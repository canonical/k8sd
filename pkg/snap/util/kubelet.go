package snaputil

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/canonical/k8sd/pkg/snap"
	"github.com/canonical/k8sd/pkg/utils"
	"gopkg.in/yaml.v3"
)

const (
	kubeletConfigFlag       = "--config"
	kubeletConfigFileName   = "kubelet-config.yaml"
	kubeletConfigAPIVersion = "kubelet.config.k8s.io/v1beta1"
	kubeletConfigKind       = "KubeletConfiguration"
)

// kubeletUpdateMu serializes read-modify-write cycles of the kubelet arguments and configuration files.
var kubeletUpdateMu sync.Mutex

// kubeletConfigField maps a deprecated kubelet flag to its KubeletConfiguration field.
type kubeletConfigField struct {
	// path is the field location in the KubeletConfiguration.
	path []string
	// parse converts the flag value to the KubeletConfiguration field value.
	parse func(string) (any, error)
	// format converts the KubeletConfiguration field value to the flag value.
	format func(any) (string, error)
}

// kubeletConfigFields are the deprecated kubelet flags that k8sd sets in the KubeletConfiguration file instead.
var kubeletConfigFields = map[string]kubeletConfigField{
	"--anonymous-auth":               {path: []string{"authentication", "anonymous", "enabled"}, parse: parseBool, format: formatScalar},
	"--authentication-token-webhook": {path: []string{"authentication", "webhook", "enabled"}, parse: parseBool, format: formatScalar},
	"--authorization-mode":           {path: []string{"authorization", "mode"}, parse: parseString, format: formatScalar},
	"--cgroup-driver":                {path: []string{"cgroupDriver"}, parse: parseString, format: formatScalar},
	"--client-ca-file":               {path: []string{"authentication", "x509", "clientCAFile"}, parse: parseString, format: formatScalar},
	"--cluster-dns":                  {path: []string{"clusterDNS"}, parse: parseList, format: formatList},
	"--cluster-domain":               {path: []string{"clusterDomain"}, parse: parseString, format: formatScalar},
	"--container-runtime-endpoint":   {path: []string{"containerRuntimeEndpoint"}, parse: parseString, format: formatScalar},
	"--eviction-hard":                {path: []string{"evictionHard"}, parse: parseEvictionThresholds, format: formatEvictionThresholds},
	"--fail-swap-on":                 {path: []string{"failSwapOn"}, parse: parseBool, format: formatScalar},
	"--read-only-port":               {path: []string{"readOnlyPort"}, parse: parseInt, format: formatScalar},
	"--register-with-taints":         {path: []string{"registerWithTaints"}, parse: parseTaints, format: formatTaints},
	"--serialize-image-pulls":        {path: []string{"serializeImagePulls"}, parse: parseBool, format: formatScalar},
	"--tls-cert-file":                {path: []string{"tlsCertFile"}, parse: parseString, format: formatScalar},
	"--tls-cipher-suites":            {path: []string{"tlsCipherSuites"}, parse: parseList, format: formatList},
	"--tls-private-key-file":         {path: []string{"tlsPrivateKeyFile"}, parse: parseString, format: formatScalar},
}

// KubeletConfigFile returns the path of the KubeletConfiguration file managed by k8sd.
func KubeletConfigFile(s snap.Snap) string {
	return filepath.Join(s.ServiceArgumentsDir(), kubeletConfigFileName)
}

// UpdateKubeletArguments updates the kubelet arguments like UpdateServiceArguments.
// Deprecated kubelet flags are written to the KubeletConfiguration file managed by k8sd, which kubelet
// loads with --config. Deprecated flags already present in the arguments file are moved there too.
// If --config points to a file not managed by k8sd, all arguments stay in the arguments file,
// so that the command-line arguments keep overriding the user configuration file.
// Returns whether the arguments or the configuration changed, i.e. whether kubelet must be restarted.
// UpdateKubeletArguments is a no-op if updateMap and deleteList are empty.
func UpdateKubeletArguments(s snap.Snap, updateMap map[string]string, deleteList []string) (bool, error) {
	if len(updateMap) == 0 && len(deleteList) == 0 {
		return false, nil
	}

	kubeletUpdateMu.Lock()
	defer kubeletUpdateMu.Unlock()

	currentArgs, err := utils.ParseArgumentFile(argumentsFileForService(s, "kubelet"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("failed to read kubelet arguments: %w", err)
	}

	configFile := KubeletConfigFile(s)
	configPath, hasConfig := currentArgs[kubeletConfigFlag]
	if v, ok := updateMap[kubeletConfigFlag]; ok {
		configPath, hasConfig = v, true
	} else if slices.Contains(deleteList, kubeletConfigFlag) {
		hasConfig = false
	}
	if hasConfig && configPath != configFile {
		return UpdateServiceArguments(s, "kubelet", updateMap, deleteList)
	}

	// Move deprecated flags from the arguments file to the configuration file, unless explicitly updated or deleted.
	configUpdates := make(map[string]string)
	for flag := range kubeletConfigFields {
		if v, ok := currentArgs[flag]; ok && !slices.Contains(deleteList, flag) {
			configUpdates[flag] = v
		}
	}

	argsUpdates := map[string]string{kubeletConfigFlag: configFile}
	for flag, v := range updateMap {
		if _, ok := kubeletConfigFields[flag]; ok {
			configUpdates[flag] = v
		} else {
			argsUpdates[flag] = v
		}
	}

	var configDeletes, argsDeletes []string
	for _, flag := range deleteList {
		if _, ok := kubeletConfigFields[flag]; ok {
			configDeletes = append(configDeletes, flag)
		}
		if flag != kubeletConfigFlag {
			argsDeletes = append(argsDeletes, flag)
		}
	}
	for flag := range configUpdates {
		if _, ok := currentArgs[flag]; ok {
			argsDeletes = append(argsDeletes, flag)
		}
	}

	configChanged, err := updateKubeletConfig(configFile, configUpdates, configDeletes)
	if err != nil {
		return false, err
	}
	argsChanged, err := UpdateServiceArguments(s, "kubelet", argsUpdates, argsDeletes)
	if err != nil {
		return false, err
	}
	return configChanged || argsChanged, nil
}

// GetKubeletArgument returns the value of a kubelet argument.
// The value from the arguments file takes precedence, like kubelet does for command-line flags.
// Deprecated flags absent from the arguments file are read from the KubeletConfiguration file managed by k8sd.
// An empty string is returned if the argument is not set.
func GetKubeletArgument(s snap.Snap, argument string) (string, error) {
	args, err := utils.ParseArgumentFile(argumentsFileForService(s, "kubelet"))
	if err != nil {
		return "", fmt.Errorf("failed to read kubelet arguments: %w", err)
	}
	if v, ok := args[argument]; ok {
		return v, nil
	}

	field, ok := kubeletConfigFields[argument]
	if !ok || args[kubeletConfigFlag] != KubeletConfigFile(s) {
		return "", nil
	}

	config, err := readKubeletConfig(KubeletConfigFile(s))
	if err != nil {
		return "", err
	}
	v, ok := getField(config, field.path)
	if !ok {
		return "", nil
	}
	formatted, err := field.format(v)
	if err != nil {
		return "", fmt.Errorf("invalid %s in kubelet configuration: %w", strings.Join(field.path, "."), err)
	}
	return formatted, nil
}

// updateKubeletConfig applies the deprecated kubelet flags to the KubeletConfiguration file.
// An empty value or a deleted flag removes the field, so that kubelet uses its default.
func updateKubeletConfig(configFile string, updateMap map[string]string, deleteList []string) (bool, error) {
	config, err := readKubeletConfig(configFile)
	if err != nil {
		return false, err
	}
	before, err := marshalKubeletConfig(config)
	if err != nil {
		return false, err
	}

	for _, flag := range deleteList {
		deleteField(config, kubeletConfigFields[flag].path)
	}
	// sort flags so that errors are deterministic
	for _, flag := range slices.Sorted(maps.Keys(updateMap)) {
		field := kubeletConfigFields[flag]
		if updateMap[flag] == "" {
			deleteField(config, field.path)
			continue
		}
		v, err := field.parse(updateMap[flag])
		if err != nil {
			return false, fmt.Errorf("invalid value %q for kubelet argument %s: %w", updateMap[flag], flag, err)
		}
		setField(config, field.path, v)
	}
	config["apiVersion"] = kubeletConfigAPIVersion
	config["kind"] = kubeletConfigKind

	after, err := marshalKubeletConfig(config)
	if err != nil {
		return false, err
	}
	if bytes.Equal(before, after) {
		return false, nil
	}
	if err := utils.WriteFile(configFile, after, 0o600); err != nil {
		return false, fmt.Errorf("failed to write kubelet configuration: %w", err)
	}
	return true, nil
}

// readKubeletConfig reads the KubeletConfiguration file. A missing file yields an empty configuration.
func readKubeletConfig(configFile string) (map[string]any, error) {
	b, err := os.ReadFile(configFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]any{}, nil
		}
		return nil, fmt.Errorf("failed to read kubelet configuration: %w", err)
	}
	config := map[string]any{}
	if err := yaml.Unmarshal(b, &config); err != nil {
		return nil, fmt.Errorf("failed to parse kubelet configuration %s: %w", configFile, err)
	}
	return config, nil
}

func marshalKubeletConfig(config map[string]any) ([]byte, error) {
	var b bytes.Buffer
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(config); err != nil {
		return nil, fmt.Errorf("failed to marshal kubelet configuration: %w", err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("failed to marshal kubelet configuration: %w", err)
	}
	return b.Bytes(), nil
}

func getField(config map[string]any, path []string) (any, bool) {
	for _, key := range path[:len(path)-1] {
		next, ok := config[key].(map[string]any)
		if !ok {
			return nil, false
		}
		config = next
	}
	v, ok := config[path[len(path)-1]]
	return v, ok
}

func setField(config map[string]any, path []string, value any) {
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

func deleteField(config map[string]any, path []string) {
	parents := []map[string]any{config}
	for _, key := range path[:len(path)-1] {
		next, ok := config[key].(map[string]any)
		if !ok {
			return
		}
		config = next
		parents = append(parents, config)
	}
	delete(config, path[len(path)-1])

	// remove parents left empty, e.g. authentication.anonymous
	for i := len(parents) - 1; i > 0 && len(parents[i]) == 0; i-- {
		delete(parents[i-1], path[i-1])
	}
}

func parseString(v string) (any, error) { return v, nil }

func parseBool(v string) (any, error) { return strconv.ParseBool(v) }

func parseInt(v string) (any, error) { return strconv.Atoi(v) }

func formatScalar(v any) (string, error) {
	switch v.(type) {
	case string, bool, int:
		return fmt.Sprint(v), nil
	}
	return "", fmt.Errorf("unexpected type %T", v)
}

// parseList parses a comma-separated list, e.g. "10.152.183.10,fd98::10".
func parseList(v string) (any, error) {
	var list []any
	for item := range strings.SplitSeq(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			list = append(list, item)
		}
	}
	return list, nil
}

func formatList(v any) (string, error) {
	list, ok := v.([]any)
	if !ok {
		return "", fmt.Errorf("unexpected type %T", v)
	}
	items := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return "", fmt.Errorf("unexpected list item type %T", item)
		}
		items = append(items, s)
	}
	return strings.Join(items, ","), nil
}

// parseEvictionThresholds parses eviction thresholds, e.g. "memory.available<100Mi,nodefs.available<1Gi".
func parseEvictionThresholds(v string) (any, error) {
	thresholds := map[string]any{}
	for item := range strings.SplitSeq(v, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		signal, quantity, ok := strings.Cut(item, "<")
		if !ok || signal == "" || quantity == "" {
			return nil, fmt.Errorf("eviction threshold %q must be in the format signal<quantity", item)
		}
		thresholds[signal] = quantity
	}
	return thresholds, nil
}

func formatEvictionThresholds(v any) (string, error) {
	thresholds, ok := v.(map[string]any)
	if !ok {
		return "", fmt.Errorf("unexpected type %T", v)
	}
	items := make([]string, 0, len(thresholds))
	for _, signal := range slices.Sorted(maps.Keys(thresholds)) {
		items = append(items, fmt.Sprintf("%s<%v", signal, thresholds[signal]))
	}
	return strings.Join(items, ","), nil
}

// parseTaints parses node taints, e.g. "key1=value1:NoSchedule,key2:NoExecute".
func parseTaints(v string) (any, error) {
	var taints []any
	for item := range strings.SplitSeq(v, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		keyValue, effect, ok := strings.Cut(item, ":")
		if !ok || effect == "" {
			return nil, fmt.Errorf("taint %q must be in the format key=value:effect or key:effect", item)
		}
		key, value, _ := strings.Cut(keyValue, "=")
		if key == "" {
			return nil, fmt.Errorf("taint %q has an empty key", item)
		}
		taint := map[string]any{"key": key, "effect": effect}
		if value != "" {
			taint["value"] = value
		}
		taints = append(taints, taint)
	}
	return taints, nil
}

func formatTaints(v any) (string, error) {
	list, ok := v.([]any)
	if !ok {
		return "", fmt.Errorf("unexpected type %T", v)
	}
	items := make([]string, 0, len(list))
	for _, item := range list {
		taint, ok := item.(map[string]any)
		if !ok {
			return "", fmt.Errorf("unexpected taint type %T", item)
		}
		value, _ := taint["value"].(string)
		items = append(items, fmt.Sprintf("%v=%s:%v", taint["key"], value, taint["effect"]))
	}
	return strings.Join(items, ","), nil
}
