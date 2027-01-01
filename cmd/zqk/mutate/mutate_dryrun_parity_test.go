package mutate_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/mutate"
	"github.com/zqk-os/zqk/cmd/zqk/object"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
)

func assertDryRunRejected(t *testing.T, args []string, msg string) (string, error) {
	t.Helper()
	dryOut, dryErr := executeMutateScript(t, "", args...)
	require.Error(t, dryErr, "%s; out=%s", msg, dryOut)
	assert.NotContains(t, dryOut, "dry_run_validated", "dry-run must never report dry_run_validated on rejected write")
	assert.NotContains(t, dryOut, "DRY-RUN VALIDATED", "dry-run must never report DRY-RUN VALIDATED on rejected write")
	return dryOut, dryErr
}

func newMutateTestProcessor(t *testing.T) *cli.Processor {
	t.Helper()
	cmd := mutate.NewMutateCmd()
	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	return proc
}

func TestMutateCmd_DryRunCommitParity_NegativeBoundary(t *testing.T) {
	cases := []struct {
		name          string
		script        string
		dryRunFlag    bool
		wantErrSubstr string
		absentGoalID  string
		absentPlanID  string
		absentBLIID   string
	}{
		{
			name:          "create_priority_plan_missing_required_description",
			script:        "BEGIN; UPSERT priority_plan { id: '" + gh3533PlanID + "', title: 'Plan without description', priority_tier: 'P1' }; COMMIT;",
			dryRunFlag:    true,
			wantErrSubstr: "description",
			absentPlanID:  gh3533PlanID,
		},
		{
			name:          "zql_isolation_dry_run_rejects_missing_description",
			script:        "BEGIN TRANSACTION ISOLATION LEVEL dry_run; UPSERT priority_plan { id: '" + gh3533PlanID + "', title: 'Plan without description', priority_tier: 'P1' }; COMMIT;",
			dryRunFlag:    false,
			wantErrSubstr: "description",
			absentPlanID:  gh3533PlanID,
		},
		{
			name: "create_backlog_item_dangling_criteria_ref",
			script: "BEGIN; " + gh3533GoalUpsert + "; UPSERT backlog_item { id: '" + gh3533BLIID +
				"', title: 'BLI with dangling criteria', description: '" + gh3533Desc +
				"', goal_refs: ['" + gh3533GoalID + "'], criteria_refs: ['CRIT-9999999999999999999-deadbeef'] }; COMMIT;",
			dryRunFlag:    true,
			wantErrSubstr: "not found",
			absentGoalID:  gh3533GoalID,
			absentBLIID:   gh3533BLIID,
		},
		{
			name:          "create_workstream_missing_owner_ref",
			script:        "BEGIN; UPSERT workstream { title: 'Workstream without owner', description: '" + gh3533Desc + "' }; COMMIT;",
			dryRunFlag:    true,
			wantErrSubstr: "owner_ref",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setupMutateTestProject(t)

			args := []string{tc.script, "-f", "json"}
			if tc.dryRunFlag {
				args = append(args, "--dry-run")
			}
			_, dryErr := assertDryRunRejected(t, args, "dry-run must fail when commit-time storage validation rejects")
			assert.Contains(t, strings.ToLower(dryErr.Error()), strings.ToLower(tc.wantErrSubstr))

			// Verify nothing was written to storage in dry-run (before running commit mode).
			proc := newMutateTestProcessor(t)
			ctx := context.Background()
			if tc.absentGoalID != "" {
				_, readErr := proc.Storage().Read(ctx, proc.SecurityContext(), tc.absentGoalID)
				assert.Error(t, readErr, "dry-run must not write goal %s", tc.absentGoalID)
			}
			if tc.absentPlanID != "" {
				_, readErr := proc.Storage().Read(ctx, proc.SecurityContext(), tc.absentPlanID)
				assert.Error(t, readErr, "dry-run must not write plan %s", tc.absentPlanID)
			}
			if tc.absentBLIID != "" {
				_, readErr := proc.Storage().Read(ctx, proc.SecurityContext(), tc.absentBLIID)
				assert.Error(t, readErr, "dry-run must not write bli %s", tc.absentBLIID)
			}
			assert.NoError(t, proc.Close())

			// Commit mode must also reject the exact same script.
			commitOut, commitErr := executeMutateScript(t, "", tc.script, "-f", "json")
			require.Error(t, commitErr, "commit mode must reject; out=%s", commitOut)
		})
	}
}

func TestMutateCmd_DryRunLifecyclePreconditionParityWithPromoteDryRun(t *testing.T) {
	setupMutateTestProject(t)

	const (
		goalID = "GOAL-1798323767000000000-p340a001"
		reqID  = "REQ-1798323767000000000-p340b001"
		critID = "CRIT-1798323767000000000-p340c001"
		bliID  = "BLI-1798323767000000000-p340d001"
	)

	seedScript := `BEGIN;
		UPSERT goal { id: '` + goalID + `', title: 'Parity Goal', description: '` + gh3533Desc + `' };
		UPSERT requirement { id: '` + reqID + `', title: 'Parity Requirement', description: '` + gh3533Desc + `', goal_refs: ['` + goalID + `'] };
		UPSERT criteria { id: '` + critID + `', title: 'Parity Criteria', description: '` + gh3533Desc + `', category: 'functional', verification_method: 'unit_test', requirement_refs: ['` + reqID + `'], status: 'originated' };
		UPSERT backlog_item { id: '` + bliID + `', title: 'Parity BLI', description: '` + gh3533Desc + `', requirement_refs: ['` + reqID + `'], criteria_refs: ['` + critID + `'], status: 'in_progress' };
	COMMIT;`
	seedOut, seedErr := executeMutateScript(t, "", seedScript, "-f", "json")
	require.NoError(t, seedErr, "seed failed: %s", seedOut)

	// 1. Run `zqk object promote <bliID> --to complete --dry-run -f json` to capture its lifecycle precondition blockers.
	promoteCmd := object.NewPromoteCmd()
	promoteCmd.SetArgs([]string{bliID, "--to", objects.ObjectStatusComplete, "--dry-run", "-f", "json"})
	origStdout := os.Stdout
	rPipe, wPipe, pipeErr := os.Pipe()
	require.NoError(t, pipeErr)
	os.Stdout = wPipe
	execErr := promoteCmd.Execute()
	require.NoError(t, wPipe.Close())
	os.Stdout = origStdout
	promoteBytes, readPipeErr := io.ReadAll(rPipe)
	require.NoError(t, rPipe.Close())
	require.NoError(t, readPipeErr)
	if execErr != nil {
		t.Logf("promote --dry-run returned error alongside JSON report: %v", execErr)
	}

	var promoteReport object.PromoteDryRunReport
	require.NoError(t, json.Unmarshal(promoteBytes, &promoteReport), "promote dry-run output: %s", string(promoteBytes))
	require.Equal(t, 0, promoteReport.ReadyCount, "promote --dry-run must report 0 ready when criteria is originated")
	require.Equal(t, 1, promoteReport.BlockedCount, "promote --dry-run must report 1 blocked when criteria is originated")
	require.NotEmpty(t, promoteReport.Steps)
	require.NotEmpty(t, promoteReport.Steps[0].Blockers, "promote --dry-run must report lifecycle precondition blockers")

	// 2. Run `zqk mutate --dry-run` attempting the same transition to complete.
	promoteScript := "BEGIN; UPSERT backlog_item { id: '" + bliID + "', status: 'complete' }; COMMIT;"
	_, dryErr := assertDryRunRejected(t, []string{promoteScript, "--dry-run", "-f", "json"}, "mutate --dry-run must reject blocked lifecycle transition")
	assert.Contains(t, dryErr.Error(), "criteria", "mutate --dry-run must report the criteria precondition blocker (promote blockers: %v)", promoteReport.Steps[0].Blockers)

	// 3. Verify commit mode also fails and storage status remains in_progress.
	_, commitErr := executeMutateScript(t, "", promoteScript, "-f", "json")
	require.Error(t, commitErr)

	proc := newMutateTestProcessor(t)
	t.Cleanup(func() { assert.NoError(t, proc.Close()) })
	obj, err := proc.Storage().Read(context.Background(), proc.SecurityContext(), bliID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusInProgress, objects.GetString(obj, objects.FieldKeyStatus))
}

func TestMutateCmd_DryRunMultiStatementOverlayParity(t *testing.T) {
	setupMutateTestProject(t)

	script := `BEGIN;
		LET $g = UPSERT goal { title: 'Overlay Goal', description: '` + gh3533Desc + `' };
		UPSERT backlog_item { title: 'Overlay BLI', description: '` + gh3533Desc + `', goal_refs: [$g.id] };
	COMMIT;`

	dryOut, dryErr := executeMutateScript(t, "", script, "--dry-run", "-f", "json")
	require.NoError(t, dryErr, "multi-statement dry-run should succeed: %s", dryOut)
	assert.Contains(t, dryOut, "dry_run_validated")

	commitOut, commitErr := executeMutateScript(t, "", script, "-f", "json")
	require.NoError(t, commitErr, "multi-statement commit should succeed: %s", commitOut)
	assert.Contains(t, commitOut, `"committed": true`)
}

func TestMutateCmd_DryRunPriorityPlanActivePreconditionParity(t *testing.T) {
	setupMutateTestProject(t)

	const planID = "PRI-1798323767000000000-p385a001"

	seedScript := "BEGIN; UPSERT priority_plan { id: '" + planID + "', title: 'Plan 385 Precondition Check', description: '" + gh3533Desc + "', status: 'conceptual' }; COMMIT;"
	seedOut, seedErr := executeMutateScript(t, "", seedScript, "-f", "json")
	require.NoError(t, seedErr, "seed failed: %s", seedOut)

	promoteScript := "BEGIN; UPSERT priority_plan { id: '" + planID + "', status: 'active' }; COMMIT;"
	_, dryErr := assertDryRunRejected(t, []string{promoteScript, "--dry-run", "-f", "json"}, "mutate --dry-run must reject priority_plan -> active without preconditions")
	assert.NotEmpty(t, dryErr.Error())

	_, commitErr := executeMutateScript(t, "", promoteScript, "-f", "json")
	require.Error(t, commitErr, "commit mode must also reject priority_plan -> active without preconditions")

	proc := newMutateTestProcessor(t)
	t.Cleanup(func() { assert.NoError(t, proc.Close()) })
	obj, err := proc.Storage().Read(context.Background(), proc.SecurityContext(), planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusConceptual, objects.GetString(obj, objects.FieldKeyStatus))
}

func TestMutateCmd_MintedIDsMatchRegistryForDivergentKinds(t *testing.T) {
	setupMutateTestProject(t)

	cases := []struct {
		kind   string
		prefix string
		extra  string
	}{
		{kind: "technical_debt", prefix: "TDE-", extra: ", debt_type: 'maintainability', impact_assessment: 'low', status: 'conceptual'"},
		{kind: "milestone", prefix: "MIL-"},
		{kind: "risk_blocker", prefix: "RIS-"},
		{kind: "workstream", prefix: "WS-", extra: ", status: 'conceptual'"},
		{kind: "roadmap", prefix: "ROAD-"},
	}

	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			script := "BEGIN; UPSERT " + tc.kind + " { title: 'Registry ID Check for " + tc.kind + "', description: '" + gh3533Desc + "'" + tc.extra + " }; COMMIT;"
			out, err := executeMutateScript(t, "", script, "--dry-run", "-f", "json")
			require.NoError(t, err, "dry-run failed for %s: %s", tc.kind, out)
			assert.Contains(t, out, tc.prefix, "expected minted ID with prefix %s in %s", tc.prefix, out)
		})
	}
}
