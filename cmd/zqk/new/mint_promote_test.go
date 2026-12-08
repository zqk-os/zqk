package newcmd

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/testkit"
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
