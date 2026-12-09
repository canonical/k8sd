package snaputil_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/canonical/k8sd/pkg/snap/mock"
	snaputil "github.com/canonical/k8sd/pkg/snap/util"
	"github.com/canonical/k8sd/pkg/utils"
	. "github.com/onsi/gomega"
)

func newKubeletMock(t *testing.T) *mock.Snap {
	return &mock.Snap{Mock: mock.Mock{ServiceArgumentsDir: t.TempDir()}}
}

func TestKubeletConfig(t *testing.T) {
	t.Run("MergesDropInsLikeKubelet", func(t *testing.T) {
		g := NewWithT(t)
		s := newKubeletMock(t)

		_, err := snaputil.WriteKubeletConfig(s, map[string]any{
			"failSwapOn":          false,
			"serializeImagePulls": false,
			"evictionHard":        map[string]any{"memory.available": "100Mi", "nodefs.available": "1Gi"},
		})
		g.Expect(err).ToNot(HaveOccurred())
		clusterDNS, clusterDomain := "10.152.183.10", "cluster.local"
		_, err = snaputil.UpdateKubeletDynamicConfig(s, &clusterDNS, &clusterDomain)
		g.Expect(err).ToNot(HaveOccurred())

		dir := snaputil.KubeletConfigDir(s)
		user := `apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
clusterDomain: user.local
serializeImagePulls: null
evictionHard:
  nodefs.available: 5Gi
maxPods: 250
`
		g.Expect(utils.WriteFile(filepath.Join(dir, "90-user.conf"), []byte(user), 0o600)).To(Succeed())
		// kubelet ignores files without the .conf extension
		g.Expect(utils.WriteFile(filepath.Join(dir, "99-ignored.yaml"), []byte("maxPods: 1\n"), 0o600)).To(Succeed())

		config, err := snaputil.KubeletConfig(s)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(config).To(Equal(map[string]any{
			"apiVersion":    "kubelet.config.k8s.io/v1beta1",
			"kind":          "KubeletConfiguration",
			"failSwapOn":    false,
			"evictionHard":  map[string]any{"memory.available": "100Mi", "nodefs.available": "5Gi"},
			"clusterDNS":    []any{"10.152.183.10"},
			"clusterDomain": "user.local",
			"maxPods":       float64(250),
		}))

		files, err := snaputil.KubeletConfigFiles(s)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(files).To(ConsistOf(
			snaputil.KubeletConfigFile(s),
			dir,
			filepath.Join(dir, "10-k8sd-dynamic.conf"),
			filepath.Join(dir, "90-user.conf"),
			filepath.Join(dir, "99-ignored.yaml"),
		))
	})

	t.Run("InvalidDropIn", func(t *testing.T) {
		g := NewWithT(t)
		s := newKubeletMock(t)

		_, err := snaputil.WriteKubeletConfig(s, map[string]any{})
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(utils.WriteFile(filepath.Join(snaputil.KubeletConfigDir(s), "90-user.conf"), []byte("maxPods: [\n"), 0o600)).To(Succeed())

		_, err = snaputil.KubeletConfig(s)
		g.Expect(err).To(MatchError(ContainSubstring("90-user.conf")))
	})
}

func TestUpdateKubeletDynamicConfig(t *testing.T) {
	g := NewWithT(t)
	s := newKubeletMock(t)
	file := filepath.Join(snaputil.KubeletConfigDir(s), "10-k8sd-dynamic.conf")

	changed, err := snaputil.UpdateKubeletDynamicConfig(s, nil, nil)
	g.Expect(err).ToNot(HaveOccurred())
	g.Expect(changed).To(BeFalse())
	g.Expect(file).ToNot(BeAnExistingFile())

	clusterDNS, clusterDomain := "10.152.183.10,fd98::10", "cluster.local"
	changed, err = snaputil.UpdateKubeletDynamicConfig(s, &clusterDNS, &clusterDomain)
	g.Expect(err).ToNot(HaveOccurred())
	g.Expect(changed).To(BeTrue())
	g.Expect(os.ReadFile(file)).To(Equal([]byte(`apiVersion: kubelet.config.k8s.io/v1beta1
clusterDNS:
- 10.152.183.10
- fd98::10
clusterDomain: cluster.local
kind: KubeletConfiguration
`)))

	// Unchanged values do not rewrite the file, which would restart kubelet.
	changed, err = snaputil.UpdateKubeletDynamicConfig(s, &clusterDNS, &clusterDomain)
	g.Expect(err).ToNot(HaveOccurred())
	g.Expect(changed).To(BeFalse())

	// nil keeps a value, an empty value removes it.
	empty := ""
	changed, err = snaputil.UpdateKubeletDynamicConfig(s, &empty, nil)
	g.Expect(err).ToNot(HaveOccurred())
	g.Expect(changed).To(BeTrue())
	g.Expect(os.ReadFile(file)).To(Equal([]byte(`apiVersion: kubelet.config.k8s.io/v1beta1
clusterDomain: cluster.local
kind: KubeletConfiguration
`)))
}
