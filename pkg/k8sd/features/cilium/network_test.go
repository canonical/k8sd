package cilium_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	apiv1_annotations "github.com/canonical/k8s-snap-api/v2/api/annotations/cilium"
	"github.com/canonical/k8sd/pkg/client/helm"
	helmmock "github.com/canonical/k8sd/pkg/client/helm/mock"
	"github.com/canonical/k8sd/pkg/client/kubernetes"
	"github.com/canonical/k8sd/pkg/k8sd/features/cilium"
	"github.com/canonical/k8sd/pkg/k8sd/types"
	"github.com/canonical/k8sd/pkg/snap"
	snapmock "github.com/canonical/k8sd/pkg/snap/mock"
	"github.com/canonical/k8sd/pkg/utils"
	testenv "github.com/canonical/k8sd/pkg/utils/microcluster"
	mctypes "github.com/canonical/microcluster/v3/microcluster/types"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/klog/v2"
	"k8s.io/klog/v2/ktesting"
	"k8s.io/utils/ptr"
)

// NOTE(hue): status.Message is not checked sometimes to avoid unnecessary complexity

var annotations = types.Annotations{
	apiv1_annotations.AnnotationDevices:             "eth+ lxdbr+",
	apiv1_annotations.AnnotationDirectRoutingDevice: "eth0",
}

func TestNetworkDisabled(t *testing.T) {
	testenv.WithState(t, func(ctx context.Context, s mctypes.State) {
		t.Run("HelmApplyFails", func(t *testing.T) {
			g := NewWithT(t)

			applyErr := errors.New("failed to apply")
			helmM := &helmmock.Mock{
				ApplyErr: applyErr,
			}
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient: helmM,
				},
			}
			network := types.Network{
				Enabled: ptr.To(false),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, nil)

			g.Expect(err).To(MatchError(applyErr))
			g.Expect(status.Enabled).To(BeFalse())
			g.Expect(status.Message).To(Equal(fmt.Sprintf(cilium.NetworkDeleteFailedMsgTmpl, err)))
			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
			g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

			callArgs := helmM.ApplyCalledWith[0]
			g.Expect(callArgs.Chart).To(Equal(cilium.ChartCilium))
			g.Expect(callArgs.State).To(Equal(helm.StateDeleted))
			g.Expect(callArgs.Values).To(BeNil())
		})

		t.Run("Success", func(t *testing.T) {
			g := NewWithT(t)

			helmM := &helmmock.Mock{}
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient: helmM,
				},
			}
			network := types.Network{
				Enabled: ptr.To(false),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, nil)

			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(status.Enabled).To(BeFalse())
			g.Expect(status.Message).To(Equal(cilium.DisabledMsg))
			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
			g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

			callArgs := helmM.ApplyCalledWith[0]
			g.Expect(callArgs.Chart).To(Equal(cilium.ChartCilium))
			g.Expect(callArgs.State).To(Equal(helm.StateDeleted))
			g.Expect(callArgs.Values).To(BeNil())
		})
	})
}

func TestNetworkEnabled(t *testing.T) {
	testenv.WithState(t, func(ctx context.Context, s mctypes.State) {
		t.Run("InvalidCIDR", func(t *testing.T) {
			g := NewWithT(t)

			helmM := &helmmock.Mock{}
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient: helmM,
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("invalid-cidr"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, nil)

			g.Expect(err).To(HaveOccurred())
			g.Expect(status.Enabled).To(BeFalse())
			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
			g.Expect(helmM.ApplyCalledWith).To(BeEmpty())
		})

		t.Run("Strict", func(t *testing.T) {
			g := NewWithT(t)

			helmM := &helmmock.Mock{}
			clientset := fake.NewSimpleClientset(
				&appsv1.Deployment{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "cilium-operator",
						Namespace: "kube-system",
					},
				},
				&appsv1.DaemonSet{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "cilium",
						Namespace: "kube-system",
					},
				},
			)
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient:       helmM,
					Strict:           true,
					KubernetesClient: &kubernetes.Client{Interface: clientset},
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, annotations)

			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(status.Enabled).To(BeTrue())
			g.Expect(status.Message).To(Equal(cilium.EnabledMsg))
			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
			g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

			callArgs := helmM.ApplyCalledWith[0]
			g.Expect(callArgs.Chart).To(Equal(cilium.ChartCilium))
			g.Expect(callArgs.State).To(Equal(helm.StatePresent))
			validateNetworkValues(g, callArgs.Values, network, snapM)
		})

		t.Run("HelmApplyFails", func(t *testing.T) {
			g := NewWithT(t)

			applyErr := errors.New("failed to apply")
			helmM := &helmmock.Mock{
				ApplyErr: applyErr,
			}
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient: helmM,
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, annotations)

			g.Expect(err).To(MatchError(applyErr))
			g.Expect(status.Enabled).To(BeFalse())
			g.Expect(status.Message).To(Equal(fmt.Sprintf(cilium.NetworkDeployFailedMsgTmpl, err)))
			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
			g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

			callArgs := helmM.ApplyCalledWith[0]
			g.Expect(callArgs.Chart).To(Equal(cilium.ChartCilium))
			g.Expect(callArgs.State).To(Equal(helm.StatePresent))
			validateNetworkValues(g, callArgs.Values, network, snapM)
		})

		t.Run("CNIExclusive", func(t *testing.T) {
			g := NewWithT(t)

			helmM := &helmmock.Mock{}
			clientset := fake.NewSimpleClientset(
				&appsv1.Deployment{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "cilium-operator",
						Namespace: "kube-system",
					},
				},
				&appsv1.DaemonSet{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "cilium",
						Namespace: "kube-system",
					},
				},
			)
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient:       helmM,
					KubernetesClient: &kubernetes.Client{Interface: clientset},
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			testAnnotations := types.Annotations{
				apiv1_annotations.AnnotationDevices:             "eth+ lxdbr+",
				apiv1_annotations.AnnotationDirectRoutingDevice: "eth0",
				apiv1_annotations.AnnotationCNIExclusive:        "true",
			}
			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, testAnnotations)

			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(status.Enabled).To(BeTrue())
			g.Expect(status.Message).To(Equal(cilium.EnabledMsg))
			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
			g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

			callArgs := helmM.ApplyCalledWith[0]
			g.Expect(callArgs.Chart).To(Equal(cilium.ChartCilium))
			g.Expect(callArgs.State).To(Equal(helm.StatePresent))

			cniValues := callArgs.Values["cni"].(map[string]interface{})
			g.Expect(cniValues["exclusive"]).To(BeTrue())
		})

		t.Run("SCTPEnabled", func(t *testing.T) {
			g := NewWithT(t)

			helmM := &helmmock.Mock{}
			clientset := fake.NewSimpleClientset(
				&appsv1.Deployment{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "cilium-operator",
						Namespace: "kube-system",
					},
				},
				&appsv1.DaemonSet{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "cilium",
						Namespace: "kube-system",
					},
				},
			)
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient:       helmM,
					KubernetesClient: &kubernetes.Client{Interface: clientset},
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			testAnnotations := types.Annotations{
				apiv1_annotations.AnnotationDevices:             "eth+ lxdbr+",
				apiv1_annotations.AnnotationDirectRoutingDevice: "eth0",
				apiv1_annotations.AnnotationSCTPEnabled:         "true",
			}
			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, testAnnotations)

			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(status.Enabled).To(BeTrue())
			g.Expect(status.Message).To(Equal(cilium.EnabledMsg))
			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
			g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

			callArgs := helmM.ApplyCalledWith[0]
			g.Expect(callArgs.Chart).To(Equal(cilium.ChartCilium))
			g.Expect(callArgs.State).To(Equal(helm.StatePresent))

			sctpValues := callArgs.Values["sctp"].(map[string]interface{})
			g.Expect(sctpValues["enabled"]).To(BeTrue())
		})

		t.Run("StrictPreservesVLANBPFBypass", func(t *testing.T) {
			g := NewWithT(t)

			origGetMountPath := cilium.GetMountPath
			t.Cleanup(func() { cilium.GetMountPath = origGetMountPath })
			cilium.GetMountPath = func(fsType string) (string, error) {
				return "/mnt/" + fsType, nil
			}

			helmM := &helmmock.Mock{}
			clientset := fake.NewSimpleClientset(
				&appsv1.Deployment{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "cilium-operator",
						Namespace: "kube-system",
					},
				},
				&appsv1.DaemonSet{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "cilium",
						Namespace: "kube-system",
					},
				},
			)
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient:       helmM,
					KubernetesClient: &kubernetes.Client{Interface: clientset},
					Strict:           true,
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}
			testAnnotations := types.Annotations{
				apiv1_annotations.AnnotationVLANBPFBypass: "100,200",
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, testAnnotations)
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(status.Enabled).To(BeTrue())
			g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

			bpfValues := helmM.ApplyCalledWith[0].Values["bpf"].(map[string]any)
			g.Expect(bpfValues["vlanBypass"]).To(Equal([]int{100, 200}))
			g.Expect(bpfValues["root"]).To(Equal("/mnt/bpf"))
			g.Expect(bpfValues["autoMount"]).To(Equal(map[string]any{"enabled": false}))
		})

		t.Run("ApplyUnchangedSkipsRolloutRestart", func(t *testing.T) {
			g := NewWithT(t)

			t0 := time.Now().Truncate(time.Second)
			helmM := &helmmock.Mock{
				ApplyChanged:            false,
				GetLastDeployedDeployed: true,
				GetLastDeployedResult:   t0,
			}
			deployment := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cilium-operator",
					Namespace: "kube-system",
				},
			}
			kubernetes.SetDeploymentRestartedAt(deployment, t0)
			daemonset := &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cilium",
					Namespace: "kube-system",
				},
			}
			daemonset.Spec.Template.Annotations = map[string]string{
				kubernetes.RestartedAtAnnotation: t0.Format(time.RFC3339),
			}
			clientset := fake.NewSimpleClientset(deployment, daemonset)
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient:       helmM,
					KubernetesClient: &kubernetes.Client{Interface: clientset},
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, annotations)

			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(status.Enabled).To(BeTrue())
			g.Expect(status.Message).To(Equal(cilium.EnabledMsg))
			g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

			dep, err := clientset.AppsV1().Deployments("kube-system").Get(context.Background(), "cilium-operator", metav1.GetOptions{})
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(dep.Spec.Template.Annotations[kubernetes.RestartedAtAnnotation]).To(Equal(t0.Format(time.RFC3339)))

			ds, err := clientset.AppsV1().DaemonSets("kube-system").Get(context.Background(), "cilium", metav1.GetOptions{})
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(ds.Spec.Template.Annotations[kubernetes.RestartedAtAnnotation]).To(Equal(t0.Format(time.RFC3339)))
		})

		t.Run("ApplyUnchangedRFC3339NanoSkipsRolloutRestart", func(t *testing.T) {
			g := NewWithT(t)

			t0 := time.Now().Truncate(time.Second)
			helmM := &helmmock.Mock{
				ApplyChanged:            false,
				GetLastDeployedDeployed: true,
				GetLastDeployedResult:   t0,
			}
			nanoTimeStr := t0.Add(250 * time.Millisecond).Format(time.RFC3339Nano)
			deployment := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cilium-operator",
					Namespace: "kube-system",
				},
			}
			deployment.Spec.Template.Annotations = map[string]string{
				kubernetes.RestartedAtAnnotation: nanoTimeStr,
			}
			daemonset := &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cilium",
					Namespace: "kube-system",
				},
			}
			daemonset.Spec.Template.Annotations = map[string]string{
				kubernetes.RestartedAtAnnotation: nanoTimeStr,
			}
			clientset := fake.NewSimpleClientset(deployment, daemonset)
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient:       helmM,
					KubernetesClient: &kubernetes.Client{Interface: clientset},
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, annotations)

			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(status.Enabled).To(BeTrue())
			g.Expect(status.Message).To(Equal(cilium.EnabledMsg))

			dep, err := clientset.AppsV1().Deployments("kube-system").Get(context.Background(), "cilium-operator", metav1.GetOptions{})
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(dep.Spec.Template.Annotations[kubernetes.RestartedAtAnnotation]).To(Equal(nanoTimeStr))

			ds, err := clientset.AppsV1().DaemonSets("kube-system").Get(context.Background(), "cilium", metav1.GetOptions{})
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(ds.Spec.Template.Annotations[kubernetes.RestartedAtAnnotation]).To(Equal(nanoTimeStr))
		})

		t.Run("ApplyUnchangedPreviousRestartFailedStillRestarts", func(t *testing.T) {
			g := NewWithT(t)

			tOld := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
			tDeployed := time.Now().Add(-1 * time.Minute).Truncate(time.Second)
			helmM := &helmmock.Mock{
				ApplyChanged:            false,
				GetLastDeployedDeployed: true,
				GetLastDeployedResult:   tDeployed,
			}
			deployment := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cilium-operator",
					Namespace: "kube-system",
				},
			}
			kubernetes.SetDeploymentRestartedAt(deployment, tOld)
			daemonset := &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cilium",
					Namespace: "kube-system",
				},
			}
			daemonset.Spec.Template.Annotations = map[string]string{
				kubernetes.RestartedAtAnnotation: tOld.Format(time.RFC3339),
			}
			clientset := fake.NewSimpleClientset(deployment, daemonset)
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient:       helmM,
					KubernetesClient: &kubernetes.Client{Interface: clientset},
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, annotations)

			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(status.Enabled).To(BeTrue())
			g.Expect(status.Message).To(Equal(cilium.EnabledMsg))
			g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

			dep, err := clientset.AppsV1().Deployments("kube-system").Get(context.Background(), "cilium-operator", metav1.GetOptions{})
			g.Expect(err).ToNot(HaveOccurred())
			depRestartedAt, err := time.Parse(time.RFC3339, dep.Spec.Template.Annotations[kubernetes.RestartedAtAnnotation])
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(depRestartedAt.After(tOld)).To(BeTrue())

			ds, err := clientset.AppsV1().DaemonSets("kube-system").Get(context.Background(), "cilium", metav1.GetOptions{})
			g.Expect(err).ToNot(HaveOccurred())
			dsRestartedAt, err := time.Parse(time.RFC3339, ds.Spec.Template.Annotations[kubernetes.RestartedAtAnnotation])
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(dsRestartedAt.After(tOld)).To(BeTrue())
		})

		t.Run("ApplyChangedTriggersRolloutRestart", func(t *testing.T) {
			g := NewWithT(t)

			helmM := &helmmock.Mock{
				ApplyChanged: true,
			}
			deployment := &appsv1.Deployment{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cilium-operator",
					Namespace: "kube-system",
				},
			}
			daemonset := &appsv1.DaemonSet{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "cilium",
					Namespace: "kube-system",
				},
			}
			clientset := fake.NewSimpleClientset(deployment, daemonset)
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient:       helmM,
					KubernetesClient: &kubernetes.Client{Interface: clientset},
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, annotations)

			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(status.Enabled).To(BeTrue())
			g.Expect(status.Message).To(Equal(cilium.EnabledMsg))
			g.Expect(helmM.ApplyCalledWith).To(HaveLen(1))

			dep, err := clientset.AppsV1().Deployments("kube-system").Get(context.Background(), "cilium-operator", metav1.GetOptions{})
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(dep.Spec.Template.Annotations).To(HaveKey(kubernetes.RestartedAtAnnotation))

			ds, err := clientset.AppsV1().DaemonSets("kube-system").Get(context.Background(), "cilium", metav1.GetOptions{})
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(ds.Spec.Template.Annotations).To(HaveKey(kubernetes.RestartedAtAnnotation))
		})

		t.Run("ApplyChangedRolloutRestartFailure", func(t *testing.T) {
			g := NewWithT(t)

			helmM := &helmmock.Mock{
				ApplyChanged: true,
			}
			clientset := fake.NewSimpleClientset()
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient:       helmM,
					KubernetesClient: &kubernetes.Client{Interface: clientset},
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, annotations)

			g.Expect(err).To(HaveOccurred())
			g.Expect(err.Error()).To(ContainSubstring("failed to rollout restart cilium to apply new network configuration"))
			g.Expect(status.Enabled).To(BeFalse())
			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
		})

		t.Run("ApplyUnchangedMissingDaemonSetFails", func(t *testing.T) {
			g := NewWithT(t)

			helmM := &helmmock.Mock{
				ApplyChanged:            false,
				GetLastDeployedDeployed: true,
				GetLastDeployedResult:   time.Now(),
			}
			clientset := fake.NewSimpleClientset()
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient:       helmM,
					KubernetesClient: &kubernetes.Client{Interface: clientset},
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, annotations)

			g.Expect(err).To(HaveOccurred())
			g.Expect(err.Error()).To(ContainSubstring("failed to get cilium daemonset"))
			g.Expect(status.Enabled).To(BeFalse())
		})
	})
}

func TestChartCiliumRetainKeys(t *testing.T) {
	g := NewWithT(t)
	g.Expect(cilium.ChartCilium.RetainKeys).To(Equal([]string{"ingressController", "gatewayAPI"}))
}

func TestNetworkMountPath(t *testing.T) {
	testenv.WithState(t, func(ctx context.Context, s mctypes.State) {
		for _, tc := range []struct {
			name string
		}{
			{name: "bpf"},
			{name: "cgroup2"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				g := NewWithT(t)

				mountPathErr := fmt.Errorf("%s not found", tc.name)
				helmM := &helmmock.Mock{}
				snapM := &snapmock.Snap{
					Mock: snapmock.Mock{
						HelmClient: helmM,
						Strict:     true,
					},
				}
				network := types.Network{
					Enabled: ptr.To(true),
					PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
				}
				apiserver := types.APIServer{
					SecurePort: ptr.To(6443),
				}
				cilium.GetMountPath = func(fsType string) (string, error) {
					if fsType == tc.name {
						return "", mountPathErr
					}
					return tc.name, nil
				}

				status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, nil)

				g.Expect(err).To(HaveOccurred())
				g.Expect(err).To(MatchError(mountPathErr))
				g.Expect(status.Enabled).To(BeFalse())
				g.Expect(status.Message).To(Equal(fmt.Sprintf(cilium.NetworkDeployFailedMsgTmpl, err)))
				g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
				g.Expect(helmM.ApplyCalledWith).To(BeEmpty())
			})
		}
	})
}

func TestNetworkMountPropagationType(t *testing.T) {
	testenv.WithState(t, func(ctx context.Context, s mctypes.State) {
		t.Run("failedGetMountSys", func(t *testing.T) {
			g := NewWithT(t)

			mountErr := errors.New("/sys not found")
			cilium.GetMountPropagationType = func(path string) (utils.MountPropagationType, error) {
				return "", mountErr
			}
			helmM := &helmmock.Mock{}
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient: helmM,
					Strict:     false,
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, nil)

			g.Expect(err).To(HaveOccurred())
			g.Expect(err).To(MatchError(mountErr))
			g.Expect(status.Enabled).To(BeFalse())
			g.Expect(status.Message).To(Equal(fmt.Sprintf(cilium.NetworkDeployFailedMsgTmpl, err)))

			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
			g.Expect(helmM.ApplyCalledWith).To(BeEmpty())
		})

		t.Run("MountPropagationPrivateOnLXDError", func(t *testing.T) {
			g := NewWithT(t)

			cilium.GetMountPropagationType = func(path string) (utils.MountPropagationType, error) {
				return utils.MountPropagationPrivate, nil
			}
			helmM := &helmmock.Mock{}
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient: helmM,
					Strict:     false,
					OnLXDErr:   errors.New("failed to check LXD"),
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}
			logger := ktesting.NewLogger(t, ktesting.NewConfig(ktesting.BufferLogs(true)))
			ctx := klog.NewContext(context.Background(), logger)

			status, err := cilium.ApplyNetwork(ctx, snapM, s, apiserver, network, nil)

			g.Expect(err).To(HaveOccurred())
			g.Expect(status.Enabled).To(BeFalse())
			g.Expect(status.Message).To(Equal(fmt.Sprintf(cilium.NetworkDeployFailedMsgTmpl, err)))

			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
			g.Expect(helmM.ApplyCalledWith).To(BeEmpty())
			testingLogger, ok := logger.GetSink().(ktesting.Underlier)
			if !ok {
				panic("Should have had a ktesting LogSink!?")
			}
			g.Expect(testingLogger.GetBuffer().String()).To(ContainSubstring("Failed to check if running on LXD"))
		})

		t.Run("MountPropagationPrivateOnLXD", func(t *testing.T) {
			g := NewWithT(t)

			cilium.GetMountPropagationType = func(path string) (utils.MountPropagationType, error) {
				return utils.MountPropagationPrivate, nil
			}
			helmM := &helmmock.Mock{}
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient: helmM,
					Strict:     false,
					OnLXD:      true,
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, nil)

			g.Expect(err).To(HaveOccurred())
			g.Expect(status.Enabled).To(BeFalse())
			g.Expect(status.Message).To(Equal(fmt.Sprintf(cilium.NetworkDeployFailedMsgTmpl, err)))

			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
			g.Expect(helmM.ApplyCalledWith).To(BeEmpty())
		})

		t.Run("MountPropagationPrivate", func(t *testing.T) {
			g := NewWithT(t)

			cilium.GetMountPropagationType = func(_ string) (utils.MountPropagationType, error) {
				return utils.MountPropagationPrivate, nil
			}
			helmM := &helmmock.Mock{}
			snapM := &snapmock.Snap{
				Mock: snapmock.Mock{
					HelmClient: helmM,
					Strict:     false,
				},
			}
			network := types.Network{
				Enabled: ptr.To(true),
				PodCIDR: ptr.To("192.0.2.0/24,2001:db8::/32"),
			}
			apiserver := types.APIServer{
				SecurePort: ptr.To(6443),
			}

			status, err := cilium.ApplyNetwork(context.Background(), snapM, s, apiserver, network, nil)

			g.Expect(err).To(HaveOccurred())
			g.Expect(status.Enabled).To(BeFalse())
			g.Expect(status.Message).To(Equal(fmt.Sprintf(cilium.NetworkDeployFailedMsgTmpl, err)))

			g.Expect(status.Version).To(Equal(cilium.CiliumAgentImageTag))
			g.Expect(helmM.ApplyCalledWith).To(BeEmpty())
		})
	})
}

func validateNetworkValues(g Gomega, values map[string]any, network types.Network, snap snap.Snap) {
	ipv4CIDR, ipv6CIDR, err := utils.SplitCIDRStrings(network.GetPodCIDR())
	g.Expect(err).ToNot(HaveOccurred())

	bpfMount, err := utils.GetMountPath("bpf")
	g.Expect(err).ToNot(HaveOccurred())

	cgrMount, err := utils.GetMountPath("cgroup2")
	g.Expect(err).ToNot(HaveOccurred())

	if snap.Strict() {
		g.Expect(values["bpf"].(map[string]any)["root"]).To(Equal(bpfMount))
		g.Expect(values["cgroup"].(map[string]any)["hostRoot"]).To(Equal(cgrMount))
		caps := values["securityContext"].(map[string]any)["capabilities"].(map[string]any)
		g.Expect(caps["ciliumAgent"]).ToNot(ContainElement("SYS_MODULE"))
		g.Expect(caps["cleanCiliumState"]).ToNot(ContainElement("SYS_MODULE"))
	} else {
		g.Expect(values).ToNot(HaveKey("securityContext"))
	}

	g.Expect(values["k8sServiceHost"]).To(Equal("127.0.0.1"))
	g.Expect(values["k8sServicePort"]).To(Equal(6443))
	g.Expect(values["ipam"].(map[string]any)["operator"].(map[string]any)["clusterPoolIPv4PodCIDRList"]).To(Equal(ipv4CIDR))
	g.Expect(values["ipam"].(map[string]any)["operator"].(map[string]any)["clusterPoolIPv6PodCIDRList"]).To(Equal(ipv6CIDR))
	g.Expect(values["ipv4"].(map[string]any)["enabled"]).To(Equal((ipv4CIDR != "")))
	g.Expect(values["ipv6"].(map[string]any)["enabled"]).To(Equal((ipv6CIDR != "")))

	devices, exists := annotations.Get(apiv1_annotations.AnnotationDevices)
	if exists {
		g.Expect(values["devices"]).To(Equal(devices))
	}

	directRoutingDevice, exists := annotations.Get(apiv1_annotations.AnnotationDirectRoutingDevice)
	if exists {
		g.Expect(values["nodePort"].(map[string]any)["directRoutingDevice"]).To(Equal(directRoutingDevice))
	}

	_, exists = annotations.Get(apiv1_annotations.AnnotationCNIExclusive)
	cniValues := values["cni"].(map[string]interface{})
	g.Expect(cniValues["exclusive"]).To(Equal(exists))
	g.Expect(cniValues["binPath"]).To(Equal(snap.CNIBinDir()))

	_, exists = annotations.Get(apiv1_annotations.AnnotationSCTPEnabled)
	sctpValues := values["sctp"].(map[string]interface{})
	g.Expect(sctpValues["enabled"]).To(Equal(exists))
}
