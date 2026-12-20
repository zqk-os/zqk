package agent

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRevertSeatWritesBlocksTraversalAndAbsolutePaths(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "repo")
	if err := fileutil.MkdirAll(root, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	outside := filepath.Join(parent, "outside.txt")
	mustWriteFile(t, outside, "do not delete\n")

	err := revertSeatWrites(nilContext, root, []string{
		"../outside.txt",
		outside,
		`..\outside.txt`,
		".",
	})
	if err == nil {
		t.Fatalf("expected error rejecting traversal/absolute paths, got nil")
	}
	if _, statErr := fileutil.Stat(outside); statErr != nil {
		t.Fatalf("outside file must not be deleted: %v", statErr)
	}
}

func TestRevertSeatWritesProtectsNormalizedKernelDataPaths(t *testing.T) {
	root := t.TempDir()
	casFile := filepath.Join(root, paths.ProcessDir, "policies", "keep.yaml")
	dataFile := filepath.Join(root, paths.ProjectDataDir, "cache", "keep.json")
	mustWriteFile(t, casFile, "id: POL-1\n")
	mustWriteFile(t, dataFile, "{}\n")

	// Non-canonical paths that normalize into .zqk/process or .zqk must still be protected.
	if err := revertSeatWrites(context.Background(), root, []string{
		"./" + paths.ProcessDir + "/policies/keep.yaml",
		"sub/../" + paths.ProjectDataDir + "/cache/keep.json",
	}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := fileutil.Stat(casFile); err != nil {
		t.Fatalf("CAS file was deleted via non-canonical path: %v", err)
	}
	if _, err := fileutil.Stat(dataFile); err != nil {
		t.Fatalf("project data file was deleted via non-canonical path: %v", err)
	}
}

func TestRevertSeatWritesHandlesDashPrefixedFileAndBlankRoot(t *testing.T) {
	if err := revertSeatWrites(context.Background(), "   ", []string{"a.go"}); err == nil {
		t.Fatalf("expected error for blank root")
	}

	root := t.TempDir()
	runGit(t, root, "init")
	runGit(t, root, "config", "user.email", "gate@test")
	runGit(t, root, "config", "user.name", "gate")

	dashFile := filepath.Join(root, "-dash-created.txt")
	mustWriteFile(t, dashFile, "temporary\n")

	// Must treat "-dash-created.txt" as a literal path, not a git ls-files flag, and remove it.
	if err := revertSeatWrites(context.Background(), root, []string{"-dash-created.txt"}); err != nil {
		t.Fatalf("revertSeatWrites failed for dash-prefixed filename: %v", err)
	}
	if _, err := fileutil.Stat(dashFile); !fileutil.IsNotExist(err) {
		t.Fatalf("expected dash-prefixed untracked file to be removed, stat err=%v", err)
	}
	if strings.Contains(dashFile, "..") {
		t.Fatalf("unexpected path: %s", dashFile)
	}
}
