package controllers

import (
	"context"
	"crypto/rsa"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/canonical/k8sd/pkg/k8sd/types"
	"github.com/canonical/k8sd/pkg/log"
	"github.com/canonical/k8sd/pkg/snap"
	snaputil "github.com/canonical/k8sd/pkg/snap/util"
	"github.com/canonical/k8sd/pkg/snap/util/cleanup"
	"github.com/canonical/k8sd/pkg/utils"
	"github.com/canonical/k8sd/pkg/utils/control"
	v1 "k8s.io/api/core/v1"
)

type NodeConfigurationController struct {
	snap      snap.Snap
	waitReady func()
	// reconciledCh is used to notify that the controller has finished its reconciliation loop.
	reconciledCh         chan struct{}
	watchDuration        time.Duration
	removeKubeProxyRules func(context.Context, snap.Snap)
}

func NewNodeConfigurationController(snap snap.Snap, waitReady func(),
	watchDuration time.Duration,
) *NodeConfigurationController {
	return &NodeConfigurationController{
		snap:                 snap,
		waitReady:            waitReady,
		reconciledCh:         make(chan struct{}, 1),
		watchDuration:        watchDuration,
		removeKubeProxyRules: cleanup.RemoveKubeProxyRules,
	}
}

// WithRemoveKubeProxyRules sets the function used to remove kube-proxy iptables rules.
func (c *NodeConfigurationController) WithRemoveKubeProxyRules(fn func(context.Context, snap.Snap)) *NodeConfigurationController {
	c.removeKubeProxyRules = fn
	return c
}

func (c *NodeConfigurationController) Run(ctx context.Context, getRSAKey func(context.Context) (*rsa.PublicKey, error),
	updateKubeProxyEnabled func(context.Context, bool) error,
) {
	ctx = log.NewContext(ctx, log.FromContext(ctx).WithValues("controller", "node-configuration"))
	log := log.FromContext(ctx)

	log.Info("Waiting for node to be ready")
	// wait for microcluster node to be ready
	c.waitReady()

	log.Info("Starting node configuration controller")

	for {
		client, err := getNewK8sClientWithRetries(ctx, c.snap, false)
		if err != nil {
			log.Error(err, "Failed to create a Kubernetes client")
		} else {
			// Bound each watch iteration so the seed Get re-runs periodically even
			// when the ConfigMap is in steady state and no watch events arrive.
			watchCtx, cancel := context.WithTimeout(ctx, c.watchDuration)
			if err := client.WatchConfigMap(watchCtx, "kube-system", "k8sd-config", func(configMap *v1.ConfigMap) error {
				err := c.reconcile(ctx, configMap, getRSAKey, updateKubeProxyEnabled)
				c.notifyReconciled()
				return err
			}); err != nil {
				// This also can fail during bootstrapping/start up when api-server is not ready
				// So the watch requests get connection refused replies
				log.WithValues("name", "k8sd-config", "namespace", "kube-system").Error(err, "Failed to watch configmap")
			}
			cancel()
		}

		select {
		case c.reconciledCh <- struct{}{}:
		default:
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (c *NodeConfigurationController) reconcile(ctx context.Context, configMap *v1.ConfigMap, getRSAKey func(context.Context) (*rsa.PublicKey, error),
	updateKubeProxyEnabled func(context.Context, bool) error,
) error {
	log := log.FromContext(ctx)

	key, err := getRSAKey(ctx)
	if err != nil {
		return fmt.Errorf("failed to load the RSA public key: %w", err)
	}
	nodeConfig, err := types.ConfigMapToClusterConfig(configMap.Data, key)
	if err != nil {
		return fmt.Errorf("failed to parse configmap data to cluster config: %w", err)
	}

	// The cluster DNS and domain are set in the dynamic kubelet configuration drop-in. They are also updated as
	// command-line flags when kubelet still gets them as flags (e.g. through extra arguments), as flags override
	// the configuration files. --cloud-provider only exists as a flag.
	currentArgs, err := utils.ParseArgumentFile(filepath.Join(c.snap.ServiceArgumentsDir(), "kubelet"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to read kubelet arguments: %w", err)
	}

	updateArgs := make(map[string]string)
	var deleteArgs []string

	for _, loop := range []struct {
		val      *string
		arg      string
		flagOnly bool
	}{
		{arg: "--cloud-provider", val: nodeConfig.Kubelet.CloudProvider, flagOnly: true},
		{arg: "--cluster-dns", val: nodeConfig.Kubelet.ClusterDNS},
		{arg: "--cluster-domain", val: nodeConfig.Kubelet.ClusterDomain},
	} {
		if _, isFlag := currentArgs[loop.arg]; !loop.flagOnly && !isFlag {
			continue
		}
		switch {
		case loop.val == nil:
			// value is not set in the configmap, no-op
		case *loop.val == "":
			// value is set in the configmap to the empty string, delete argument
			deleteArgs = append(deleteArgs, loop.arg)
		case *loop.val != "":
			// value is set in the configmap, update argument
			updateArgs[loop.arg] = *loop.val
		}
	}

	argsChanged, err := snaputil.UpdateServiceArguments(c.snap, "kubelet", updateArgs, deleteArgs)
	if err != nil {
		return fmt.Errorf("failed to update kubelet arguments: %w", err)
	}
	configChanged, err := snaputil.UpdateKubeletDynamicConfig(c.snap, nodeConfig.Kubelet.ClusterDNS, nodeConfig.Kubelet.ClusterDomain)
	if err != nil {
		return fmt.Errorf("failed to update kubelet configuration: %w", err)
	}

	if argsChanged || configChanged {
		log.Info("Kubelet configuration changed, restarting kubelet", "updateArgs", updateArgs, "deleteArgs", deleteArgs, "configChanged", configChanged)
		// This may fail if other controllers try to restart the services at the same time, hence the retry.
		if err := control.RetryFor(ctx, 5, 5*time.Second, func() error {
			if err := c.snap.RestartServices(ctx, []string{"kubelet"}); err != nil {
				return fmt.Errorf("failed to restart kubelet to apply node configuration: %w", err)
			}
			return nil
		}); err != nil {
			return fmt.Errorf("failed after retry: %w", err)
		}
	}

	kubeProxyEnabled := nodeConfig.Network.GetKubeProxyEnabled()
	if err := snap.WithKubeProxyStateLock(func() error {
		if kubeProxyEnabled {
			if err := snaputil.MarkKubeProxyDisabled(c.snap, false); err != nil {
				return fmt.Errorf("failed to clear kube-proxy disabled marker: %w", err)
			}
			if err := control.RetryFor(ctx, 5, 5*time.Second, func() error {
				return c.snap.StartServices(ctx, []string{"kube-proxy"})
			}); err != nil {
				return fmt.Errorf("failed to start kube-proxy: %w", err)
			}
			return nil
		}

		alreadyDisabled, err := snaputil.IsKubeProxyDisabled(c.snap)
		if err != nil {
			return fmt.Errorf("failed to check kube-proxy disabled state: %w", err)
		}
		if !alreadyDisabled {
			if err := control.RetryFor(ctx, 5, 5*time.Second, func() error {
				return c.snap.StopServices(ctx, []string{"kube-proxy"})
			}); err != nil {
				return fmt.Errorf("failed to stop kube-proxy: %w", err)
			}
			// Rule cleanup is best effort: kube-proxy --cleanup exits non-zero even
			// when there is nothing to remove, so its result must not block the
			// disabled marker or the reconcile loop would retry forever.
			c.removeKubeProxyRules(ctx, c.snap)
			if err := snaputil.MarkKubeProxyDisabled(c.snap, true); err != nil {
				return fmt.Errorf("failed to mark kube-proxy as disabled: %w", err)
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := updateKubeProxyEnabled(ctx, kubeProxyEnabled); err != nil {
		return fmt.Errorf("failed to update kube-proxy enabled state: %w", err)
	}
	return nil
}

// ReconciledCh returns the channel where the controller pushes when a reconciliation loop is finished.
func (c *NodeConfigurationController) ReconciledCh() <-chan struct{} {
	return c.reconciledCh
}

func (c *NodeConfigurationController) notifyReconciled() {
	select {
	case c.reconciledCh <- struct{}{}:
	default:
	}
}
