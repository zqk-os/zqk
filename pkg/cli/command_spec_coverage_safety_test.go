package cli

import (
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAnalyzeCommandSpecCoverageNilRootAndAppleDoubleSkip(t *testing.T) {
	dir := t.TempDir()
	if err := fileutil.WriteFileAtomic(filepath.Join(dir, "status_command.yaml"), []byte("name: status\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write spec: %v", err)
	}
	if err := fileutil.WriteFileAtomic(filepath.Join(dir, "._status_command.yaml"), []byte("binary"), paths.FilePerm644); err != nil {
		t.Fatalf("write appledouble: %v", err)
	}

	cov, err := AnalyzeCommandSpecCoverage(nil, dir)
	if err != nil {
		t.Fatalf("AnalyzeCommandSpecCoverage(nil) failed: %v", err)
	}
	if cov.CommandSpecCount != 1 {
		t.Fatalf("CommandSpecCount = %d, want 1 (AppleDouble sidecar must be skipped)", cov.CommandSpecCount)
	}

	baselinePath := filepath.Join(dir, "baseline.json")
	if err := WriteCommandSpecCoverageBaseline(baselinePath, CommandSpecCoverage{
		CommandsWithoutSpecs: []string{"demo"},
	}); err != nil {
		t.Fatalf("WriteCommandSpecCoverageBaseline: %v", err)
	}
	loaded, err := LoadCommandSpecCoverageBaseline(baselinePath)
	if err != nil || len(loaded.CommandsWithoutSpecs) != 1 || loaded.CommandsWithoutSpecs[0] != "demo" {
		t.Fatalf("LoadCommandSpecCoverageBaseline = (%#v, %v), want [demo]", loaded, err)
	}
}
