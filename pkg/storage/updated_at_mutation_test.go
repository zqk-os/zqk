package storage

import (
	"context"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestFileObjectStorage_UpdateBumpsUpdatedAtOnSystemAndUserMutations(t *testing.T) {
	tmpDir := t.TempDir()
	MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	fs, err := NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	defer func() { _ = fs.Shutdown(context.Background()) }()
	t.Cleanup(func() {
		if err := RunProjectTestTeardown(TempProjectTeardown(tmpDir, fs)); err != nil {
			t.Logf("teardown: %v", err)
		}
	})

	ctx := WithCLIOperation(pkgctx.NewSystemContext())
	sysSecCtx := pkgctx.NewSystemSecurityContext()
	bgCtx := pkgctx.WithAllowCoreObjectDelete(pkgctx.WithLifecycleBreakGlass(ctx, "test seed historical timestamps"))

	const (
		bliID        = "BLI-UPDATED-AT-1483"
		origCreated  = "2025-06-15T08:51:43Z"
		seedUpdated1 = "2025-06-15T08:51:43Z"
		seedUpdated2 = "2025-07-01T10:00:00Z"
		seedUpdated3 = "2025-08-01T10:00:00Z"
		seedUpdated4 = "2025-09-01T10:00:00Z"
	)

	bli := map[string]any{
		objects.FieldKeyID:            bliID,
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Track updated_at bump on mutation",
		objects.FieldKeyDescription:   "Initial description for updated_at regression test.",
		objects.FieldKeyStatus:        objects.ObjectStatusExploring,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyPriority:      "medium",
		objects.FieldKeyPriorityTier:  "P2",
	}
	CreateCASVisible(t, fs, ctx, sysSecCtx, bli, objects.ObjectStatusPlanned)

	seedTimestamps := func(t *testing.T, updatedAt string) {
		t.Helper()
		if err := fs.Update(bgCtx, sysSecCtx, bliID, map[string]any{
			objects.FieldKeyCreatedAt: origCreated,
			objects.FieldKeyUpdatedAt: updatedAt,
		}); err != nil {
			t.Fatalf("seed timestamps (%s): %v", updatedAt, err)
		}
		got, err := fs.Read(ctx, sysSecCtx, bliID)
		if err != nil {
			t.Fatalf("read seeded object: %v", err)
		}
		if ua, _ := got[objects.FieldKeyUpdatedAt].(string); ua != updatedAt {
			t.Fatalf("seeded updated_at = %q, want %q", ua, updatedAt)
		}
	}

	assertBumpedAfter := func(t *testing.T, priorUpdatedAt, wantActor string) map[string]any {
		t.Helper()
		got, err := fs.Read(ctx, sysSecCtx, bliID)
		if err != nil {
			t.Fatalf("read updated object: %v", err)
		}
		if ca, _ := got[objects.FieldKeyCreatedAt].(string); ca != origCreated {
			t.Fatalf("created_at must remain immutable: got %q, want %q", ca, origCreated)
		}
		uaStr, _ := got[objects.FieldKeyUpdatedAt].(string)
		if uaStr == "" {
			t.Fatal("updated_at must be non-empty after mutation")
		}
		priorTime, err := time.Parse(time.RFC3339, priorUpdatedAt)
		if err != nil {
			t.Fatalf("parse priorUpdatedAt: %v", err)
		}
		gotTime, err := time.Parse(time.RFC3339, uaStr)
		if err != nil {
			t.Fatalf("parse got updated_at %q: %v", uaStr, err)
		}
		if !gotTime.After(priorTime) {
			t.Fatalf("updated_at must advance strictly past prior timestamp: got %q, prior %q", uaStr, priorUpdatedAt)
		}
		if ub, _ := got[objects.FieldKeyUpdatedBy].(string); ub != wantActor {
			t.Fatalf("updated_by = %q, want %q", ub, wantActor)
		}
		return got
	}

	t.Run("system_account_description_update_bumps_updated_at", func(t *testing.T) {
		seedTimestamps(t, seedUpdated1)
		if err := fs.Update(ctx, sysSecCtx, bliID, map[string]any{
			objects.FieldKeyDescription: "Groomed description via system CLI account.",
		}); err != nil {
			t.Fatalf("update description: %v", err)
		}
		got := assertBumpedAfter(t, seedUpdated1, pkgctx.SystemAccountID)
		if got[objects.FieldKeyDescription] != "Groomed description via system CLI account." {
			t.Fatalf("description did not persist: got %v", got[objects.FieldKeyDescription])
		}
	})

	t.Run("system_account_priority_update_bumps_updated_at", func(t *testing.T) {
		seedTimestamps(t, seedUpdated2)
		if err := fs.Update(ctx, sysSecCtx, bliID, map[string]any{
			objects.FieldKeyPriority: "high",
		}); err != nil {
			t.Fatalf("update priority: %v", err)
		}
		got := assertBumpedAfter(t, seedUpdated2, pkgctx.SystemAccountID)
		if got[objects.FieldKeyPriority] != "high" {
			t.Fatalf("priority did not persist: got %v", got[objects.FieldKeyPriority])
		}
	})

	t.Run("system_account_status_promotion_bumps_updated_at", func(t *testing.T) {
		const goalID = "GOAL-UPDATED-AT-1483"
		goal := map[string]any{
			objects.FieldKeyID:          goalID,
			objects.FieldKeyKind:        objects.KindGoal,
			objects.FieldKeyTitle:       "Goal Status Promotion Bumps UpdatedAt",
			objects.FieldKeyDescription: "Verify status promotion bumps updated_at while preserving created_at.",
			objects.FieldKeyStatus:      objects.ObjectStatusProposed,
			objects.FieldKeyMetric:      "recency",
			objects.FieldKeyTarget:      "100%",
		}
		CreateCASVisible(t, fs, ctx, sysSecCtx, goal, objects.ObjectStatusActive)
		if err := fs.Update(bgCtx, sysSecCtx, goalID, map[string]any{
			objects.FieldKeyStatus:    objects.ObjectStatusProposed,
			objects.FieldKeyCreatedAt: origCreated,
			objects.FieldKeyUpdatedAt: seedUpdated3,
		}); err != nil {
			t.Fatalf("seed goal timestamps: %v", err)
		}

		if err := fs.Update(ctx, sysSecCtx, goalID, map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusActive,
		}); err != nil {
			t.Fatalf("update status: %v", err)
		}
		got, err := fs.Read(ctx, sysSecCtx, goalID)
		if err != nil {
			t.Fatalf("read promoted goal: %v", err)
		}
		if got[objects.FieldKeyStatus] != objects.ObjectStatusActive {
			t.Fatalf("status did not persist: got %v", got[objects.FieldKeyStatus])
		}
		if ca, _ := got[objects.FieldKeyCreatedAt].(string); ca != origCreated {
			t.Fatalf("created_at must remain immutable: got %q, want %q", ca, origCreated)
		}
		uaStr, _ := got[objects.FieldKeyUpdatedAt].(string)
		priorT, _ := time.Parse(time.RFC3339, seedUpdated3)
		gotT, err := time.Parse(time.RFC3339, uaStr)
		if err != nil || !gotT.After(priorT) {
			t.Fatalf("updated_at must advance strictly past %q: got %q (err=%v)", seedUpdated3, uaStr, err)
		}
		if ub, _ := got[objects.FieldKeyUpdatedBy].(string); ub != pkgctx.SystemAccountID {
			t.Fatalf("updated_by = %q, want %q", ub, pkgctx.SystemAccountID)
		}
	})

	t.Run("non_system_actor_update_bumps_updated_at_and_updated_by", func(t *testing.T) {
		seedTimestamps(t, seedUpdated4)
		agentSecCtx := pkgctx.NewSecurityContext("ACC-AGENT-1483", []string{"agent"}, []string{"read:*", "write:*"})
		if err := fs.Update(ctx, agentSecCtx, bliID, map[string]any{
			objects.FieldKeyDescription: "Updated by non-system agent actor.",
		}); err != nil {
			t.Fatalf("agent update: %v", err)
		}
		assertBumpedAfter(t, seedUpdated4, "ACC-AGENT-1483")
	})

	t.Run("break_glass_explicit_updated_at_still_respected", func(t *testing.T) {
		const explicitTS = "2025-10-10T12:34:56Z"
		if err := fs.Update(bgCtx, sysSecCtx, bliID, map[string]any{
			objects.FieldKeyUpdatedAt: explicitTS,
		}); err != nil {
			t.Fatalf("break-glass explicit updated_at: %v", err)
		}
		got, err := fs.Read(ctx, sysSecCtx, bliID)
		if err != nil {
			t.Fatalf("read after break-glass: %v", err)
		}
		if ua, _ := got[objects.FieldKeyUpdatedAt].(string); ua != explicitTS {
			t.Fatalf("break-glass explicit updated_at = %q, want %q", ua, explicitTS)
		}
	})
}
