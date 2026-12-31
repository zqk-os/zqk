package newcmd

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEnqueueMintPromoteJob_requiresArgs(t *testing.T) {
	if _, err := enqueueMintPromoteJob("", "DOC-1"); err == nil {
		t.Fatal("expected error for empty project root")
	}
	if _, err := enqueueMintPromoteJob("/tmp", ""); err == nil {
		t.Fatal("expected error for empty object id")
	}
}

func TestEnqueueMintPromoteJob_CreateAndUpdateIdempotent(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cmd.new.mint_promote",
	})

	// 1. First enqueue creates the one-time scheduler_job
	jobID1, err := enqueueMintPromoteJob(proj.Root, "BLI-TEST-999")
	if err != nil {
		t.Fatalf("first enqueueMintPromoteJob failed: %v", err)
	}
	if !strings.HasPrefix(jobID1, mintPromoteJobPrefix) {
		t.Fatalf("expected job ID prefix %q, got %q", mintPromoteJobPrefix, jobID1)
	}

	// 2. Second enqueue for same objectID hits the existing-job Update path
	jobID2, err := enqueueMintPromoteJob(proj.Root, "BLI-TEST-999")
	if err != nil {
		t.Fatalf("second enqueueMintPromoteJob (update path) failed: %v", err)
	}
	if jobID2 != jobID1 {
		t.Fatalf("expected idempotent job ID %q, got %q", jobID1, jobID2)
	}
}

func TestEnqueueMintPromoteJob_StorageErrorAndTriggerQueueBlocked(t *testing.T) {
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteStandardFile(blockingFile, []byte("x")); err != nil {
		t.Fatalf("write blocking file: %v", err)
	}
	if _, err := enqueueMintPromoteJob(blockingFile, "BLI-TEST-ERR"); err == nil {
		t.Fatal("expected storage error when projectRoot is a regular file")
	}

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cmd.new.mint_promote_trigger_warn",
	})
	triggerFileAsDir := filepath.Join(proj.Root, paths.ProjectDataDir, scheduler.TriggerQueueDir, scheduler.TriggerQueueFile)
	if err := fileutil.EnsureDir(triggerFileAsDir); err != nil {
		t.Fatalf("create blocking trigger queue dir: %v", err)
	}
	jobID, err := enqueueMintPromoteJob(proj.Root, "BLI-TEST-WARN")
	if err != nil {
		t.Fatalf("expected warn-only trigger queue failure to succeed, got: %v", err)
	}
	if !strings.HasPrefix(jobID, mintPromoteJobPrefix) {
		t.Fatalf("expected job ID prefix %q, got %q", mintPromoteJobPrefix, jobID)
	}

	// Overlong objectID (>255 bytes) triggers provider.Create ENAMETOOLONG error.
	if _, err := enqueueMintPromoteJob(proj.Root, strings.Repeat("a", 300)); err == nil {
		t.Fatal("expected create error for overlong objectID")
	}
}
