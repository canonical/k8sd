package helm

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/gomega"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chartutil"
	kubefake "helm.sh/helm/v3/pkg/kube/fake"
	releasepkg "helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
)

func writeTestChart(t *testing.T, baseDir, relDir, version string) InstallableChart {
	t.Helper()
	chartDir := filepath.Join(baseDir, relDir)
	if err := os.MkdirAll(filepath.Join(chartDir, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	chartYAML := "apiVersion: v2\nname: test-chart\nversion: " + version + "\n"
	if err := os.WriteFile(filepath.Join(chartDir, "Chart.yaml"), []byte(chartYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	valuesYAML := "defaultKey: from-chart\ndevices: null\n"
	if err := os.WriteFile(filepath.Join(chartDir, "values.yaml"), []byte(valuesYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cmTemplate := `apiVersion: v1
kind: ConfigMap
metadata:
  name: test-cm
  namespace: {{ .Release.Namespace }}
data:
  values: {{ .Values | toJson | quote }}
`
	if err := os.WriteFile(filepath.Join(chartDir, "templates", "configmap.yaml"), []byte(cmTemplate), 0o600); err != nil {
		t.Fatal(err)
	}
	return InstallableChart{
		Name:         "test-release",
		Namespace:    "kube-system",
		ManifestPath: relDir,
	}
}

func newMemoryHelmClient(t *testing.T, baseDir string) (Client, *storage.Storage) {
	t.Helper()
	mem := driver.NewMemory()
	mem.SetNamespace("kube-system")
	store := storage.Init(mem)

	client := NewClientWithActionConfig(
		baseDir,
		time.Minute,
		10,
		func(_ context.Context, _ string) (*action.Configuration, error) {
			return &action.Configuration{
				Releases:     store,
				Capabilities: chartutil.DefaultCapabilities.Copy(),
				KubeClient: &kubefake.PrintingKubeClient{
					Out: io.Discard,
				},
				Log: func(string, ...any) {},
			}, nil
		},
	)
	return client, store
}

func mustLastRelease(t *testing.T, store *storage.Storage, name string) *releasepkg.Release {
	t.Helper()
	rel, err := store.Last(name)
	if err != nil {
		t.Fatalf("failed to get last release %s: %v", name, err)
	}
	return rel
}

func TestApply_SingleOwnerDropsRemovedAndOutOfBandValues(t *testing.T) {
	g := NewWithT(t)
	baseDir := t.TempDir()
	chart := writeTestChart(t, baseDir, "charts/test", "0.1.0")
	c, store := newMemoryHelmClient(t, baseDir)

	changed, err := c.Apply(t.Context(), chart, StatePresent, map[string]any{
		"foo":   "bar",
		"stale": "present-initially",
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(changed).To(BeTrue())

	// Second apply omits "stale": single-owner chart must reset removed keys instead of resurrecting them.
	changed, err = c.Apply(t.Context(), chart, StatePresent, map[string]any{
		"foo": "bar",
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(changed).To(BeTrue())

	rel, err := store.Last(chart.Name)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(rel.Version).To(Equal(2))
	g.Expect(rel.Config).To(Equal(map[string]any{"foo": "bar"}))

	// Identical subsequent reconcile must be a no-op with no extra Helm revision.
	changed, err = c.Apply(t.Context(), chart, StatePresent, map[string]any{
		"foo": "bar",
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(changed).To(BeFalse())

	rel, err = store.Last(chart.Name)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(rel.Version).To(Equal(2))
}

func TestApply_NilValuesIdempotent(t *testing.T) {
	g := NewWithT(t)
	baseDir := t.TempDir()
	chart := writeTestChart(t, baseDir, "charts/nil-vals", "0.1.0")
	c, store := newMemoryHelmClient(t, baseDir)

	changed, err := c.Apply(t.Context(), chart, StatePresent, nil)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(changed).To(BeTrue())

	changed, err = c.Apply(t.Context(), chart, StatePresent, nil)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(changed).To(BeFalse())

	rel, err := store.Last(chart.Name)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(rel.Version).To(Equal(1))
}

func TestApply_RetainKeysPreservesSharedSubsectionsAndDropsRemovedKeys(t *testing.T) {
	g := NewWithT(t)
	baseDir := t.TempDir()
	chart := writeTestChart(t, baseDir, "charts/cilium", "1.20.0")
	chart.RetainKeys = []string{"ingressController", "gatewayAPI"}
	c, store := newMemoryHelmClient(t, baseDir)

	// 1. Network controller installs with "devices" annotation set.
	changed, err := c.Apply(t.Context(), chart, StatePresent, map[string]any{
		"kubeProxyReplacement": true,
		"devices":              "eth0",
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(changed).To(BeTrue())

	// 2. Gateway controller enables gatewayAPI via StateUpgradeOnly.
	changed, err = c.Apply(t.Context(), chart, StateUpgradeOnly, map[string]any{
		"gatewayAPI": map[string]any{
			"enabled": true,
			"gatewayClass": map[string]any{
				"create": "false",
			},
		},
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(changed).To(BeTrue())

	// 3. Operator removes "devices" annotation; network controller reconciles without "devices".
	// "devices" must be dropped while "gatewayAPI" is preserved via RetainKeys.
	changed, err = c.Apply(t.Context(), chart, StatePresent, map[string]any{
		"kubeProxyReplacement": true,
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(changed).To(BeTrue())

	rel, err := store.Last(chart.Name)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(rel.Config).To(Equal(map[string]any{
		"kubeProxyReplacement": true,
		"gatewayAPI": map[string]any{
			"enabled": true,
			"gatewayClass": map[string]any{
				"create": "false",
			},
		},
	}))

	// 4. Gateway controller disables gatewayAPI via StateUpgradeOnly: replaces "gatewayAPI" wholesale.
	changed, err = c.Apply(t.Context(), chart, StateUpgradeOnly, map[string]any{
		"gatewayAPI": map[string]any{
			"enabled": false,
		},
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(changed).To(BeTrue())

	rel, err = store.Last(chart.Name)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(rel.Config).To(Equal(map[string]any{
		"kubeProxyReplacement": true,
		"gatewayAPI": map[string]any{
			"enabled": false,
		},
	}))

	// 5. Re-applying identical StateUpgradeOnly is a no-op.
	changed, err = c.Apply(t.Context(), chart, StateUpgradeOnly, map[string]any{
		"gatewayAPI": map[string]any{
			"enabled": false,
		},
	})
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(changed).To(BeFalse())
}

func TestGetDeployedConfig_NotInstalled(t *testing.T) {
	g := NewWithT(t)
	baseDir := t.TempDir()
	chart := writeTestChart(t, baseDir, "charts/test", "0.1.0")
	c, _ := newMemoryHelmClient(t, baseDir)

	cfg, deployed, err := c.GetDeployedConfig(t.Context(), chart)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(deployed).To(BeFalse())
	g.Expect(cfg).To(BeNil())
}

func TestGetDeployedConfig_PendingOrFailed(t *testing.T) {
	g := NewWithT(t)
	baseDir := t.TempDir()
	chart := writeTestChart(t, baseDir, "charts/test", "0.1.0")
	c, store := newMemoryHelmClient(t, baseDir)

	_, err := c.Apply(t.Context(), chart, StatePresent, map[string]any{
		"service": map[string]any{"clusterIP": "10.152.183.10"},
	})
	g.Expect(err).NotTo(HaveOccurred())

	rel := mustLastRelease(t, store, chart.Name)
	rel.Info.Status = releasepkg.StatusFailed
	g.Expect(store.Update(rel)).To(Succeed())

	cfg, deployed, err := c.GetDeployedConfig(t.Context(), chart)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(deployed).To(BeFalse())
	g.Expect(cfg).To(BeNil())

	rel.Info.Status = releasepkg.StatusPendingInstall
	g.Expect(store.Update(rel)).To(Succeed())

	cfg, deployed, err = c.GetDeployedConfig(t.Context(), chart)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(deployed).To(BeFalse())
	g.Expect(cfg).To(BeNil())
}

func TestGetDeployedConfig_Deployed(t *testing.T) {
	g := NewWithT(t)
	baseDir := t.TempDir()
	chart := writeTestChart(t, baseDir, "charts/test", "0.1.0")
	c, _ := newMemoryHelmClient(t, baseDir)

	values := map[string]any{
		"service": map[string]any{
			"clusterIP": "10.152.183.10",
		},
		"replicaCount": float64(2),
	}
	_, err := c.Apply(t.Context(), chart, StatePresent, values)
	g.Expect(err).NotTo(HaveOccurred())

	cfg, deployed, err := c.GetDeployedConfig(t.Context(), chart)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(deployed).To(BeTrue())
	g.Expect(cfg).To(HaveKey("service"))
	svc, ok := cfg["service"].(map[string]any)
	g.Expect(ok).To(BeTrue())
	g.Expect(svc["clusterIP"]).To(Equal("10.152.183.10"))

	// Mutating the returned map does not alter stored release state.
	svc["clusterIP"] = "mutated"
	cfg2, deployed2, err := c.GetDeployedConfig(t.Context(), chart)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(deployed2).To(BeTrue())
	svc2 := cfg2["service"].(map[string]any)
	g.Expect(svc2["clusterIP"]).To(Equal("10.152.183.10"))
}

func TestGetDeployedConfig_FailedRevisionOverDeployedRevisionReturnsDeployedConfig(t *testing.T) {
	g := NewWithT(t)
	baseDir := t.TempDir()
	chart := writeTestChart(t, baseDir, "charts/test", "0.1.0")
	c, store := newMemoryHelmClient(t, baseDir)

	values := map[string]any{
		"service": map[string]any{
			"clusterIP": "10.152.183.10",
		},
	}
	_, err := c.Apply(t.Context(), chart, StatePresent, values)
	g.Expect(err).NotTo(HaveOccurred())

	rel1 := mustLastRelease(t, store, chart.Name)
	g.Expect(rel1.Version).To(Equal(1))
	g.Expect(rel1.Info.Status).To(Equal(releasepkg.StatusDeployed))

	rel2 := &releasepkg.Release{
		Name:      chart.Name,
		Namespace: chart.Namespace,
		Version:   2,
		Info: &releasepkg.Info{
			Status: releasepkg.StatusFailed,
		},
		Config: map[string]any{
			"service": map[string]any{
				"clusterIP": "10.152.183.99",
			},
		},
	}
	g.Expect(store.Create(rel2)).To(Succeed())

	// A newer failed revision does not hide the active deployed revision.
	cfg, deployed, err := c.GetDeployedConfig(t.Context(), chart)
	g.Expect(err).NotTo(HaveOccurred())
	g.Expect(deployed).To(BeTrue())
	g.Expect(cfg).To(HaveKey("service"))
	svc := cfg["service"].(map[string]any)
	g.Expect(svc["clusterIP"]).To(Equal("10.152.183.10"))
}
