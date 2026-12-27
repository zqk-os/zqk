package storage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

const cov85UnlinkTarget = "GOAL-cov85-unlink"

func TestReferenceStringMatchesObjectID_ColonForms(t *testing.T) {
	cases := []struct {
		ref, target string
		want        bool
	}{
		{"", cov85UnlinkTarget, false},
		{cov85UnlinkTarget, "", false},
		{"zqk:" + cov85UnlinkTarget, cov85UnlinkTarget, true},
		{"team:alpha:" + cov85UnlinkTarget, cov85UnlinkTarget, true},
		{"team:alpha:GOAL-other", cov85UnlinkTarget, false},
		{"team:" + cov85UnlinkTarget + ":GOAL-other", cov85UnlinkTarget, false},
	}
	for _, tc := range cases {
		if got := ReferenceStringMatchesObjectID(tc.ref, tc.target); got != tc.want {
			t.Errorf("ReferenceStringMatchesObjectID(%q, %q) = %v, want %v", tc.ref, tc.target, got, tc.want)
		}
	}
}

func TestStripReferenceFieldsRemovingID_StringSlicesAndLeftoverFields(t *testing.T) {
	if StripReferenceFieldsRemovingID(nil, cov85UnlinkTarget) != nil {
		t.Fatal("nil object must yield no updates")
	}
	obj := map[string]any{
		objects.FieldKeyID:       "REQ-cov85",
		objects.FieldKeyKind:     objects.KindRequirement,
		objects.FieldKeyGoalRefs: []string{"GOAL-keep", cov85UnlinkTarget},
		"commit_refs":            []any{cov85UnlinkTarget},
	}

	updates := StripReferenceFieldsRemovingID(obj, cov85UnlinkTarget)

	if got, ok := updates[objects.FieldKeyGoalRefs].([]string); !ok || !slices.Equal(got, []string{"GOAL-keep"}) {
		t.Fatalf("goal_refs update = %#v, want [GOAL-keep]", updates[objects.FieldKeyGoalRefs])
	}
	if _, ok := updates["commit_refs"]; ok {
		t.Fatal("leftover non-kernel commit_refs must not be stripped")
	}
}

func TestShouldCascadeDeleteDependent_DefaultsWithoutKindOrSpec(t *testing.T) {
	cases := map[string]map[string]any{
		"nil dependent": nil,
		"no kind":       {objects.FieldKeyID: "REQ-cov85"},
		"unknown kind":  {objects.FieldKeyID: "XYZ-cov85", objects.FieldKeyKind: "cov85_unknown_kind", "goal_ref": cov85UnlinkTarget},
	}
	for name, dep := range cases {
		if !ShouldCascadeDeleteDependent(dep, cov85UnlinkTarget) {
			t.Errorf("%s: want default cascade", name)
		}
	}
	if !ShouldCascadeDeleteDependent(map[string]any{objects.FieldKeyKind: objects.KindRequirement}, "") {
		t.Error("empty deleted id: want default cascade")
	}
}

func TestShouldCascadeDeleteDependent_StringSliceMatchesAnySlice(t *testing.T) {
	SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	dep := func(refs any) map[string]any {
		return map[string]any{
			objects.FieldKeyID:       "REQ-cov85-cascade",
			objects.FieldKeyKind:     objects.KindRequirement,
			objects.FieldKeyGoalRefs: refs,
			"commit_refs":            []any{cov85UnlinkTarget},
		}
	}

	fromAny := ShouldCascadeDeleteDependent(dep([]any{"GOAL-keep", cov85UnlinkTarget}), cov85UnlinkTarget)
	fromStrings := ShouldCascadeDeleteDependent(dep([]string{"GOAL-keep", cov85UnlinkTarget}), cov85UnlinkTarget)

	if fromAny != fromStrings {
		t.Fatalf("[]string refs cascade=%v, []any refs cascade=%v; must agree", fromStrings, fromAny)
	}
}

func TestUnlinkWouldStripArchivedCriteriaLineage_IgnoresNilAndNonCriteria(t *testing.T) {
	if err := UnlinkWouldStripArchivedCriteriaLineage(nil, "CRIT-1"); err != nil {
		t.Fatalf("nil dependent: %v", err)
	}
	complete := map[string]any{
		objects.FieldKeyID:     "BLI-cov85",
		objects.FieldKeyKind:   objects.KindBacklogItem,
		objects.FieldKeyStatus: objects.ObjectStatusComplete,
	}
	if err := UnlinkWouldStripArchivedCriteriaLineage(complete, cov85UnlinkTarget); err != nil {
		t.Fatalf("non-criteria unlink from complete BLI: %v", err)
	}
}

// rereadFailStore lets the first Read succeed and fails every later Read of the dependent.
type rereadFailStore struct {
	mockStorageForUnlinkTest
	reads int
}

func (s *rereadFailStore) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	s.reads++
	if s.reads > 1 {
		return nil, errors.New("disk read failed")
	}
	return s.mockStorageForUnlinkTest.Read(ctx, secCtx, id)
}

func TestUnlinkReferencesFromDependents_RereadFailureNamesReferrer(t *testing.T) {
	store := &rereadFailStore{mockStorageForUnlinkTest: mockStorageForUnlinkTest{objects: map[string]map[string]any{
		"REQ-cov85-reread": {
			objects.FieldKeyID:       "REQ-cov85-reread",
			objects.FieldKeyKind:     objects.KindRequirement,
			objects.FieldKeyGoalRefs: []any{cov85UnlinkTarget},
		},
	}}}

	err := UnlinkReferencesFromDependents(t.Context(), pkgctx.NewSystemSecurityContext(), store, cov85UnlinkTarget, []string{"REQ-cov85-reread"})

	if err == nil || !strings.Contains(err.Error(), "REQ-cov85-reread") {
		t.Fatalf("want error naming REQ-cov85-reread after failed re-read, got %v", err)
	}
	if got := store.objects["REQ-cov85-reread"][objects.FieldKeyGoalRefs]; len(got.([]any)) != 0 {
		t.Fatalf("update must have been applied before the re-read, goal_refs=%#v", got)
	}
}
