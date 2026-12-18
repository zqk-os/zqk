package object

import (
	stdctx "context"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func seedListEpicFixture(t *testing.T, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, epicID, title string, planRefs []string) {
	t.Helper()
	refs := make([]any, 0, len(planRefs))
	for _, ref := range planRefs {
		refs = append(refs, ref)
	}
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, map[string]any{
		objects.FieldKeyID:               epicID,
		objects.FieldKeyKind:             objects.KindEpic,
		objects.FieldKeyTitle:            title,
		objects.FieldKeyStatus:           objects.ObjectStatusActive,
		objects.FieldKeyPriorityPlanRefs: refs,
	}, objects.ObjectStatusActive)
}

func TestInProcess_List_EpicFlag(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	ctx := stdctx.Background()
	planA := "PRI-LIST-EPIC-A"
	planB := "PRI-LIST-EPIC-B"
	planC := "PRI-LIST-EPIC-C"
	seedListPlanFixture(t, provider, secCtx, planA, "Epic Plan A")
	seedListPlanFixture(t, provider, secCtx, planB, "Epic Plan B")
	seedListPlanFixture(t, provider, secCtx, planC, "Epic Plan C")

	epicID := "EPC-LIST-EPIC-001"
	emptyEpicID := "EPC-LIST-EPIC-EMPTY"
	seedListEpicFixture(t, provider, secCtx, epicID, "List Epic", []string{planA, planB})
	seedListEpicFixture(t, provider, secCtx, emptyEpicID, "Empty Epic", nil)

	bliA := plannedBLI("BLI-EPIC-A1", "Epic Plan A Item", map[string]any{
		objects.FieldKeyPriorityPlanRef: planA,
	})
	bliB := plannedBLI("BLI-EPIC-B1", "Epic Plan B Item", map[string]any{
		objects.FieldKeyPriorityPlanRef: planB,
	})
	bliC := plannedBLI("BLI-EPIC-C1", "Epic Plan C Item", map[string]any{
		objects.FieldKeyPriorityPlanRef: planC,
	})
	storage.CreateCASVisible(t, provider, ctx, secCtx, bliA, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, ctx, secCtx, bliB, objectStatusPlanned)
	storage.CreateCASVisible(t, provider, ctx, secCtx, bliC, objectStatusPlanned)

	t.Run("flag_registered", func(t *testing.T) {
		cmd := NewListCmd()
		ef := cmd.Flags().Lookup("epic")
		if ef == nil {
			t.Fatal("expected --epic flag to be registered on list command")
		}
		if ef.Value.Type() != "string" {
			t.Errorf("expected --epic flag type 'string', got %q", ef.Value.Type())
		}
	})

	t.Run("filters_by_epic_priority_plan_refs", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--epic", epicID)
		if err != nil {
			t.Fatalf("--epic filter failed: %v", err)
		}
		if !strings.Contains(out, "BLI-EPIC-A1") || !strings.Contains(out, "BLI-EPIC-B1") {
			t.Errorf("expected epic plan A/B items in output, got:\n%s", out)
		}
		if strings.Contains(out, "BLI-EPIC-C1") {
			t.Errorf("did not expect plan C item in --epic %s output:\n%s", epicID, out)
		}
	})

	t.Run("filters_priority_plan_kind_by_id", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "priority_plan", "--epic", epicID)
		if err != nil {
			t.Fatalf("--epic priority_plan filter failed: %v", err)
		}
		if !strings.Contains(out, planA) || !strings.Contains(out, planB) {
			t.Errorf("expected epic plan IDs %s and %s in output, got:\n%s", planA, planB, out)
		}
		if strings.Contains(out, planC) {
			t.Errorf("did not expect plan C in --epic priority_plan output:\n%s", out)
		}
	})

	t.Run("empty_priority_plan_refs_yields_empty", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--epic", emptyEpicID)
		if err != nil {
			t.Fatalf("expected empty epic --epic to succeed, got: %v", err)
		}
		if strings.Contains(out, "BLI-EPIC-A1") || strings.Contains(out, "BLI-EPIC-B1") || strings.Contains(out, "BLI-EPIC-C1") {
			t.Errorf("expected empty result for epic with no priority_plan_refs, got:\n%s", out)
		}
	})

	t.Run("unknown_epic_fails_closed", func(t *testing.T) {
		_, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--epic", "EPC-DOES-NOT-EXIST-999")
		if err == nil {
			t.Fatal("expected error for unknown --epic ID, got nil")
		}
		msg := err.Error()
		if !strings.Contains(msg, "unknown --epic") && !strings.Contains(msg, "not found") {
			t.Errorf("expected clear unknown-epic error, got: %v", err)
		}
	})

	t.Run("malformed_epic_fails_closed", func(t *testing.T) {
		_, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--epic", "PRI-NOT-AN-EPIC")
		if err == nil {
			t.Fatal("expected error for malformed --epic ID, got nil")
		}
		if !strings.Contains(err.Error(), "invalid --epic") {
			t.Errorf("expected invalid --epic error, got: %v", err)
		}
	})
}
