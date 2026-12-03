package workflow

import (
	"context"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/validation"
)

// TestWhatsNext_SurfacesProjectMgmtAlongsideKernel verifies that workflow whats-next
// resolves user-authored zqk:project_mgmt plans and backlog items alongside zqk:kernel
// starter objects on real CAS storage.
func TestWhatsNext_SurfacesProjectMgmtAlongsideKernel(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})

	store, err := storage.NewFileObjectStorageForTest(proj.Root)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, proj.Root, store)

	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := pkgctx.WithSecurityContext(context.Background(), secCtx)

	// Seed a starter plan in zqk:kernel (active, no BLIs)
	starterPlan := map[string]any{
		objects.FieldKeyID:            "PRI-STARTER-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Starter Kernel Plan",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyNamespaceID:   validation.DefaultNamespaceKernel,
	}
	storage.CreateCASVisible(t, store, ctx, secCtx, starterPlan, objects.ObjectStatusActive)

	// Seed a user-authored plan in zqk:project_mgmt (in_progress) with a BLI in zqk:project_mgmt
	userPlan := map[string]any{
		objects.FieldKeyID:            "PRI-USER-PM-001",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "User Project Management Plan",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyNamespaceID:   validation.DefaultNamespaceProjectMgmt,
	}
	storage.CreateCASVisible(t, store, ctx, secCtx, userPlan, objects.ObjectStatusInProgress)

	userBLI := map[string]any{
		objects.FieldKeyID:              "BLI-USER-PM-001",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "User Project Management BLI",
		objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
		objects.FieldKeyPriorityPlanRef: "PRI-USER-PM-001",
		objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		objects.FieldKeyNamespaceID:     validation.DefaultNamespaceProjectMgmt,
	}
	storage.CreateCASVisible(t, store, ctx, secCtx, userBLI, objects.ObjectStatusPlanned)

	planID, summ, activePlans := resolvePriorityPlanForWhatsNext(ctx, store, "", nil)
	if planID != "PRI-USER-PM-001" {
		t.Fatalf("expected PRI-USER-PM-001 from zqk:project_mgmt, got %q (summ=%+v)", planID, summ)
	}
	if len(activePlans) < 2 {
		t.Fatalf("expected both kernel and project_mgmt active plans, got %d: %+v", len(activePlans), activePlans)
	}

	counts := countBacklogByStatus(ctx, store, planID, nil)
	if counts[objects.ObjectStatusPlanned] != 1 {
		t.Fatalf("expected 1 planned BLI in zqk:project_mgmt plan, got %+v", counts)
	}
}
