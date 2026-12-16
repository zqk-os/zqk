package object

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestFormatPromoteDryRunText_SummaryAndBlockers(t *testing.T) {
	t.Parallel()

	report := PromoteDryRunReport{
		DryRun:                  true,
		Cascade:                 true,
		TargetStatus:            "planned",
		OrderedIDs:              []string{"BLI-001", "BLI-002", "PRI-001"},
		CyclesBroken:            []string{"BLI-001"},
		AffectedDependents:      []string{"EPIC-001", "PRI-001"},
		TotalObjects:            3,
		ReadyCount:              1,
		AlreadyAtTargetCount:    1,
		BlockedCount:            1,
		TotalAffectedDependents: 2,
		Steps: []PromoteDryRunStep{
			{
				Order:           1,
				ID:              "BLI-001",
				Kind:            "backlog_item",
				CurrentStatus:   "originated",
				NextStatus:      "planned",
				PlannedHops:     []string{"planned"},
				Action:          promoteDryRunActionPromote,
				Dependents:      []string{"PRI-001"},
				DependentsCount: 1,
			},
			{
				Order:           2,
				ID:              "BLI-002",
				Kind:            "backlog_item",
				CurrentStatus:   "planned",
				NextStatus:      "planned",
				Action:          promoteDryRunActionAlreadyAtTarget,
				DependentsCount: 0,
			},
			{
				Order:           3,
				ID:              "PRI-001",
				Kind:            "priority_plan",
				CurrentStatus:   "grooming",
				Action:          promoteDryRunActionBlocked,
				Blockers:        []string{"in_progress: missing required field milestone_ref"},
				FixHints:        []string{"populate required field 'milestone_ref' via 'zqk object update PRI-001 --set milestone_ref=<value>'"},
				Dependents:      []string{"EPIC-001"},
				DependentsCount: 1,
			},
		},
	}

	txt := formatPromoteDryRunText(report)
	assert.Contains(t, txt, "Promote Dry-Run Preview (no storage mutations)")
	assert.Contains(t, txt, "Target status: planned")
	assert.Contains(t, txt, "Cascade: enabled (family draft dependencies expanded)")
	assert.Contains(t, txt, "Topological order: BLI-001 -> BLI-002 -> PRI-001")
	assert.Contains(t, txt, "Cycle guard: broke cycle(s) via ontological rank at BLI-001")
	assert.Contains(t, txt, "Summary: total=3 ready=1 already_at_target=1 blocked=1 affected_dependents=2")
	assert.Contains(t, txt, "Blast radius dependents: EPIC-001, PRI-001")
	assert.Contains(t, txt, "1. [READY] BLI-001 (backlog_item): originated -> planned (dependents: 1)")
	assert.Contains(t, txt, "2. [NOOP]  BLI-002 (backlog_item): already 'planned' (dependents: 0)")
	assert.Contains(t, txt, "3. [BLOCKED] PRI-001 (priority_plan): stuck at 'grooming' (dependents: 1)")
	assert.Contains(t, txt, "in_progress: missing required field milestone_ref")
	assert.Contains(t, txt, "fix: populate required field 'milestone_ref'")
}

func TestNewPromoteCmd_HasDryRunFlag(t *testing.T) {
	t.Parallel()
	cmd := NewPromoteCmd()
	f := cmd.Flags().Lookup("dry-run")
	require.NotNil(t, f, "expected --dry-run flag on object promote command")
	assert.Equal(t, "false", f.DefValue)
}

func TestPromoteDryRun_FamilyTopologicalOrderBlastRadiusAndZeroMutation(t *testing.T) {
	_ = SetupTestEnvironment(t)

	ctx := context.Background()
	cmd := NewPromoteCmd()
	require.NoError(t, cmd.Flags().Set("dry-run", "true"))
	require.NoError(t, cmd.Flags().Set("family", "true"))
	require.NoError(t, cmd.Flags().Set("format", "json"))
	var outBuf bytes.Buffer
	ctx = pkgctx.WithCommandOutputWriter(ctx, &outBuf)
	cmd.SetOut(&outBuf)
	cmd.SetContext(ctx)

	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	secCtx := proc.SecurityContext()

	criID := "CRI-DR-FAM-001"
	reqID := "REQ-DR-FAM-001"
	bliID := "BLI-DR-FAM-001"

	seedObjs := []map[string]any{
		{
			objects.FieldKeyID:          criID,
			objects.FieldKeyKind:        objects.KindCriteria,
			objects.FieldKeyTitle:       "Dry-run Family Criteria",
			objects.FieldKeyStatus:      "conceptual",
			objects.FieldKeyCategory:    "acceptance",
			objects.FieldKeyDescription: "Acceptance criterion for topological dry-run blast-radius proof.",
		},
		{
			objects.FieldKeyID:           reqID,
			objects.FieldKeyKind:         objects.KindRequirement,
			objects.FieldKeyTitle:        "Dry-run Family Requirement",
			objects.FieldKeyStatus:       "conceptual",
			objects.FieldKeyDescription:  "Requirement referencing draft criterion for dry-run preview.",
			objects.FieldKeyPriority:     "p1",
			objects.FieldKeyCriteriaRefs: []string{criID},
		},
		{
			objects.FieldKeyID:              bliID,
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "Dry-run Family Backlog Item",
			objects.FieldKeyDescription:     "Backlog item referencing draft requirement and criterion.",
			objects.FieldKeyStatus:          "conceptual",
			objects.FieldKeyRequirementRefs: []string{reqID},
			objects.FieldKeyCriteriaRefs:    []string{criID},
		},
	}
	for _, obj := range seedObjs {
		require.NoError(t, proc.Storage().Create(ctx, secCtx, obj))
	}

	// Start from leaf BLI with --family --dry-run -f json; must expand to CRI -> REQ -> BLI.
	require.NoError(t, promoteObjectIDs(cmd, proc, []string{bliID}))

	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &report), "raw output: %s", outBuf.String())

	assert.True(t, report.DryRun)
	assert.True(t, report.Cascade)
	assert.Equal(t, []string{criID, reqID, bliID}, report.OrderedIDs)
	assert.Equal(t, 3, report.TotalObjects)
	assert.Equal(t, 3, report.ReadyCount)
	assert.Equal(t, 0, report.BlockedCount)
	require.Len(t, report.Steps, 3)

	assert.Equal(t, criID, report.Steps[0].ID)
	assert.Equal(t, "conceptual", report.Steps[0].CurrentStatus)
	assert.Equal(t, "originated", report.Steps[0].NextStatus)
	assert.Equal(t, []string{"originated"}, report.Steps[0].PlannedHops)
	assert.Equal(t, promoteDryRunActionPromote, report.Steps[0].Action)

	assert.Equal(t, reqID, report.Steps[1].ID)
	assert.Equal(t, "originated", report.Steps[1].NextStatus)

	assert.Equal(t, bliID, report.Steps[2].ID)
	assert.Equal(t, "originated", report.Steps[2].NextStatus)

	// Zero-mutation proof: all 3 objects must remain untouched on the draft plane.
	for _, id := range []string{criID, reqID, bliID} {
		obj, readErr := proc.Storage().Read(ctx, secCtx, id)
		require.NoError(t, readErr)
		assert.Equal(t, "conceptual", obj[objects.FieldKeyStatus], "dry-run must not mutate %s", id)
		assert.True(t, storage.IsDraftPlaneOnly(proc.ProjectRoot(), "", id), "dry-run must keep %s on draft plane", id)
	}
}

func TestPromoteDryRun_MissingIDAndBlockedPreconditionsShowFixHints(t *testing.T) {
	_ = SetupTestEnvironment(t)

	ctx := context.Background()
	cmd := NewPromoteCmd()
	require.NoError(t, cmd.Flags().Set("dry-run", "true"))
	require.NoError(t, cmd.Flags().Set("format", "json"))
	var outBuf bytes.Buffer
	ctx = pkgctx.WithCommandOutputWriter(ctx, &outBuf)
	cmd.SetOut(&outBuf)
	cmd.SetContext(ctx)

	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	secCtx := proc.SecurityContext()

	// Create a draft criterion + draft requirement referencing it; promoting ONLY the requirement
	// (without --family) must be blocked by cross-plane membrane validation with a --family fix hint.
	draftCriID := "CRI-DR-BLK-001"
	blockedReqID := "REQ-DR-BLK-001"
	missingID := "BLI-DR-MISSING-999"
	require.NoError(t, proc.Storage().Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:          draftCriID,
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyTitle:       "Unpromoted Draft Criterion",
		objects.FieldKeyStatus:      "conceptual",
		objects.FieldKeyCategory:    "acceptance",
		objects.FieldKeyDescription: "Draft criterion intentionally omitted from promote args.",
	}))
	require.NoError(t, proc.Storage().Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:           blockedReqID,
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyTitle:        "Blocked Requirement",
		objects.FieldKeyStatus:       "conceptual",
		objects.FieldKeyDescription:  "Requirement referencing unpromoted draft criterion.",
		objects.FieldKeyPriority:     "p1",
		objects.FieldKeyCriteriaRefs: []string{draftCriID},
	}))

	require.NoError(t, promoteObjectIDs(cmd, proc, []string{blockedReqID, missingID}))

	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &report), "raw output: %s", outBuf.String())

	assert.True(t, report.DryRun)
	assert.Equal(t, 2, report.TotalObjects)
	assert.Equal(t, 2, report.BlockedCount)
	require.Len(t, report.Steps, 2)

	for _, step := range report.Steps {
		assert.Equal(t, promoteDryRunActionBlocked, step.Action)
		assert.NotEmpty(t, step.Blockers, "expected blockers for %s", step.ID)
		assert.NotEmpty(t, step.FixHints, "expected actionable fix hints for %s", step.ID)
	}

	// Verify text format renders fix: lines and YAML format marshals cleanly.
	require.NoError(t, cmd.Flags().Set("format", "text"))
	outBuf.Reset()
	require.NoError(t, promoteObjectIDs(cmd, proc, []string{blockedReqID, missingID}))
	assert.Contains(t, outBuf.String(), "fix:")
	assert.Contains(t, outBuf.String(), "Topological order:")

	require.NoError(t, cmd.Flags().Set("format", "yaml"))
	outBuf.Reset()
	require.NoError(t, promoteObjectIDs(cmd, proc, []string{missingID}))
	assert.Contains(t, outBuf.String(), "dry_run: true")
	assert.Contains(t, outBuf.String(), "fix_hints:")

	// Confirm zero mutation on the blocked requirement.
	obj, readErr := proc.Storage().Read(ctx, secCtx, blockedReqID)
	require.NoError(t, readErr)
	assert.Equal(t, "conceptual", obj[objects.FieldKeyStatus])
}

func TestPromoteDryRun_CycleGuardReportsBrokenCycles(t *testing.T) {
	_ = SetupTestEnvironment(t)

	ctx := context.Background()
	cmd := NewPromoteCmd()
	require.NoError(t, cmd.Flags().Set("dry-run", "true"))
	require.NoError(t, cmd.Flags().Set("format", "json"))
	var outBuf bytes.Buffer
	ctx = pkgctx.WithCommandOutputWriter(ctx, &outBuf)
	cmd.SetOut(&outBuf)
	cmd.SetContext(ctx)

	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	secCtx := proc.SecurityContext()

	criID := "CRI-DR-CYC-001"
	reqID := "REQ-DR-CYC-001"
	require.NoError(t, proc.Storage().Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:                criID,
		objects.FieldKeyKind:              objects.KindCriteria,
		objects.FieldKeyTitle:             "Cycle Dry-Run Criteria",
		objects.FieldKeyStatus:            "conceptual",
		objects.FieldKeyCategory:          "acceptance",
		objects.FieldKeyDescription:       "Criteria participating in mutual reference cycle.",
		objects.FieldKeyRelatedObjectRefs: []string{reqID},
	}))
	require.NoError(t, proc.Storage().Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:           reqID,
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyTitle:        "Cycle Dry-Run Requirement",
		objects.FieldKeyStatus:       "conceptual",
		objects.FieldKeyDescription:  "Requirement participating in mutual reference cycle.",
		objects.FieldKeyPriority:     "p1",
		objects.FieldKeyCriteriaRefs: []string{criID},
	}))

	require.NoError(t, promoteObjectIDs(cmd, proc, []string{reqID, criID}))

	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &report), "raw output: %s", outBuf.String())

	assert.Equal(t, []string{criID, reqID}, report.OrderedIDs)
	assert.Equal(t, []string{criID}, report.CyclesBroken)

	// Zero mutation proof on cycled objects.
	for _, id := range []string{criID, reqID} {
		obj, readErr := proc.Storage().Read(ctx, secCtx, id)
		require.NoError(t, readErr)
		assert.Equal(t, "conceptual", obj[objects.FieldKeyStatus])
	}
}

func TestBuildPromoteFixHints_AllBranches(t *testing.T) {
	t.Parallel()

	hints := buildPromoteFixHints("REQ-100", objects.KindRequirement, "originated",
		[]string{
			"complete: qa_success verification failed: missing test",
			"originated: cross-plane reference prohibited",
			"planned: object not found",
			"active: missing required field priority",
		},
		[]validation.ValidationError{
			{Field: "criteria_refs", Rule: "required", Message: "criteria_refs is required"},
			{Field: "description", Rule: "min_length", Message: "too short"},
			{Field: "goal_refs", Rule: "membrane_check", Message: "references draft object"},
		},
	)
	joined := strings.Join(hints, "\n")
	assert.Contains(t, joined, `populate required field "criteria_refs"`)
	assert.Contains(t, joined, `update field "description"`)
	assert.Contains(t, joined, "--family")
	assert.Contains(t, joined, "system truth-sentinel --once --ids REQ-100")
	assert.Contains(t, joined, "SCH-truth-sentinel")
	assert.NotContains(t, joined, "qa verify")
	assert.Contains(t, joined, "object list")

	fallback := buildPromoteFixHints("BLI-200", objects.KindBacklogItem, "planned", []string{"custom blocker"}, nil)
	require.Len(t, fallback, 1)
	assert.Contains(t, fallback[0], "object requirements BLI-200")
}

func TestBuildPromoteFixHints_Latch1AndLatch2Hints(t *testing.T) {
	t.Parallel()

	// Latch 1 (artifacts missing) must not be shadowed even if a blocker mentions qa_success.
	latch1Hints := buildPromoteFixHints("BLI-101", objects.KindBacklogItem, "in_progress",
		[]string{
			"complete: qa_success verification failed: latch 1 failed (data existence): Missing required deliverable artifacts for BLI-101",
		},
		nil,
	)
	latch1Joined := strings.Join(latch1Hints, "\n")
	assert.Contains(t, latch1Joined, "artifacts")
	assert.Contains(t, latch1Joined, `object update BLI-101 --field 'artifacts=["path/to/deliverable"]'`)
	assert.NotContains(t, latch1Joined, "qa verify")
	assert.NotContains(t, latch1Joined, "truth-sentinel")

	// Latch 2 (QASuccess missing) names real issuance paths and scheduler jobs.
	latch2Hints := buildPromoteFixHints("BLI-102", objects.KindBacklogItem, "in_progress",
		[]string{
			"complete: QA Auditor has not issued a verified QASuccess for BLI-102",
		},
		nil,
	)
	latch2Joined := strings.Join(latch2Hints, "\n")
	assert.Contains(t, latch2Joined, "system truth-sentinel --once --ids BLI-102")
	assert.Contains(t, latch2Joined, "SCH-truth-sentinel")
	assert.Contains(t, latch2Joined, "qa.AuditorService")
	assert.NotContains(t, latch2Joined, "qa verify")
}

func TestFormatCompleteGateFailure_Latch1VsLatch2(t *testing.T) {
	t.Parallel()

	latch1Missing := formatCompleteGateFailure("BLI-301", "complete",
		errors.New("latch 1 failed (data existence): Missing required deliverable artifacts for BLI-301"))
	assert.Contains(t, latch1Missing, "artifacts")
	assert.Contains(t, latch1Missing, `object update BLI-301 --field 'artifacts=["path/to/deliverable"]'`)
	assert.NotContains(t, latch1Missing, "qa_success")
	assert.NotContains(t, latch1Missing, "qa verify")

	latch1Unreadable := formatCompleteGateFailure("BLI-302", "complete",
		errors.New("latch 1 failed (data existence): artifact file does not exist or cannot be read: pkg/foo.go"))
	assert.Contains(t, latch1Unreadable, "artifacts")
	assert.Contains(t, latch1Unreadable, "object update BLI-302 --field")
	assert.NotContains(t, latch1Unreadable, "qa_success")

	latch2Missing := formatCompleteGateFailure("BLI-303", "complete",
		errors.New("QA Auditor has not issued a verified QASuccess for BLI-303"))
	assert.Contains(t, latch2Missing, "qa_success")
	assert.Contains(t, latch2Missing, "system truth-sentinel --once --ids BLI-303")
	assert.Contains(t, latch2Missing, "SCH-truth-sentinel")
	assert.Contains(t, latch2Missing, "qa.AuditorService")
	assert.NotContains(t, latch2Missing, "qa verify")
}

func TestPromoteDryRun_AndLivePromote_CompleteLatches(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:                     "cmd.object.promote_dryrun.complete_latches",
		SeedSchemaPlane:          true,
		ForceRemoveRootOnCleanup: true,
	})
	t.Chdir(proj.Root)
	t.Setenv("ZQK_PROJECT_ROOT", proj.Root)
	t.Setenv(zqkenv.TestRoot().Name(), proj.Root)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "1")
	t.Chdir(proj.Root)

	ctx := context.Background()
	cmd := NewPromoteCmd()
	require.NoError(t, cmd.Flags().Set("dry-run", "true"))
	require.NoError(t, cmd.Flags().Set("to", "complete"))
	require.NoError(t, cmd.Flags().Set("format", "json"))
	var outBuf bytes.Buffer
	ctx = pkgctx.WithCommandOutputWriter(ctx, &outBuf)
	cmd.SetOut(&outBuf)
	cmd.SetContext(cli.WithStorageProvider(ctx, proj.FileStorage))
	cli.SetContext(cmd, cli.ContextForProjectRoot(proj.Root))

	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	secCtx := pkgctx.NewSystemSecurityContext()

	goalID := "GOAL-LATCH-001"
	reqID := "REQ-LATCH-001"
	criID := "CRI-LATCH-001"
	milID := "MIL-LATCH-001"
	priID := "PRI-LATCH-001"
	bliNoArtifacts := "BLI-LATCH-001"
	bliWithArtifacts := "BLI-LATCH-002"

	deliverableRel1 := filepath.Join("pkg", "deliverable_proof_1.txt")
	deliverableAbs1 := filepath.Join(proc.ProjectRoot(), deliverableRel1)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(deliverableAbs1)))
	require.NoError(t, fileutil.WriteStandardFile(deliverableAbs1, []byte("ok 1\n")))
	productCommit := testkit.ProductCommitMentioningBacklog(t, proc.ProjectRoot(), bliNoArtifacts, deliverableRel1)

	deliverableRel := filepath.Join("pkg", "deliverable_proof_2.txt")
	deliverableAbs := filepath.Join(proc.ProjectRoot(), deliverableRel)
	require.NoError(t, fileutil.WriteStandardFile(deliverableAbs, []byte("ok 2\n")))
	productCommitWithArt := testkit.ProductCommitMentioningBacklog(t, proc.ProjectRoot(), bliWithArtifacts, deliverableRel)

	storage.CreateCASVisible(t, proc.Storage(), ctx, secCtx, map[string]any{
		objects.FieldKeyID:     goalID,
		objects.FieldKeyKind:   objects.KindGoal,
		objects.FieldKeyTitle:  "Latch Goal",
		objects.FieldKeyStatus: objects.ObjectStatusActive,
		objects.FieldKeyTarget: "1",
		objects.FieldKeyMetric: "count",
	}, objects.ObjectStatusActive)
	storage.CreateCASVisible(t, proc.Storage(), ctx, secCtx, map[string]any{
		objects.FieldKeyID:          criID,
		objects.FieldKeyKind:        objects.KindCriteria,
		objects.FieldKeyTitle:       "Latch Criterion",
		objects.FieldKeyStatus:      objects.ObjectStatusValidated,
		objects.FieldKeyCategory:    "acceptance",
		objects.FieldKeyDescription: "Verified criterion for complete latch test.",
	}, objects.ObjectStatusValidated)
	storage.CreateCASVisible(t, proc.Storage(), ctx, secCtx, map[string]any{
		objects.FieldKeyID:           reqID,
		objects.FieldKeyKind:         objects.KindRequirement,
		objects.FieldKeyTitle:        "Latch Requirement",
		objects.FieldKeyStatus:       objects.ObjectStatusActive,
		objects.FieldKeyDescription:  "Requirement for complete latch test.",
		objects.FieldKeyPriority:     "p1",
		objects.FieldKeyGoalRefs:     []string{goalID},
		objects.FieldKeyCriteriaRefs: []string{criID},
	}, objects.ObjectStatusActive)
	storage.CreateCASVisible(t, proc.Storage(), ctx, secCtx, map[string]any{
		objects.FieldKeyID:     milID,
		objects.FieldKeyKind:   objects.KindMilestone,
		objects.FieldKeyTitle:  "Latch Milestone",
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
	}, objects.ObjectStatusInProgress)
	storage.CreateCASVisible(t, proc.Storage(), ctx, secCtx, map[string]any{
		objects.FieldKeyID:            priID,
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Latch Priority Plan",
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeyMilestoneRefs: []string{milID},
	}, objects.ObjectStatusActive)

	baseBLI := func(id, commitHash string, artifacts []string) map[string]any {
		m := map[string]any{
			objects.FieldKeyID:                       id,
			objects.FieldKeyKind:                     objects.KindBacklogItem,
			objects.FieldKeyTitle:                    "Latch BLI " + id,
			objects.FieldKeyDescription:              "Backlog item exercising complete guard hints.",
			objects.FieldKeyStatus:                   objects.ObjectStatusInProgress,
			objects.FieldKeyPriority:                 "high",
			objects.FieldKeyPriorityTier:             "P1",
			objects.FieldKeyEstimatedEffort:          "1h",
			objects.FieldKeyActualEffort:             "1h",
			objects.FieldKeyProblemStatement:         "Ensure complete guard identifies missing artifacts vs missing QASuccess.",
			objects.FieldKeyAcceptanceConsiderations: "Latch 1 and Latch 2 emit exact remediation commands.",
			objects.FieldKeyGoalRefs:                 []string{goalID},
			objects.FieldKeyRequirementRefs:          []string{reqID},
			objects.FieldKeyCriteriaRefs:             []string{criID},
			objects.FieldKeyPriorityPlanRef:          priID,
			objects.FieldKeyMilestoneRefs:            []string{milID},
			objects.FieldKeyStakeholderType:          "builder",
			objects.FieldKeyCommitHashes:             []string{commitHash},
		}
		if len(artifacts) > 0 {
			m[objects.FieldKeyArtifacts] = artifacts
		}
		return m
	}

	storage.CreateCASVisible(t, proc.Storage(), ctx, secCtx, baseBLI(bliNoArtifacts, productCommit, nil), objects.ObjectStatusInProgress)
	storage.CreateCASVisible(t, proc.Storage(), ctx, secCtx, baseBLI(bliWithArtifacts, productCommitWithArt, []string{deliverableRel}), objects.ObjectStatusInProgress)

	// 1. Dry-run Latch 1 (no artifacts) -> must name artifacts field and update command, NOT qa_success or qa verify.
	outBuf.Reset()
	require.NoError(t, promoteObjectIDs(cmd, proc, []string{bliNoArtifacts}))
	var latch1Report PromoteDryRunReport
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &latch1Report), "raw: %s", outBuf.String())
	require.Len(t, latch1Report.Steps, 1)
	assert.Equal(t, promoteDryRunActionBlocked, latch1Report.Steps[0].Action)
	latch1Blockers := strings.Join(latch1Report.Steps[0].Blockers, "\n")
	latch1Hints := strings.Join(latch1Report.Steps[0].FixHints, "\n")
	assert.Contains(t, latch1Blockers, "artifacts")
	assert.NotContains(t, latch1Blockers, "qa_success")
	assert.Contains(t, latch1Hints, "object update "+bliNoArtifacts+" --field")
	assert.Contains(t, latch1Hints, "artifacts")
	assert.NotContains(t, latch1Hints, "qa verify")
	assert.NotContains(t, latch1Hints, "truth-sentinel")

	// 2. Dry-run Latch 2 (artifacts present, no QASuccess) -> must name truth-sentinel --once --ids and scheduler IDs.
	outBuf.Reset()
	require.NoError(t, promoteObjectIDs(cmd, proc, []string{bliWithArtifacts}))
	var latch2Report PromoteDryRunReport
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &latch2Report), "raw: %s", outBuf.String())
	require.Len(t, latch2Report.Steps, 1)
	assert.Equal(t, promoteDryRunActionBlocked, latch2Report.Steps[0].Action)
	latch2Hints := strings.Join(latch2Report.Steps[0].FixHints, "\n")
	assert.Contains(t, latch2Hints, "system truth-sentinel --once --ids "+bliWithArtifacts)
	assert.Contains(t, latch2Hints, "SCH-truth-sentinel")
	assert.Contains(t, latch2Hints, "qa.AuditorService")
	assert.NotContains(t, latch2Hints, "qa verify")

	// 3. Live promote --to complete fails with Latch 1 / Latch 2 gate remediation.
	liveCmd := NewPromoteCmd()
	require.NoError(t, liveCmd.Flags().Set("to", "complete"))
	var liveOut bytes.Buffer
	liveCtx := pkgctx.WithCommandOutputWriter(context.Background(), &liveOut)
	liveCmd.SetOut(&liveOut)
	liveCmd.SetContext(cli.WithStorageProvider(liveCtx, proj.FileStorage))
	cli.SetContext(liveCmd, cli.ContextForProjectRoot(proj.Root))
	liveProc, err := cli.NewProcessor(liveCmd)
	require.NoError(t, err)

	err1 := promoteObjectIDs(liveCmd, liveProc, []string{bliNoArtifacts})
	require.Error(t, err1)
	assert.Contains(t, err1.Error(), "latch 1 failed")
	assert.Contains(t, err1.Error(), "artifacts")
	assert.Contains(t, err1.Error(), "object update "+bliNoArtifacts+" --field")
	assert.NotContains(t, err1.Error(), "qa_success")
	assert.NotContains(t, err1.Error(), "qa verify")

	err2 := promoteObjectIDs(liveCmd, liveProc, []string{bliWithArtifacts})
	require.Error(t, err2)
	assert.Contains(t, err2.Error(), "system truth-sentinel --once --ids "+bliWithArtifacts)
	assert.Contains(t, err2.Error(), "qa.AuditorService")
	assert.NotContains(t, err2.Error(), "qa verify")
}

func TestPromoteErgonomics_ASTAuditorZeroHighMediumViolations(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))

	files := []string{
		filepath.Join(repoRoot, "cmd", "zqk", "object", "promote_dryrun.go"),
		filepath.Join(repoRoot, "cmd", "zqk", "object", "promote_topo.go"),
		filepath.Join(repoRoot, "pkg", "cli", "bldr_cli_cmd_v1", "object_promote_command_builder.go"),
	}

	auditor := qa.NewASTAuditor()
	for _, f := range files {
		violations, err := auditor.AuditFile(f)
		require.NoError(t, err, "AuditFile(%s)", f)
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", f, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
