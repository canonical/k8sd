package snaputil_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/canonical/k8sd/pkg/snap/mock"
	snaputil "github.com/canonical/k8sd/pkg/snap/util"
	"github.com/canonical/k8sd/pkg/utils"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"
)

func newKubeletMock(t *testing.T, args string) *mock.Snap {
	t.Helper()
	dir := t.TempDir()
	if args != "" {
		if err := utils.WriteFile(filepath.Join(dir, "kubelet"), []byte(args), 0o600); err != nil {
			t.Fatalf("failed to write kubelet arguments: %v", err)
		}
	}
	return &mock.Snap{Mock: mock.Mock{ServiceArgumentsDir: dir}}
}

func readKubeletConfig(g Gomega, s *mock.Snap) map[string]any {
	b, err := os.ReadFile(snaputil.KubeletConfigFile(s))
	g.Expect(err).ToNot(HaveOccurred())
	config := map[string]any{}
	g.Expect(yaml.Unmarshal(b, &config)).To(Succeed())
	return config
}

func readKubeletArgs(g Gomega, s *mock.Snap) map[string]string {
	args, err := utils.ParseArgumentFile(filepath.Join(s.Mock.ServiceArgumentsDir, "kubelet"))
	g.Expect(err).ToNot(HaveOccurred())
	return args
}

func TestUpdateKubeletArguments(t *testing.T) {
	t.Run("MigratesDeprecatedFlags", func(t *testing.T) {
		g := NewWithT(t)
		// arguments file of a node bootstrapped with an older snap revision
		s := newKubeletMock(t, `--anonymous-auth="false"
--authentication-token-webhook="true"
--authorization-mode="Webhook"
--cgroup-driver="systemd"
--client-ca-file="/etc/kubernetes/pki/client-ca.crt"
--cluster-dns="10.152.183.10,fd98::10"
--cluster-domain="cluster.local"
--container-runtime-endpoint="/run/containerd/containerd.sock"
--containerd="/run/containerd/containerd.sock"
--eviction-hard="memory.available<100Mi,nodefs.available<1Gi,imagefs.available<1Gi"
--fail-swap-on="false"
--kubeconfig="/etc/kubernetes/kubelet.conf"
--node-ip="10.0.0.2"
--node-labels="node-role.kubernetes.io/worker=,k8sd.io/role=worker"
--read-only-port="0"
--register-with-taints="taint1=:PreferNoSchedule,taint2=value:NoSchedule"
--root-dir="/var/lib/kubelet"
--serialize-image-pulls="false"
--tls-cert-file="/etc/kubernetes/pki/kubelet.crt"
--tls-cipher-suites="TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,TLS_RSA_WITH_AES_256_GCM_SHA384"
--tls-private-key-file="/etc/kubernetes/pki/kubelet.key"
`)

		changed, err := snaputil.UpdateKubeletArguments(s, nil, []string{"--containerd"})
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(changed).To(BeTrue())

		g.Expect(readKubeletArgs(g, s)).To(Equal(map[string]string{
			"--config":      snaputil.KubeletConfigFile(s),
			"--kubeconfig":  "/etc/kubernetes/kubelet.conf",
			"--node-ip":     "10.0.0.2",
			"--node-labels": "node-role.kubernetes.io/worker=,k8sd.io/role=worker",
			"--root-dir":    "/var/lib/kubelet",
		}))
		g.Expect(readKubeletConfig(g, s)).To(Equal(map[string]any{
			"apiVersion": "kubelet.config.k8s.io/v1beta1",
			"kind":       "KubeletConfiguration",
			"authentication": map[string]any{
				"anonymous": map[string]any{"enabled": false},
				"webhook":   map[string]any{"enabled": true},
				"x509":      map[string]any{"clientCAFile": "/etc/kubernetes/pki/client-ca.crt"},
			},
			"authorization":            map[string]any{"mode": "Webhook"},
			"cgroupDriver":             "systemd",
			"clusterDNS":               []any{"10.152.183.10", "fd98::10"},
			"clusterDomain":            "cluster.local",
			"containerRuntimeEndpoint": "/run/containerd/containerd.sock",
			"evictionHard": map[string]any{
				"memory.available":  "100Mi",
				"nodefs.available":  "1Gi",
				"imagefs.available": "1Gi",
			},
			"failSwapOn":   false,
			"readOnlyPort": 0,
			"registerWithTaints": []any{
				map[string]any{"key": "taint1", "effect": "PreferNoSchedule"},
				map[string]any{"key": "taint2", "value": "value", "effect": "NoSchedule"},
			},
			"serializeImagePulls": false,
			"tlsCertFile":         "/etc/kubernetes/pki/kubelet.crt",
			"tlsCipherSuites":     []any{"TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256", "TLS_RSA_WITH_AES_256_GCM_SHA384"},
			"tlsPrivateKeyFile":   "/etc/kubernetes/pki/kubelet.key",
		}))

		for key, expected := range map[string]string{
			"--cluster-dns":          "10.152.183.10,fd98::10",
			"--register-with-taints": "taint1=:PreferNoSchedule,taint2=value:NoSchedule",
			"--read-only-port":       "0",
			"--node-ip":              "10.0.0.2",
			"--containerd":           "",
		} {
			val, err := snaputil.GetKubeletArgument(s, key)
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(val).To(Equal(expected), key)
		}

		// A second migration does not require a kubelet restart
		changed, err = snaputil.UpdateKubeletArguments(s, nil, []string{"--containerd"})
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(changed).To(BeFalse())
	})

	t.Run("UpdatesConfiguration", func(t *testing.T) {
		g := NewWithT(t)
		s := newKubeletMock(t, "")
		g.Expect(utils.WriteFile(filepath.Join(s.Mock.ServiceArgumentsDir, "kubelet"), []byte(`--config="`+snaputil.KubeletConfigFile(s)+`"
--cluster-domain="new.local"
`), 0o600)).To(Succeed())
		// configuration provided by the user in the k8sd configuration file is preserved
		g.Expect(utils.WriteFile(snaputil.KubeletConfigFile(s), []byte(`apiVersion: kubelet.config.k8s.io/v1beta1
kind: KubeletConfiguration
maxPods: 250
clusterDomain: old.local
clusterDNS: [10.152.183.10]
`), 0o600)).To(Succeed())

		changed, err := snaputil.UpdateKubeletArguments(s, map[string]string{"--cloud-provider": "external"}, []string{"--cluster-dns"})
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(changed).To(BeTrue())

		g.Expect(readKubeletArgs(g, s)).To(Equal(map[string]string{
			"--config":         snaputil.KubeletConfigFile(s),
			"--cloud-provider": "external",
		}))
		g.Expect(readKubeletConfig(g, s)).To(Equal(map[string]any{
			"apiVersion":    "kubelet.config.k8s.io/v1beta1",
			"kind":          "KubeletConfiguration",
			"maxPods":       250,
			"clusterDomain": "new.local",
		}))

		// An empty value removes the field from the configuration
		changed, err = snaputil.UpdateKubeletArguments(s, map[string]string{"--cluster-domain": ""}, nil)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(changed).To(BeTrue())
		g.Expect(readKubeletConfig(g, s)).ToNot(HaveKey("clusterDomain"))

		changed, err = snaputil.UpdateKubeletArguments(s, map[string]string{"--cluster-domain": ""}, nil)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(changed).To(BeFalse())
	})

	t.Run("UserConfigFile", func(t *testing.T) {
		g := NewWithT(t)
		s := newKubeletMock(t, `--config="/etc/kubernetes/my-kubelet.yaml"
--anonymous-auth="false"
--cluster-dns="10.152.183.10"
`)

		changed, err := snaputil.UpdateKubeletArguments(s, map[string]string{"--cluster-dns": "10.152.183.20"}, nil)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(changed).To(BeTrue())

		// flags take precedence over the user configuration file, so they are kept
		g.Expect(readKubeletArgs(g, s)).To(Equal(map[string]string{
			"--config":         "/etc/kubernetes/my-kubelet.yaml",
			"--anonymous-auth": "false",
			"--cluster-dns":    "10.152.183.20",
		}))
		g.Expect(snaputil.KubeletConfigFile(s)).ToNot(BeAnExistingFile())
	})

	t.Run("InvalidValues", func(t *testing.T) {
		for flag, value := range map[string]string{
			"--anonymous-auth":       "maybe",
			"--read-only-port":       "none",
			"--eviction-hard":        "memory.available=100Mi",
			"--register-with-taints": "key=value",
		} {
			t.Run(flag, func(t *testing.T) {
				g := NewWithT(t)
				s := newKubeletMock(t, "")

				_, err := snaputil.UpdateKubeletArguments(s, map[string]string{flag: value}, nil)
				g.Expect(err).To(MatchError(ContainSubstring(flag)))
				g.Expect(snaputil.KubeletConfigFile(s)).ToNot(BeAnExistingFile())
			})
		}
	})

	t.Run("NoChanges", func(t *testing.T) {
		g := NewWithT(t)
		s := newKubeletMock(t, "")

		changed, err := snaputil.UpdateKubeletArguments(s, nil, nil)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(changed).To(BeFalse())
		g.Expect(filepath.Join(s.Mock.ServiceArgumentsDir, "kubelet")).ToNot(BeAnExistingFile())
	})
}
