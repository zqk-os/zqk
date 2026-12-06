package projecttemp

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/pipeline"
)

func TestProjectTemp_CompleteEdgeCoverage(t *testing.T) {
	if IsProbableGitWorktreeRoot("") {
		t.Fatalf("empty dir should not be a git worktree root")
	}

	if err := RunIsolatedRootStrip(""); err != nil {
		t.Fatalf("RunIsolatedRootStrip empty root failed: %v", err)
	}

	if outcomeSkipStrip(nil) {
		t.Fatalf("nil context should not skip strip")
	}
	if outcomeSkipStrip(&pipeline.Context{}) {
		t.Fatalf("nil outcome map should not skip strip")
	}

	// Non-string payload passed directly to stageStripZQKLayout returns nil, nil.
	stage := stageStripZQKLayout()
	if _, err := stage(nil, 42); err != nil {
		t.Fatalf("unexpected error on non-string payload: %v", err)
	}
}
