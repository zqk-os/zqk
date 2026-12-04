package object

import (
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestObjectCLI_UpdateAndPromoteBumpUpdatedAt1483(t *testing.T) {
	testEnv := SetupTestEnvironment(t)
	root := testEnv.GetTestRoot()

	fieldRegistry := objects.GetGlobalFieldRegistry()
	if err := fieldRegistry.LoadFields(); err != nil {
		t.Fatalf("load field registry: %v", err)
	}
	goalFields, err := fieldRegistry.GetFieldsForKind(objects.KindGoal)
	if err != nil {
		t.Fatalf("get goal fields: %v", err)
	}

	fs, err := storage.NewFileObjectStorage(root)
	if err != nil {
		t.Fatalf("open storage: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, root, fs)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	cliCtx := storage.WithCLIOperation(ctx)

	const (
		goalID       = "GOAL-CLI-UPDATED-AT-1483"
		origCreated  = "2025-06-15T08:51:43Z"
		seedUpdated1 = "2025-06-15T08:51:43Z"
		seedUpdated2 = "2025-07-15T08:51:43Z"
	)

	goal := createTestObject(objects.KindGoal, goalID, goalFields, 0)
	goal[objects.FieldKeyStatus] = objects.ObjectStatusProposed
	goal[objects.FieldKeyTitle] = "CLI updated_at bump regression test"
	goal[objects.FieldKeyDescription] = "Verify object update and promote bump updated_at while preserving created_at."
	goal[objects.FieldKeyMetric] = "recency"
	goal[objects.FieldKeyTarget] = "100%"
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, goal, objects.ObjectStatusActive)

	bgCtx := pkgctx.WithAllowCoreObjectDelete(pkgctx.WithLifecycleBreakGlass(cliCtx, "seed historical timestamps for CLI test"))
	seed := func(t *testing.T, status, updatedAt string) {
		t.Helper()
		if err := fs.Update(bgCtx, secCtx, goalID, map[string]any{
			objects.FieldKeyStatus:    status,
			objects.FieldKeyCreatedAt: origCreated,
			objects.FieldKeyUpdatedAt: updatedAt,
		}); err != nil {
			t.Fatalf("seed timestamps (%s): %v", updatedAt, err)
		}
		flushCtx, cancel := storage.DurabilityFlushContext()
		defer cancel()
		if err := fs.EnsureCLIObjectMutationVisible(flushCtx, []string{objects.KindGoal}); err != nil {
			t.Fatalf("ensure visible: %v", err)
		}
	}

	assertUpdatedAfter := func(t *testing.T, priorUpdatedAt string) map[string]any {
		t.Helper()
		fsCheck, err := storage.NewFileObjectStorage(root)
		if err != nil {
			t.Fatalf("reopen storage: %v", err)
		}
		testkit.RegisterStorageTestCleanup(t, root, fsCheck)
		got, err := fsCheck.Read(cliCtx, secCtx, goalID)
		if err != nil {
			t.Fatalf("read %s: %v", goalID, err)
		}
		if ca, _ := got[objects.FieldKeyCreatedAt].(string); ca != origCreated {
			t.Fatalf("created_at must remain immutable: got %q, want %q", ca, origCreated)
		}
		ua, _ := got[objects.FieldKeyUpdatedAt].(string)
		priorT, err := time.Parse(time.RFC3339, priorUpdatedAt)
		if err != nil {
			t.Fatalf("parse priorUpdatedAt: %v", err)
		}
		gotT, err := time.Parse(time.RFC3339, ua)
		if err != nil {
			t.Fatalf("parse got updated_at %q: %v", ua, err)
		}
		if !gotT.After(priorT) {
			t.Fatalf("updated_at must bump past prior timestamp: got %q, prior %q", ua, priorUpdatedAt)
		}
		return got
	}

	// 1. `zqk object update <ID> --field description=...` bumps updated_at.
	seed(t, objects.ObjectStatusProposed, seedUpdated1)
	cmdUpdate := testEnv.CreateCLICommand("object", "update", goalID, "--field", "description=Updated via CLI object update")
	if out, err := cmdUpdate.CombinedOutput(); err != nil {
		t.Fatalf("object update failed: %v\n%s", err, string(out))
	}
	gotAfterUpdate := assertUpdatedAfter(t, seedUpdated1)
	if gotAfterUpdate[objects.FieldKeyDescription] != "Updated via CLI object update" {
		t.Fatalf("description did not persist: got %v", gotAfterUpdate[objects.FieldKeyDescription])
	}

	// 2. `zqk object promote <ID>` bumps updated_at and preserves created_at.
	seed(t, objects.ObjectStatusProposed, seedUpdated2)
	cmdPromote := testEnv.CreateCLICommand("object", "promote", goalID)
	if out, err := cmdPromote.CombinedOutput(); err != nil {
		t.Fatalf("object promote failed: %v\n%s", err, string(out))
	}
	gotAfterPromote := assertUpdatedAfter(t, seedUpdated2)
	if st, _ := gotAfterPromote[objects.FieldKeyStatus].(string); st != objects.ObjectStatusActive {
		t.Fatalf("expected status active after promote, got %q", st)
	}
}
