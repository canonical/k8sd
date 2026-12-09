package snaputil

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/canonical/k8sd/pkg/snap"
	"github.com/canonical/k8sd/pkg/utils"
	jsonpatch "gopkg.in/evanphx/json-patch.v4"
	"sigs.k8s.io/yaml"
)

const (
	kubeletConfigAPIVersion = "kubelet.config.k8s.io/v1beta1"
	kubeletConfigKind       = "KubeletConfiguration"
	// kubeletDropInExtension is the extension of the files kubelet loads from --config-dir.
	kubeletDropInExtension = ".conf"
)

// kubeletDynamicConfigMu serializes read-modify-write cycles of the dynamic kubelet configuration.
var kubeletDynamicConfigMu sync.Mutex

// KubeletConfigFile returns the base KubeletConfiguration file, written by k8sd and passed to kubelet with --config.
func KubeletConfigFile(s snap.Snap) string {
	return filepath.Join(s.ServiceArgumentsDir(), "kubelet-config.yaml")
}

// KubeletConfigDir returns the kubelet drop-in configuration directory, passed to kubelet with --config-dir.
// Drop-ins override the base configuration in lexical order; command-line flags override both.
func KubeletConfigDir(s snap.Snap) string {
	return filepath.Join(s.ServiceArgumentsDir(), "kubelet-config.d")
}

// kubeletDynamicConfigFile is the drop-in holding the kubelet settings that k8sd updates while the node runs.
func kubeletDynamicConfigFile(s snap.Snap) string {
	return filepath.Join(KubeletConfigDir(s), "10-k8sd-dynamic.conf")
}

// WriteKubeletConfig writes the base KubeletConfiguration file and creates the drop-in directory.
// Returns whether the file changed.
func WriteKubeletConfig(s snap.Snap, config map[string]any) (bool, error) {
	if err := ensureKubeletConfigDir(s); err != nil {
		return false, err
	}
	return writeKubeletConfigFile(KubeletConfigFile(s), config)
}

// ensureKubeletConfigDir creates the kubelet drop-in directory in the existing service arguments directory.
// kubelet fails to start if the directory passed with --config-dir does not exist.
func ensureKubeletConfigDir(s snap.Snap) error {
	if err := os.Mkdir(KubeletConfigDir(s), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("failed to create kubelet configuration directory: %w", err)
	}
	return nil
}

// UpdateKubeletDynamicConfig updates the cluster DNS and domain in the dynamic kubelet configuration drop-in.
// A nil value leaves the setting unchanged, an empty value removes it.
// Returns whether the drop-in changed. UpdateKubeletDynamicConfig is a no-op if both values are nil.
func UpdateKubeletDynamicConfig(s snap.Snap, clusterDNS *string, clusterDomain *string) (bool, error) {
	if clusterDNS == nil && clusterDomain == nil {
		return false, nil
	}

	kubeletDynamicConfigMu.Lock()
	defer kubeletDynamicConfigMu.Unlock()

	if err := ensureKubeletConfigDir(s); err != nil {
		return false, err
	}

	file := kubeletDynamicConfigFile(s)
	config, err := readKubeletConfigFile(file)
	if err != nil {
		return false, err
	}

	if clusterDNS != nil {
		var servers []any
		for server := range strings.SplitSeq(*clusterDNS, ",") {
			if server = strings.TrimSpace(server); server != "" {
				servers = append(servers, server)
			}
		}
		if len(servers) > 0 {
			config["clusterDNS"] = servers
		} else {
			delete(config, "clusterDNS")
		}
	}
	if clusterDomain != nil {
		if *clusterDomain != "" {
			config["clusterDomain"] = *clusterDomain
		} else {
			delete(config, "clusterDomain")
		}
	}

	return writeKubeletConfigFile(file, config)
}

// KubeletConfig returns the KubeletConfiguration that kubelet loads from the files: the base configuration
// with the drop-ins applied in lexical order, the way kubelet merges them. It does not include command-line flags.
func KubeletConfig(s snap.Snap) (map[string]any, error) {
	merged, err := os.ReadFile(KubeletConfigFile(s))
	if err != nil {
		return nil, fmt.Errorf("failed to read kubelet configuration: %w", err)
	}
	if merged, err = yaml.YAMLToJSON(merged); err != nil {
		return nil, fmt.Errorf("failed to parse kubelet configuration: %w", err)
	}

	if err := filepath.WalkDir(KubeletConfigDir(s), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || filepath.Ext(path) != kubeletDropInExtension {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		patch, err := yaml.YAMLToJSON(b)
		if err != nil {
			return fmt.Errorf("failed to parse %s: %w", path, err)
		}
		if merged, err = jsonpatch.MergePatch(merged, patch); err != nil {
			return fmt.Errorf("failed to merge %s: %w", path, err)
		}
		return nil
	}); err != nil {
		return nil, fmt.Errorf("failed to read kubelet configuration drop-ins: %w", err)
	}

	config := map[string]any{}
	if err := yaml.Unmarshal(merged, &config); err != nil {
		return nil, fmt.Errorf("failed to parse merged kubelet configuration: %w", err)
	}
	return config, nil
}

// KubeletConfigFiles returns the existing kubelet configuration files and the drop-in directory.
// A change to any of them is applied by restarting kubelet.
func KubeletConfigFiles(s snap.Snap) ([]string, error) {
	var files []string
	if _, err := os.Stat(KubeletConfigFile(s)); err == nil {
		files = append(files, KubeletConfigFile(s))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("failed to stat kubelet configuration: %w", err)
	}
	if err := filepath.WalkDir(KubeletConfigDir(s), func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		files = append(files, path)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("failed to list kubelet configuration drop-ins: %w", err)
	}
	return files, nil
}

// readKubeletConfigFile reads a KubeletConfiguration file. A missing file yields an empty configuration.
func readKubeletConfigFile(file string) (map[string]any, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return map[string]any{}, nil
		}
		return nil, fmt.Errorf("failed to read kubelet configuration: %w", err)
	}
	config := map[string]any{}
	if err := yaml.Unmarshal(b, &config); err != nil {
		return nil, fmt.Errorf("failed to parse kubelet configuration %s: %w", file, err)
	}
	if config == nil {
		config = map[string]any{}
	}
	return config, nil
}

// writeKubeletConfigFile writes a KubeletConfiguration file if its content changed.
func writeKubeletConfigFile(file string, config map[string]any) (bool, error) {
	config["apiVersion"] = kubeletConfigAPIVersion
	config["kind"] = kubeletConfigKind
	b, err := yaml.Marshal(config)
	if err != nil {
		return false, fmt.Errorf("failed to marshal kubelet configuration: %w", err)
	}

	if old, err := os.ReadFile(file); err == nil && bytes.Equal(old, b) {
		return false, nil
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("failed to read kubelet configuration: %w", err)
	}
	if err := utils.WriteFile(file, b, 0o600); err != nil {
		return false, fmt.Errorf("failed to write kubelet configuration: %w", err)
	}
	return true, nil
}
