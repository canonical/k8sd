package cilium

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/canonical/k8sd/pkg/client/helm"
	"github.com/canonical/k8sd/pkg/client/kubernetes"
	"github.com/canonical/k8sd/pkg/k8sd/types"
	"github.com/canonical/k8sd/pkg/log"
	"github.com/canonical/k8sd/pkg/snap"
	"github.com/canonical/k8sd/pkg/utils"
	"github.com/canonical/k8sd/pkg/utils/control"
	mctypes "github.com/canonical/microcluster/v3/microcluster/types"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	NetworkDeleteFailedMsgTmpl = "Failed to delete Cilium Network, the error was: %v"
	NetworkDeployFailedMsgTmpl = "Failed to deploy Cilium Network, the error was: %v"
)

// required for unittests.
var (
	GetMountPath            = utils.GetMountPath
	GetMountPropagationType = utils.GetMountPropagationType
)

// Cilium uses vxlan encapsulation protocol by default. Since we are using the default
// cilium tunnel encapsulation protocol, we have to make sure that Cilium's vxlan is the
// only interface using the default vxlan port. Otherwise, Cilium might conflict with
// other tools such as fan-netwotking, which use the same vxlan destination port.
func checkAndSanitizeCiliumVXLAN(port int) error {
	vxlanDevices, err := utils.ListVXLANInterfaces()
	if err != nil {
		return fmt.Errorf("listing vxlan interfaces failed: %w", err)
	}

	for _, vxlanDevice := range vxlanDevices {
		if vxlanDevice.Port == nil {
			// This vxlan interface does not have a port set
			// or it was not included in the output of `ip -d -j link list type vxlan`.
			continue
		}

		devicePort := *vxlanDevice.Port

		if devicePort == port && vxlanDevice.Name != ciliumVXLANDeviceName {
			return fmt.Errorf("interface %s uses the same destination port as cilium. Please consider changing the Cilium tunnel port", vxlanDevice.Name)
		}
	}

	return nil
}

// ApplyNetwork will deploy Cilium when network.Enabled is true.
// ApplyNetwork will remove Cilium when network.Enabled is false.
// ApplyNetwork requires that bpf and cgroups2 are already mounted and available when running under strict snap confinement. If they are not, it will fail (since Cilium will not have the required permissions to mount them).
// ApplyNetwork requires that `/sys` is mounted as a shared mount when running under classic snap confinement. This is to ensure that Cilium will be able to automatically mount bpf and cgroups2 on the pods.
// ApplyNetwork will always return a FeatureStatus indicating the current status of the
// deployment.
// ApplyNetwork returns an error if anything fails. The error is also wrapped in the .Message field of the
// returned FeatureStatus.
func ApplyNetwork(ctx context.Context, snap snap.Snap, s mctypes.State, apiserver types.APIServer, network types.Network, annotations types.Annotations) (types.FeatureStatus, error) {
	m := snap.HelmClient()

	if !network.GetEnabled() {
		if _, err := m.Apply(ctx, ChartCilium, helm.StateDeleted, nil); err != nil {
			err = fmt.Errorf("failed to uninstall network: %w", err)
			return types.FeatureStatus{
				Enabled: false,
				Version: CiliumAgentImageTag,
				Message: fmt.Sprintf(NetworkDeleteFailedMsgTmpl, err),
			}, err
		}
		return types.FeatureStatus{
			Enabled: false,
			Version: CiliumAgentImageTag,
			Message: DisabledMsg,
		}, nil
	}

	config, err := internalConfig(annotations)
	if err != nil {
		err = fmt.Errorf("failed to parse annotations: %w", err)
		return types.FeatureStatus{
			Enabled: false,
			Version: CiliumAgentImageTag,
			Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
		}, err
	}

	localhostAddress, err := utils.GetLocalhostAddress()
	if err != nil {
		err = fmt.Errorf("failed to determine localhost address: %w", err)
		return types.FeatureStatus{
			Enabled: false,
			Version: CiliumAgentImageTag,
			Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
		}, err
	}

	nodeIP := net.ParseIP(s.Address().Hostname())
	if nodeIP == nil {
		err = fmt.Errorf("failed to parse node IP address %q", s.Address().Hostname())
		return types.FeatureStatus{
			Enabled: false,
			Version: CiliumAgentImageTag,
			Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
		}, err
	}

	ipv4CIDR, ipv6CIDR, err := utils.SplitCIDRStrings(network.GetPodCIDR())
	if err != nil {
		err = fmt.Errorf("invalid kube-proxy --cluster-cidr value: %w", err)
		return types.FeatureStatus{
			Enabled: false,
			Version: CiliumAgentImageTag,
			Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
		}, err
	}

	ciliumNodePortValues := map[string]any{
		"enabled": true,
		// With kube-proxy replacement enabled, we can safely enable the health check
		// since kube-proxy won't be running and won't conflict with the health check port
		"enableHealthCheck": true,
	}

	if config.directRoutingDevice != "" {
		ciliumNodePortValues["directRoutingDevice"] = config.directRoutingDevice
	}

	if err := checkAndSanitizeCiliumVXLAN(config.tunnelPort); err != nil {
		return types.FeatureStatus{
			Enabled: false,
			Version: CiliumAgentImageTag,
			Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
		}, err
	}

	bpfValues := map[string]any{}
	if config.vlanBPFBypass != nil {
		bpfValues["vlanBypass"] = config.vlanBPFBypass
	}

	values := map[string]any{
		"bpf": bpfValues,
		"image": map[string]any{
			"repository": ciliumAgentImageRepo,
			"tag":        CiliumAgentImageTag,
			"useDigest":  false,
		},
		"socketLB": map[string]any{
			"enabled": true,
		},
		"cni": map[string]any{
			"confPath":     "/etc/cni/net.d",
			"binPath":      snap.CNIBinDir(),
			"exclusive":    config.cniExclusive,
			"chainingMode": "portmap",
		},
		"sctp": map[string]any{
			"enabled": config.sctpEnabled,
		},
		"operator": map[string]any{
			"replicas": 1,
			"image": map[string]any{
				"repository": ciliumOperatorImageRepo,
				"tag":        ciliumOperatorImageTag,
				"useDigest":  false,
			},
		},
		"ipv4": map[string]any{
			"enabled": ipv4CIDR != "",
		},
		"ipv6": map[string]any{
			"enabled": ipv6CIDR != "",
		},
		"ipam": map[string]any{
			"operator": map[string]any{
				"clusterPoolIPv4PodCIDRList": ipv4CIDR,
				"clusterPoolIPv6PodCIDRList": ipv6CIDR,
			},
		},
		"envoy": map[string]any{
			"enabled": false, // 1.16+ installs envoy as a standalone daemonset by default if not explicitly disabled
		},
		// Enable kube-proxy replacement mode so that Cilium handles all kube-proxy functionality
		// https://docs.cilium.io/en/v1.15/network/kubernetes/kubeproxy-free/
		"kubeProxyReplacement":     true,
		"nodePort":                 ciliumNodePortValues,
		"disableEnvoyVersionCheck": true,
		// socketLB requires an endpoint to the apiserver that's not managed by the kube-proxy
		// so we point to the localhost:secureport to talk to either the kube-apiserver or the kube-apiserver-proxy
		"k8sServiceHost": strings.Trim(localhostAddress.String(), "[]"), // Cilium already adds the brackets for ipv6 addresses, so we need to remove them
		"k8sServicePort": apiserver.GetSecurePort(),
		// This flag enables the runtime device detection which is set to true by default in Cilium 1.16+
		"enableRuntimeDeviceDetection": true,
		"sessionAffinity":              true,
		"loadBalancer": map[string]any{
			"protocolDifferentiation": map[string]any{
				"enabled": true,
			},
		},
		"tunnelPort": config.tunnelPort,
	}

	// Revert these values to default in case they were changed in previous versions
	if ipv4CIDR == "" && ipv6CIDR != "" {
		values["routingMode"] = "tunnel"
		values["ipv6NativeRoutingCIDR"] = ""
		values["autoDirectNodeRoutes"] = false
	}

	if config.devices != "" {
		values["devices"] = config.devices
	}

	if snap.Strict() {
		bpfMnt, err := GetMountPath("bpf")
		if err != nil {
			err = fmt.Errorf("failed to get bpf mount path: %w", err)
			return types.FeatureStatus{
				Enabled: false,
				Version: CiliumAgentImageTag,
				Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
			}, err
		}

		cgrMnt, err := GetMountPath("cgroup2")
		if err != nil {
			err = fmt.Errorf("failed to get cgroup2 mount path: %w", err)
			return types.FeatureStatus{
				Enabled: false,
				Version: CiliumAgentImageTag,
				Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
			}, err
		}

		bpfValues["autoMount"] = map[string]any{
			"enabled": false,
		}
		bpfValues["root"] = bpfMnt
		values["cgroup"] = map[string]any{
			"autoMount": map[string]any{
				"enabled": false,
			},
			"hostRoot": cgrMnt,
		}
		// Strict containerd drops CAP_SYS_MODULE from its bounding set; host modules load via snapd.
		values["securityContext"] = map[string]any{
			"capabilities": map[string]any{
				"ciliumAgent": []string{
					"CHOWN",
					"KILL",
					"NET_ADMIN",
					"NET_RAW",
					"IPC_LOCK",
					"SYS_ADMIN",
					"SYS_RESOURCE",
					"DAC_OVERRIDE",
					"FOWNER",
					"SETGID",
					"SETUID",
					"SYSLOG",
				},
				"cleanCiliumState": []string{
					"NET_ADMIN",
					"SYS_ADMIN",
					"SYS_RESOURCE",
				},
			},
		}
	} else {
		pt, err := GetMountPropagationType("/sys")
		if err != nil {
			err = fmt.Errorf("failed to get mount propagation type for /sys: %w", err)
			return types.FeatureStatus{
				Enabled: false,
				Version: CiliumAgentImageTag,
				Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
			}, err
		}
		if pt == utils.MountPropagationPrivate {
			onLXD, err := snap.OnLXD(ctx)
			if err != nil {
				logger := log.FromContext(ctx)
				logger.Error(err, "Failed to check if running on LXD")
			}
			if onLXD {
				err := fmt.Errorf("/sys is not a shared mount on the LXD container, this might be resolved by updating LXD on the host to version 5.0.2 or newer")
				return types.FeatureStatus{
					Enabled: false,
					Version: CiliumAgentImageTag,
					Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
				}, err
			}

			err = fmt.Errorf("/sys is not a shared mount")
			return types.FeatureStatus{
				Enabled: false,
				Version: CiliumAgentImageTag,
				Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
			}, err
		}
	}

	changed, err := m.Apply(ctx, ChartCilium, helm.StatePresent, values)
	if err != nil {
		err = fmt.Errorf("failed to enable network: %w", err)
		return types.FeatureStatus{
			Enabled: false,
			Version: CiliumAgentImageTag,
			Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
		}, err
	}

	needsRestart, err := ciliumNeedsRolloutRestart(ctx, snap, ChartCilium, changed)
	if err != nil {
		err = fmt.Errorf("failed to check if cilium rollout restart is needed: %w", err)
		return types.FeatureStatus{
			Enabled: false,
			Version: CiliumAgentImageTag,
			Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
		}, err
	}

	if !needsRestart {
		return types.FeatureStatus{
			Enabled: true,
			Version: CiliumAgentImageTag,
			Message: EnabledMsg,
		}, nil
	}
	if err := rolloutRestartCilium(ctx, snap, 3); err != nil {
		err = fmt.Errorf("failed to rollout restart cilium to apply new network configuration: %w", err)
		return types.FeatureStatus{
			Enabled: false,
			Version: CiliumAgentImageTag,
			Message: fmt.Sprintf(NetworkDeployFailedMsgTmpl, err),
		}, err
	}

	return types.FeatureStatus{
		Enabled: true,
		Version: CiliumAgentImageTag,
		Message: EnabledMsg,
	}, nil
}

func workloadNeedsRestart(annotations map[string]string, lastDeployed time.Time) bool {
	if annotations == nil {
		return true
	}
	restartedAtStr := annotations[kubernetes.RestartedAtAnnotation]
	if restartedAtStr == "" {
		return true
	}
	restartedAt, err := time.Parse(time.RFC3339Nano, restartedAtStr)
	if err != nil {
		return true
	}
	return restartedAt.Truncate(time.Second).Before(lastDeployed.Truncate(time.Second))
}

func ciliumNeedsRolloutRestart(ctx context.Context, snap snap.Snap, chart helm.InstallableChart, changed bool) (bool, error) {
	if changed {
		return true, nil
	}

	lastDeployed, deployed, err := snap.HelmClient().GetLastDeployed(ctx, chart)
	if err != nil {
		return false, fmt.Errorf("failed to get last deployed time for chart %s: %w", chart.Name, err)
	}
	if !deployed {
		return false, nil
	}

	client, err := snap.KubernetesClient("")
	if err != nil {
		return false, fmt.Errorf("failed to create kubernetes client: %w", err)
	}

	ds, err := client.AppsV1().DaemonSets(chart.Namespace).Get(ctx, "cilium", metav1.GetOptions{})
	if err != nil {
		return false, fmt.Errorf("failed to get cilium daemonset: %w", err)
	}
	if workloadNeedsRestart(ds.Spec.Template.Annotations, lastDeployed) {
		return true, nil
	}

	dep, err := client.AppsV1().Deployments(chart.Namespace).Get(ctx, "cilium-operator", metav1.GetOptions{})
	if err != nil {
		return false, fmt.Errorf("failed to get cilium-operator deployment: %w", err)
	}
	if workloadNeedsRestart(dep.Spec.Template.Annotations, lastDeployed) {
		return true, nil
	}

	return false, nil
}

func rolloutRestartCilium(ctx context.Context, snap snap.Snap, attempts int) error {
	client, err := snap.KubernetesClient("")
	if err != nil {
		return fmt.Errorf("failed to create kubernetes client: %w", err)
	}

	if err := control.RetryFor(ctx, attempts, 0, func() error {
		if err := client.RestartDeployment(ctx, "cilium-operator", "kube-system"); err != nil {
			return fmt.Errorf("failed to restart cilium-operator deployment: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("failed to restart cilium-operator deployment after %d attempts: %w", attempts, err)
	}

	if err := control.RetryFor(ctx, attempts, 0, func() error {
		if err := client.RestartDaemonset(ctx, "cilium", "kube-system"); err != nil {
			return fmt.Errorf("failed to restart cilium daemonset: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("failed to restart cilium daemonset after %d attempts: %w", attempts, err)
	}

	return nil
}
