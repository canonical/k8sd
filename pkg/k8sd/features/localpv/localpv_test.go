package localpv_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/canonical/k8sd/pkg/client/helm"
	helmmock "github.com/canonical/k8sd/pkg/client/helm/mock"
	"github.com/canonical/k8sd/pkg/client/kubernetes"
	"github.com/canonical/k8sd/pkg/k8sd/features/localpv"
	"github.com/canonical/k8sd/pkg/k8sd/images"
	"github.com/canonical/k8sd/pkg/k8sd/types"
	snapmock "github.com/canonical/k8sd/pkg/snap/mock"
	. "github.com/onsi/gomega"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clientgotesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
)

func TestChartAndImages(t *testing.T) {
	g := NewWithT(t)

	g.Expect(localpv.Chart.Name).To(Equal("ck-storage"))
	g.Expect(localpv.Chart.Namespace).To(Equal("kube-system"))
	g.Expect(localpv.Chart.ManifestPath).To(Equal(filepath.Join("charts", "rawfile-localpv-0.16.0.tgz")))
	g.Expect(localpv.ImageTag).To(Equal("0.16.0-ck0"))

	g.Expect(images.Images()).To(ContainElements(
		"ghcr.io/canonical/rawfile-localpv:0.16.0-ck0",
		"ghcr.io/canonical/csi-node-driver-registrar:2.17.0-ck0",
		"ghcr.io/canonical/csi-provisioner:6.3.0-ck0",
		"ghcr.io/canonical/csi-resizer:2.2.1-ck0",
		"ghcr.io/canonical/csi-snapshotter:8.6.0-ck0",
	))
}

func TestDisabled(t *testing.T) {
	t.Run("HelmApplyFails", func(t *testing.T) {
		g := NewWithT(t)

		applyErr := errors.New("failed to apply")
		helmM := &helmmock.Mock{
			ApplyErr: applyErr,
		}
		clientset := fake.NewSimpleClientset(&storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name: "csi-rawfile-default",
			},
		})
		snapM := &snapmock.Snap{
			Mock: snapmock.Mock{
				HelmClient:       helmM,
				KubernetesClient: &kubernetes.Client{Interface: clientset},
			},
		}
		cfg := types.LocalStorage{
			Enabled: ptr.To(false),
		}

		status, err := localpv.ApplyLocalStorage(context.Background(), snapM, cfg, nil)

		g.Expect(err).To(MatchError(applyErr))
		g.Expect(status.Enabled).To(BeFalse())
		g.Expect(status.Message).To(ContainSubstring(applyErr.Error()))
		g.Expect(status.Version).To(Equal(localpv.ImageTag))
		g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

		callArgs := helmM.ApplyCalledWith[0]
		g.Expect(callArgs.Chart).To(Equal(localpv.Chart))
		g.Expect(callArgs.State).To(Equal(helm.StateDeleted))
		g.Expect(callArgs.Values).To(BeNil())

		_, getErr := clientset.StorageV1().StorageClasses().Get(context.Background(), "csi-rawfile-default", metav1.GetOptions{})
		g.Expect(getErr).ToNot(HaveOccurred())
	})

	t.Run("KubernetesClientFails", func(t *testing.T) {
		g := NewWithT(t)

		clientErr := errors.New("failed to create client")
		helmM := &helmmock.Mock{}
		snapM := &snapmock.Snap{
			Mock: snapmock.Mock{
				HelmClient:          helmM,
				KubernetesClientErr: clientErr,
			},
		}
		cfg := types.LocalStorage{
			Enabled: ptr.To(false),
		}

		status, err := localpv.ApplyLocalStorage(context.Background(), snapM, cfg, nil)

		g.Expect(err).To(MatchError(clientErr))
		g.Expect(status.Enabled).To(BeFalse())
		g.Expect(status.Message).To(ContainSubstring(clientErr.Error()))
		g.Expect(status.Version).To(Equal(localpv.ImageTag))
		g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

		callArgs := helmM.ApplyCalledWith[0]
		g.Expect(callArgs.Chart).To(Equal(localpv.Chart))
		g.Expect(callArgs.State).To(Equal(helm.StateDeleted))
		g.Expect(callArgs.Values).To(BeNil())
	})

	t.Run("DeleteStorageClassFails", func(t *testing.T) {
		g := NewWithT(t)

		deleteErr := errors.New("forbidden")
		helmM := &helmmock.Mock{}
		clientset := fake.NewSimpleClientset(&storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name: "csi-rawfile-default",
			},
		})
		clientset.PrependReactor("delete", "storageclasses", func(_ clientgotesting.Action) (bool, runtime.Object, error) {
			return true, nil, deleteErr
		})
		snapM := &snapmock.Snap{
			Mock: snapmock.Mock{
				HelmClient:       helmM,
				KubernetesClient: &kubernetes.Client{Interface: clientset},
			},
		}
		cfg := types.LocalStorage{
			Enabled: ptr.To(false),
		}

		status, err := localpv.ApplyLocalStorage(context.Background(), snapM, cfg, nil)

		g.Expect(err).To(MatchError(deleteErr))
		g.Expect(status.Enabled).To(BeFalse())
		g.Expect(status.Message).To(ContainSubstring(deleteErr.Error()))
		g.Expect(status.Version).To(Equal(localpv.ImageTag))
	})

	t.Run("StorageClassAlreadyAbsent", func(t *testing.T) {
		g := NewWithT(t)

		helmM := &helmmock.Mock{}
		clientset := fake.NewSimpleClientset()
		snapM := &snapmock.Snap{
			Mock: snapmock.Mock{
				HelmClient:       helmM,
				KubernetesClient: &kubernetes.Client{Interface: clientset},
			},
		}
		cfg := types.LocalStorage{
			Enabled: ptr.To(false),
		}

		status, err := localpv.ApplyLocalStorage(context.Background(), snapM, cfg, nil)

		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(status.Enabled).To(BeFalse())
		g.Expect(status.Message).To(Equal("disabled"))
		g.Expect(status.Version).To(Equal(localpv.ImageTag))
		g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

		callArgs := helmM.ApplyCalledWith[0]
		g.Expect(callArgs.Chart).To(Equal(localpv.Chart))
		g.Expect(callArgs.State).To(Equal(helm.StateDeleted))
		g.Expect(callArgs.Values).To(BeNil())
	})

	t.Run("Success", func(t *testing.T) {
		g := NewWithT(t)

		helmM := &helmmock.Mock{}
		clientset := fake.NewSimpleClientset(&storagev1.StorageClass{
			ObjectMeta: metav1.ObjectMeta{
				Name: "csi-rawfile-default",
			},
		})
		snapM := &snapmock.Snap{
			Mock: snapmock.Mock{
				HelmClient:       helmM,
				KubernetesClient: &kubernetes.Client{Interface: clientset},
			},
		}
		cfg := types.LocalStorage{
			Enabled: ptr.To(false),
		}

		status, err := localpv.ApplyLocalStorage(context.Background(), snapM, cfg, nil)

		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(status.Enabled).To(BeFalse())
		g.Expect(status.Message).To(Equal("disabled"))
		g.Expect(status.Version).To(Equal(localpv.ImageTag))
		g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

		callArgs := helmM.ApplyCalledWith[0]
		g.Expect(callArgs.Chart).To(Equal(localpv.Chart))
		g.Expect(callArgs.State).To(Equal(helm.StateDeleted))
		g.Expect(callArgs.Values).To(BeNil())

		_, getErr := clientset.StorageV1().StorageClasses().Get(context.Background(), "csi-rawfile-default", metav1.GetOptions{})
		g.Expect(apierrors.IsNotFound(getErr)).To(BeTrue())
	})
}

func TestEnabled(t *testing.T) {
	t.Run("HelmApplyFails", func(t *testing.T) {
		g := NewWithT(t)

		applyErr := errors.New("failed to apply")
		helmM := &helmmock.Mock{
			ApplyErr: applyErr,
		}
		snapM := &snapmock.Snap{
			Mock: snapmock.Mock{
				HelmClient:     helmM,
				KubeletRootDir: "/var/lib/kubelet",
			},
		}
		cfg := types.LocalStorage{
			Enabled:       ptr.To(true),
			Default:       ptr.To(true),
			ReclaimPolicy: ptr.To("Delete"),
			LocalPath:     ptr.To("/var/snap/k8s/common/rawfile-storage"),
		}

		status, err := localpv.ApplyLocalStorage(context.Background(), snapM, cfg, nil)

		g.Expect(err).To(MatchError(applyErr))
		g.Expect(status.Enabled).To(BeFalse())
		g.Expect(status.Message).To(ContainSubstring(applyErr.Error()))
		g.Expect(status.Version).To(Equal(localpv.ImageTag))
		g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

		callArgs := helmM.ApplyCalledWith[0]
		g.Expect(callArgs.Chart).To(Equal(localpv.Chart))
		g.Expect(callArgs.State).To(Equal(helm.StatePresent))

		validateValues(g, callArgs.Values, cfg, snapM)
	})

	t.Run("Success", func(t *testing.T) {
		g := NewWithT(t)

		helmM := &helmmock.Mock{}
		snapM := &snapmock.Snap{
			Mock: snapmock.Mock{
				HelmClient:     helmM,
				KubeletRootDir: "/var/lib/kubelet",
			},
		}
		cfg := types.LocalStorage{
			Enabled:       ptr.To(true),
			Default:       ptr.To(true),
			ReclaimPolicy: ptr.To("Retain"),
			LocalPath:     ptr.To("/var/snap/k8s/common/rawfile-storage"),
		}

		status, err := localpv.ApplyLocalStorage(context.Background(), snapM, cfg, nil)

		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(status.Enabled).To(BeTrue())
		g.Expect(status.Message).To(Equal("enabled at /var/snap/k8s/common/rawfile-storage"))
		g.Expect(status.Version).To(Equal(localpv.ImageTag))
		g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

		callArgs := helmM.ApplyCalledWith[0]
		g.Expect(callArgs.Chart).To(Equal(localpv.Chart))
		g.Expect(callArgs.State).To(Equal(helm.StatePresent))

		validateValues(g, callArgs.Values, cfg, snapM)
	})
}

func validateValues(g Gomega, values map[string]any, cfg types.LocalStorage, snap *snapmock.Snap) {
	g.Expect(values["nameOverride"]).To(Equal("rawfile-csi"))
	g.Expect(values["fullnameOverride"]).To(Equal("ck-storage-rawfile-csi"))

	image := values["image"].(map[string]any)
	g.Expect(image["registry"]).To(Equal("ghcr.io"))
	g.Expect(image["repository"]).To(Equal("canonical/rawfile-localpv"))
	g.Expect(image["tag"]).To(Equal(localpv.ImageTag))

	csiSideCars := values["csiSideCars"].(map[string]any)
	g.Expect(csiSideCars["image"].(map[string]any)["registry"]).To(Equal("ghcr.io"))

	analytics := values["analytics"].(map[string]any)
	g.Expect(analytics["enabled"]).To(BeFalse())
	g.Expect(analytics["gaDnsNameservers"]).To(Equal(""))

	auth := values["auth"].(map[string]any)
	g.Expect(auth["enabled"]).To(BeTrue())

	capabilities := values["capabilities"].(map[string]any)
	g.Expect(capabilities["resize"].(map[string]any)["enabled"]).To(BeTrue())
	g.Expect(capabilities["apiServer"].(map[string]any)["enabled"]).To(BeFalse())
	g.Expect(capabilities["snapshots"].(map[string]any)["enabled"]).To(BeFalse())

	crds := values["crds"].(map[string]any)
	g.Expect(crds["enabled"]).To(BeFalse())

	metrics := values["metrics"].(map[string]any)
	g.Expect(metrics["enabled"]).To(BeTrue())
	g.Expect(metrics["serviceMonitor"].(map[string]any)["enabled"]).To(BeFalse())

	controller := values["controller"].(map[string]any)
	g.Expect(controller).ToNot(HaveKey("csiDriverArgs"))
	g.Expect(controller).ToNot(HaveKey("image"))
	resizerImage := controller["externalResizer"].(map[string]any)["image"].(map[string]any)
	g.Expect(resizerImage["repository"]).To(Equal("canonical/csi-resizer"))
	g.Expect(resizerImage["tag"]).To(Equal("2.2.1-ck0"))

	node := values["node"].(map[string]any)
	g.Expect(node).ToNot(HaveKey("image"))
	g.Expect(node).ToNot(HaveKey("storage"))
	g.Expect(node["defaultPool"]).To(Equal("default"))
	pools := node["storagePools"].(map[string]any)
	g.Expect(pools["default"].(map[string]any)["path"]).To(Equal(cfg.GetLocalPath()))
	g.Expect(node["metadataDirPath"]).To(Equal(filepath.Join(cfg.GetLocalPath(), "meta")))
	g.Expect(node["kubeletPath"]).To(Equal(snap.KubeletRootDir()))
	g.Expect(node["tolerations"]).To(Equal([]map[string]any{{"operator": "Exists"}}))

	registrarImage := node["driverRegistrar"].(map[string]any)["image"].(map[string]any)
	g.Expect(registrarImage["repository"]).To(Equal("canonical/csi-node-driver-registrar"))
	g.Expect(registrarImage["tag"]).To(Equal("2.17.0-ck0"))

	provisionerImage := node["externalProvisioner"].(map[string]any)["image"].(map[string]any)
	g.Expect(provisionerImage["repository"]).To(Equal("canonical/csi-provisioner"))
	g.Expect(provisionerImage["tag"]).To(Equal("6.3.0-ck0"))

	snapshotterImage := node["externalSnapshotter"].(map[string]any)["image"].(map[string]any)
	g.Expect(snapshotterImage["repository"]).To(Equal("canonical/csi-snapshotter"))
	g.Expect(snapshotterImage["tag"]).To(Equal("8.6.0-ck0"))

	g.Expect(node["snapshotController"].(map[string]any)["enabled"]).To(BeFalse())

	g.Expect(values).ToNot(HaveKey("storageClass"))
	storageClasses := values["storageClasses"].([]map[string]any)
	g.Expect(storageClasses).To(HaveLen(1))
	sc := storageClasses[0]
	g.Expect(sc["name"]).To(Equal("csi-rawfile-default"))
	g.Expect(sc["enabled"]).To(BeTrue())
	g.Expect(sc["isDefault"]).To(Equal(cfg.GetDefault()))
	g.Expect(sc["reclaimPolicy"]).To(Equal(cfg.GetReclaimPolicy()))
	g.Expect(sc["volumeBindingMode"]).To(Equal("WaitForFirstConsumer"))
	g.Expect(sc["allowVolumeExpansion"]).To(BeTrue())
	g.Expect(sc["fsType"]).To(Equal("ext4"))
	g.Expect(sc["thinProvision"]).To(Equal("true"))
	g.Expect(sc["copyOnWrite"]).To(Equal(""))

	snapshotClasses := values["snapshotClasses"].([]map[string]any)
	g.Expect(snapshotClasses).ToNot(BeNil())
	g.Expect(snapshotClasses).To(BeEmpty())
}
