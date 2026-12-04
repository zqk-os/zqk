package storage

import (
	"context"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestHasNonEmptyMetadataValue(t *testing.T) {
	if hasNonEmptyMetadataValue(nil, objects.FieldKeyCreatedAt) {
		t.Fatal("nil map must return false")
	}
	if hasNonEmptyMetadataValue(map[string]any{}, objects.FieldKeyCreatedAt) {
		t.Fatal("missing key must return false")
	}
	if hasNonEmptyMetadataValue(map[string]any{objects.FieldKeyCreatedAt: nil}, objects.FieldKeyCreatedAt) {
		t.Fatal("nil value must return false")
	}
	if hasNonEmptyMetadataValue(map[string]any{objects.FieldKeyCreatedAt: "   "}, objects.FieldKeyCreatedAt) {
		t.Fatal("whitespace string must return false")
	}
	if hasNonEmptyMetadataValue(map[string]any{objects.FieldKeyCreatedAt: time.Time{}}, objects.FieldKeyCreatedAt) {
		t.Fatal("zero time.Time must return false")
	}
	if !hasNonEmptyMetadataValue(map[string]any{objects.FieldKeyCreatedAt: "2025-06-15T08:51:43Z"}, objects.FieldKeyCreatedAt) {
		t.Fatal("non-empty RFC3339 string must return true")
	}
	if !hasNonEmptyMetadataValue(map[string]any{objects.FieldKeyCreatedAt: time.Date(2025, 6, 15, 8, 51, 43, 0, time.UTC)}, objects.FieldKeyCreatedAt) {
		t.Fatal("non-zero time.Time must return true")
	}
}

func TestFileObjectStorage_UpdatePreservesImmutableCreatedAt(t *testing.T) {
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
	secCtx := pkgctx.NewSystemSecurityContext()
	const origCreatedAt = "2025-06-15T08:51:43Z"

	goal := map[string]any{
		objects.FieldKeyID:          "GOAL-IMMUTABLE-CA-1",
		objects.FieldKeyKind:        objects.KindGoal,
		objects.FieldKeyTitle:       "Goal With Immutable CreatedAt",
		objects.FieldKeyDescription: "Verify created_at is never overwritten across updates and promotions.",
		objects.FieldKeyStatus:      objects.ObjectStatusProposed,
		objects.FieldKeyMetric:      "data-safety",
		objects.FieldKeyTarget:      "100%",
	}
	CreateCASVisible(t, fs, ctx, secCtx, goal, objects.ObjectStatusActive)

	// Seed a known historical created_at at status=proposed on the CAS-resident goal via break-glass.
	bgCtx := pkgctx.WithAllowCoreObjectDelete(pkgctx.WithLifecycleBreakGlass(ctx, "test seed historical created_at"))
	if err := fs.Update(bgCtx, secCtx, "GOAL-IMMUTABLE-CA-1", map[string]any{
		objects.FieldKeyStatus:    objects.ObjectStatusProposed,
		objects.FieldKeyCreatedAt: origCreatedAt,
	}); err != nil {
		t.Fatalf("seed created_at failed: %v", err)
	}
	beforeObj, err := fs.Read(ctx, secCtx, "GOAL-IMMUTABLE-CA-1")
	if err != nil {
		t.Fatalf("read seeded goal: %v", err)
	}
	if ca, _ := beforeObj[objects.FieldKeyCreatedAt].(string); ca != origCreatedAt {
		t.Fatalf("seeded created_at did not persist: got %q, want %q", ca, origCreatedAt)
	}

	// 1. Explicit manual mutation of created_at must be rejected by the provenance guard.
	userSecCtx := pkgctx.NewSecurityContext("ACC-AGENT", []string{"agent"}, []string{"read:*", "write:*"})
	if err := fs.Update(ctx, userSecCtx, "GOAL-IMMUTABLE-CA-1", map[string]any{
		objects.FieldKeyStatus:    objects.ObjectStatusActive,
		objects.FieldKeyCreatedAt: "2099-01-01T00:00:00Z",
	}); err == nil {
		t.Fatal("expected manual mutation of created_at to be rejected, got nil error")
	}

	// 2. Normal status promotion (proposed -> active) succeeds and preserves immutable created_at.
	if err := fs.Update(ctx, userSecCtx, "GOAL-IMMUTABLE-CA-1", map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}); err != nil {
		t.Fatalf("update goal status failed: %v", err)
	}

	got, err := fs.Read(ctx, secCtx, "GOAL-IMMUTABLE-CA-1")
	if err != nil {
		t.Fatalf("read updated goal: %v", err)
	}
	if st, _ := got[objects.FieldKeyStatus].(string); st != objects.ObjectStatusActive {
		t.Fatalf("expected status active, got %q", st)
	}
	if ca, _ := got[objects.FieldKeyCreatedAt].(string); ca != origCreatedAt {
		t.Fatalf("created_at must remain immutable: got %q, want %q", ca, origCreatedAt)
	}
}
