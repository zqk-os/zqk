package rollup

import (
	"context"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestIsChildOfParent_ExcludesParentSelfObject(t *testing.T) {
	t.Parallel()

	parentGoal := map[string]any{
		objects.FieldKeyID:     "GOAL-123",
		objects.FieldKeyKind:   objects.KindGoal,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}
	if isChildOfParent(parentGoal, objects.KindGoal, "GOAL-123") {
		t.Fatal("expected parent goal NOT to be counted as its own child")
	}

	childReq := map[string]any{
		objects.FieldKeyID:     "REQ-456",
		objects.FieldKeyKind:   objects.KindRequirement,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		"goal_refs":            []string{"GOAL-123"},
	}
	if !isChildOfParent(childReq, objects.KindGoal, "GOAL-123") {
		t.Fatal("expected child requirement referencing GOAL-123 to match")
	}
}

func TestFetchChildrenForParent_ExcludesSelfFromGenericList(t *testing.T) {
	t.Parallel()

	objs := []map[string]any{
		{
			objects.FieldKeyID:     "GOAL-999",
			objects.FieldKeyKind:   objects.KindGoal,
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		},
		{
			objects.FieldKeyID:     "REQ-999",
			objects.FieldKeyKind:   objects.KindRequirement,
			objects.FieldKeyStatus: objects.ObjectStatusActive,
			"goal_refs":            []string{"GOAL-999"},
		},
	}

	children, err := FetchChildrenForParent(context.Background(), pkgctx.NewSystemSecurityContext(), listStub{objs: objs}, objects.KindGoal, "GOAL-999")
	if err != nil {
		t.Fatalf("FetchChildrenForParent failed: %v", err)
	}
	if len(children) != 1 {
		t.Fatalf("expected 1 child (excluding parent GOAL-999 itself), got %d: %+v", len(children), children)
	}
	if got := objects.GetString(children[0], objects.FieldKeyID); got != "REQ-999" {
		t.Fatalf("expected child REQ-999, got %q", got)
	}
}
