package rollback

import (
	"context"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestRollbackApplyAndReconstruct_UseBreakGlassForArchivedRecovery(t *testing.T) {
	projectRoot := t.TempDir()

	pointID, err := Capture(projectRoot, "lifecycle", "goal:GOAL-1:archived", func() ([]ObjectState, error) {
		return []ObjectState{
			{
				Kind: objects.KindGoal,
				ID:   "GOAL-1",
				State: map[string]any{
					objects.FieldKeyID:     "GOAL-1",
					objects.FieldKeyKind:   objects.KindGoal,
					objects.FieldKeyStatus: objects.ObjectStatusOriginated,
				},
			},
			{
				Kind: objects.KindRequirement,
				ID:   "REQ-1",
				State: map[string]any{
					objects.FieldKeyID:     "REQ-1",
					objects.FieldKeyKind:   objects.KindRequirement,
					objects.FieldKeyStatus: objects.ObjectStatusActive,
				},
			},
		}, nil
	})
	if err != nil {
		t.Fatalf("capture rollback point: %v", err)
	}

	var applyBreakGlassSeen []bool
	mockApply := &cycle202MockStorage{
		updateFn: func(ctx context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			applyBreakGlassSeen = append(applyBreakGlassSeen, pkgctx.HasLifecycleBreakGlass(ctx))
			return nil
		},
	}
	if err := Apply(context.Background(), projectRoot, pointID, mockApply); err != nil {
		t.Fatalf("rollback Apply failed: %v", err)
	}
	if len(applyBreakGlassSeen) != 2 {
		t.Fatalf("expected 2 Apply updates, got %d", len(applyBreakGlassSeen))
	}
	for i, seen := range applyBreakGlassSeen {
		if !seen {
			t.Fatalf("Apply update %d did not carry lifecycle break-glass context (needed to restore from archived)", i)
		}
	}

	var reconstructBreakGlassSeen []bool
	mockReconstruct := &cycle202MockStorage{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
			return map[string]any{
				objects.FieldKeyID:     id,
				objects.FieldKeyKind:   objects.KindCriteria,
				objects.FieldKeyStatus: objects.ObjectStatusArchived,
			}, nil
		},
		updateFn: func(ctx context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
			reconstructBreakGlassSeen = append(reconstructBreakGlassSeen, pkgctx.HasLifecycleBreakGlass(ctx))
			return nil
		},
	}
	refs := []ObjectRef{{Kind: objects.KindCriteria, ID: "CRIT-1"}}
	if err := ApplyReconstruct(context.Background(), projectRoot, time.Now().UTC(), refs, mockReconstruct, nil); err != nil {
		t.Fatalf("rollback ApplyReconstruct failed: %v", err)
	}
	if len(reconstructBreakGlassSeen) != 1 || !reconstructBreakGlassSeen[0] {
		t.Fatalf("ApplyReconstruct update did not carry lifecycle break-glass context: %v", reconstructBreakGlassSeen)
	}
}
