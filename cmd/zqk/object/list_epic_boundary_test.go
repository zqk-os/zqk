package object

import (
	stdctx "context"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func seedListEpicBoundaryFixture(t *testing.T, provider storage.ObjectStorageProvider, secCtx *pkgctx.SecurityContext, epicID, title string, planRefs []string) {
	t.Helper()
	obj := map[string]any{
		objects.FieldKeyID:     epicID,
		objects.FieldKeyKind:   objects.KindEpic,
		objects.FieldKeyTitle:  title,
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}
	if planRefs != nil {
		obj[objects.FieldKeyPriorityPlanRefs] = planRefs
	}
	storage.CreateCASVisible(t, provider, stdctx.Background(), secCtx, obj, objects.ObjectStatusActive)
}

// TestInProcess_List_EpicFlag_Boundaries covers fail-closed --epic validation and
// empty-success when a valid epic resolves to no matching backlog items.
func TestInProcess_List_EpicFlag_Boundaries(t *testing.T) {
	tempDir, provider, secCtx, cleanup := setupInProcessTestContext(t)
	defer cleanup()

	ctx := stdctx.Background()
	emptyEpic := "EPC-LIST-BOUND-EMPTY"
	seedListEpicBoundaryFixture(t, provider, secCtx, emptyEpic, "Boundary Empty Epic", nil)

	orphanPlan := "PRI-LIST-EPIC-ORPHAN"
	seedListPlanFixture(t, provider, secCtx, orphanPlan, "Orphan Plan Not On Epic")
	bliOrphan := plannedBLI("BLI-EPIC-BOUND-ORPHAN", "Unrelated to empty epic", map[string]any{
		objects.FieldKeyPriorityPlanRef: orphanPlan,
	})
	storage.CreateCASVisible(t, provider, ctx, secCtx, bliOrphan, objectStatusPlanned)

	t.Run("unknown_epic_fails_closed", func(t *testing.T) {
		_, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--epic", "EPC-DOES-NOT-EXIST-999")
		if err == nil {
			t.Fatal("expected error for unknown --epic ID, got nil")
		}
		msg := err.Error()
		if !strings.Contains(msg, "unknown --epic") {
			t.Errorf("expected error mentioning unknown --epic, got: %v", err)
		}
	})

	t.Run("invalid_prefix_pri_fails_closed", func(t *testing.T) {
		_, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--epic", "PRI-NOT-AN-EPIC")
		if err == nil {
			t.Fatal("expected error for invalid --epic prefix (PRI-*), got nil")
		}
		if !strings.Contains(err.Error(), "invalid --epic") {
			t.Errorf("expected invalid --epic error, got: %v", err)
		}
	})

	t.Run("invalid_prefix_bare_fails_closed", func(t *testing.T) {
		_, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--epic", "not-an-epic-id")
		if err == nil {
			t.Fatal("expected error for bare/invalid --epic value, got nil")
		}
		if !strings.Contains(err.Error(), "invalid --epic") {
			t.Errorf("expected invalid --epic error, got: %v", err)
		}
	})

	t.Run("valid_epic_no_matching_blis_empty_success", func(t *testing.T) {
		out, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--epic", emptyEpic)
		if err != nil {
			t.Fatalf("expected empty success for valid epic with no matching BLIs, got: %v", err)
		}
		if strings.Contains(out, "BLI-EPIC-BOUND-ORPHAN") {
			t.Errorf("did not expect unrelated BLI in empty-epic output:\n%s", out)
		}
	})

	t.Run("bad_ids_not_silently_ignored", func(t *testing.T) {
		cases := []struct {
			id      string
			wantSub string
		}{
			{id: "EPC-MISSING-SILENT-001", wantSub: "unknown --epic"},
			{id: "BLI-NOT-EPIC", wantSub: "invalid --epic"},
			{id: "garbage", wantSub: "invalid --epic"},
		}
		for _, tc := range cases {
			_, err := executeObjectCommand(t, tempDir, provider, "list", "backlog_item", "--epic", tc.id)
			if err == nil {
				t.Fatalf("expected fail-closed error for --epic %q, got nil (must not silently ignore)", tc.id)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("--epic %q: expected %q in error, got: %v", tc.id, tc.wantSub, err)
			}
		}
	})
}
