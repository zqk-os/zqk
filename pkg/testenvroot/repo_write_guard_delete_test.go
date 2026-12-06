package testenvroot

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSnapshotRepoState_DetectsDeletedFileAndEmptyRoot(t *testing.T) {
	t.Parallel()

	if _, err := SnapshotRepoState("   "); err == nil {
		t.Fatal("expected error for blank repoRoot")
	}

	repoRoot := t.TempDir()
	processDir := filepath.Join(repoRoot, paths.ProcessBacklogDir)
	if err := fileutil.MkdirAll(processDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(processDir, "victim.yaml")
	if err := fileutil.WriteFile(target, []byte("id: BLI-VICTIM\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}

	snap, err := SnapshotRepoState(repoRoot)
	if err != nil {
		t.Fatalf("SnapshotRepoState failed: %v", err)
	}
	if err := fileutil.Remove(target); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}

	err = snap.VerifyNoMutations()
	if err == nil {
		t.Fatal("expected VerifyNoMutations to detect deleted file")
	}
	if !strings.Contains(err.Error(), "file deleted") {
		t.Fatalf("expected 'file deleted' in error, got: %v", err)
	}
}
