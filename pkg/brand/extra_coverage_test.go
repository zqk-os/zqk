package brand_test

import (
	"github.com/zqk-os/zqk/pkg/brand"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"path/filepath"
	"testing"
)

func TestBrand_ExtraCoverage(t *testing.T) {
	// 1. brand.EnvPrefix and brand.EnvVar
	pfx := brand.EnvPrefix()
	if pfx == "" {
		t.Errorf("expected non-empty brand.EnvPrefix")
	}
	ev := brand.EnvVar("TEST_KEY")
	if ev != pfx+"_TEST_KEY" {
		t.Errorf("unexpected brand.EnvVar: %s", ev)
	}

	// 2. brand.ProductName and brand.SetProductName
	origProd := brand.ProductName()
	t.Cleanup(func() { brand.SetProductName(origProd) })
	brand.SetProductName("AcmeCorp")
	if brand.ProductName() != "AcmeCorp" {
		t.Errorf("expected AcmeCorp, got %s", brand.ProductName())
	}
	brand.SetProductName("") // should be ignored
	if brand.ProductName() != "AcmeCorp" {
		t.Errorf("expected AcmeCorp after empty brand.SetProductName, got %s", brand.ProductName())
	}

	// 3. brand.NamespacePrefix and brand.SetNamespacePrefix
	origNS := brand.NamespacePrefix()
	t.Cleanup(func() { brand.SetNamespacePrefix(origNS) })
	brand.SetNamespacePrefix("acme")
	if brand.NamespacePrefix() != "acme" {
		t.Errorf("expected acme, got %s", brand.NamespacePrefix())
	}
	brand.SetNamespacePrefix("") // should be ignored
	if brand.NamespacePrefix() != "acme" {
		t.Errorf("expected acme after empty brand.SetNamespacePrefix, got %s", brand.NamespacePrefix())
	}

	// 4. brand.ProductNamespacePrefix suffix checks
	if p := brand.ProductNamespacePrefix("brand-admin"); p != "brand" {
		t.Errorf("expected brand, got %s", p)
	}
	if p := brand.ProductNamespacePrefix("brand-admin-admin"); p != "brand" {
		t.Errorf("expected brand, got %s", p)
	}
	if p := brand.ProductNamespacePrefix(""); p != "zqk" {
		t.Errorf("expected default namespace for empty prefix, got %s", p)
	}

	// 5. brand.ApplyCanonicalExecutable
	content := "Run zqk command now"
	if res := brand.ApplyCanonicalExecutable(content, ""); res != content {
		t.Errorf("expected unchanged content for empty exe, got %s", res)
	}
	if res := brand.ApplyCanonicalExecutable(content, brand.CanonicalExecutableToken); res != content {
		t.Errorf("expected unchanged content for canonical token, got %s", res)
	}
	if res := brand.ApplyCanonicalExecutable(content, "mytool"); res != "Run mytool command now" {
		t.Errorf("expected mytool replacement, got %s", res)
	}

	// 6. brand.LoadFromProject
	tempDir := t.TempDir()
	cfgDir := filepath.Join(tempDir, "config")
	if err := fileutil.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}

	yamlContent := []byte(`
brand:
  executable_name: "acme-cli"
  product_name: "Acme"
  namespace_prefix: "acme"
`)
	if err := fileutil.WriteFile(filepath.Join(cfgDir, "zqk.yaml"), yamlContent, 0o644); err != nil {
		t.Fatalf("write zqk.yaml: %v", err)
	}

	localYaml := []byte(`
brand:
  executable_name: "acme-local"
`)
	if err := fileutil.WriteFile(filepath.Join(cfgDir, "zqk-local.yaml"), localYaml, 0o644); err != nil {
		t.Fatalf("write zqk-local.yaml: %v", err)
	}

	cfg := brand.LoadFromProject(tempDir)
	if cfg.ExecutableName != "acme-local" || cfg.ProductName != "Acme" || cfg.NamespacePrefix != "acme" {
		t.Errorf("unexpected loaded brand config: %+v", cfg)
	}
}
