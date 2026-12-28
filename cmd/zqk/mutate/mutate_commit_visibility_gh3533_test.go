package mutate_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/mutate"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	gh3533GoalID = "GOAL-1798323766000000000-a3533a01"
	gh3533BLIID  = "BLI-1798323766000000000-a3533b01"
	gh3533PlanID = "PRI-1798323766000000000-a3533d01"
	gh3533Desc   = "An example object used to reproduce GH 3533."
	gh3533TDEID  = "TDE-1798323766000000000-a3533e01"

	gh3533GoalUpsert = "UPSERT goal { id: '" + gh3533GoalID + "', title: 'Visible mutate goal', description: '" + gh3533Desc + "' }"
)

type gh3533Case struct {
	name    string
	script  string
	dryRun  bool
	wantErr string
	// wantUnknown is the typed error expected when a create names fields its spec does not define.
	wantUnknown *mutation.UnknownFieldError
	// header is the bracketed transaction disposition in table output.
	header string
	// casIDs must be listed and counted by storage; draftIDs stay on the draft plane, listed, and marked draft.
	casIDs   map[string]string
	draftIDs map[string]string
	absent   map[string]string
}

func gh3533Cases() []gh3533Case {
	goalUpsert := gh3533GoalUpsert
	return []gh3533Case{
		{
			name:     "goal_without_status_is_cas_visible",
			script:   "BEGIN; " + goalUpsert + "; COMMIT;",
			header:   "[COMMITTED]",
			casIDs:   map[string]string{gh3533GoalID: objects.KindGoal},
			draftIDs: map[string]string{},
		},
		{
			name: "backlog_item_without_status_is_cas_visible",
			script: "BEGIN; " + goalUpsert + "; UPSERT backlog_item { id: '" + gh3533BLIID +
				"', title: 'Visible mutate backlog item', description: '" + gh3533Desc + "', goal_refs: ['" + gh3533GoalID + "'] }; COMMIT;",
			header:   "[COMMITTED]",
			casIDs:   map[string]string{gh3533GoalID: objects.KindGoal, gh3533BLIID: objects.KindBacklogItem},
			draftIDs: map[string]string{},
		},
		{
			name:    "goal_too_short_title_rejected",
			script:  "BEGIN; UPSERT goal { id: '" + gh3533GoalID + "', title: 'x', description: '" + gh3533Desc + "' }; COMMIT;",
			wantErr: "too short",
			absent:  map[string]string{gh3533GoalID: objects.KindGoal},
		},
		{
			name:    "backlog_item_too_short_title_rejected",
			script:  "BEGIN; UPSERT backlog_item { id: '" + gh3533BLIID + "', title: 'x' }; COMMIT;",
			wantErr: "too short",
			absent:  map[string]string{gh3533BLIID: objects.KindBacklogItem},
		},
		{
			name: "backlog_item_without_parent_rejected",
			script: "BEGIN; UPSERT backlog_item { id: '" + gh3533BLIID + "', title: 'Orphan mutate backlog item', description: '" +
				gh3533Desc + "' }; COMMIT;",
			wantErr: "hierarchical parent",
			absent:  map[string]string{gh3533BLIID: objects.KindBacklogItem},
		},
		{
			name: "partial_persistence_names_written_objects",
			script: "BEGIN; " + goalUpsert + "; UPSERT priority_plan { id: '" + gh3533PlanID +
				"', title: 'Plan without description', priority_tier: 'P1' }; COMMIT;",
			wantErr: "not rolled back: " + gh3533GoalID,
			casIDs:  map[string]string{gh3533GoalID: objects.KindGoal},
			absent:  map[string]string{gh3533PlanID: objects.KindPriorityPlan},
		},
		{
			name:    "dry_run_rejects_too_short_title",
			script:  "BEGIN; UPSERT goal { id: '" + gh3533GoalID + "', title: 'x' }; COMMIT;",
			dryRun:  true,
			wantErr: "too short",
			absent:  map[string]string{gh3533GoalID: objects.KindGoal},
		},
		{
			name: "explicit_preliminary_status_reports_staged_drafts",
			script: "BEGIN; UPSERT goal { id: '" + gh3533GoalID + "', title: 'Draft mutate goal', description: '" +
				gh3533Desc + "', status: 'conceptual' }; COMMIT;",
			header:   "[STAGED AS DRAFTS]",
			casIDs:   map[string]string{},
			draftIDs: map[string]string{gh3533GoalID: objects.KindGoal},
		},
	}
}

// gh3533UnknownFieldCases cover a backlog_item carrying technical_debt_refs, which the
// backlog_item spec does not define; promote used to be the first gate to notice.
func gh3533UnknownFieldCases() []gh3533Case {
	script := "BEGIN; " + gh3533GoalUpsert + "; UPSERT backlog_item { id: '" + gh3533BLIID +
		"', title: 'Backlog item with debt refs', description: '" + gh3533Desc + "', goal_refs: ['" + gh3533GoalID +
		"'], technical_debt_refs: ['" + gh3533TDEID + "'] }; COMMIT;"
	want := &mutation.UnknownFieldError{Kind: objects.KindBacklogItem, Fields: []string{"technical_debt_refs"}}
	absent := map[string]string{gh3533GoalID: objects.KindGoal, gh3533BLIID: objects.KindBacklogItem}
	cases := make([]gh3533Case, 0, 2)
	for _, dryRun := range []bool{false, true} {
		cases = append(cases, gh3533Case{
			name:        "backlog_item_unknown_field_rejected/dry_run=" + strconv.FormatBool(dryRun),
			script:      script,
			dryRun:      dryRun,
			wantErr:     `field "technical_debt_refs" is not defined on resolved spec for kind backlog_item`,
			wantUnknown: want,
			absent:      absent,
		})
	}
	return cases
}

func TestMutateCmd_CommitVisibilityAndMintValidation_GH3533(t *testing.T) {
	for _, tc := range append(gh3533Cases(), gh3533UnknownFieldCases()...) {
		t.Run(tc.name, func(t *testing.T) {
			root := setupMutateTestProject(t)
			args := []string{tc.script, "--format", "table"}
			if tc.dryRun {
				args = append(args, "--dry-run")
			}
			out, err := executeMutateScript(t, "", args...)
			if tc.wantErr != "" {
				require.Error(t, err, "output: %s", out)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.NotContains(t, out, "COMMITTED")
				assertGH3533UnknownField(t, err, tc.wantUnknown)
			} else {
				require.NoError(t, err, "output: %s", out)
				assert.Contains(t, out, tc.header)
				if len(tc.draftIDs) > 0 {
					assert.NotContains(t, out, "COMMITTED")
				}
			}
			assertGH3533Planes(t, root, tc)
		})
	}
}

func TestMutateCmd_StagedDraftsNeverClaimCommitted_GH3533(t *testing.T) {
	setupMutateTestProject(t)
	script := "BEGIN; UPSERT goal { id: '" + gh3533GoalID + "', title: 'Draft mutate goal', description: '" +
		gh3533Desc + "', status: 'conceptual' }; COMMIT;"
	out, err := executeMutateScript(t, "", script, "--format", "table")
	require.NoError(t, err, "output: %s", out)
	assert.NotContains(t, out, "COMMITTED")
	assert.Contains(t, out, "staged_draft")
	assert.Contains(t, out, "object promote "+gh3533GoalID)
}

func assertGH3533UnknownField(t *testing.T, err error, want *mutation.UnknownFieldError) {
	t.Helper()
	if want == nil {
		return
	}
	var got *mutation.UnknownFieldError
	require.ErrorAs(t, err, &got)
	assert.Equal(t, want.Kind, got.Kind)
	assert.Equal(t, want.Fields, got.Fields)
}

func assertGH3533Planes(t *testing.T, root string, tc gh3533Case) {
	t.Helper()
	cmd := mutate.NewMutateCmd()
	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, proc.Close()) })
	ctx := context.Background()
	for id, kind := range tc.casIDs {
		assert.Falsef(t, fileutil.Exists(storage.ObjectDraftPlanePath(root, kind, id)), "%s must not be on the draft plane", id)
		assert.Containsf(t, listedIDs(t, ctx, proc, kind), id, "%s must be visible to object list", id)
		count, countErr := proc.Storage().Count(ctx, proc.SecurityContext(), storage.ListFilter{Kind: kind})
		require.NoError(t, countErr)
		assert.GreaterOrEqualf(t, count, 1, "%s must be counted", kind)
	}
	for id, kind := range tc.draftIDs {
		assert.Truef(t, fileutil.Exists(storage.ObjectDraftPlanePath(root, kind, id)), "%s must be on the draft plane", id)
		assert.Containsf(t, listedIDs(t, ctx, proc, kind), id, "draft %s must be listed", id)
		assert.Truef(t, listedObjectMarkedDraft(t, ctx, proc, kind, id), "draft %s must be marked draft", id)
		count, countErr := proc.Storage().Count(ctx, proc.SecurityContext(), storage.ListFilter{Kind: kind})
		require.NoError(t, countErr)
		assert.GreaterOrEqualf(t, count, 1, "draft %s must be counted", id)
	}
	for id, kind := range tc.absent {
		assert.Falsef(t, fileutil.Exists(storage.ObjectDraftPlanePath(root, kind, id)), "rejected %s must not be written as a draft", id)
		assert.NotContainsf(t, listedIDs(t, ctx, proc, kind), id, "rejected %s must not be listed", id)
	}
}

func listedIDs(t *testing.T, ctx context.Context, proc *cli.Processor, kind string) string {
	t.Helper()
	res, err := proc.Storage().List(ctx, proc.SecurityContext(), nil, storage.ListFilter{Kind: kind})
	require.NoError(t, err)
	ids := make([]string, 0, len(res.Objects))
	for _, obj := range res.Objects {
		ids = append(ids, objects.GetString(obj, objects.FieldKeyID))
	}
	return strings.Join(ids, ",")
}

func listedObjectMarkedDraft(t *testing.T, ctx context.Context, proc *cli.Processor, kind, id string) bool {
	t.Helper()
	res, err := proc.Storage().List(ctx, proc.SecurityContext(), nil, storage.ListFilter{Kind: kind})
	require.NoError(t, err)
	for _, obj := range res.Objects {
		if objects.GetString(obj, objects.FieldKeyID) != id {
			continue
		}
		return koi.GetBoolOr(obj, "draft", false)
	}
	return false
}
