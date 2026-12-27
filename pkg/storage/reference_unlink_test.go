package storage

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestReferenceStringMatchesObjectID(t *testing.T) {
	if !ReferenceStringMatchesObjectID("BLI-1", "BLI-1") {
		t.Fatal("bare id")
	}
	if !ReferenceStringMatchesObjectID("backlog_item:BLI-1", "BLI-1") {
		t.Fatal("kind prefix")
	}
	if ReferenceStringMatchesObjectID("BLI-2", "BLI-1") {
		t.Fatal("mismatch")
	}
}

func TestStripReferenceFieldsRemovingID(t *testing.T) {
	obj := map[string]any{
		objects.FieldKeyID:           "REQ-1",
		objects.FieldKeyKind:         "requirement",
		objects.FieldKeyCriteriaRefs: []any{"CRIT-1", "CRIT-2"},
		"strategic_plan_ref":         "STRAT-1",
		objects.FieldKeyCommitHashes: []any{"abc123"},
	}
	updates := StripReferenceFieldsRemovingID(obj, "CRIT-1")
	if updates == nil {
		t.Fatal("expected updates")
	}
	refs, _ := updates[objects.FieldKeyCriteriaRefs].([]any)
	if len(refs) != 1 || refs[0] != "CRIT-2" {
		t.Fatalf("criteria_refs: %#v", updates[objects.FieldKeyCriteriaRefs])
	}
	if _, ok := updates["strategic_plan_ref"]; ok {
		t.Fatalf("unexpected strategic_plan change: %#v", updates["strategic_plan_ref"])
	}
	if _, ok := updates[objects.FieldKeyCommitHashes]; ok {
		t.Fatal("commit_hashes must not be stripped")
	}
}

type mockStorageForUnlinkTest struct {
	ObjectStorageProvider
	objects map[string]map[string]any
	readErr map[string]error
	// dropUpdates makes Update report success without applying the change.
	dropUpdates bool
}

func (m *mockStorageForUnlinkTest) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if err := m.readErr[id]; err != nil {
		return nil, err
	}
	if obj, ok := m.objects[id]; ok {
		return maps.Clone(obj), nil
	}
	return nil, ErrObjectNotFound
}

func (m *mockStorageForUnlinkTest) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, updates map[string]any) error {
	if m.dropUpdates {
		return nil
	}
	if obj, ok := m.objects[id]; ok {
		for k, v := range updates {
			obj[k] = v
		}
		return nil
	}
	return ErrObjectNotFound
}

func TestUnlinkReferencesFromDependents_RefusesArchivedCriteriaLineageUnderCompleteBLI(t *testing.T) {
	mockStore := &mockStorageForUnlinkTest{
		objects: map[string]map[string]any{
			"BLI-COMPLETE-1": {
				objects.FieldKeyID:           "BLI-COMPLETE-1",
				objects.FieldKeyKind:         objects.KindBacklogItem,
				objects.FieldKeyStatus:       objects.ObjectStatusComplete,
				objects.FieldKeyCriteriaRefs: []any{"CRIT-1"},
			},
		},
	}
	err := UnlinkReferencesFromDependents(context.Background(), pkgctx.NewSystemSecurityContext(), mockStore, "CRIT-1", []string{"BLI-COMPLETE-1"})
	if err == nil {
		t.Fatal("expected error refusing to unlink criteria from complete BLI, got nil")
	}
}

func TestUnlinkReferencesFromDependents_FailsClosedNamingReferrer_GH3549(t *testing.T) {
	const deletedID = "GOAL-DUP-3549"
	newReq := func() map[string]any {
		return map[string]any{
			objects.FieldKeyID:       "REQ-3549",
			objects.FieldKeyKind:     objects.KindRequirement,
			objects.FieldKeyGoalRefs: []any{"GOAL-ORIG-3549", deletedID},
		}
	}
	cases := []struct {
		name        string
		store       *mockStorageForUnlinkTest
		deps        []string
		wantErr     bool
		wantGoalRef []any
	}{
		{
			name:        "strips_reference",
			store:       &mockStorageForUnlinkTest{objects: map[string]map[string]any{"REQ-3549": newReq()}},
			deps:        []string{"REQ-3549"},
			wantGoalRef: []any{"GOAL-ORIG-3549"},
		},
		{
			name:  "missing_referrer_is_skipped",
			store: &mockStorageForUnlinkTest{objects: map[string]map[string]any{}},
			deps:  []string{"REQ-3549"},
		},
		{
			name: "read_failure_names_referrer",
			store: &mockStorageForUnlinkTest{
				objects: map[string]map[string]any{"REQ-3549": newReq()},
				readErr: map[string]error{"REQ-3549": errors.New("permission denied")},
			},
			deps:    []string{"REQ-3549"},
			wantErr: true,
		},
		{
			name: "update_not_applied_names_referrer",
			store: &mockStorageForUnlinkTest{
				objects:     map[string]map[string]any{"REQ-3549": newReq()},
				dropUpdates: true,
			},
			deps:    []string{"REQ-3549"},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := UnlinkReferencesFromDependents(context.Background(), pkgctx.NewSystemSecurityContext(), tc.store, deletedID, tc.deps)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "REQ-3549") {
					t.Fatalf("want error naming REQ-3549, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantGoalRef == nil {
				return
			}
			if got := tc.store.objects["REQ-3549"][objects.FieldKeyGoalRefs]; !reflect.DeepEqual(got, tc.wantGoalRef) {
				t.Fatalf("goal_refs = %#v, want %#v", got, tc.wantGoalRef)
			}
		})
	}
}

func TestUnlinkWouldStripArchivedCriteriaLineage_AllowsInProgress(t *testing.T) {
	dep := map[string]any{
		objects.FieldKeyID:     "BLI-WIP",
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
	}
	if err := UnlinkWouldStripArchivedCriteriaLineage(dep, "CRIT-1"); err != nil {
		t.Fatalf("in_progress BLI should allow CRIT unlink, got %v", err)
	}
}
