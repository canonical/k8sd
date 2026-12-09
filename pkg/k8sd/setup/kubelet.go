package setup

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/canonical/k8sd/pkg/snap"
	snaputil "github.com/canonical/k8sd/pkg/snap/util"
	"github.com/canonical/k8sd/pkg/utils"
)

var (
	kubeletTLSCipherSuites = []string{
		"TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256",
		"TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384",
		"TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305",
		"TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256",
		"TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384",
		"TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305",
		"TLS_RSA_WITH_AES_128_GCM_SHA256",
		"TLS_RSA_WITH_AES_256_GCM_SHA384",
	}

	kubeletControlPlaneLabels = []string{
		"node-role.kubernetes.io/control-plane=", // mark node with role "control-plane"
		"node-role.kubernetes.io/worker=",        // mark node with role "worker"
		"k8sd.io/role=control-plane",             // mark as k8sd control plane node
	}

	kubeletWorkerLabels = []string{
		"node-role.kubernetes.io/worker=", // mark node with role "worker"
		"k8sd.io/role=worker",             // mark as k8sd worker node
	}

	// kubeletManagedArgs are the kubelet arguments that k8sd owns and that cannot be set through extra arguments.
	kubeletManagedArgs = []string{"--config", "--config-dir"}

	// kubeletFlagDefaults are the values kubelet uses for these settings when neither a flag nor a configuration
	// file sets them. They differ from the KubeletConfiguration defaults (see applyLegacyDefaults in
	// k8s.io/kubernetes/cmd/kubelet/app/options), so they are written to the configuration file when a k8sd
	// setting is removed, keeping the behaviour kubelet had when k8sd passed these settings as flags.
	kubeletFlagDefaults = map[string]any{
		"--anonymous-auth":               true,
		"--authentication-token-webhook": false,
		"--authorization-mode":           "AlwaysAllow",
		"--eviction-hard":                map[string]any{},
		"--read-only-port":               10255,
	}
)

// kubeletSetting is a kubelet setting that k8sd writes to the base KubeletConfiguration file.
type kubeletSetting struct {
	// flag is the deprecated command-line flag that k8sd used to pass the setting with.
	flag string
	// flagValue is the value k8sd passed with flag.
	flagValue string
	// path is the location of the setting in the KubeletConfiguration.
	path []string
	// value is the value of the setting in the KubeletConfiguration. Nil leaves the setting unset.
	value any
}

// KubeletControlPlane configures kubelet on a control plane node.
func KubeletControlPlane(snap snap.Snap, hostname string, nodeIPs []net.IP, clusterDNS string, clusterDomain string, cloudProvider string, registerWithTaints []string, extraArgs map[string]*string) error {
	return kubelet(snap, hostname, nodeIPs, clusterDNS, clusterDomain, cloudProvider, registerWithTaints, kubeletControlPlaneLabels, extraArgs)
}

// KubeletWorker configures kubelet on a worker node.
func KubeletWorker(snap snap.Snap, hostname string, nodeIPs []net.IP, clusterDNS string, clusterDomain string, cloudProvider string, extraArgs map[string]*string) error {
	return kubelet(snap, hostname, nodeIPs, clusterDNS, clusterDomain, cloudProvider, nil, kubeletWorkerLabels, extraArgs)
}

// kubelet configures kubelet on the local node.
// Settings that kubelet accepts in its configuration file are written to the base KubeletConfiguration file,
// and the cluster DNS and domain to the dynamic drop-in. Extra arguments stay command-line flags, which
// override the configuration files. A deleted (nil) extra argument removes the matching k8sd setting.
func kubelet(snap snap.Snap, hostname string, nodeIPs []net.IP, clusterDNS string, clusterDomain string, cloudProvider string, taints []string, labels []string, extraArgs map[string]*string) error {
	for _, arg := range kubeletManagedArgs {
		if _, ok := extraArgs[arg]; ok {
			return fmt.Errorf("kubelet argument %s is managed by k8sd, add kubelet configuration to a drop-in in %s instead", arg, snaputil.KubeletConfigDir(snap))
		}
	}

	settings, err := kubeletSettings(snap, taints)
	if err != nil {
		return err
	}
	updateArgs, deleteArgs := utils.ServiceArgsFromMap(extraArgs)

	config := map[string]any{}
	for _, s := range settings {
		if v, ok := extraArgs[s.flag]; ok && v == nil {
			removeKubeletSetting(config, s)
		} else {
			setKubeletSetting(config, s)
		}
	}

	args := map[string]string{
		"--config":      snaputil.KubeletConfigFile(snap),
		"--config-dir":  snaputil.KubeletConfigDir(snap),
		"--kubeconfig":  filepath.Join(snap.KubernetesConfigDir(), "kubelet.conf"),
		"--node-labels": strings.Join(labels, ","),
		"--root-dir":    snap.KubeletRootDir(),
	}
	if hostname != snap.Hostname() {
		args["--hostname-override"] = hostname
	}
	if cloudProvider != "" {
		args["--cloud-provider"] = cloudProvider
	}
	ips := []string{}
	for _, nodeIP := range nodeIPs {
		if !nodeIP.IsLoopback() {
			ips = append(ips, nodeIP.String())
		}
	}
	if len(ips) > 0 {
		args["--node-ip"] = strings.Join(ips, ",")
	}

	// Apply extra arguments over the defaults, so they can override them.
	for arg, value := range updateArgs {
		args[arg] = value
	}
	for _, arg := range deleteArgs {
		delete(args, arg)
	}
	// Remove flags of settings now set in the configuration files, unless set through extra arguments.
	for _, s := range settings {
		if _, ok := updateArgs[s.flag]; !ok {
			deleteArgs = append(deleteArgs, s.flag)
		}
	}
	for _, flag := range []string{"--cluster-dns", "--cluster-domain"} {
		if _, ok := updateArgs[flag]; !ok {
			deleteArgs = append(deleteArgs, flag)
		}
	}
	// A deleted extra argument removes the cluster DNS or domain set by k8sd.
	if v, ok := extraArgs["--cluster-dns"]; ok && v == nil {
		clusterDNS = ""
	}
	if v, ok := extraArgs["--cluster-domain"]; ok && v == nil {
		clusterDomain = ""
	}

	if _, err := snaputil.WriteKubeletConfig(snap, config); err != nil {
		return fmt.Errorf("failed to write kubelet configuration: %w", err)
	}
	if _, err := snaputil.UpdateKubeletDynamicConfig(snap, &clusterDNS, &clusterDomain); err != nil {
		return fmt.Errorf("failed to write kubelet dynamic configuration: %w", err)
	}
	if _, err := snaputil.UpdateServiceArguments(snap, "kubelet", args, deleteArgs); err != nil {
		return fmt.Errorf("failed to write kubelet arguments: %w", err)
	}
	return nil
}

// MigrateKubeletArguments moves the kubelet settings of a node configured by an older revision from
// command-line flags to the kubelet configuration files. A flag that still has the value k8sd set is moved;
// a flag with another value was set by the user and stays, as flags override the configuration files.
// Nodes that already use the configuration files, or a configuration file not managed by k8sd, are left unchanged.
// taints are the taints the node was registered with by k8sd.
// Returns whether the kubelet arguments changed.
func MigrateKubeletArguments(snap snap.Snap, taints []string) (bool, error) {
	args, err := utils.ParseArgumentFile(filepath.Join(snap.ServiceArgumentsDir(), "kubelet"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("failed to read kubelet arguments: %w", err)
	}
	if _, ok := args["--config"]; ok {
		return false, nil
	}

	settings, err := kubeletSettings(snap, taints)
	if err != nil {
		return false, err
	}

	config := map[string]any{}
	var deleteArgs []string
	for _, s := range settings {
		value, ok := args[s.flag]
		switch {
		case !ok:
			// removed through extra arguments, keep the kubelet default for the flag
			removeKubeletSetting(config, s)
		case value == s.flagValue:
			setKubeletSetting(config, s)
			deleteArgs = append(deleteArgs, s.flag)
		default:
			// set by the user, the flag keeps overriding the configuration file
			setKubeletSetting(config, s)
		}
	}

	var clusterDNS, clusterDomain *string
	if v, ok := args["--cluster-dns"]; ok {
		clusterDNS = &v
		deleteArgs = append(deleteArgs, "--cluster-dns")
	}
	if v, ok := args["--cluster-domain"]; ok {
		clusterDomain = &v
		deleteArgs = append(deleteArgs, "--cluster-domain")
	}

	if _, err := snaputil.WriteKubeletConfig(snap, config); err != nil {
		return false, fmt.Errorf("failed to write kubelet configuration: %w", err)
	}
	if _, err := snaputil.UpdateKubeletDynamicConfig(snap, clusterDNS, clusterDomain); err != nil {
		return false, fmt.Errorf("failed to write kubelet dynamic configuration: %w", err)
	}
	updateArgs := map[string]string{
		"--config":     snaputil.KubeletConfigFile(snap),
		"--config-dir": snaputil.KubeletConfigDir(snap),
	}
	if _, err := snaputil.UpdateServiceArguments(snap, "kubelet", updateArgs, deleteArgs); err != nil {
		return false, fmt.Errorf("failed to write kubelet arguments: %w", err)
	}
	return true, nil
}

// kubeletSettings returns the settings k8sd writes to the base KubeletConfiguration file.
func kubeletSettings(snap snap.Snap, taints []string) ([]kubeletSetting, error) {
	registerWithTaints, err := kubeletTaints(taints)
	if err != nil {
		return nil, err
	}
	clientCAFile := filepath.Join(snap.KubernetesPKIDir(), "client-ca.crt")
	tlsCertFile := filepath.Join(snap.KubernetesPKIDir(), "kubelet.crt")
	tlsPrivateKeyFile := filepath.Join(snap.KubernetesPKIDir(), "kubelet.key")

	return []kubeletSetting{
		{flag: "--anonymous-auth", flagValue: "false", path: []string{"authentication", "anonymous", "enabled"}, value: false},
		{flag: "--authentication-token-webhook", flagValue: "true", path: []string{"authentication", "webhook", "enabled"}, value: true},
		{flag: "--authorization-mode", flagValue: "Webhook", path: []string{"authorization", "mode"}, value: "Webhook"},
		{flag: "--cgroup-driver", flagValue: "systemd", path: []string{"cgroupDriver"}, value: "systemd"},
		{flag: "--client-ca-file", flagValue: clientCAFile, path: []string{"authentication", "x509", "clientCAFile"}, value: clientCAFile},
		{flag: "--container-runtime-endpoint", flagValue: snap.ContainerdSocketPath(), path: []string{"containerRuntimeEndpoint"}, value: snap.ContainerdSocketPath()},
		{
			flag:      "--eviction-hard",
			flagValue: "memory.available<100Mi,nodefs.available<1Gi,imagefs.available<1Gi",
			path:      []string{"evictionHard"},
			value:     map[string]any{"memory.available": "100Mi", "nodefs.available": "1Gi", "imagefs.available": "1Gi"},
		},
		{flag: "--fail-swap-on", flagValue: "false", path: []string{"failSwapOn"}, value: false},
		{flag: "--read-only-port", flagValue: "0", path: []string{"readOnlyPort"}, value: 0},
		{flag: "--register-with-taints", flagValue: strings.Join(taints, ","), path: []string{"registerWithTaints"}, value: registerWithTaints},
		{flag: "--serialize-image-pulls", flagValue: "false", path: []string{"serializeImagePulls"}, value: false},
		{flag: "--tls-cert-file", flagValue: tlsCertFile, path: []string{"tlsCertFile"}, value: tlsCertFile},
		{flag: "--tls-cipher-suites", flagValue: strings.Join(kubeletTLSCipherSuites, ","), path: []string{"tlsCipherSuites"}, value: kubeletTLSCipherSuites},
		{flag: "--tls-private-key-file", flagValue: tlsPrivateKeyFile, path: []string{"tlsPrivateKeyFile"}, value: tlsPrivateKeyFile},
	}, nil
}

// kubeletTaints converts node taints in the format key=value:effect or key:effect to KubeletConfiguration taints.
// Returns nil if there are no taints.
func kubeletTaints(taints []string) (any, error) {
	if len(taints) == 0 {
		return nil, nil
	}
	result := make([]any, 0, len(taints))
	for _, taint := range taints {
		keyValue, effect, ok := strings.Cut(taint, ":")
		key, value, _ := strings.Cut(keyValue, "=")
		if !ok || key == "" || effect == "" {
			return nil, fmt.Errorf("invalid taint %q, must be in the format key=value:effect or key:effect", taint)
		}
		t := map[string]any{"key": key, "effect": effect}
		if value != "" {
			t["value"] = value
		}
		result = append(result, t)
	}
	return result, nil
}

func setKubeletSetting(config map[string]any, s kubeletSetting) {
	if s.value != nil {
		setPath(config, s.path, s.value)
	}
}

// removeKubeletSetting removes a k8sd setting, so that kubelet uses its default for the flag.
func removeKubeletSetting(config map[string]any, s kubeletSetting) {
	if v, ok := kubeletFlagDefaults[s.flag]; ok {
		setPath(config, s.path, v)
	}
}

func setPath(config map[string]any, path []string, value any) {
	for _, key := range path[:len(path)-1] {
		next, ok := config[key].(map[string]any)
		if !ok {
			next = map[string]any{}
			config[key] = next
		}
		config = next
	}
	config[path[len(path)-1]] = value
}
