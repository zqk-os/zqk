package scanner

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestYAMLScanner_BoundaryCases(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	// Create normal backlog file, CAS 64-hex file, AppleDouble file, non-YAML file, excluded dir, excluded pattern, and unmapped dir.
	dirs := []string{
		filepath.Join(root, "backlog"),
		filepath.Join(root, "accounts"),
		filepath.Join(root, "custom_unmapped"),
		filepath.Join(root, "_internal"),
	}
	for _, d := range dirs {
		if err := fileutil.MkdirAll(d, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	casHex := strings.Repeat("a1", 32)
	files := map[string]string{
		filepath.Join(root, "backlog", "BLI-001.yaml"):     "id: BLI-001\nkind: backlog_item\n",
		filepath.Join(root, "backlog", casHex+".yaml"):     "id: BLI-CAS-1\nkind: backlog_item\n",
		filepath.Join(root, "backlog", "._BLI-001.yaml"):   "id: appledouble\n",
		filepath.Join(root, "backlog", "README.md"):        "# ignore\n",
		filepath.Join(root, "backlog", "skip.yaml.hash"):   "hash\n",
		filepath.Join(root, "accounts", "admin.yaml"):      "id: account:admin\nkind: account\n",
		filepath.Join(root, "custom_unmapped", "item.yml"): "title: no-id\n",
		filepath.Join(root, "_internal", "hidden.yaml"):    "id: HIDDEN\n",
	}
	for p, body := range files {
		if err := fileutil.WriteFile(p, []byte(body), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	s := NewYAMLScanner(root)
	// Inject an invalid glob pattern to exercise filepath.Match error fallback.
	s.excludePatterns = append(s.excludePatterns, "[invalid-pattern")

	found, err := s.Scan()
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}

	byID := make(map[string]*YAMLFile)
	for _, f := range found {
		byID[f.ObjectID] = f
	}

	if _, ok := byID["BLI-001"]; !ok {
		t.Fatalf("expected BLI-001 in scan results, got %+v", byID)
	}
	if cas, ok := byID["BLI-CAS-1"]; !ok || cas.Kind != "backlog_item" {
		t.Fatalf("expected CAS file resolved to BLI-CAS-1, got %+v", cas)
	}
	if acc, ok := byID["account:admin"]; !ok {
		t.Fatalf("expected account:admin resolved from file, got %+v", acc)
	}
	if unm, ok := byID["item"]; !ok || unm.ObjectType != "custom_unmapped" {
		t.Fatalf("expected unmapped dir fallback object type, got %+v", unm)
	}
	if _, ok := byID["HIDDEN"]; ok {
		t.Fatal("expected _internal file to be excluded")
	}

	if s.isHexString("zzzz") {
		t.Fatal("expected isHexString(zzzz) == false")
	}
	if !s.isHexString("0123456789abcdefABCDEF") {
		t.Fatal("expected valid hex string == true")
	}

	// extractIDAndKindFromFile on file without id returns empty strings.
	noIDPath := filepath.Join(root, "custom_unmapped", "item.yml")
	if id, kind := s.extractIDAndKindFromFile(noIDPath); id != "" || kind != "" {
		t.Fatalf("expected empty id/kind for file without id, got (%q, %q)", id, kind)
	}

	// shouldExclude matches excluded directory segment directly.
	if !s.shouldExclude(filepath.Join("nested", "_internal", "file.yaml")) {
		t.Fatal("expected nested _internal path to be excluded")
	}
}

func TestScannerConfig_BoundaryCases(t *testing.T) {
	// Missing file and invalid YAML fall back to default config.
	cfg, err := LoadScannerConfig(filepath.Join(t.TempDir(), "nonexistent.yaml"))
	if err != nil || cfg == nil || len(cfg.ExcludeDirectories) == 0 {
		t.Fatalf("LoadScannerConfig missing file = (%+v, %v)", cfg, err)
	}

	badYAML := filepath.Join(t.TempDir(), "bad.yaml")
	if err := fileutil.WriteFile(badYAML, []byte(":::bad: [yaml"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	cfg2, err := LoadScannerConfig(badYAML)
	if err != nil || cfg2 == nil || len(cfg2.ExcludePatterns) == 0 {
		t.Fatalf("LoadScannerConfig bad yaml = (%+v, %v)", cfg2, err)
	}

	// Unconfigured scanner name falls back to global ExcludeDirectories/ExcludePatterns.
	if dirs := cfg2.GetExcludeDirectories("unknown_scanner"); len(dirs) == 0 {
		t.Fatal("expected fallback ExcludeDirectories for unknown scanner")
	}
	if pats := cfg2.GetExcludePatterns("unknown_scanner"); len(pats) == 0 {
		t.Fatal("expected fallback ExcludePatterns for unknown scanner")
	}

	ResetGlobalScannerConfig()
	if global := GetGlobalScannerConfig(); global == nil {
		t.Fatal("expected non-nil GetGlobalScannerConfig after reset")
	}
}
