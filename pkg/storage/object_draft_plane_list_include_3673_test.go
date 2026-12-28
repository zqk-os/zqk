package storage

import (
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestObjectDraftPlane_ListAndCountIncludeDrafts_Issue3673(t *testing.T) {
	testRoot, fileStorage, secCtx := SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	if testRoot == "" || fileStorage == nil || secCtx == nil {
		t.Fatal("expected complete storage test environment")
	}
	ctx := WithCLIOperation(pkgctx.NewSystemContext())
	storageCtx := pkgctx.GetStorageContext()

	draftID := "GOAL-1777000000000000000-draftinc01"
	casID := "GOAL-1777000000000000000-draftinc02"
	if err := fileStorage.Create(ctx, secCtx, draftPlaneGoal(draftID, "Draft goal")); err != nil {
		t.Fatalf("Create draft goal: %v", err)
	}
	if !fileStorage.objectDraftPlaneExists(objects.KindGoal, draftID) {
		t.Fatal("expected draft goal on draft plane")
	}
	CreateCASVisible(t, fileStorage, ctx, secCtx, draftPlaneGoal(casID, "CAS goal"), "originated")

	got, err := fileStorage.Read(ctx, secCtx, draftID)
	if err != nil {
		t.Fatalf("Get must follow draft plane: %v", err)
	}
	if objects.GetString(got, objects.FieldKeyID) != draftID {
		t.Fatalf("get id=%v", got[objects.FieldKeyID])
	}

	result, err := fileStorage.List(ctx, secCtx, storageCtx, ListFilter{Kind: objects.KindGoal})
	if err != nil {
		t.Fatalf("List goal: %v", err)
	}
	if !listContainsID(result, draftID) {
		t.Fatalf("List must include draft-plane id %s (consistent with get)", draftID)
	}
	if !listContainsID(result, casID) {
		t.Fatalf("List must still include CAS id %s", casID)
	}
	draftObj := listObjectByID(result, draftID)
	if !objectMarkedDraft(draftObj) {
		t.Fatalf("listed draft %s must be marked as a draft, got %#v", draftID, draftObj)
	}
	casObj := listObjectByID(result, casID)
	if objectMarkedDraft(casObj) {
		t.Fatalf("CAS object %s must not be marked as a draft, got %#v", casID, casObj)
	}

	n, err := fileStorage.Count(ctx, secCtx, ListFilter{Kind: objects.KindGoal})
	if err != nil {
		t.Fatalf("Count goal: %v", err)
	}
	if n != len(result.Objects) {
		t.Fatalf("Count=%d List=%d (draft plane must be included in both)", n, len(result.Objects))
	}
	if n < 2 {
		t.Fatalf("Count expected >=2 (draft+CAS), got %d", n)
	}

	conceptual, err := fileStorage.List(ctx, secCtx, storageCtx, ListFilter{
		Kind:    objects.KindGoal,
		Filters: map[string]any{objects.FieldKeyStatus: objects.ObjectStatusConceptual},
	})
	if err != nil {
		t.Fatalf("List status=conceptual: %v", err)
	}
	if !listContainsID(conceptual, draftID) {
		t.Fatalf("status=conceptual must include draft-plane id %s", draftID)
	}

	originated, err := fileStorage.Count(ctx, secCtx, ListFilter{
		Kind:    objects.KindGoal,
		Filters: map[string]any{objects.FieldKeyStatus: objects.ObjectStatusOriginated},
	})
	if err != nil {
		t.Fatalf("Count status=originated: %v", err)
	}
	if originated < 1 {
		t.Fatalf("Count status=originated expected >=1, got %d", originated)
	}
}

func draftPlaneGoal(id, title string) map[string]any {
	obj := draftPlaneDocEntry(id, title, objects.ObjectStatusConceptual)
	obj[objects.FieldKeyKind] = objects.KindGoal
	obj[objects.FieldKeyDescription] = "A sufficiently detailed description."
	delete(obj, objects.FieldKeyPath)
	delete(obj, objects.FieldKeySummary)
	delete(obj, objects.FieldKeyGroup)
	delete(obj, objects.FieldKeyContentSearchable)
	return obj
}

func listObjectByID(result *QueryResult, id string) map[string]any {
	if result == nil {
		return nil
	}
	for _, obj := range result.Objects {
		if objects.GetString(obj, objects.FieldKeyID) == id {
			return obj
		}
	}
	return nil
}

func objectMarkedDraft(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	raw, present := obj["draft"]
	if !present {
		return false
	}
	switch v := raw.(type) {
	case bool:
		return v
	default:
		return false
	}
}
