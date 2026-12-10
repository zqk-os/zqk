package scanner

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestYAMLScannerSafetyCaseExtAndCleanRoot(t *testing.T) {
	t.Parallel()

	var nilScanner *YAMLScanner
	if _, err := nilScanner.Scan(); err == nil {
		t.Fatal("nil YAMLScanner.Scan() expected error, got nil")
	}

	if _, err := NewYAMLScanner("   ").Scan(); err == nil {
		t.Fatal("blank rootPath Scan() expected error, got nil")
	}

	var nilCfg *ScannerConfig
	if dirs := nilCfg.GetExcludeDirectories("yaml_scanner"); dirs != nil {
		t.Fatalf("nil GetExcludeDirectories() = %v, want nil", dirs)
	}
	if pats := nilCfg.GetExcludePatterns("yaml_scanner"); pats != nil {
		t.Fatalf("nil GetExcludePatterns() = %v, want nil", pats)
	}

	// Defensive copy check on ScannerConfig slices.
	cfg := getDefaultScannerConfig()
	dirs := cfg.GetExcludeDirectories("yaml_scanner")
	dirs[0] = "MUTATED"
	if cfg.GetExcludeDirectories("yaml_scanner")[0] == "MUTATED" {
		t.Fatal("GetExcludeDirectories returned aliased slice")
	}

	// Uppercase .YAML/.YML extensions + trailing slash rootPath.
	root := t.TempDir()
	blisDir := filepath.Join(root, "backlog_items")
	if err := fileutil.MkdirAll(blisDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(blisDir, "BLI-001.YAML"), []byte("id: BLI-001\n")); err != nil {
		t.Fatalf("write BLI-001.YAML: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(blisDir, "BLI-002.YML"), []byte("id: BLI-002\n")); err != nil {
		t.Fatalf("write BLI-002.YML: %v", err)
	}

	s := NewYAMLScanner(root + string(filepath.Separator))
	if s.isHexString("") {
		t.Fatal("isHexString(\"\") = true, want false")
	}
	files, err := s.Scan()
	if err != nil {
		t.Fatalf("Scan() unexpected error: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 files, got %d", len(files))
	}
	ids := map[string]bool{}
	for _, f := range files {
		ids[f.ObjectID] = true
	}
	if !ids["BLI-001"] || !ids["BLI-002"] {
		t.Fatalf("expected trimmed uppercase extension IDs BLI-001 & BLI-002, got %+v", ids)
	}
}
