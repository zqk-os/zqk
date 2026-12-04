package scheduler

import (
	"context"
	"slices"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

func TestObjectTouchedSince_StringAndTimeTypes(t *testing.T) {
	since := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		obj  map[string]any
		want bool
	}{
		{
			name: "updated_at_rfc3339_after_since",
			obj: map[string]any{
				objects.FieldKeyCreatedAt: "2025-06-15T08:51:43Z",
				objects.FieldKeyUpdatedAt: "2026-12-04T08:05:00Z",
			},
			want: true,
		},
		{
			name: "updated_at_rfc3339nano_after_since",
			obj: map[string]any{
				objects.FieldKeyCreatedAt: "2025-06-15T08:51:43Z",
				objects.FieldKeyUpdatedAt: "2026-12-04T08:00:00.123456Z",
			},
			want: true,
		},
		{
			name: "updated_at_time_value_after_since",
			obj: map[string]any{
				objects.FieldKeyCreatedAt: "2025-06-15T08:51:43Z",
				objects.FieldKeyUpdatedAt: time.Date(2026, 12, 4, 8, 1, 0, 0, time.UTC),
			},
			want: true,
		},
		{
			name: "both_timestamps_before_since",
			obj: map[string]any{
				objects.FieldKeyCreatedAt: "2025-06-15T08:51:43Z",
				objects.FieldKeyUpdatedAt: "2026-12-04T07:59:59Z",
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := objectTouchedSince(tc.obj, since); got != tc.want {
				t.Fatalf("objectTouchedSince() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGroomingDeliveryComplete_DetectsUpdatedExistingBLI(t *testing.T) {
	tmpDir := t.TempDir()
	storagepkg.MustEnsureProcessSpecsLayoutForTest(t, tmpDir)
	fs, err := storagepkg.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	defer func() { _ = fs.Shutdown(context.Background()) }()
	t.Cleanup(func() {
		if err := storagepkg.RunProjectTestTeardown(storagepkg.TempProjectTeardown(tmpDir, fs)); err != nil {
			t.Logf("teardown: %v", err)
		}
	})

	ctx := storagepkg.WithCLIOperation(pkgctx.NewSystemContext())
	sysSecCtx := pkgctx.NewSystemSecurityContext()
	bgCtx := pkgctx.WithAllowCoreObjectDelete(pkgctx.WithLifecycleBreakGlass(ctx, "seed historical BLI timestamps"))

	const (
		bliID       = "BLI-GROOM-1483"
		origCreated = "2025-06-15T08:51:43Z"
	)

	bli := map[string]any{
		objects.FieldKeyID:            bliID,
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Existing BLI groomed during cap_stage_grooming",
		objects.FieldKeyDescription:   "Pre-existing BLI awaiting grooming.",
		objects.FieldKeyStatus:        objects.ObjectStatusExploring,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyPriority:      "medium",
		objects.FieldKeyPriorityTier:  "P2",
	}
	storagepkg.CreateCASVisible(t, fs, ctx, sysSecCtx, bli, objects.ObjectStatusPlanned)

	// Seed historical created_at and updated_at well before stage entry.
	if err := fs.Update(bgCtx, sysSecCtx, bliID, map[string]any{
		objects.FieldKeyCreatedAt: origCreated,
		objects.FieldKeyUpdatedAt: origCreated,
	}); err != nil {
		t.Fatalf("seed historical timestamps: %v", err)
	}

	h := NewCapOrchestratorHandler(fs, tmpDir, logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).(*CapOrchestratorHandler)
	h.markStageEntered("cap_stage_grooming", "PRI-GROOM-1483")

	// Before grooming mutation, groomingDeliveryComplete must return false.
	if ok, _ := h.groomingDeliveryComplete(ctx); ok {
		t.Fatal("expected groomingDeliveryComplete=false before any mutation since stage entry")
	}

	// Groom existing BLI via normal system CLI update (same path as `zqk object update`).
	if err := fs.Update(ctx, sysSecCtx, bliID, map[string]any{
		objects.FieldKeyDescription: "Groomed scope and acceptance criteria for CAP delivery.",
	}); err != nil {
		t.Fatalf("grooming update failed: %v", err)
	}

	// Verify created_at stayed immutable while updated_at advanced.
	updated, err := fs.Read(ctx, sysSecCtx, bliID)
	if err != nil {
		t.Fatalf("read groomed BLI: %v", err)
	}
	if ca, _ := updated[objects.FieldKeyCreatedAt].(string); ca != origCreated {
		t.Fatalf("created_at mutated: got %q, want %q", ca, origCreated)
	}

	pending, err := h.readPendingStage()
	if err != nil {
		t.Fatalf("readPendingStage: %v", err)
	}
	entered, err := time.Parse(time.RFC3339, pending.EnteredAt)
	if err != nil {
		t.Fatalf("parse pending.EnteredAt: %v", err)
	}
	ids, found := h.listGroomingArtifactsSince(ctx, entered)
	if !found || !slices.Contains(ids, bliID) {
		t.Fatalf("listGroomingArtifactsSince = (%v, %v), want %q included", ids, found, bliID)
	}

	ok, detail := h.groomingDeliveryComplete(ctx)
	if !ok {
		t.Fatalf("expected groomingDeliveryComplete=true after updating existing BLI, got detail=%q", detail)
	}
}
