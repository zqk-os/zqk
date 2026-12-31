package object

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func seedAtomicPromotePlanFixture(t *testing.T, provider storage.ObjectStorageProvider, planID, bliID string) {
	t.Helper()
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	goalID := "GOAL-3759-" + planID
	msID := "MIL-3759-" + planID
	perID := "PER-3759-" + planID

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            goalID,
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Atomic Promote Test Goal",
		objects.FieldKeyDescription:   "Goal anchoring atomic promote regression test.",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyTarget:        "100",
		objects.FieldKeyMetric:        "percent",
	}, objects.ObjectStatusActive)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            msID,
		objects.FieldKeyKind:          objects.KindMilestone,
		objects.FieldKeyTitle:         "Atomic Promote Test Milestone",
		objects.FieldKeyDescription:   "Milestone anchoring atomic promote regression test.",
		objects.FieldKeyStatus:        objects.ObjectStatusInProgress,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyGoalRefs:      []any{goalID},
		objects.FieldKeyTargetDate:    "2099-12-31",
	}, objects.ObjectStatusInProgress)

	askID := "ASK-3759-" + planID
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            askID,
		objects.FieldKeyKind:          objects.KindAgentSkill,
		objects.FieldKeyTitle:         "Atomic Promote Test Skill",
		objects.FieldKeyDescription:   "Agent skill anchoring test persona.",
		objects.FieldKeyStatus:        objects.ObjectStatusApproved,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusApproved)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:             perID,
		objects.FieldKeyKind:           objects.KindPersona,
		objects.FieldKeyTitle:          "Atomic Promote Test Persona",
		objects.FieldKeyDescription:    "Persona anchoring active priority plan.",
		objects.FieldKeyStatus:         objects.ObjectStatusApproved,
		objects.FieldKeySchemaVersion:  objects.DefaultSchemaVersion,
		"role":                         "engineer",
		objects.FieldKeyAgentSkillRefs: []any{askID},
	}, objects.ObjectStatusApproved)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            planID,
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Atomic Promote Test Plan",
		objects.FieldKeyDescription:   "Priority plan in active status with planned child BLI.",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		objects.FieldKeyActiveOrder:   5,
		objects.FieldKeyMilestoneRef:  msID,
		objects.FieldKeyPersonaRefs:   []any{perID},
	}, objects.ObjectStatusActive)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:                       bliID,
		objects.FieldKeyKind:                     objects.KindBacklogItem,
		objects.FieldKeyTitle:                    "Atomic Promote Test BLI",
		objects.FieldKeyDescription:              "Planned backlog item blocking plan completion.",
		objects.FieldKeyStatus:                   objects.ObjectStatusPlanned,
		objects.FieldKeySchemaVersion:            objects.DefaultSchemaVersion,
		objects.FieldKeyPriority:                 "high",
		objects.FieldKeyPriorityPlanRef:          planID,
		objects.FieldKeyMilestoneRef:             msID,
		objects.FieldKeyProblemStatement:         "Ensure promote --to is atomic across multi-hop transitions.",
		objects.FieldKeyAcceptanceConsiderations: "Must not leave intermediate status when target is unreachable.",
	}, objects.ObjectStatusPlanned)
}

func setupAtomicPromoteTestFixture(t *testing.T, suffix string) (string, storage.ObjectStorageProvider, string, string) {
	t.Helper()
	tempDir, provider := setupRequirementsTestStorage(t)
	planID := "PRI-3759-" + suffix
	bliID := "BLI-3759-" + suffix
	seedAtomicPromotePlanFixture(t, provider, planID, bliID)
	return tempDir, provider, planID, bliID
}

func TestObjectPromoteTo_AtomicNoPartialMutationAndParkGuidance_GH3759(t *testing.T) {
	tempDir, provider, planID, bliID := setupAtomicPromoteTestFixture(t, "ATOMIC")

	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. `promote <plan> --to complete` must fail because child BLI is planned (not terminal),
	//    and MUST NOT leave the plan in intermediate `in_progress` or clear `active_order`.
	outComp, errComp := executeObjectCommand(t, tempDir, provider, "promote", planID, "--to", objects.ObjectStatusComplete)
	require.Error(t, errComp, "expected promote --to complete to fail when child BLI is planned; output=%s", outComp)

	planObj, err := provider.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusActive, objects.GetString(planObj, objects.FieldKeyStatus),
		"failed promote --to complete must leave plan at active, not in_progress")
	assert.Equal(t, 5, planObj[objects.FieldKeyActiveOrder],
		"failed promote --to complete must preserve active_order")

	// 2. `promote <plan> --to archived` from non-terminal `active` must fail, guide to `zqk object park`,
	//    and leave `active` + `active_order` untouched.
	outArch, errArch := executeObjectCommand(t, tempDir, provider, "promote", planID, "--to", objects.ObjectStatusArchived)
	require.Error(t, errArch, "expected promote --to archived from active to fail; output=%s", outArch)
	archMsg := errArch.Error() + "\n" + outArch
	assert.Contains(t, archMsg, "park")
	assert.Contains(t, archMsg, "--to archived")

	planObj, err = provider.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusActive, objects.GetString(planObj, objects.FieldKeyStatus),
		"failed promote --to archived must leave plan at active")
	assert.Equal(t, 5, planObj[objects.FieldKeyActiveOrder])

	// 3. `promote <bli> --to complete` must not leave BLI in `testing` or `in_progress` when complete fails.
	outBLI, errBLI := executeObjectCommand(t, tempDir, provider, "promote", bliID, "--to", objects.ObjectStatusComplete)
	require.Error(t, errBLI, "expected promote --to complete on unverified BLI to fail; output=%s", outBLI)

	bliObj, err := provider.Read(ctx, secCtx, bliID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusPlanned, objects.GetString(bliObj, objects.FieldKeyStatus),
		"failed promote --to complete must leave BLI at planned, not testing or in_progress")

	// 4. `promote <bli> --to deferred` and `--to roadmap` must fail and guide to `zqk object park`.
	for _, parkStatus := range []string{objects.ObjectStatusDeferred, objects.ObjectStatusRoadmap} {
		outPark, errPark := executeObjectCommand(t, tempDir, provider, "promote", bliID, "--to", parkStatus)
		require.Error(t, errPark, "expected promote --to %s to fail; output=%s", parkStatus, outPark)
		msg := errPark.Error() + "\n" + outPark
		assert.Contains(t, msg, "park")
		assert.Contains(t, msg, "--to "+parkStatus)

		bliObj, err = provider.Read(ctx, secCtx, bliID)
		require.NoError(t, err)
		assert.Equal(t, objects.ObjectStatusPlanned, objects.GetString(bliObj, objects.FieldKeyStatus))
	}
}

func TestApplyAtomicPromoteHops_RollbackOnMidFlightFailure_GH3759(t *testing.T) {
	tempDir, provider, planID, _ := setupAtomicPromoteTestFixture(t, "ROLLBACK")

	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	planObj, err := provider.Read(ctx, secCtx, planID)
	require.NoError(t, err)

	env, err := initObjectTransitionEnv(ctx, tempDir)
	require.NoError(t, err)
	lc, err := env.lifecycleLoader.LoadLifecycle(objects.KindPriorityPlan)
	require.NoError(t, err)

	cmd := NewPromoteCmd()
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	setTestCLIContext(t, cmd, tempDir, provider)
	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, proc.Close())
	})
	tc := &transitionContext{
		ctx:          ctx,
		secCtx:       secCtx,
		env:          env,
		flushTracker: newFlushKindTracker(1),
	}
	target := &loadedLifecycleTarget{
		id:            planID,
		current:       planObj,
		kind:          objects.KindPriorityPlan,
		currentStatus: objects.ObjectStatusActive,
		lifecycle:     lc,
	}

	// Hop 1 (active -> in_progress) succeeds and clears active_order;
	// Hop 2 (in_progress -> complete) fails because child BLI is still planned.
	// applyAtomicPromoteHops must roll back to `active` and restore `active_order`.
	hops := []atomicPromoteHop{
		{
			from:        objects.ObjectStatusActive,
			to:          objects.ObjectStatusInProgress,
			clearFields: objects.TransitionClearFields(lc, objects.ObjectStatusActive, objects.ObjectStatusInProgress),
		},
		{
			from: objects.ObjectStatusInProgress,
			to:   objects.ObjectStatusComplete,
		},
	}
	snapshot := captureAtomicPromoteSnapshot(planObj, objects.ObjectStatusActive, hops)

	applyErr := applyAtomicPromoteHops(cmd, proc, tc, target, objects.ObjectStatusComplete, hops, snapshot)
	require.Error(t, applyErr)
	assert.Contains(t, applyErr.Error(), "rolled back to 'active'")

	after, err := provider.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusActive, objects.GetString(after, objects.FieldKeyStatus))
	assert.Equal(t, 5, after[objects.FieldKeyActiveOrder], "rollback must restore cleared active_order")
}

func TestObjectDemote_AuditedTransitionReversalAndReverseFlag_GH3759(t *testing.T) {
	tempDir, provider, planID, _ := setupAtomicPromoteTestFixture(t, "REV")

	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	// Move plan to `in_progress` (check-valve state with no normal downward demote edge).
	require.NoError(t, provider.Update(ctx, secCtx, planID, map[string]any{
		objects.FieldKeyStatus:      objects.ObjectStatusInProgress,
		objects.FieldKeyActiveOrder: storage.FieldUnset,
	}))

	// 1. Bare demote and demote --to active WITHOUT --reason must fail closed.
	outBare, errBare := executeObjectCommand(t, tempDir, provider, "demote", planID)
	require.Error(t, errBare, "bare demote from in_progress must fail; output=%s", outBare)

	outNoReason, errNoReason := executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", objects.ObjectStatusActive)
	require.Error(t, errNoReason, "demote --to active without --reason must fail; output=%s", outNoReason)
	assert.Contains(t, errNoReason.Error()+"\n"+outNoReason, "--reason")

	// 2. --reverse without --reason must fail closed; --reverse + --to must fail closed.
	outRevNoReason, errRevNoReason := executeObjectCommand(t, tempDir, provider, "demote", planID, "--reverse")
	require.Error(t, errRevNoReason, "demote --reverse without --reason must fail; output=%s", outRevNoReason)
	assert.Contains(t, errRevNoReason.Error()+"\n"+outRevNoReason, "--reason")

	outConflict, errConflict := executeObjectCommand(t, tempDir, provider, "demote", planID, "--reverse", "--to", objects.ObjectStatusActive, "--reason", "conflict")
	require.Error(t, errConflict, "demote --reverse --to must fail; output=%s", outConflict)
	assert.Contains(t, errConflict.Error()+"\n"+outConflict, "cannot be combined")

	// 3. --reverse --dry-run --reason previews in_progress -> active without mutating storage.
	outDry, errDry := executeObjectCommand(t, tempDir, provider, "demote", planID, "--reverse", "--dry-run", "--reason", "accidental promote")
	require.NoError(t, errDry, "demote --reverse --dry-run failed: %s", outDry)
	assert.Contains(t, outDry, "in_progress -> active")

	planObj, err := provider.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusInProgress, objects.GetString(planObj, objects.FieldKeyStatus))

	// 4. --reverse --reason reverses in_progress -> active with audit trail.
	reasonText := "Reversing accidental promote from active to in_progress (#3759)"
	outRev, errRev := executeObjectCommand(t, tempDir, provider, "demote", planID, "--reverse", "--reason", reasonText)
	require.NoError(t, errRev, "demote --reverse --reason failed: %s", outRev)
	assert.True(t, strings.Contains(outRev, "active") && strings.Contains(outRev, reasonText), "output=%s", outRev)

	planObj, err = provider.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusActive, objects.GetString(planObj, objects.FieldKeyStatus))

	// 5. Explicit --to active --reason also works from in_progress.
	require.NoError(t, provider.Update(ctx, secCtx, planID, map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
	}))
	outToReason, errToReason := executeObjectCommand(t, tempDir, provider, "demote", planID, "--to", objects.ObjectStatusActive, "--reason", reasonText)
	require.NoError(t, errToReason, "demote --to active --reason failed: %s", outToReason)

	planObj, err = provider.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusActive, objects.GetString(planObj, objects.FieldKeyStatus))
}
