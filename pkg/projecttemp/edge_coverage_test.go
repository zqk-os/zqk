package projecttemp

import (
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/pipeline"
)

func TestIsProbableGitWorktreeRoot_EmptyReturnsFalse(t *testing.T) {
	t.Parallel()
	if IsProbableGitWorktreeRoot("") {
		t.Fatal("expected empty dir not to be treated as a git worktree root")
	}
}

func TestRunIsolatedRootStrip_EmptySkipsSafely(t *testing.T) {
	t.Parallel()
	if err := RunIsolatedRootStrip(""); err != nil {
		t.Fatalf("expected nil error for empty root, got %v", err)
	}
}

func TestOutcomeSkipStrip_NilContextAndOutcome(t *testing.T) {
	t.Parallel()
	if outcomeSkipStrip(nil) {
		t.Fatal("expected nil pctx to return false")
	}
	if outcomeSkipStrip(&pipeline.Context{}) {
		t.Fatal("expected nil Outcome map to return false")
	}
}

func TestStageStripZQKLayout_NonStringOrEmptyPayloadNoOp(t *testing.T) {
	t.Parallel()
	stage := stageStripZQKLayout()
	pctx := &pipeline.Context{Ctx: pkgctx.NewSystemContext(), Outcome: make(map[string]any)}

	if _, err := stage(pctx, 12345); err != nil {
		t.Fatalf("expected non-string payload to no-op cleanly, got %v", err)
	}
	if _, err := stage(pctx, ""); err != nil {
		t.Fatalf("expected empty string payload to no-op cleanly, got %v", err)
	}
}
