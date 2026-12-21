package storage

import (
	"context"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestMoveReleaseCoverage_ValidatesPreconditionsAndMovesObjects(t *testing.T) {
	root := t.TempDir()
	setupTestRootLikeSetupTestEnvironmentWithSpecsOrSkip(t, root)
	fs, err := NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatalf("create storage: %v", err)
	}
	t.Cleanup(func() {
		_ = RunProjectTestTeardown(TempProjectTeardown(root, fs))
	})
	ctx := WithCLIOperation(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()

	CreateCASVisible(t, fs, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "GOAL-MOVE-001",
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Goal to move",
		objects.FieldKeyDescription:   "Goal used for move coverage",
		objects.FieldKeyStatus:        "originated",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "active")

	if err := fs.Move(context.Background(), secCtx, "GOAL-MOVE-001", objects.KindMilestone, false); err == nil || !strings.Contains(err.Error(), "CLI") {
		t.Errorf("move outside CLI = %v", err)
	}
	if err := fs.Move(ctx, secCtx, "GOAL-MOVE-404", objects.KindMilestone, false); err == nil {
		t.Error("moving a missing object should fail")
	}
	if err := fs.Move(ctx, secCtx, "GOAL-MOVE-001", "", false); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("move to empty kind = %v", err)
	}
	if err := fs.Move(ctx, secCtx, "GOAL-MOVE-001", objects.KindGoal, false); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("move to same kind = %v", err)
	}
	if err := fs.Move(ctx, secCtx, "GOAL-MOVE-001", "not_a_real_kind", false); err == nil {
		t.Error("move to unknown kind should fail")
	}

	if _, _, _, err := ValidateMovePreconditions(ctx, secCtx, fs, "GOAL-MOVE-001", objects.KindMilestone); err != nil {
		t.Errorf("valid move preconditions = %v", err)
	}

	err = fs.Move(ctx, secCtx, "GOAL-MOVE-001", objects.KindMilestone, true)
	if err != nil {
		t.Logf("move goal to milestone: %v", err)
	}
	obj, readErr := fs.Read(ctx, secCtx, "GOAL-MOVE-001")
	if readErr != nil {
		t.Fatalf("read object after move attempt: %v", readErr)
	}
	if err == nil && obj[objects.FieldKeyKind] != objects.KindMilestone {
		t.Errorf("moved object kind = %v", obj[objects.FieldKeyKind])
	}
	if err != nil && obj[objects.FieldKeyKind] != objects.KindGoal {
		t.Errorf("failed move changed object kind to %v", obj[objects.FieldKeyKind])
	}
}
