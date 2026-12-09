package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	apiv2 "github.com/canonical/k8s-snap-api/v2/api"
	"github.com/canonical/k8sd/pkg/client/kubernetes"
	"github.com/canonical/k8sd/pkg/k8sd/api/impl"
	"github.com/canonical/k8sd/pkg/k8sd/database"
	databaseutil "github.com/canonical/k8sd/pkg/k8sd/database/util"
	"github.com/canonical/k8sd/pkg/k8sd/features"
	"github.com/canonical/k8sd/pkg/k8sd/types"
	"github.com/canonical/k8sd/pkg/log"
	mctypes "github.com/canonical/microcluster/v3/microcluster/types"
)

func (e *Endpoints) getClusterStatus(s mctypes.State, r *http.Request) mctypes.Response {
	ctx := log.NewContext(r.Context(), log.FromContext(r.Context()).WithValues("endpoint", "getClusterStatus"))

	// fail if node is not initialized yet
	if err := s.Database().IsOpen(ctx); err != nil {
		return mctypes.Unavailable(fmt.Errorf("daemon not yet initialized"))
	}

	members, err := impl.GetClusterMembers(ctx, e.provider.Snap())
	if err != nil {
		return mctypes.InternalError(fmt.Errorf("failed to get cluster members: %w", err))
	}
	config, err := databaseutil.GetClusterConfig(ctx, s)
	if err != nil {
		return mctypes.InternalError(fmt.Errorf("failed to get cluster config: %w", err))
	}

	client, err := e.provider.Snap().KubernetesClient("")
	if err != nil {
		return mctypes.InternalError(fmt.Errorf("failed to create k8s client: %w", err))
	}

	ready, err := e.clusterIsReady(ctx, strings.ToLower(s.Name()), config, client)
	if err != nil {
		return mctypes.InternalError(err)
	}

	var statuses map[types.FeatureName]types.FeatureStatus
	if err := s.Database().Transaction(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		statuses, err = database.GetFeatureStatuses(r.Context(), tx)
		if err != nil {
			return fmt.Errorf("failed to get feature statuses: %w", err)
		}
		return nil
	}); err != nil {
		return mctypes.InternalError(fmt.Errorf("database transaction failed: %w", err))
	}

	return mctypes.SyncResponse(true, &apiv2.ClusterStatusResponse{
		ClusterStatus: apiv2.ClusterStatus{
			Ready:   ready,
			Members: members,
			Config:  config.ToUserFacing(),
			Datastore: apiv2.Datastore{
				Type:    config.Datastore.GetType(),
				Servers: config.Datastore.GetExternalServers(),
			},
			DNS:           statuses[features.DNS].ToAPI(),
			Network:       statuses[features.Network].ToAPI(),
			LoadBalancer:  statuses[features.LoadBalancer].ToAPI(),
			Ingress:       statuses[features.Ingress].ToAPI(),
			Gateway:       statuses[features.Gateway].ToAPI(),
			MetricsServer: statuses[features.MetricsServer].ToAPI(),
			LocalStorage:  statuses[features.LocalStorage].ToAPI(),
		},
	})
}

// clusterIsReady reports whether the cluster is ready. nodeName is the Kubernetes node name of the local node.
func (e *Endpoints) clusterIsReady(ctx context.Context, nodeName string, config types.ClusterConfig, client *kubernetes.Client) (bool, error) {
	log := log.FromContext(ctx)

	ready, err := client.HasReadyNodes(ctx)
	if err != nil {
		return false, fmt.Errorf("failed to check if cluster has ready nodes: %w", err)
	}

	if config.DNS.GetEnabled() {
		if err := e.checkKubeletClusterDNS(ctx, nodeName, client); err != nil {
			log.Error(err, "kubelet does not have the correct cluster DNS")
			ready = false
		}
	}

	if config.Network.GetEnabled() {
		if err := features.StatusChecks.CheckNetwork(ctx, e.provider.Snap()); err != nil {
			log.Error(err, "network pods are not ready")
			ready = false
		}
	}

	return ready, nil
}

// checkKubeletClusterDNS checks if the cluster DNS of the running kubelet of the local node
// matches the coredns service clusterIP.
func (e *Endpoints) checkKubeletClusterDNS(ctx context.Context, nodeName string, client *kubernetes.Client) error {
	// this is similar to what we do in the coredns feature to get the cluster IP and update kubelet.
	// note that this is a bit brittle and might break if we change e.g. the coredns service name or namespace.
	corednsClusterIP, err := client.GetServiceClusterIP(ctx, "coredns", "kube-system")
	if err != nil {
		return fmt.Errorf("failed to get coredns service cluster IP: %w", err)
	}

	if corednsClusterIP == "" {
		return errors.New("coredns does not have a cluster IP yet")
	}

	clusterDNS, err := client.GetKubeletClusterDNS(ctx, nodeName)
	if err != nil {
		return err
	}

	if kubeletDNS := strings.Join(clusterDNS, ","); kubeletDNS != corednsClusterIP {
		return fmt.Errorf("kubelet cluster DNS %q does not match coredns service clusterIP %q", kubeletDNS, corednsClusterIP)
	}

	return nil
}
