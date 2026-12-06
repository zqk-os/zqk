package cas

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestRepairCASHFilenameMismatch_BlocksQuarantineTraversal(t *testing.T) {
	root := t.TempDir()
	corrupt := filepath.Join(root, "deadbeef.yaml")
	if err := fileutil.WriteFile(corrupt, []byte("id: BLI-1\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}

	for _, badKind := range []string{"../escape", "sub/dir", `sub\dir`, "..", ".", "kind\x00evil"} {
		if _, err := RepairCASHFilenameMismatch(context.Background(), root, badKind, "BLI-1", corrupt, &CASCorruptionRepairOptions{DryRun: true}); err == nil {
			t.Fatalf("expected error for traversal kind %q", badKind)
		}
	}
	for _, badID := range []string{"../escape", "../../etc/passwd", "sub/id", `sub\id`, "..", ".", "BLI\x00evil"} {
		if _, err := RepairCASHFilenameMismatch(context.Background(), root, "backlog_item", badID, corrupt, &CASCorruptionRepairOptions{DryRun: true}); err == nil {
			t.Fatalf("expected error for traversal objectID %q", badID)
		}
	}
}

func TestBatchRepairCASMismatch_NilContextSafe(t *testing.T) {
	results, err := BatchRepairCASMismatch(context.TODO(), t.TempDir(), nil, nil)
	if err != nil {
		t.Fatalf("BatchRepairCASMismatch with nil/TODO ctx failed: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("expected 0 results, got %d", len(results))
	}
}
