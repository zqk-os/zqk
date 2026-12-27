package storage

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestUnlinkInboundReferencesBeforeDelete_CancelledContextFailsClosed(t *testing.T) {
	_, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	if len(objects.GetGlobalKindMapper().GetAllKinds()) == 0 {
		t.Fatal("bootstrapped test root must register kinds")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	deps, err := fos.unlinkInboundReferencesBeforeDelete(ctx, secCtx, "GOAL-cov85-scan", objects.KindGoal, nil)
	if !errors.Is(err, context.Canceled) || deps != nil {
		t.Fatalf("cancelled scan = %v, %v; want nil, context.Canceled", deps, err)
	}
}

func TestUnlinkInboundReferencesBeforeDelete_NoReferrersReturnsEmpty(t *testing.T) {
	_, fos, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)

	deps, err := fos.unlinkInboundReferencesBeforeDelete(t.Context(), secCtx, "GOAL-cov85-unreferenced", objects.KindGoal, nil)
	if err != nil || len(deps) != 0 {
		t.Fatalf("unreferenced target = %v, %v; want no blocking dependents", deps, err)
	}
}

func TestAppendReferrersOfID_SkipsObjectsWithoutID(t *testing.T) {
	const target = "GOAL-cov85-ref"
	objs := []map[string]any{
		{objects.FieldKeyKind: objects.KindRequirement, objects.FieldKeyGoalRefs: []any{target}},
		{objects.FieldKeyID: "REQ-cov85-1", objects.FieldKeyKind: objects.KindRequirement, objects.FieldKeyGoalRefs: []any{target}},
		{objects.FieldKeyID: "REQ-cov85-2", objects.FieldKeyKind: objects.KindRequirement, objects.FieldKeyGoalRefs: []any{"GOAL-other"}},
	}
	seen := map[string]struct{}{target: {}}

	got := appendReferrersOfID(objs, target, seen, nil)

	if !slices.Equal(got, []string{"REQ-cov85-1"}) {
		t.Fatalf("referrers = %v, want [REQ-cov85-1]", got)
	}
	if again := appendReferrersOfID(objs, target, seen, nil); again != nil {
		t.Fatalf("seen referrers must not be appended twice, got %v", again)
	}
}

func TestMergeDependentIDs_UnionsWithoutDuplicates(t *testing.T) {
	indexed := []string{"REQ-a", "REQ-b"}

	got := mergeDependentIDs(indexed, []string{"REQ-b", "REQ-c"})

	if !slices.Equal(got, []string{"REQ-a", "REQ-b", "REQ-c"}) {
		t.Fatalf("merged = %v", got)
	}
	if !slices.Equal(indexed, []string{"REQ-a", "REQ-b"}) {
		t.Fatalf("merge mutated its input: %v", indexed)
	}
}
