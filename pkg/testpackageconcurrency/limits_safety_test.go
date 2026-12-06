package testpackageconcurrency

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLimits_DeterministicMinOnAliasKeysAndMerge(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, paths.ProjectDataDir, paths.TestBundlesDir)
	if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	raw := `{"schema_version":1,"max_concurrent_jobs_by_package":{"./pkg/foo":1,"pkg/foo":8,"  pkg/foo ":4}}`
	if err := fileutil.WriteFile(filepath.Join(dir, LimitsFileName), []byte(raw), paths.FilePerm600); err != nil {
		t.Fatalf("write limits failed: %v", err)
	}
	for i := 0; i < 20; i++ {
		m, err := ReadLimitsMap(root)
		if err != nil {
			t.Fatalf("ReadLimitsMap failed: %v", err)
		}
		if got := m["pkg/foo"]; got != 1 {
			t.Fatalf("iteration %d: expected deterministic min 1 for aliased pkg/foo, got %d", i, got)
		}
	}

	merged := MergeLimitMaps(
		map[string]int{"./pkg/bar": 2, "pkg/big": 99},
		map[string]int{"pkg/bar": 6, "  ": 3, "pkg/zero": 0},
	)
	if merged["pkg/bar"] != 2 {
		t.Fatalf("expected merged min 2 for pkg/bar, got %v", merged)
	}
	if merged["pkg/big"] != 32 {
		t.Fatalf("expected clamped cap 32 for pkg/big, got %d", merged["pkg/big"])
	}
	if _, ok := merged["pkg/zero"]; ok {
		t.Fatalf("expected zero limit omitted, got %v", merged)
	}
}
