package storage

import (
	"context"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestUpdate_DualPlaneCASBackedObjectStaysOnCAS(t *testing.T) {
	dir, st, _ := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	secCtx := pkgctx.NewSystemSecurityContext()
	ctx := WithCLIOperation(WithSkipWriteBehind(pkgctx.WithPromoteOnCreate(context.Background())))

	const decID = "DEC-1777000000000000000-dualplane01"
	decObj := map[string]any{
		objects.FieldKeyID:          decID,
		objects.FieldKeyKind:        objects.KindDecision,
		objects.FieldKeyTitle:       "Dual-plane CAS-backed decision update test",
		objects.FieldKeyDescription: "Verify CAS-backed decision updates persist to CAS and remove stale draft shadow.",
		objects.FieldKeyStatus:      objects.ObjectStatusOriginated,
	}
	if err := st.Create(ctx, secCtx, decObj); err != nil {
		t.Fatalf("Create CAS decision: %v", err)
	}
	if !CasBackedObjectID(dir, objects.KindDecision, decID) {
		t.Fatalf("expected %s to be CAS-backed after Create", decID)
	}

	// Simulate a stale dual-plane draft file left behind alongside the CAS object.
	if err := st.WriteObjectToDraftPlane(decID, objects.KindDecision, []byte("id: "+decID+"\nkind: decision\nstatus: originated\n")); err != nil {
		t.Fatalf("WriteObjectToDraftPlane: %v", err)
	}
	if !st.objectDraftPlaneExists(objects.KindDecision, decID) {
		t.Fatalf("expected stale draft file to exist before Update")
	}

	// Transitioning to post-originated 'draft' must update CAS and clear the stale draft file.
	if err := st.Update(ctx, secCtx, decID, map[string]any{
		objects.FieldKeyStatus: "draft",
	}); err != nil {
		t.Fatalf("Update decision originated->draft: %v", err)
	}

	got, err := st.Read(ctx, secCtx, decID)
	if err != nil {
		t.Fatalf("Read after Update: %v", err)
	}
	if gotStatus, _ := got[objects.FieldKeyStatus].(string); gotStatus != "draft" {
		t.Fatalf("expected Read status 'draft' from CAS, got %q", gotStatus)
	}
	if st.objectDraftPlaneExists(objects.KindDecision, decID) {
		t.Fatalf("expected stale dual-plane draft file to be cleaned up after CAS update")
	}
}
