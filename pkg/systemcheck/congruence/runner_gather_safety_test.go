package congruence

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestRunnerAndGather_NilAndBoundaryGuards(t *testing.T) {
	if _, err := RunCongruence(nilContext, t.TempDir(), nil, nil, Options{}); err == nil {
		t.Fatal("expected error for nil ctx in RunCongruence")
	}
	if _, err := RunCongruence(t.Context(), "   ", nil, nil, Options{}); err == nil {
		t.Fatal("expected error for blank projectRoot in RunCongruence")
	}

	// Nil report and nil ctx must not panic.
	EmitCongruenceAlertEvent(nilContext, t.TempDir(), nil, nil, nil)

	if counts := GatherObjectCountByKindForReport(nilContext, "   ", nil, false); counts != nil {
		t.Fatalf("expected nil counts for blank projectRoot, got %v", counts)
	}

	dirs := StreamBackedDirsForReport()
	if !slices.IsSorted(dirs) {
		t.Fatalf("expected StreamBackedDirsForReport to be sorted, got %v", dirs)
	}
}

func TestGatherProcessIntegrity_SkipsAppleDoubleAndSortsUnmanaged(t *testing.T) {
	root := t.TempDir()
	processDir := datacell.ProcessPrimaryDir(root)
	subDir := filepath.Join(processDir, "goals")
	if err := fileutil.MkdirAll(subDir, paths.DirPerm750); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(processDir, "._stray.yaml"), []byte("appledouble"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile AppleDouble failed: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(processDir, "real_stray.txt"), []byte("stray"), paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile real stray failed: %v", err)
	}
	for _, name := range []string{"z_unmanaged.yaml", "a_unmanaged.yaml"} {
		content := "id: " + name + "\nkind: goal\n"
		if err := fileutil.WriteFile(filepath.Join(subDir, name), []byte(content), paths.FilePerm600); err != nil {
			t.Fatalf("WriteFile unmanaged failed: %v", err)
		}
	}

	integrity := scanIntegrityConcurrently(root, nil)
	if slices.Contains(integrity.FilesAtRoot, "._stray.yaml") {
		t.Fatalf("expected AppleDouble sidecar to be skipped, got FilesAtRoot=%v", integrity.FilesAtRoot)
	}
	if !slices.Contains(integrity.FilesAtRoot, "real_stray.txt") {
		t.Fatalf("expected real_stray.txt in FilesAtRoot, got %v", integrity.FilesAtRoot)
	}
	if !slices.IsSorted(integrity.UnmanagedFiles) {
		t.Fatalf("expected sorted UnmanagedFiles, got %v", integrity.UnmanagedFiles)
	}
}
