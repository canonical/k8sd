package setup_test

import (
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/canonical/k8sd/pkg/k8sd/setup"
	"github.com/canonical/k8sd/pkg/snap/mock"
	snaputil "github.com/canonical/k8sd/pkg/snap/util"
	"github.com/canonical/k8sd/pkg/utils"
	. "github.com/onsi/gomega"
	"sigs.k8s.io/yaml"
)

// These values are hard-coded and need to be updated if the
// implementation changes.
var (
	expectedControlPlaneLabels = "node-role.kubernetes.io/control-plane=,node-role.kubernetes.io/worker=,k8sd.io/role=control-plane"
	expectedWorkerLabels       = "node-role.kubernetes.io/worker=,k8sd.io/role=worker"
)

var kubeletTLSCipherSuites = []any{
	"TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256",
	"TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384",
	"TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305",
	"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256",
	"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384",
	"TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305",
	"TLS_RSA_WITH_AES_128_GCM_SHA256",
	"TLS_RSA_WITH_AES_256_GCM_SHA384",
}

func mustSetupSnapAndDirectories(t *testing.T, createMock func(*mock.Snap, string)) (s *mock.Snap) {
	g := NewWithT(t)
	dir := t.TempDir()
	s = &mock.Snap{}
	createMock(s, dir)
	g.Expect(setup.EnsureAllDirectories(s)).To(Succeed())
	return s
}

func setKubeletMock(s *mock.Snap, dir string) {
	s.Mock = mock.Mock{
		KubernetesPKIDir:     filepath.Join(dir, "pki"),
		KubernetesConfigDir:  filepath.Join(dir, "k8s-config"),
		KubeletRootDir:       filepath.Join(dir, "kubelet-root"),
		ServiceArgumentsDir:  filepath.Join(dir, "args"),
		ContainerdSocketDir:  filepath.Join(dir, "containerd-run"),
		ContainerdSocketPath: filepath.Join(dir, "containerd-run", "containerd.sock"),
	}
}

// expectedKubeletConfig is the base KubeletConfiguration k8sd writes.
func expectedKubeletConfig(s *mock.Snap) map[string]any {
	return map[string]any{
		"apiVersion": "kubelet.config.k8s.io/v1beta1",
		"kind":       "KubeletConfiguration",
		"authentication": map[string]any{
			"anonymous": map[string]any{"enabled": false},
			"webhook":   map[string]any{"enabled": true},
			"x509":      map[string]any{"clientCAFile": filepath.Join(s.Mock.KubernetesPKIDir, "client-ca.crt")},
		},
		"authorization":            map[string]any{"mode": "Webhook"},
		"cgroupDriver":             "systemd",
		"containerRuntimeEndpoint": s.Mock.ContainerdSocketPath,
		"evictionHard": map[string]any{
			"memory.available":  "100Mi",
			"nodefs.available":  "1Gi",
			"imagefs.available": "1Gi",
		},
		"failSwapOn":          false,
		"readOnlyPort":        float64(0),
		"serializeImagePulls": false,
		"tlsCertFile":         filepath.Join(s.Mock.KubernetesPKIDir, "kubelet.crt"),
		"tlsCipherSuites":     kubeletTLSCipherSuites,
		"tlsPrivateKeyFile":   filepath.Join(s.Mock.KubernetesPKIDir, "kubelet.key"),
	}
}

func readYAML(g Gomega, file string) map[string]any {
	b, err := os.ReadFile(file)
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

func dynamicConfigFile(s *mock.Snap) string {
	return filepath.Join(snaputil.KubeletConfigDir(s), "10-k8sd-dynamic.conf")
}

func TestKubelet(t *testing.T) {
	t.Run("ControlPlane", func(t *testing.T) {
		g := NewWithT(t)
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		g.Expect(setup.KubeletControlPlane(s, "dev", []net.IP{net.ParseIP("192.168.0.1")}, "10.152.1.1", "test-cluster.local", "provider", []string{"node-role.kubernetes.io/control-plane:NoSchedule", "taint2=value:PreferNoSchedule"}, nil)).To(Succeed())

		g.Expect(readKubeletArgs(g, s)).To(Equal(map[string]string{
			"--config":            snaputil.KubeletConfigFile(s),
			"--config-dir":        snaputil.KubeletConfigDir(s),
			"--kubeconfig":        filepath.Join(s.Mock.KubernetesConfigDir, "kubelet.conf"),
			"--node-labels":       expectedControlPlaneLabels,
			"--root-dir":          s.Mock.KubeletRootDir,
			"--hostname-override": "dev",
			"--cloud-provider":    "provider",
			"--node-ip":           "192.168.0.1",
		}))

		expected := expectedKubeletConfig(s)
		expected["registerWithTaints"] = []any{
			map[string]any{"key": "node-role.kubernetes.io/control-plane", "effect": "NoSchedule"},
			map[string]any{"key": "taint2", "value": "value", "effect": "PreferNoSchedule"},
		}
		g.Expect(readYAML(g, snaputil.KubeletConfigFile(s))).To(Equal(expected))
		g.Expect(readYAML(g, dynamicConfigFile(s))).To(Equal(map[string]any{
			"apiVersion":    "kubelet.config.k8s.io/v1beta1",
			"kind":          "KubeletConfiguration",
			"clusterDNS":    []any{"10.152.1.1"},
			"clusterDomain": "test-cluster.local",
		}))

		info, err := os.Stat(snaputil.KubeletConfigFile(s))
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
	})

	t.Run("ControlPlaneWithExtraArgs", func(t *testing.T) {
		g := NewWithT(t)
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		extraArgs := map[string]*string{
			"--cluster-domain": utils.Pointer("override.local"), // stays a flag, overriding the configuration
			"--cloud-provider": nil,                             // removes the flag
			"--fail-swap-on":   nil,                             // removes the k8sd setting
			"--read-only-port": nil,                             // falls back to the kubelet flag default
			"--my-extra-arg":   utils.Pointer("my-extra-val"),
		}
		g.Expect(setup.KubeletControlPlane(s, "dev", []net.IP{net.ParseIP("192.168.0.1")}, "10.152.1.1", "test-cluster.local", "provider", nil, extraArgs)).To(Succeed())

		g.Expect(readKubeletArgs(g, s)).To(Equal(map[string]string{
			"--config":            snaputil.KubeletConfigFile(s),
			"--config-dir":        snaputil.KubeletConfigDir(s),
			"--kubeconfig":        filepath.Join(s.Mock.KubernetesConfigDir, "kubelet.conf"),
			"--node-labels":       expectedControlPlaneLabels,
			"--root-dir":          s.Mock.KubeletRootDir,
			"--hostname-override": "dev",
			"--node-ip":           "192.168.0.1",
			"--cluster-domain":    "override.local",
			"--my-extra-arg":      "my-extra-val",
		}))

		expected := expectedKubeletConfig(s)
		delete(expected, "failSwapOn")
		expected["readOnlyPort"] = float64(10255)
		g.Expect(readYAML(g, snaputil.KubeletConfigFile(s))).To(Equal(expected))
	})

	t.Run("ControlPlaneNoOptional", func(t *testing.T) {
		g := NewWithT(t)
		s := mustSetupSnapAndDirectories(t, setKubeletMock)
		s.Mock.Hostname = "dev"

		g.Expect(setup.KubeletControlPlane(s, "dev", []net.IP{}, "", "", "", nil, nil)).To(Succeed())

		g.Expect(readKubeletArgs(g, s)).To(Equal(map[string]string{
			"--config":      snaputil.KubeletConfigFile(s),
			"--config-dir":  snaputil.KubeletConfigDir(s),
			"--kubeconfig":  filepath.Join(s.Mock.KubernetesConfigDir, "kubelet.conf"),
			"--node-labels": expectedControlPlaneLabels,
			"--root-dir":    s.Mock.KubeletRootDir,
		}))
		g.Expect(readYAML(g, snaputil.KubeletConfigFile(s))).To(Equal(expectedKubeletConfig(s)))
		g.Expect(readYAML(g, dynamicConfigFile(s))).To(Equal(map[string]any{
			"apiVersion": "kubelet.config.k8s.io/v1beta1",
			"kind":       "KubeletConfiguration",
		}))
	})

	t.Run("WorkerWithExtraArgs", func(t *testing.T) {
		g := NewWithT(t)
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		extraArgs := map[string]*string{
			"--register-with-taints": utils.Pointer("foo=bar:NoSchedule"),
			"--cluster-dns":          nil,
		}
		g.Expect(setup.KubeletWorker(s, "dev", []net.IP{net.ParseIP("2001:db8::")}, "10.152.1.1", "test-cluster.local", "", extraArgs)).To(Succeed())

		g.Expect(readKubeletArgs(g, s)).To(Equal(map[string]string{
			"--config":               snaputil.KubeletConfigFile(s),
			"--config-dir":           snaputil.KubeletConfigDir(s),
			"--kubeconfig":           filepath.Join(s.Mock.KubernetesConfigDir, "kubelet.conf"),
			"--node-labels":          expectedWorkerLabels,
			"--root-dir":             s.Mock.KubeletRootDir,
			"--hostname-override":    "dev",
			"--node-ip":              "2001:db8::",
			"--register-with-taints": "foo=bar:NoSchedule",
		}))
		g.Expect(readYAML(g, snaputil.KubeletConfigFile(s))).To(Equal(expectedKubeletConfig(s)))
		g.Expect(readYAML(g, dynamicConfigFile(s))).To(Equal(map[string]any{
			"apiVersion":    "kubelet.config.k8s.io/v1beta1",
			"kind":          "KubeletConfiguration",
			"clusterDomain": "test-cluster.local",
		}))
	})

	t.Run("RejectsManagedArgs", func(t *testing.T) {
		for _, arg := range []string{"--config", "--config-dir"} {
			t.Run(arg, func(t *testing.T) {
				g := NewWithT(t)
				s := mustSetupSnapAndDirectories(t, setKubeletMock)

				err := setup.KubeletWorker(s, "dev", nil, "", "", "", map[string]*string{arg: utils.Pointer("/my/config")})
				g.Expect(err).To(MatchError(ContainSubstring(arg)))
				g.Expect(snaputil.KubeletConfigFile(s)).ToNot(BeAnExistingFile())
			})
		}
	})

	t.Run("InvalidTaint", func(t *testing.T) {
		g := NewWithT(t)
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		g.Expect(setup.KubeletControlPlane(s, "dev", nil, "", "", "", []string{"no-effect"}, nil)).To(MatchError(ContainSubstring("no-effect")))
	})

	t.Run("NoArgsDir", func(t *testing.T) {
		g := NewWithT(t)
		s := mustSetupSnapAndDirectories(t, setKubeletMock)
		s.Mock.ServiceArgumentsDir = filepath.Join(t.TempDir(), "nonexistent")

		g.Expect(setup.KubeletWorker(s, "dev", nil, "10.152.1.1", "test-cluster.local", "", nil)).ToNot(Succeed())
	})
}

// legacyControlPlaneArgs are the kubelet arguments an older revision wrote on a control plane node.
func legacyControlPlaneArgs(s *mock.Snap) string {
	pki := s.Mock.KubernetesPKIDir
	return `--anonymous-auth="false"
--authentication-token-webhook="true"
--authorization-mode="Webhook"
--cgroup-driver="systemd"
--client-ca-file="` + filepath.Join(pki, "client-ca.crt") + `"
--cluster-dns="10.152.183.10"
--cluster-domain="cluster.local"
--container-runtime-endpoint="` + s.Mock.ContainerdSocketPath + `"
--eviction-hard="memory.available<100Mi,nodefs.available<1Gi,imagefs.available<1Gi"
--fail-swap-on="false"
--kubeconfig="/etc/kubernetes/kubelet.conf"
--node-ip="10.0.0.2"
--node-labels="node-role.kubernetes.io/control-plane=,node-role.kubernetes.io/worker=,k8sd.io/role=control-plane"
--read-only-port="0"
--register-with-taints="node-role.kubernetes.io/control-plane:NoSchedule"
--root-dir="/var/lib/kubelet"
--serialize-image-pulls="false"
--tls-cert-file="` + filepath.Join(pki, "kubelet.crt") + `"
--tls-cipher-suites="TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305,TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305,TLS_RSA_WITH_AES_128_GCM_SHA256,TLS_RSA_WITH_AES_256_GCM_SHA384"
--tls-private-key-file="` + filepath.Join(pki, "kubelet.key") + `"
`
}

func TestMigrateKubeletArguments(t *testing.T) {
	controlPlaneTaints := []string{"node-role.kubernetes.io/control-plane:NoSchedule"}

	t.Run("MovesK8sdFlags", func(t *testing.T) {
		g := NewWithT(t)
		s := mustSetupSnapAndDirectories(t, setKubeletMock)
		g.Expect(os.WriteFile(filepath.Join(s.Mock.ServiceArgumentsDir, "kubelet"), []byte(legacyControlPlaneArgs(s)), 0o600)).To(Succeed())

		changed, err := setup.MigrateKubeletArguments(s, controlPlaneTaints)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(changed).To(BeTrue())

		g.Expect(readKubeletArgs(g, s)).To(Equal(map[string]string{
			"--config":      snaputil.KubeletConfigFile(s),
			"--config-dir":  snaputil.KubeletConfigDir(s),
			"--kubeconfig":  "/etc/kubernetes/kubelet.conf",
			"--node-ip":     "10.0.0.2",
			"--node-labels": expectedControlPlaneLabels,
			"--root-dir":    "/var/lib/kubelet",
		}))
		expected := expectedKubeletConfig(s)
		expected["registerWithTaints"] = []any{map[string]any{"key": "node-role.kubernetes.io/control-plane", "effect": "NoSchedule"}}
		g.Expect(readYAML(g, snaputil.KubeletConfigFile(s))).To(Equal(expected))
		g.Expect(readYAML(g, dynamicConfigFile(s))).To(Equal(map[string]any{
			"apiVersion":    "kubelet.config.k8s.io/v1beta1",
			"kind":          "KubeletConfiguration",
			"clusterDNS":    []any{"10.152.183.10"},
			"clusterDomain": "cluster.local",
		}))

		// The node is migrated only once.
		changed, err = setup.MigrateKubeletArguments(s, controlPlaneTaints)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(changed).To(BeFalse())
	})

	t.Run("KeepsUserSettings", func(t *testing.T) {
		g := NewWithT(t)
		s := mustSetupSnapAndDirectories(t, setKubeletMock)
		// a worker whose eviction thresholds were changed, and whose --anonymous-auth and --read-only-port were removed
		args := `--authentication-token-webhook="true"
--authorization-mode="Webhook"
--eviction-hard="memory.available<500Mi"
--kubeconfig="/etc/kubernetes/kubelet.conf"
--register-with-taints=""
--root-dir="/var/lib/kubelet"
`
		g.Expect(os.WriteFile(filepath.Join(s.Mock.ServiceArgumentsDir, "kubelet"), []byte(args), 0o600)).To(Succeed())

		changed, err := setup.MigrateKubeletArguments(s, nil)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(changed).To(BeTrue())

		g.Expect(readKubeletArgs(g, s)).To(Equal(map[string]string{
			"--config":        snaputil.KubeletConfigFile(s),
			"--config-dir":    snaputil.KubeletConfigDir(s),
			"--eviction-hard": "memory.available<500Mi",
			"--kubeconfig":    "/etc/kubernetes/kubelet.conf",
			"--root-dir":      "/var/lib/kubelet",
		}))
		// Removed flags keep the kubelet flag defaults, which differ from the configuration file defaults.
		g.Expect(readYAML(g, snaputil.KubeletConfigFile(s))).To(Equal(map[string]any{
			"apiVersion": "kubelet.config.k8s.io/v1beta1",
			"kind":       "KubeletConfiguration",
			"authentication": map[string]any{
				"anonymous": map[string]any{"enabled": true},
				"webhook":   map[string]any{"enabled": true},
			},
			"authorization": map[string]any{"mode": "Webhook"},
			"evictionHard": map[string]any{
				"memory.available":  "100Mi",
				"nodefs.available":  "1Gi",
				"imagefs.available": "1Gi",
			},
			"readOnlyPort": float64(10255),
		}))
		g.Expect(dynamicConfigFile(s)).ToNot(BeAnExistingFile())
		g.Expect(snaputil.KubeletConfigDir(s)).To(BeADirectory())
	})

	t.Run("UserConfigFile", func(t *testing.T) {
		g := NewWithT(t)
		s := mustSetupSnapAndDirectories(t, setKubeletMock)
		args := "--config=\"/etc/kubernetes/my-kubelet.yaml\"\n--anonymous-auth=\"false\"\n"
		g.Expect(os.WriteFile(filepath.Join(s.Mock.ServiceArgumentsDir, "kubelet"), []byte(args), 0o600)).To(Succeed())

		changed, err := setup.MigrateKubeletArguments(s, nil)
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(changed).To(BeFalse())
		g.Expect(os.ReadFile(filepath.Join(s.Mock.ServiceArgumentsDir, "kubelet"))).To(Equal([]byte(args)))
		g.Expect(snaputil.KubeletConfigFile(s)).ToNot(BeAnExistingFile())
	})
}
