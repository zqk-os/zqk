package mutate_test

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/object"
	"github.com/zqk-os/zqk/pkg/mutation"
	"github.com/zqk-os/zqk/pkg/objects"
)

func runObjectCmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := object.NewObjectCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestMutateCLI_RelatedObjectRefs_And_AppendRemove(t *testing.T) {
	_ = setupMutateTestProject(t)

	// 1. Seed goal + priority_plan with related_object_refs via ZQL UPSERT
	seedScript := `
		BEGIN;
		UPSERT goal {
			id: "` + gh3533GoalID + `",
			title: "Goal for ZQL Convenience",
			description: "` + gh3533Desc + `"
		};
		UPSERT priority_plan {
			id: "` + gh3533PlanID + `",
			title: "Plan for ZQL Convenience",
			description: "` + gh3533Desc + `",
			related_object_refs: ["` + gh3533GoalID + `"]
		};
		COMMIT;
	`
	out, err := executeMutateScript(t, "", seedScript, "-f", "json")
	require.NoError(t, err, "out=%s", out)

	// 2. Create a second goal and append it to related_object_refs via ZQL APPEND
	goal2 := "GOAL-1798323766000000000-a3533a02"
	appendScript := `
		BEGIN;
		UPSERT goal {
			id: "` + goal2 + `",
			title: "Second Goal for Append",
			description: "` + gh3533Desc + `"
		};
		APPEND priority_plan ID "` + gh3533PlanID + `" {
			related_object_refs: ["` + goal2 + `"]
		};
		COMMIT;
	`
	out, err = executeMutateScript(t, "", appendScript, "-f", "json")
	require.NoError(t, err, "out=%s", out)

	proc := newMutateTestProcessor(t)
	planObj, err := proc.Storage().Read(context.Background(), proc.SecurityContext(), gh3533PlanID)
	require.NoError(t, err)
	require.Equal(t, []any{gh3533GoalID, goal2}, planObj[objects.FieldKeyRelatedObjectRefs])

	// 3. Remove the first goal via ZQL REMOVE (idempotent)
	removeScript := `
		BEGIN;
		REMOVE priority_plan ID "` + gh3533PlanID + `" {
			related_object_refs: ["` + gh3533GoalID + `"]
		};
		COMMIT;
	`
	out, err = executeMutateScript(t, "", removeScript, "-f", "json")
	require.NoError(t, err, "out=%s", out)

	planObj, err = proc.Storage().Read(context.Background(), proc.SecurityContext(), gh3533PlanID)
	require.NoError(t, err)
	require.Equal(t, []any{goal2}, planObj[objects.FieldKeyRelatedObjectRefs])
}

func TestMutateCLI_MatchWhereSet_DryRunAndCommit(t *testing.T) {
	_ = setupMutateTestProject(t)

	bli2 := "BLI-1798323766000000000-a3533b02"
	seedScript := `
		BEGIN;
		UPSERT goal {
			id: "` + gh3533GoalID + `",
			title: "Goal for Match Set",
			description: "` + gh3533Desc + `"
		};
		UPSERT backlog_item {
			id: "` + gh3533BLIID + `",
			title: "First Match BLI",
			description: "` + gh3533Desc + `",
			priority_tier: "P2",
			goal_refs: ["` + gh3533GoalID + `"]
		};
		UPSERT backlog_item {
			id: "` + bli2 + `",
			title: "Second Match BLI",
			description: "` + gh3533Desc + `",
			priority_tier: "P2",
			goal_refs: ["` + gh3533GoalID + `"]
		};
		COMMIT;
	`
	out, err := executeMutateScript(t, "", seedScript)
	require.NoError(t, err, "out=%s", out)

	// Dry-run produces per-target receipts without mutating storage
	matchScript := `BEGIN; MATCH (b:backlog_item) WHERE b.priority_tier = "P2" SET { priority_tier: "P1" }; COMMIT;`
	dryOut, err := executeMutateScript(t, "", matchScript, "--dry-run", "-f", "json")
	require.NoError(t, err, "dryOut=%s", dryOut)

	var dryReceipt mutation.ZQLExecutionReceipt
	require.NoError(t, json.Unmarshal([]byte(dryOut), &dryReceipt))
	require.Len(t, dryReceipt.Receipts, 2)
	for _, r := range dryReceipt.Receipts {
		require.Equal(t, mutation.ReceiptStatusDryRunValidated, r.Status)
	}

	// Commit mutates both targets in storage
	commitOut, err := executeMutateScript(t, "", matchScript, "-f", "json")
	require.NoError(t, err, "commitOut=%s", commitOut)

	proc := newMutateTestProcessor(t)
	for _, id := range []string{gh3533BLIID, bli2} {
		obj, rErr := proc.Storage().Read(context.Background(), proc.SecurityContext(), id)
		require.NoError(t, rErr)
		require.Equal(t, "P1", obj["priority_tier"])
	}
}

func TestMutateCLI_Promote_MatchesObjectPromoteDryRun(t *testing.T) {
	_ = setupMutateTestProject(t)

	// Seed a goal in 'proposed' (draft plane) and promote to 'active' via ZQL PROMOTE
	seedScript := `
		BEGIN;
		UPSERT goal {
			id: "` + gh3533GoalID + `",
			title: "Goal for Promote Parity",
			description: "` + gh3533Desc + `",
			status: "proposed"
		};
		COMMIT;
	`
	out, err := executeMutateScript(t, "", seedScript)
	require.NoError(t, err, "out=%s", out)

	// Compare against `zqk object promote --to active --dry-run`
	objDryOut, objDryErr := runObjectCmd(t, "promote", gh3533GoalID, "--to", "active", "--dry-run", "--format", "json")
	require.NoError(t, objDryErr, "objDryOut=%s", objDryOut)

	zqlDryOut, zqlDryErr := executeMutateScript(t, "", `BEGIN; PROMOTE "`+gh3533GoalID+`" TO active; COMMIT;`, "--dry-run", "-f", "json")
	require.NoError(t, zqlDryErr, "zqlDryOut=%s", zqlDryOut)

	var dryReceipt mutation.ZQLExecutionReceipt
	require.NoError(t, json.Unmarshal([]byte(zqlDryOut), &dryReceipt))
	require.NotEmpty(t, dryReceipt.Receipts)
	require.Equal(t, mutation.ReceiptStatusDryRunValidated, dryReceipt.Receipts[0].Status)

	// Commit PROMOTE and verify storage status updated
	zqlCommitOut, zqlCommitErr := executeMutateScript(t, "", `BEGIN; PROMOTE "`+gh3533GoalID+`" TO active; COMMIT;`, "-f", "json")
	require.NoError(t, zqlCommitErr, "zqlCommitOut=%s", zqlCommitOut)

	proc := newMutateTestProcessor(t)
	goalObj, err := proc.Storage().Read(context.Background(), proc.SecurityContext(), gh3533GoalID)
	require.NoError(t, err)
	require.Equal(t, "active", goalObj[objects.FieldKeyStatus])

	// Blocked multi-hop promotion on backlog_item: compare blocker reporting against `zqk object promote --dry-run`
	bliOut, bliErr := executeMutateScript(t, "", `
		BEGIN;
		UPSERT backlog_item {
			id: "`+gh3533BLIID+`",
			title: "Blocked Promote BLI",
			description: "`+gh3533Desc+`",
			status: "originated",
			goal_refs: ["`+gh3533GoalID+`"]
		};
		COMMIT;
	`)
	require.NoError(t, bliErr, "bliOut=%s", bliOut)

	_, _ = runObjectCmd(t, "promote", gh3533BLIID, "--to", "complete", "--dry-run", "--format", "json")
	zqlBlockOut, zqlBlockErr := executeMutateScript(t, "", `BEGIN; PROMOTE "`+gh3533BLIID+`" TO complete; COMMIT;`, "--dry-run", "-f", "json")
	require.Error(t, zqlBlockErr, "zqlBlockOut=%s", zqlBlockOut)
	require.Contains(t, zqlBlockErr.Error(), "Precondition not met")
}
