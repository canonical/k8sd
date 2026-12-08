package setup_test

import (
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/canonical/k8sd/pkg/k8sd/setup"
	"github.com/canonical/k8sd/pkg/snap/mock"
	snaputil "github.com/canonical/k8sd/pkg/snap/util"
	"github.com/canonical/k8sd/pkg/utils"
	. "github.com/onsi/gomega"
)

// These values are hard-coded and need to be updated if the
// implementation changes.
var (
	expectedControlPlaneLabels = "node-role.kubernetes.io/control-plane=,node-role.kubernetes.io/worker=,k8sd.io/role=control-plane"
	expectedWorkerLabels       = "node-role.kubernetes.io/worker=,k8sd.io/role=worker"
	expectedEvictionHard       = "imagefs.available<1Gi,memory.available<100Mi,nodefs.available<1Gi"
)

var kubeletTLSCipherSuites = "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305,TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305,TLS_RSA_WITH_AES_128_GCM_SHA256,TLS_RSA_WITH_AES_256_GCM_SHA384"

// kubeletCommandLineArgs are the kubelet arguments that are not deprecated in favour of the configuration file.
var kubeletCommandLineArgs = []string{"--cloud-provider", "--hostname-override", "--kubeconfig", "--my-extra-arg", "--node-ip", "--node-labels", "--root-dir"}

type kubeletArgTest struct {
	key         string
	expectedVal string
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

func defaultKubeletArgs(s *mock.Snap, labels string) []kubeletArgTest {
	return []kubeletArgTest{
		{key: "--authorization-mode", expectedVal: "Webhook"},
		{key: "--anonymous-auth", expectedVal: "false"},
		{key: "--authentication-token-webhook", expectedVal: "true"},
		{key: "--client-ca-file", expectedVal: filepath.Join(s.Mock.KubernetesPKIDir, "client-ca.crt")},
		{key: "--container-runtime-endpoint", expectedVal: s.Mock.ContainerdSocketPath},
		{key: "--cgroup-driver", expectedVal: "systemd"},
		{key: "--eviction-hard", expectedVal: expectedEvictionHard},
		{key: "--fail-swap-on", expectedVal: "false"},
		{key: "--hostname-override", expectedVal: "dev"},
		{key: "--kubeconfig", expectedVal: filepath.Join(s.Mock.KubernetesConfigDir, "kubelet.conf")},
		{key: "--node-labels", expectedVal: labels},
		{key: "--read-only-port", expectedVal: "0"},
		{key: "--root-dir", expectedVal: s.Mock.KubeletRootDir},
		{key: "--serialize-image-pulls", expectedVal: "false"},
		{key: "--tls-cipher-suites", expectedVal: kubeletTLSCipherSuites},
		{key: "--tls-cert-file", expectedVal: filepath.Join(s.Mock.KubernetesPKIDir, "kubelet.crt")},
		{key: "--tls-private-key-file", expectedVal: filepath.Join(s.Mock.KubernetesPKIDir, "kubelet.key")},
	}
}

// expectKubeletArgs checks the effective kubelet arguments, and that only the arguments
// that are not deprecated are passed on the command line, next to the k8sd configuration file.
func expectKubeletArgs(t *testing.T, s *mock.Snap, tests []kubeletArgTest) {
	for _, tc := range tests {
		t.Run(tc.key, func(t *testing.T) {
			g := NewWithT(t)
			val, err := snaputil.GetKubeletArgument(s, tc.key)
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(val).To(Equal(tc.expectedVal))
		})
	}

	g := NewWithT(t)
	expectedKeys := []string{"--config"}
	for _, tc := range tests {
		if slices.Contains(kubeletCommandLineArgs, tc.key) {
			expectedKeys = append(expectedKeys, tc.key)
		}
	}
	args, err := utils.ParseArgumentFile(filepath.Join(s.Mock.ServiceArgumentsDir, "kubelet"))
	g.Expect(err).ToNot(HaveOccurred())
	g.Expect(slices.Collect(maps.Keys(args))).To(ConsistOf(expectedKeys))
	g.Expect(args["--config"]).To(Equal(snaputil.KubeletConfigFile(s)))
}

func TestKubelet(t *testing.T) {
	t.Run("ControlPlaneArgs", func(t *testing.T) {
		g := NewWithT(t)

		// Create a mock snap
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		// Call the kubelet control plane setup function
		g.Expect(setup.KubeletControlPlane(s, "dev", []net.IP{net.ParseIP("192.168.0.1")}, "10.152.1.1", "test-cluster.local", "provider", nil, nil)).To(Succeed())

		expectKubeletArgs(t, s, append(defaultKubeletArgs(s, expectedControlPlaneLabels),
			kubeletArgTest{key: "--register-with-taints", expectedVal: ""},
			kubeletArgTest{key: "--cluster-dns", expectedVal: "10.152.1.1"},
			kubeletArgTest{key: "--cloud-provider", expectedVal: "provider"},
			kubeletArgTest{key: "--cluster-domain", expectedVal: "test-cluster.local"},
			kubeletArgTest{key: "--node-ip", expectedVal: "192.168.0.1"},
		))

		config, err := os.ReadFile(snaputil.KubeletConfigFile(s))
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(string(config)).To(ContainSubstring("apiVersion: kubelet.config.k8s.io/v1beta1"))
		g.Expect(string(config)).To(ContainSubstring("kind: KubeletConfiguration"))
	})

	t.Run("ControlPlaneWithExtraArgs", func(t *testing.T) {
		g := NewWithT(t)

		// Create a mock snap
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		extraArgs := map[string]*string{
			"--cluster-domain": utils.Pointer("override.local"),
			"--cloud-provider": nil, // This should trigger a delete
			"--fail-swap-on":   nil, // This should trigger a delete from the configuration file
			"--my-extra-arg":   utils.Pointer("my-extra-val"),
		}
		// Call the kubelet control plane setup function
		g.Expect(setup.KubeletControlPlane(s, "dev", []net.IP{net.ParseIP("192.168.0.1")}, "10.152.1.1", "test-cluster.local", "provider", nil, extraArgs)).To(Succeed())

		tests := slices.DeleteFunc(defaultKubeletArgs(s, expectedControlPlaneLabels), func(tc kubeletArgTest) bool {
			return tc.key == "--fail-swap-on"
		})
		expectKubeletArgs(t, s, append(tests,
			kubeletArgTest{key: "--register-with-taints", expectedVal: ""},
			kubeletArgTest{key: "--cluster-dns", expectedVal: "10.152.1.1"},
			// Overwritten by extraArgs
			kubeletArgTest{key: "--cluster-domain", expectedVal: "override.local"},
			kubeletArgTest{key: "--node-ip", expectedVal: "192.168.0.1"},
			kubeletArgTest{key: "--my-extra-arg", expectedVal: "my-extra-val"},
		))

		// Ensure that the deleted arguments are unset
		for _, key := range []string{"--cloud-provider", "--fail-swap-on"} {
			val, err := snaputil.GetKubeletArgument(s, key)
			g.Expect(err).ToNot(HaveOccurred())
			g.Expect(val).To(BeZero())
		}
	})

	t.Run("ControlPlaneArgsNoOptional", func(t *testing.T) {
		g := NewWithT(t)

		// Create a mock snap
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		// Call the kubelet control plane setup function
		g.Expect(setup.KubeletControlPlane(s, "dev", []net.IP{}, "", "", "", nil, nil)).To(Succeed())

		expectKubeletArgs(t, s, append(defaultKubeletArgs(s, expectedControlPlaneLabels),
			kubeletArgTest{key: "--register-with-taints", expectedVal: ""},
		))
	})

	t.Run("ControlPlaneUserConfigFile", func(t *testing.T) {
		g := NewWithT(t)

		// Create a mock snap
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		userConfig := "/etc/kubernetes/my-kubelet-config.yaml"
		extraArgs := map[string]*string{"--config": &userConfig}
		g.Expect(setup.KubeletControlPlane(s, "dev", []net.IP{net.ParseIP("192.168.0.1")}, "10.152.1.1", "test-cluster.local", "provider", []string{"key=value:NoSchedule"}, extraArgs)).To(Succeed())

		// All arguments stay on the command line, so that they keep overriding the user configuration file.
		tests := append(defaultKubeletArgs(s, expectedControlPlaneLabels),
			kubeletArgTest{key: "--register-with-taints", expectedVal: "key=value:NoSchedule"},
			kubeletArgTest{key: "--cluster-dns", expectedVal: "10.152.1.1"},
			kubeletArgTest{key: "--cloud-provider", expectedVal: "provider"},
			kubeletArgTest{key: "--cluster-domain", expectedVal: "test-cluster.local"},
			kubeletArgTest{key: "--node-ip", expectedVal: "192.168.0.1"},
			kubeletArgTest{key: "--config", expectedVal: userConfig},
		)
		for i := range tests {
			if tests[i].key == "--eviction-hard" {
				// the flag value is kept as is
				tests[i].expectedVal = "memory.available<100Mi,nodefs.available<1Gi,imagefs.available<1Gi"
			}
		}
		args, err := utils.ParseArgumentFile(filepath.Join(s.Mock.ServiceArgumentsDir, "kubelet"))
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(args).To(HaveLen(len(tests)))
		for _, tc := range tests {
			g.Expect(args).To(HaveKeyWithValue(tc.key, tc.expectedVal))
		}
		g.Expect(snaputil.KubeletConfigFile(s)).ToNot(BeAnExistingFile())
	})

	t.Run("WorkerArgs", func(t *testing.T) {
		g := NewWithT(t)

		// Create a mock snap
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		// Call the kubelet worker setup function
		g.Expect(setup.KubeletWorker(s, "dev", []net.IP{net.ParseIP("192.168.0.1")}, "10.152.1.1", "test-cluster.local", "provider", nil)).To(Succeed())

		expectKubeletArgs(t, s, append(defaultKubeletArgs(s, expectedWorkerLabels),
			kubeletArgTest{key: "--register-with-taints", expectedVal: ""},
			kubeletArgTest{key: "--cloud-provider", expectedVal: "provider"},
			kubeletArgTest{key: "--cluster-dns", expectedVal: "10.152.1.1"},
			kubeletArgTest{key: "--cluster-domain", expectedVal: "test-cluster.local"},
			kubeletArgTest{key: "--node-ip", expectedVal: "192.168.0.1"},
		))
	})

	t.Run("WorkerWithExtraArgs", func(t *testing.T) {
		g := NewWithT(t)

		// Create a mock snap
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		taintsStr := "foo=bar:NoSchedule,baz=:NoExecute"
		extraArgs := map[string]*string{
			"--cluster-domain":       utils.Pointer("override.local"),
			"--cloud-provider":       nil,
			"--register-with-taints": utils.Pointer(taintsStr),
		}

		// Call the kubelet worker setup function
		g.Expect(setup.KubeletWorker(s, "dev", []net.IP{net.ParseIP("192.168.0.1")}, "10.152.1.1", "test-cluster.local", "provider", extraArgs)).To(Succeed())

		expectKubeletArgs(t, s, append(defaultKubeletArgs(s, expectedWorkerLabels),
			kubeletArgTest{key: "--register-with-taints", expectedVal: taintsStr},
			kubeletArgTest{key: "--cluster-dns", expectedVal: "10.152.1.1"},
			kubeletArgTest{key: "--cluster-domain", expectedVal: "override.local"},
			kubeletArgTest{key: "--node-ip", expectedVal: "192.168.0.1"},
		))

		// Ensure that the cloud-provider argument was deleted
		val, err := snaputil.GetKubeletArgument(s, "--cloud-provider")
		g.Expect(err).ToNot(HaveOccurred())
		g.Expect(val).To(BeZero())
	})

	t.Run("WorkerArgsNoOptional", func(t *testing.T) {
		g := NewWithT(t)

		// Create a mock snap
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		// Call the kubelet worker setup function
		g.Expect(setup.KubeletWorker(s, "dev", []net.IP{}, "", "", "", nil)).To(Succeed())

		expectKubeletArgs(t, s, append(defaultKubeletArgs(s, expectedWorkerLabels),
			kubeletArgTest{key: "--register-with-taints", expectedVal: ""},
		))
	})

	t.Run("ControlPlaneNoArgsDir", func(t *testing.T) {
		g := NewWithT(t)
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		s.Mock.ServiceArgumentsDir = "nonexistent"

		g.Expect(setup.KubeletControlPlane(s, "dev", []net.IP{net.ParseIP("192.168.0.1")}, "10.152.1.1", "test-cluster.local", "provider", nil, nil)).ToNot(Succeed())
	})

	t.Run("WorkerNoArgsDir", func(t *testing.T) {
		g := NewWithT(t)
		s := mustSetupSnapAndDirectories(t, setKubeletMock)

		s.Mock.ServiceArgumentsDir = "nonexistent"

		g.Expect(setup.KubeletWorker(s, "dev", []net.IP{net.ParseIP("192.168.0.1")}, "10.152.1.1", "test-cluster.local", "provider", nil)).ToNot(Succeed())
	})

	t.Run("HostnameOverride", func(t *testing.T) {
		g := NewWithT(t)

		// Create a mock snap
		s := mustSetupSnapAndDirectories(t, setKubeletMock)
		s.Mock.Hostname = "dev"

		// Call the kubelet control plane setup function
		g.Expect(setup.KubeletControlPlane(s, "dev", []net.IP{net.ParseIP("192.168.0.1")}, "10.152.1.1", "test-cluster.local", "provider", nil, nil)).To(Succeed())

		val, err := snaputil.GetKubeletArgument(s, "--hostname-override")
		g.Expect(err).To(Not(HaveOccurred()))
		g.Expect(val).To(BeEmpty())
	})

	t.Run("IPv6", func(t *testing.T) {
		g := NewWithT(t)

		// Create a mock snap
		s := mustSetupSnapAndDirectories(t, setKubeletMock)
		s.Mock.Hostname = "dev"

		// Call the kubelet control plane setup function
		g.Expect(setup.KubeletControlPlane(s, "dev", []net.IP{net.ParseIP("2001:db8::")}, "2001:db8::1", "test-cluster.local", "provider", nil, nil)).To(Succeed())

		tests := []kubeletArgTest{
			{key: "--cluster-dns", expectedVal: "2001:db8::1"},
			{key: "--node-ip", expectedVal: "2001:db8::"},
		}
		for _, tc := range tests {
			t.Run(tc.key, func(t *testing.T) {
				g := NewWithT(t)
				val, err := snaputil.GetKubeletArgument(s, tc.key)
				g.Expect(err).ToNot(HaveOccurred())
				g.Expect(val).To(Equal(tc.expectedVal))
			})
		}
	})
}
