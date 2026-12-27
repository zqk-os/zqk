package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
)

const (
	bndStatusGrooming   = "grooming"
	bndStatusTesting    = "testing"
	bndStatusInProgress = "in_progress"
)

// bndObj builds a fixture object from alternating field/value pairs.
func bndObj(id, kind, status string, kv ...any) map[string]any {
	obj := map[string]any{
		objects.FieldKeyID:     id,
		objects.FieldKeyKind:   kind,
		objects.FieldKeyStatus: status,
	}
	for i := 0; i+1 < len(kv); i += 2 {
		obj[fmt.Sprint(kv[i])] = kv[i+1]
	}
	return obj
}

// bndStore indexes fixtures and derives reverse dependents from every *_ref(s)
// field, mirroring storage.DependentsForID.
func bndStore(objs ...map[string]any) (*memMembraneStore, func(string) []string) {
	store := &memMembraneStore{objs: make(map[string]map[string]any, len(objs))}
	index := map[string][]string{}
	for _, obj := range objs {
		id := objects.GetString(obj, objects.FieldKeyID)
		store.objs[id] = obj
		for field, val := range obj {
			if !strings.HasSuffix(field, "_ref") && !strings.HasSuffix(field, "_refs") {
				continue
			}
			for _, ref := range StringRefsFromAny(val) {
				index[ref] = append(index[ref], id)
			}
		}
	}
	for ref := range index {
		slices.Sort(index[ref])
	}
	return store, func(id string) []string { return index[id] }
}

func bndLifecycles() staticLifecycles {
	lc := storyLifecycles()
	star := archiveStarLifecycle()
	lc[kindPriorityPlan] = &objects.Lifecycle{
		Statuses: []objects.Status{{
			Value:     objects.ObjectStatusArchived,
			Shockwave: objects.ShockwavePolicy{Mode: objects.ShockwaveModePrune, Fail: objects.ShockwaveFailClosed},
		}},
		Transitions: []objects.Transition{{From: "*", To: objects.ObjectStatusArchived, Manual: true}},
	}
	for _, kind := range []string{
		objects.KindTestCase, objects.KindEpic, kindMilestone, kindGoal, kindWorkstream,
		kindRoadmap, objects.KindPersona, objects.KindPolicy,
	} {
		lc[kind] = star
	}
	return lc
}

func bndPlan(t *testing.T, store *memMembraneStore, deps func(string) []string, seeds ...string) (*MembraneHopPlan, error) {
	t.Helper()
	return PlanStageMembraneHop(context.Background(), pkgctx.NewSystemSecurityContext(), store, bndLifecycles(), deps, seeds, objects.ObjectStatusArchived)
}

func bndMemberIDs(plan *MembraneHopPlan) []string {
	ids := plan.ClusterIDs()
	slices.Sort(ids)
	return ids
}

func bndBoundaryIDs(plan *MembraneHopPlan) []string {
	ids := make([]string, 0, len(plan.Boundaries))
	for _, b := range plan.Boundaries {
		ids = append(ids, b.ID)
	}
	return ids
}

func bndSorted(ids ...string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

// threeStalePlanFixture mirrors the Plan 345 incident: three grooming plans whose
// BLIs share one epic and one milestone with an in_progress lead plan and a
// complete plan. Only the stale plans' own story objects may hop.
func threeStalePlanFixture() []map[string]any {
	hubs := []any{"EPC-HUB"}
	allPlans := []any{"PRI-A", "PRI-B", "PRI-C", "PRI-LEAD", "PRI-DONE"}
	allBLIs := []any{"BLI-A", "BLI-B", "BLI-C", "BLI-LEAD", "BLI-DONE"}
	objs := []map[string]any{
		bndObj("EPC-HUB", objects.KindEpic, objects.ObjectStatusCompleted,
			objects.FieldKeyPriorityPlanRefs, allPlans, objects.FieldKeyBacklogItemRefs, allBLIs),
		bndObj("MIL-HUB", kindMilestone, objects.ObjectStatusComplete, objects.FieldKeyPriorityPlanRefs, allPlans),
		bndObj("GOAL-HUB", kindGoal, objects.ObjectStatusActive),
		bndObj("WS-HUB", kindWorkstream, objects.ObjectStatusActive),
		bndObj("PER-HUB", objects.KindPersona, objects.ObjectStatusActive),
		bndObj("PRI-LEAD", kindPriorityPlan, bndStatusInProgress, objects.FieldKeyMilestoneRefs, []any{"MIL-HUB"}),
		bndObj("BLI-LEAD", kindBacklogItem, bndStatusInProgress, objects.FieldKeyPriorityPlanRef, "PRI-LEAD",
			objects.FieldKeyEpicRefs, hubs, objects.FieldKeyRequirementRefs, []any{"REQ-LEAD"}),
		bndObj("REQ-LEAD", kindRequirement, objects.ObjectStatusActive),
		bndObj("PRI-DONE", kindPriorityPlan, objects.ObjectStatusComplete),
		bndObj("BLI-DONE", kindBacklogItem, objects.ObjectStatusComplete, objects.FieldKeyPriorityPlanRef, "PRI-DONE",
			objects.FieldKeyEpicRefs, hubs),
	}
	for _, x := range []string{"A", "B", "C"} {
		objs = append(objs,
			bndObj("PRI-"+x, kindPriorityPlan, bndStatusGrooming, objects.FieldKeyMilestoneRefs, []any{"MIL-HUB"},
				objects.FieldKeyWorkstreamRefs, []any{"WS-HUB"}, objects.FieldKeyGoalRefs, []any{"GOAL-HUB"},
				objects.FieldKeyPersonaRefs, []any{"PER-HUB"}),
			bndObj("BLI-"+x, kindBacklogItem, bndStatusTesting, objects.FieldKeyPriorityPlanRef, "PRI-"+x,
				objects.FieldKeyEpicRefs, hubs, objects.FieldKeyMilestoneRefs, []any{"MIL-HUB"},
				objects.FieldKeyGoalRefs, []any{"GOAL-HUB"}, objects.FieldKeyRequirementRefs, []any{"REQ-" + x},
				objects.FieldKeyCriteriaRefs, []any{"CRIT-" + x}),
			bndObj("REQ-"+x, kindRequirement, objects.ObjectStatusComplete, objects.FieldKeyGoalRefs, []any{"GOAL-HUB"},
				objects.FieldKeyCriteriaRefs, []any{"CRIT-" + x}),
			bndObj("CRIT-"+x, kindCriteria, objects.ObjectStatusComplete),
			bndObj("TST-"+x, objects.KindTestCase, objects.ObjectStatusComplete,
				objects.FieldKeyRequirementRefs, []any{"REQ-" + x}, objects.FieldKeyCriteriaRefs, []any{"CRIT-" + x}),
		)
	}
	return objs
}

func threeStalePlanMembers() []string {
	out := []string{}
	for _, x := range []string{"A", "B", "C"} {
		out = append(out, "PRI-"+x, "BLI-"+x, "REQ-"+x, "CRIT-"+x, "TST-"+x)
	}
	return bndSorted(out...)
}

func TestPlanStageMembraneHop_ThreeStalePlansStayInsideOwnedCluster(t *testing.T) {
	t.Parallel()
	store, deps := bndStore(threeStalePlanFixture()...)
	plan, err := bndPlan(t, store, deps, "PRI-A", "PRI-B", "PRI-C")
	if err != nil {
		t.Fatalf("park of three stale plans must stay inside their owned cluster, got %v", err)
	}
	if got, want := bndMemberIDs(plan), threeStalePlanMembers(); !slices.Equal(got, want) {
		t.Fatalf("members = %v, want %v", got, want)
	}
	if got := plan.ClusterSize(); got != 15 {
		t.Fatalf("cluster size = %d, want 15", got)
	}
	boundaries := bndBoundaryIDs(plan)
	for _, hub := range []string{"EPC-HUB", "MIL-HUB"} {
		if !slices.Contains(boundaries, hub) {
			t.Fatalf("boundaries %v must name lineage hub %s", boundaries, hub)
		}
	}
	for _, b := range plan.Boundaries {
		if b.Reason != MembraneBoundaryLineageHub {
			t.Fatalf("boundary %s reason = %q, want %q", b.ID, b.Reason, MembraneBoundaryLineageHub)
		}
	}
}

func TestApplyStageMembraneHop_BoundedClusterLeavesHubsAndSiblingsUntouched(t *testing.T) {
	t.Parallel()
	store, deps := bndStore(threeStalePlanFixture()...)
	before := map[string]string{}
	for id, obj := range store.objs {
		before[id] = objects.GetString(obj, objects.FieldKeyStatus)
	}
	preview, err := bndPlan(t, store, deps, "PRI-A", "PRI-B", "PRI-C")
	if err != nil {
		t.Fatalf("dry-run plan: %v", err)
	}
	commit, err := bndPlan(t, store, deps, "PRI-A", "PRI-B", "PRI-C")
	if err != nil {
		t.Fatalf("commit plan: %v", err)
	}
	if !slices.Equal(preview.ClusterIDs(), commit.ClusterIDs()) || !slices.Equal(bndBoundaryIDs(preview), bndBoundaryIDs(commit)) {
		t.Fatalf("dry-run and commit plans diverged: %v/%v vs %v/%v",
			preview.ClusterIDs(), bndBoundaryIDs(preview), commit.ClusterIDs(), bndBoundaryIDs(commit))
	}
	if err := ApplyStageMembraneHop(context.Background(), pkgctx.NewSystemSecurityContext(), store, deps, commit); err != nil {
		t.Fatalf("apply: %v", err)
	}
	members := threeStalePlanMembers()
	for id, obj := range store.objs {
		got := objects.GetString(obj, objects.FieldKeyStatus)
		want := before[id]
		if slices.Contains(members, id) {
			want = objects.ObjectStatusArchived
		}
		if got != want {
			t.Fatalf("%s status = %s, want %s", id, got, want)
		}
	}
}

// hubBoundaryCase links a grooming seed plan and a live sibling plan through one
// shared hub; the hub must stop traversal so the sibling's BLI never joins.
type hubBoundaryCase struct {
	name     string
	hubKind  string
	bliField string
}

func hubBoundaryFixture(tc hubBoundaryCase) []map[string]any {
	hubID := "HUB-" + tc.hubKind
	bli := func(id, status, plan string) map[string]any {
		obj := bndObj(id, kindBacklogItem, status, objects.FieldKeyPriorityPlanRef, plan)
		if tc.bliField != "" {
			obj[tc.bliField] = []any{hubID}
		}
		return obj
	}
	return []map[string]any{
		bndObj(hubID, tc.hubKind, objects.ObjectStatusActive,
			objects.FieldKeyPriorityPlanRefs, []any{"PRI-A", "PRI-S"},
			objects.FieldKeyBacklogItemRefs, []any{"BLI-A", "BLI-S"}),
		bndObj("PRI-A", kindPriorityPlan, bndStatusGrooming),
		bndObj("PRI-S", kindPriorityPlan, bndStatusInProgress),
		bli("BLI-A", bndStatusTesting, "PRI-A"),
		bli("BLI-S", bndStatusInProgress, "PRI-S"),
	}
}

func TestPlanStageMembraneHop_LineageHubsBoundTraversal(t *testing.T) {
	t.Parallel()
	cases := []hubBoundaryCase{
		{name: "shared epic", hubKind: objects.KindEpic, bliField: objects.FieldKeyEpicRefs},
		{name: "shared milestone", hubKind: kindMilestone, bliField: objects.FieldKeyMilestoneRefs},
		{name: "shared goal", hubKind: kindGoal, bliField: objects.FieldKeyGoalRefs},
		{name: "shared workstream", hubKind: kindWorkstream, bliField: objects.FieldKeyWorkstreamRefs},
		{name: "shared roadmap", hubKind: kindRoadmap},
		{name: "shared persona", hubKind: objects.KindPersona, bliField: objects.FieldKeyPersonaRefs},
		{name: "shared policy", hubKind: objects.KindPolicy, bliField: objects.FieldKeyPolicyRefs},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, deps := bndStore(hubBoundaryFixture(tc)...)
			plan, err := bndPlan(t, store, deps, "PRI-A")
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			if got, want := bndMemberIDs(plan), bndSorted("PRI-A", "BLI-A"); !slices.Equal(got, want) {
				t.Fatalf("members = %v, want %v", got, want)
			}
			if !slices.Contains(bndBoundaryIDs(plan), "HUB-"+tc.hubKind) {
				t.Fatalf("boundaries %v must name the shared hub", bndBoundaryIDs(plan))
			}
		})
	}
}

// sharedStoryCase adds objects around a base cluster (PRI-A → BLI-A → REQ-A, CRIT-A)
// next to a live sibling plan PRI-S whose BLI-S is in progress.
type sharedStoryCase struct {
	name           string
	extra          []map[string]any
	bliARefs       map[string][]any
	wantMembers    []string
	wantBoundaries []string
}

func sharedStoryFixture(tc sharedStoryCase) []map[string]any {
	bliA := bndObj("BLI-A", kindBacklogItem, bndStatusTesting, objects.FieldKeyPriorityPlanRef, "PRI-A")
	refs := map[string][]any{
		objects.FieldKeyRequirementRefs: {"REQ-A"},
		objects.FieldKeyCriteriaRefs:    {"CRIT-A"},
	}
	for field, extra := range tc.bliARefs {
		refs[field] = append(refs[field], extra...)
	}
	for field, ids := range refs {
		bliA[field] = ids
	}
	base := []map[string]any{
		bndObj("PRI-A", kindPriorityPlan, bndStatusGrooming),
		bliA,
		bndObj("REQ-A", kindRequirement, objects.ObjectStatusComplete, objects.FieldKeyCriteriaRefs, []any{"CRIT-A"}),
		bndObj("CRIT-A", kindCriteria, objects.ObjectStatusComplete, objects.FieldKeyRequirementRefs, []any{"REQ-A"}),
		bndObj("PRI-S", kindPriorityPlan, bndStatusInProgress),
	}
	return append(base, tc.extra...)
}

func sharedStoryCases() []sharedStoryCase {
	baseMembers := []string{"PRI-A", "BLI-A", "REQ-A", "CRIT-A"}
	liveSibling := func(field string, ids ...any) map[string]any {
		return bndObj("BLI-S", kindBacklogItem, bndStatusInProgress, objects.FieldKeyPriorityPlanRef, "PRI-S", field, ids)
	}
	return []sharedStoryCase{
		{name: "requirement-criteria cycle stays bounded", wantMembers: baseMembers},
		{
			name:           "requirement shared with a live sibling plan stays",
			bliARefs:       map[string][]any{objects.FieldKeyRequirementRefs: {"REQ-SH"}},
			extra:          []map[string]any{bndObj("REQ-SH", kindRequirement, objects.ObjectStatusActive), liveSibling(objects.FieldKeyRequirementRefs, "REQ-SH")},
			wantMembers:    baseMembers,
			wantBoundaries: []string{"REQ-SH"},
		},
		{
			name:           "criteria shared with a live sibling plan stays",
			bliARefs:       map[string][]any{objects.FieldKeyCriteriaRefs: {"CRIT-SH"}},
			extra:          []map[string]any{bndObj("CRIT-SH", kindCriteria, objects.ObjectStatusActive), liveSibling(objects.FieldKeyCriteriaRefs, "CRIT-SH")},
			wantMembers:    baseMembers,
			wantBoundaries: []string{"CRIT-SH"},
		},
		{
			name: "test case verifying a live requirement stays",
			extra: []map[string]any{
				bndObj("TST-SH", objects.KindTestCase, objects.ObjectStatusComplete, objects.FieldKeyRequirementRefs, []any{"REQ-A", "REQ-S"}),
				bndObj("REQ-S", kindRequirement, objects.ObjectStatusActive),
				liveSibling(objects.FieldKeyRequirementRefs, "REQ-S"),
			},
			wantMembers:    baseMembers,
			wantBoundaries: []string{"TST-SH"},
		},
		{
			name:     "requirement shared with an archived sibling plan hops",
			bliARefs: map[string][]any{objects.FieldKeyRequirementRefs: {"REQ-SH"}},
			extra: []map[string]any{
				bndObj("REQ-SH", kindRequirement, objects.ObjectStatusComplete),
				bndObj("PRI-OLD", kindPriorityPlan, objects.ObjectStatusArchived),
				bndObj("BLI-OLD", kindBacklogItem, objects.ObjectStatusArchived, objects.FieldKeyPriorityPlanRef, "PRI-OLD",
					objects.FieldKeyRequirementRefs, []any{"REQ-SH"}),
			},
			wantMembers: append(slices.Clone(baseMembers), "REQ-SH", "BLI-OLD"),
		},
		{
			name: "test case owned only by the cluster hops",
			extra: []map[string]any{
				bndObj("TST-A", objects.KindTestCase, objects.ObjectStatusComplete, objects.FieldKeyRequirementRefs, []any{"REQ-A"}),
			},
			wantMembers: append(slices.Clone(baseMembers), "TST-A"),
		},
	}
}

func TestPlanStageMembraneHop_SharedStoryObjectsWithLiveOwnersStay(t *testing.T) {
	t.Parallel()
	for _, tc := range sharedStoryCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, deps := bndStore(sharedStoryFixture(tc)...)
			ghostDeps := func(id string) []string { return append(deps(id), "BLI-GHOST") }
			plan, err := bndPlan(t, store, ghostDeps, "PRI-A")
			if err != nil {
				t.Fatalf("plan: %v", err)
			}
			if got, want := bndMemberIDs(plan), bndSorted(tc.wantMembers...); !slices.Equal(got, want) {
				t.Fatalf("members = %v, want %v", got, want)
			}
			if got, want := bndBoundaryIDs(plan), bndSorted(tc.wantBoundaries...); !slices.Equal(got, want) {
				t.Fatalf("boundaries = %v, want %v", got, want)
			}
			for _, b := range plan.Boundaries {
				if b.Reason != MembraneBoundarySharedOwner || b.OwnerID == "" {
					t.Fatalf("boundary %+v must name the live owner that keeps it", b)
				}
			}
		})
	}
}

func TestPlanStageMembraneHop_BoundedWalkStillFailsClosedOnMissingRef(t *testing.T) {
	t.Parallel()
	store, deps := bndStore(
		bndObj("PRI-A", kindPriorityPlan, bndStatusGrooming),
		bndObj("BLI-A", kindBacklogItem, bndStatusTesting, objects.FieldKeyPriorityPlanRef, "PRI-A",
			objects.FieldKeyCriteriaRefs, []any{"CRIT-MISSING"}),
	)
	_, err := bndPlan(t, store, deps, "PRI-A")
	var blocked *MembraneHopBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("want MembraneHopBlockedError, got %v", err)
	}
	if blocked.BlockingID != "CRIT-MISSING" {
		t.Fatalf("blocking id = %s, want CRIT-MISSING", blocked.BlockingID)
	}
}

func TestMembraneHopPlan_CheckClusterLimit(t *testing.T) {
	t.Parallel()
	three := &MembraneHopPlan{To: objects.ObjectStatusArchived, Members: []MembraneMember{
		{ID: "BLI-1", Kind: kindBacklogItem},
		{ID: "BLI-2", Kind: kindBacklogItem},
		{ID: "REQ-1", Kind: kindRequirement},
		{ID: "REQ-2", Kind: kindRequirement, Skip: true},
	}}
	cases := []struct {
		name    string
		plan    *MembraneHopPlan
		limit   int
		wantErr bool
	}{
		{name: "under limit", plan: three, limit: 4},
		{name: "at limit counts only applied members", plan: three, limit: 3},
		{name: "over limit", plan: three, limit: 2, wantErr: true},
		{name: "non-positive limit disables the guard", plan: three, limit: 0},
		{name: "nil plan", plan: nil, limit: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.plan.CheckClusterLimit(tc.limit)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			var limitErr *MembraneClusterLimitError
			if !errors.As(err, &limitErr) {
				t.Fatalf("want MembraneClusterLimitError, got %v", err)
			}
			if limitErr.Size != 3 || limitErr.Limit != tc.limit {
				t.Fatalf("size/limit = %d/%d, want 3/%d", limitErr.Size, limitErr.Limit, tc.limit)
			}
			if !strings.Contains(err.Error(), "2 backlog_item, 1 requirement") {
				t.Fatalf("error must carry the blast radius, got %q", err.Error())
			}
		})
	}
}
