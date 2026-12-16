package localpv

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/canonical/k8sd/pkg/client/helm"
	"github.com/canonical/k8sd/pkg/k8sd/types"
	"github.com/canonical/k8sd/pkg/snap"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	storageClassName    = "csi-rawfile-default"
	enabledMsg          = "enabled at %s"
	disabledMsg         = "disabled"
	deployFailedMsgTmpl = "Failed to deploy Local Storage, the error was: %v"
	deleteFailedMsgTmpl = "Failed to delete Local Storage, the error was: %v"
)

// ApplyLocalStorage deploys the rawfile-localpv CSI driver when cfg.Enabled is true
// and removes both the Helm release and its StorageClass when cfg.Enabled is false.
func ApplyLocalStorage(ctx context.Context, snap snap.Snap, cfg types.LocalStorage, _ types.Annotations) (types.FeatureStatus, error) {
	m := snap.HelmClient()

	if !cfg.GetEnabled() {
		if _, err := m.Apply(ctx, Chart, helm.StateDeleted, nil); err != nil {
			err = fmt.Errorf("failed to delete rawfile-localpv helm package: %w", err)
			return types.FeatureStatus{
				Enabled: false,
				Version: ImageTag,
				Message: fmt.Sprintf(deleteFailedMsgTmpl, err),
			}, err
		}
		if err := deleteStorageClass(ctx, snap); err != nil {
			err = fmt.Errorf("failed to delete storage class %s: %w", storageClassName, err)
			return types.FeatureStatus{
				Enabled: false,
				Version: ImageTag,
				Message: fmt.Sprintf(deleteFailedMsgTmpl, err),
			}, err
		}
		return types.FeatureStatus{
			Enabled: false,
			Version: ImageTag,
			Message: disabledMsg,
		}, nil
	}

	values := map[string]any{
		// Keep legacy resource names and selector labels for an in-place DaemonSet upgrade.
		"nameOverride":     "rawfile-csi",
		"fullnameOverride": "ck-storage-rawfile-csi",
		"image": map[string]any{
			"registry":   imageRegistry,
			"repository": imageRepo,
			"tag":        ImageTag,
		},
		"csiSideCars": map[string]any{
			"image": map[string]any{
				"registry": imageRegistry,
			},
		},
		"analytics": map[string]any{
			"enabled":          false,
			"gaDnsNameservers": "",
		},
		// Let the chart generate and preserve the internal-gRPC auth secret via Helm lookup.
		"auth": map[string]any{
			"enabled": true,
		},
		"capabilities": map[string]any{
			"resize": map[string]any{
				"enabled": true,
			},
			"apiServer": map[string]any{
				"enabled": false,
			},
			"snapshots": map[string]any{
				"enabled": false,
			},
		},
		"crds": map[string]any{
			"enabled": false,
		},
		"metrics": map[string]any{
			"enabled": true,
			"serviceMonitor": map[string]any{
				"enabled": false,
			},
		},
		"controller": map[string]any{
			"externalResizer": map[string]any{
				"image": map[string]any{
					"repository": csiResizerRepo,
					"tag":        csiResizerTag,
				},
			},
		},
		"node": map[string]any{
			"defaultPool": "default",
			"storagePools": map[string]any{
				"default": map[string]any{
					"path": cfg.GetLocalPath(),
				},
			},
			"metadataDirPath": filepath.Join(cfg.GetLocalPath(), "meta"),
			"kubeletPath":     snap.KubeletRootDir(),
			// Upstream v0.16.0 leaves node tolerations empty; preserve tainted-node scheduling.
			"tolerations": []map[string]any{
				{
					"operator": "Exists",
				},
			},
			"driverRegistrar": map[string]any{
				"image": map[string]any{
					"repository": csiNodeDriverRegistrarRepo,
					"tag":        csiNodeDriverRegistrarTag,
				},
			},
			"externalProvisioner": map[string]any{
				"image": map[string]any{
					"repository": csiProvisionerRepo,
					"tag":        csiProvisionerTag,
				},
			},
			"externalSnapshotter": map[string]any{
				"image": map[string]any{
					"repository": csiSnapshotterRepo,
					"tag":        csiSnapshotterTag,
				},
			},
			"snapshotController": map[string]any{
				"enabled": false,
			},
		},
		"storageClasses": []map[string]any{
			{
				"name":                 storageClassName,
				"enabled":              true,
				"isDefault":            cfg.GetDefault(),
				"reclaimPolicy":        cfg.GetReclaimPolicy(),
				"volumeBindingMode":    "WaitForFirstConsumer",
				"allowVolumeExpansion": true,
				"fsType":               "ext4",
				// Preserve sparse files; v0.16.0 defaults to thick provisioning.
				"thinProvision": "true",
				// Explicit empty string avoids Sprig toString(nil) rendering "<nil>".
				"copyOnWrite": "",
			},
		},
		// Empty list prevents the snapshotclass hook from running without snapshot CRDs.
		"snapshotClasses": []map[string]any{},
	}

	if _, err := m.Apply(ctx, Chart, helm.StatePresent, values); err != nil {
		err = fmt.Errorf("failed to install rawfile-localpv helm package: %w", err)
		return types.FeatureStatus{
			Enabled: false,
			Version: ImageTag,
			Message: fmt.Sprintf(deployFailedMsgTmpl, err),
		}, err
	}

	return types.FeatureStatus{
		Enabled: true,
		Version: ImageTag,
		Message: fmt.Sprintf(enabledMsg, cfg.GetLocalPath()),
	}, nil
}

// deleteStorageClass removes the hook-managed StorageClass left behind by helm uninstall.
func deleteStorageClass(ctx context.Context, snap snap.Snap) error {
	client, err := snap.KubernetesClient("")
	if err != nil {
		return fmt.Errorf("failed to create kubernetes client: %w", err)
	}
	if err := client.StorageV1().StorageClasses().Delete(ctx, storageClassName, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}
