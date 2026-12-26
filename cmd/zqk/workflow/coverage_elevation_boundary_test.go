package workflow

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentprompt"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scenario"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vds"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type workflowFailingStorage struct {
	storage.ObjectStorageProvider
	createFailAt int
	createCalls  int
	updateErr    error
	countErr     error
	bothNeighErr error
	dirNeighbors map[string][]map[string]any
}

func (s *workflowFailingStorage) Create(ctx context.Context, sec *pkgctx.SecurityContext, obj map[string]any) error {
	s.createCalls++
	if s.createFailAt > 0 && s.createCalls == s.createFailAt {
		return errors.New("simulated create failure")
	}
	if s.ObjectStorageProvider != nil {
		return s.ObjectStorageProvider.Create(ctx, sec, obj)
	}
	return nil
}

func (s *workflowFailingStorage) Update(ctx context.Context, sec *pkgctx.SecurityContext, id string, data map[string]any) error {
	if s.updateErr != nil {
		return s.updateErr
	}
	if s.ObjectStorageProvider != nil {
		return s.ObjectStorageProvider.Update(ctx, sec, id, data)
	}
	return nil
}

func (s *workflowFailingStorage) Count(ctx context.Context, sec *pkgctx.SecurityContext, filter storage.ListFilter) (int, error) {
	if s.countErr != nil {
		return 0, s.countErr
	}
	if s.ObjectStorageProvider != nil {
		return s.ObjectStorageProvider.Count(ctx, sec, filter)
	}
	return 0, nil
}

func (s *workflowFailingStorage) GetNeighbors(ctx context.Context, sec *pkgctx.SecurityContext, id, dir string) ([]map[string]any, error) {
	if dir == "both" && s.bothNeighErr != nil {
		return nil, s.bothNeighErr
	}
	if s.dirNeighbors != nil {
		if items, ok := s.dirNeighbors[id+":"+dir]; ok {
			return items, nil
		}
	}
	if s.ObjectStorageProvider != nil {
		return s.ObjectStorageProvider.GetNeighbors(ctx, sec, id, dir)
	}
	return nil, nil
}

func enterUnrootedWorkflowDir(t *testing.T) {
	t.Helper()
	unrootedWorktree := filepath.Join(t.TempDir(), paths.ProjectDataDir, "worktrees", "isolated-no-root")
	t.Setenv(zqkenv.ProjectRoot().Name(), unrootedWorktree)
	t.Setenv(zqkenv.TestRoot().Name(), "")
}

func TestWhatsNext_ResolveLiteActiveTaskAndMeasureBoundaries(t *testing.T) {
	t.Parallel()

	// resolveLiteActiveTask: nil/empty, match by AccountID, match by personaID, no match.
	assert.Nil(t, resolveLiteActiveTask(nil, nil, nil))
	lite := &whatsnext.WhatsNextLitePayload{
		ActiveTasksByAssignee: map[string]*whatsnext.ActiveTaskNode{
			"ACC-ALICE":  {ID: "ATK-1", Status: "in_progress", Title: "Alice task"},
			"PER-WORKER": {ID: "ATK-2", Status: "proposed", Title: "Worker task"},
		},
	}
	gotAcc := resolveLiteActiveTask(lite, &pkgctx.SecurityContext{AccountID: "ACC-ALICE"}, nil)
	require.NotNil(t, gotAcc)
	assert.Equal(t, "ATK-1", gotAcc[objects.FieldKeyID])

	gotPer := resolveLiteActiveTask(lite, &pkgctx.SecurityContext{AccountID: "ACC-OTHER"}, []string{"PER-MISS", "PER-WORKER"})
	require.NotNil(t, gotPer)
	assert.Equal(t, "ATK-2", gotPer[objects.FieldKeyID])

	assert.Nil(t, resolveLiteActiveTask(lite, &pkgctx.SecurityContext{AccountID: "ACC-NONE"}, []string{"PER-NONE"}))

	// applyLiteMeasureState: explicit cvsID invokes measure, non-empty sessions hits zero-cost skip.
	outExplicit := whatsNextOut{}
	applyLiteMeasureState(t.TempDir(), "CVS-MISSING-1", false, &outExplicit)
	require.NotNil(t, outExplicit.MeasureSessionID)
	assert.Equal(t, "CVS-MISSING-1", *outExplicit.MeasureSessionID)
	assert.NotEmpty(t, outExplicit.MeasureError)

	outHotPath := whatsNextOut{
		ConvergenceSessionsActive: []whatsNextCVSRow{{ID: "CVS-1", Status: "active"}},
	}
	applyLiteMeasureState(t.TempDir(), "", false, &outHotPath)
	assert.Contains(t, outHotPath.MeasureSkipReason, "zero-cost hot path")

	// applySyncSweepMeasureState with non-empty cvsID.
	outSweep := whatsNextOut{}
	applySyncSweepMeasureState(t.TempDir(), "CVS-MISSING-2", false, &outSweep)
	assert.NotEmpty(t, outSweep.MeasureError)
}

func TestWhatsNext_FindActiveAgentTaskAndTaskPromptBuilder(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sec := &pkgctx.SecurityContext{AccountID: "ACC-ENGINEER"}

	// Empty security context / assignees short-circuits.
	assert.Nil(t, findActiveAgentTaskForSyncSweep(ctx, newMemoryWorkflowStore(), nil, nil))
	assert.Nil(t, findActiveAgentTaskForSyncSweep(ctx, newMemoryWorkflowStore(), &pkgctx.SecurityContext{}, nil))

	// Storage containing non-matching status, non-matching assignee, proposed, and in_progress tasks.
	storeProposedOnly := newMemoryWorkflowStore(
		map[string]any{
			objects.FieldKeyID:                 "ATK-DONE",
			objects.FieldKeyKind:               objects.KindAgentTask,
			objects.FieldKeyStatus:             objects.ObjectStatusComplete,
			objects.FieldKeyAssigneePersonaRef: "ACC-ENGINEER",
		},
		map[string]any{
			objects.FieldKeyID:                 "ATK-OTHER",
			objects.FieldKeyKind:               objects.KindAgentTask,
			objects.FieldKeyStatus:             objects.ObjectStatusProposed,
			objects.FieldKeyAssigneePersonaRef: "PER-OTHER",
		},
		map[string]any{
			objects.FieldKeyID:                 "ATK-PROP",
			objects.FieldKeyKind:               objects.KindAgentTask,
			objects.FieldKeyStatus:             objects.ObjectStatusProposed,
			objects.FieldKeyAssigneePersonaRef: "PER-ENG",
		},
	)
	gotProp := findActiveAgentTaskForSyncSweep(ctx, storeProposedOnly, sec, []string{"PER-ENG"})
	require.NotNil(t, gotProp)
	assert.Equal(t, "ATK-PROP", gotProp[objects.FieldKeyID])

	// in_progress wins over proposed.
	storeInProg := newMemoryWorkflowStore(
		map[string]any{
			objects.FieldKeyID:                 "ATK-PROP-2",
			objects.FieldKeyKind:               objects.KindAgentTask,
			objects.FieldKeyStatus:             objects.ObjectStatusProposed,
			objects.FieldKeyAssigneePersonaRef: "ACC-ENGINEER",
		},
		map[string]any{
			objects.FieldKeyID:                 "ATK-ACTIVE",
			objects.FieldKeyKind:               objects.KindAgentTask,
			objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
			objects.FieldKeyAssigneePersonaRef: "ACC-ENGINEER",
		},
	)
	gotActive := findActiveAgentTaskForSyncSweep(ctx, storeInProg, sec, nil)
	require.NotNil(t, gotActive)
	assert.Equal(t, "ATK-ACTIVE", gotActive[objects.FieldKeyID])
}

func TestWhatsNext_TaskPromptBuilderAndSyncSweepInstruction(t *testing.T) {
	t.Parallel()

	sec := &pkgctx.SecurityContext{AccountID: "ACC-ENGINEER"}
	ctx := pkgctx.WithSecurityContext(context.Background(), sec)

	// buildSyncSweepTaskPrompt: nil task, envelope passthrough, and full step+plan rendering.
	mockSP := &mockWhatsNextStorage{data: map[string]map[string]any{
		"PRI-PROMPT-1": {
			objects.FieldKeyID:    "PRI-PROMPT-1",
			objects.FieldKeyKind:  objects.KindPriorityPlan,
			objects.FieldKeyTitle: "Coverage Elevation Plan",
		},
	}}
	assert.Empty(t, buildSyncSweepTaskPrompt(ctx, mockSP, sec, t.TempDir(), nil, nil))

	envelopeBody := "# Task Envelope\n" + agentprompt.TaskEnvelopeMarker + "\nDo work"
	envTask := map[string]any{objects.FieldKeyDescription: envelopeBody}
	assert.Equal(t, envelopeBody, buildSyncSweepTaskPrompt(ctx, mockSP, sec, t.TempDir(), envTask, nil))

	richTask := map[string]any{
		objects.FieldKeyID:                 "ATK-RICH",
		objects.FieldKeyTitle:              "Rich Task",
		objects.FieldKeyDescription:        "Execute boundary tests",
		objects.FieldKeyPipelineRef:        "PRI-PROMPT-1",
		objects.FieldKeyAssigneePersonaRef: "PER-ENG",
		objects.FieldKeyTaskSteps: []any{
			map[string]any{
				objects.FieldKeyTitle:       "Run unit tests",
				objects.FieldKeyStatus:      "pending",
				objects.FieldKeyDescription: "Verify race-free coverage",
				objects.FieldKeyCommand:     "go test -race ./...",
			},
		},
	}
	built := buildSyncSweepTaskPrompt(ctx, mockSP, sec, t.TempDir(), richTask, []whatsNextCVSRow{{ID: "CVS-PROMPT-1"}})
	assert.NotEmpty(t, built)

	// resolveSyncSweepInstruction branches: explicit prompt, system CAP instruction, onboarding fallback.
	outPrompt := whatsNextOut{}
	resolveSyncSweepInstruction(ctx, mockSP, sec, t.TempDir(), "custom-task-prompt", &outPrompt)
	assert.Equal(t, "custom-task-prompt", outPrompt.AgentInstruction)

	outSys := whatsNextOut{BacklogCountsByStatus: map[string]int{"planned": 1}}
	resolveSyncSweepInstruction(ctx, mockSP, pkgctx.NewSystemSecurityContext(), t.TempDir(), "", &outSys)
	assert.NotEmpty(t, outSys.AgentInstruction)

	outOnboard := whatsNextOut{AgentInstruction: "continue"}
	resolveSyncSweepInstruction(ctx, mockSP, sec, t.TempDir(), "", &outOnboard)
	assert.NotEmpty(t, outOnboard.AgentInstruction)
}

func TestWhatsNext_LiteResolutionAndFilterBranches(t *testing.T) {
	t.Parallel()

	ctx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSystemSecurityContext())

	// resolveLiteCandidatePlan edge branches.
	id, st := resolveLiteCandidatePlan("PRI-EXP", nil)
	assert.Equal(t, "PRI-EXP", id)
	assert.Empty(t, st)

	idNil, stNil := resolveLiteCandidatePlan("", nil)
	assert.Empty(t, idNil)
	assert.Empty(t, stNil)

	idAct, stAct := resolveLiteCandidatePlan("", &whatsnext.WhatsNextLitePayload{
		ActivePlans: []whatsnext.WhatsNextPriorityPlan{{ID: "PRI-ACT-1", Status: "in_progress"}},
	})
	assert.Equal(t, "PRI-ACT-1", idAct)
	assert.Equal(t, "in_progress", stAct)

	// shouldSyncSweepFromLite branches: nil storage, completed status, nil lite, stale fallback.
	assert.False(t, shouldSyncSweepFromLite(ctx, nil, t.TempDir(), "PRI-1", "", "", nil))
	assert.True(t, shouldSyncSweepFromLite(ctx, &mockWhatsNextStorage{data: map[string]map[string]any{}}, t.TempDir(), "PRI-DONE", "", "", &whatsnext.WhatsNextLitePayload{
		LeadPlan: &whatsnext.WhatsNextPriorityPlan{ID: "PRI-DONE", Status: objects.ObjectStatusComplete},
	}))
	assert.False(t, shouldSyncSweepFromLite(ctx, &mockWhatsNextStorage{data: map[string]map[string]any{}}, t.TempDir(), "", "", "", nil))

	// populateWhatsNextFromLite: completed/blank active plans filtered, EvaluatePhiLead fallback, completed lead cleared.
	liteWithPlans := &whatsnext.WhatsNextLitePayload{
		ActivePlans: []whatsnext.WhatsNextPriorityPlan{
			{ID: "PRI-BLANK", Title: "   ", Status: "in_progress"},
			{ID: "PRI-COMP", Title: "Done", Status: objects.ObjectStatusComplete},
		},
		Plans: []*whatsnext.PlanNode{
			{ID: "PRI-PHI", Title: "Phi Ranked Plan", Status: "in_progress"},
		},
		TotalBacklogCounts:  map[string]int{"planned": 2},
		PackagingCuesByPlan: map[string]string{"PRI-PHI": "custom-packaging-cue"},
	}
	outPhi := whatsNextOut{BacklogCountsByStatus: map[string]int{}}
	populateWhatsNextFromLite(ctx, nil, t.TempDir(), "", "", "", liteWithPlans, &outPhi)
	require.NotNil(t, outPhi.PriorityPlan)
	assert.Equal(t, "PRI-PHI", outPhi.PriorityPlan.ID)
	assert.Equal(t, "custom-packaging-cue", outPhi.PackagingCue)

	// populateWhatsNextFromLite with nil BacklogCountsByStatus and TotalBacklogCounts fallback.
	outTotal := whatsNextOut{}
	populateWhatsNextFromLite(ctx, nil, t.TempDir(), "", "", "", &whatsnext.WhatsNextLitePayload{
		TotalBacklogCounts: map[string]int{"planned": 3},
	}, &outTotal)
	assert.Equal(t, 3, outTotal.BacklogCountsByStatus["planned"])

	// resolvePriorityPlanFromLite: activePlans[0] branch and explicit not-found fallback.
	planFromAct, actList := resolvePriorityPlanFromLite(ctx, nil, t.TempDir(), "", "", "", &whatsnext.WhatsNextLitePayload{}, []whatsNextPriorityPlan{
		{ID: "PRI-FIRST", Title: "First Active", Status: "in_progress"},
	})
	require.NotNil(t, planFromAct)
	assert.Len(t, actList, 1)
	assert.Equal(t, "PRI-FIRST", planFromAct.ID)

	planExpFallback := resolveExplicitPlanFromLite(ctx, nil, "PRI-UNSEEN", &whatsnext.WhatsNextLitePayload{})
	require.NotNil(t, planExpFallback)
	assert.Equal(t, "PRI-UNSEEN", planExpFallback.ID)
}

func TestWhatsNext_StarterFilterAndBLICountEdgeCases(t *testing.T) {
	t.Parallel()

	ctx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSystemSecurityContext())

	// filterStarterWhatsNextCandidates: explicit passthrough and non-starter filtering.
	items := []map[string]any{
		{objects.FieldKeyID: "PRI-STARTER-COMMUNITY-001", objects.FieldKeyKind: objects.KindPriorityPlan},
		{objects.FieldKeyID: "PRI-REAL-999", objects.FieldKeyKind: objects.KindPriorityPlan},
	}
	assert.Len(t, filterStarterWhatsNextCandidates(ctx, newMemoryWorkflowStore(), "PRI-STARTER-COMMUNITY-001", items), 2)
	filtered := filterStarterWhatsNextCandidates(ctx, newMemoryWorkflowStore(), "", items)
	assert.Len(t, filtered, 1)
	assert.Equal(t, "PRI-REAL-999", filtered[0][objects.FieldKeyID])

	// hasPersonaMatch with empty slice, countBacklogByStatus with empty status -> "unknown", countOpenLinkedBLIs mismatched plan & non-fuel status.
	assert.True(t, hasPersonaMatch(map[string]any{objects.FieldKeyPersonaRefs: []string{}}, []string{"PER-1"}))
	storeBLIs := newMemoryWorkflowStore(
		map[string]any{
			objects.FieldKeyID:              "BLI-UNKNOWN-ST",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyPriorityPlanRef: "PRI-COUNT-1",
			objects.FieldKeyStatus:          "",
		},
		map[string]any{
			objects.FieldKeyID:              "BLI-OTHER-PLAN",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyPriorityPlanRef: "PRI-OTHER",
			objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
		},
		map[string]any{
			objects.FieldKeyID:              "BLI-DRAFT-FUEL",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyPriorityPlanRef: "PRI-COUNT-1",
			objects.FieldKeyStatus:          objects.ObjectStatusConceptual,
		},
	)
	counts := countBacklogByStatus(ctx, storeBLIs, "PRI-COUNT-1", nil)
	assert.Equal(t, 1, counts["unknown"])
	assert.Equal(t, 0, countOpenLinkedBLIs(ctx, storeBLIs, "PRI-COUNT-1", []string{"PER-WORKER"}))
}

func TestWhatsNextRender_NilGuardsAndDriveBoundaries(t *testing.T) {
	t.Parallel()

	ctx := pkgctx.WithSecurityContext(context.Background(), pkgctx.NewSystemSecurityContext())

	// Nil guards across render helpers.
	enrichWhatsNextKernelAmbience(ctx, nil, nil, "", nil)
	applyWhatsNextStrategicReplenishment(ctx, nil, t.TempDir(), nil, nil)
	outReplenish := whatsNextOut{}
	applyWhatsNextStrategicReplenishment(ctx, nil, t.TempDir(), &outReplenish, &whatsnext.WhatsNextLitePayload{RunwayDepth: 4})
	assert.Equal(t, 4, outReplenish.RunwayDepth)

	appendMissingBuiltinsSyncHint(ctx, nil, "", nil)
	applySearchComplianceSignal(nil, t.TempDir())
	applyWhatsNextTelemetrySignals(nil, t.TempDir())
	applyStreamAdvisories(nil, t.TempDir())
	applyLLMSpendSummary(nil, t.TempDir())
	enrichWhatsNextRemedies(&cobra.Command{}, "", nil)
	compileWhatsNextDrive(nil, ctx, nil, "", nil)

	// appendMissingBuiltinsSyncHint deduplication when hint already present.
	rootWithProc := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(rootWithProc, paths.ProcessDir), paths.DirPerm755))
	outDupHint := whatsNextOut{}
	emptyStore := newMemoryWorkflowStore()
	appendMissingBuiltinsSyncHint(ctx, emptyStore, rootWithProc, &outDupHint)
	firstLen := len(outDupHint.RemedyRecipes)
	require.Equal(t, 1, firstLen)
	appendMissingBuiltinsSyncHint(ctx, emptyStore, rootWithProc, &outDupHint)
	assert.Equal(t, firstLen, len(outDupHint.RemedyRecipes))

	// loadDrivePersona reading a persona from storage via personaIDs fallback.
	storePersona := newMemoryWorkflowStore(map[string]any{
		objects.FieldKeyID:   "PER-DRIVE-1",
		objects.FieldKeyKind: objects.KindPersona,
		objects.FieldKeyRole: "developer",
	})
	loaded := loadDrivePersona(ctx, storePersona, pkgctx.NewSystemSecurityContext(), "", []string{"PER-DRIVE-1"})
	require.NotNil(t, loaded)
	assert.Equal(t, "PER-DRIVE-1", loaded[objects.FieldKeyID])

	// applyDriveEventOverrides: EventIdle with PriorityPlan nil and ActivePlans[0] present.
	outIdle := &whatsNextOut{
		ActivePlans: []whatsNextPriorityPlan{{ID: "PRI-ACT-IDLE", Status: "in_progress"}},
	}
	drive, hint := applyDriveEventOverrides(outIdle, interactionpolicy.EventIdle, 2, 1, "base", "")
	assert.Contains(t, drive, "PRI-ACT-IDLE")
	assert.NotEmpty(t, hint)

	// buildWhatsNextCorrespondence with personaIDs fallback and missing feed dir.
	corr := buildWhatsNextCorrespondence(t.TempDir(), "agent-boundary", "", []string{"PER-CORR-1"}, nil)
	require.NotNil(t, corr)
	assert.Equal(t, "PER-CORR-1", corr.PersonaID)

	// enrichWhatsNextRemedies with --auto-remedy flag true on temp root.
	remedyCmd := NewWhatsNextCmd()
	require.NoError(t, remedyCmd.Flags().Set("auto-remedy", "true"))
	outRem := whatsNextOut{}
	enrichWhatsNextRemedies(remedyCmd, t.TempDir(), &outRem)
}

func TestWorkflowAdd_HelpersAndErrorBoundaries(t *testing.T) {
	t.Parallel()

	// extractPlanActiveOrder type branches.
	assert.Equal(t, 0, extractPlanActiveOrder(map[string]any{}))
	assert.Equal(t, 3, extractPlanActiveOrder(map[string]any{objects.FieldKeyActiveOrder: float64(3)}))
	assert.Equal(t, 5, extractPlanActiveOrder(map[string]any{objects.FieldKeyActiveOrder: 5}))
	assert.Equal(t, 0, extractPlanActiveOrder(map[string]any{objects.FieldKeyActiveOrder: "invalid"}))

	// resolveBacklogPriorityTier branches.
	assert.Equal(t, "P1", resolveBacklogPriorityTier(map[string]any{}, "high"))
	assert.Equal(t, "P0", resolveBacklogPriorityTier(map[string]any{objects.FieldKeyPriorityTier: "P0"}, "custom-unknown"))
	assert.Equal(t, "P2", resolveBacklogPriorityTier(map[string]any{}, "custom-unknown"))

	// anyRefListContains branches.
	assert.False(t, anyRefListContains(nil, "PRI-1"))
	assert.True(t, anyRefListContains([]any{"PRI-1"}, "PRI-1"))
	assert.True(t, anyRefListContains([]string{"PRI-2"}, "PRI-2"))
	assert.False(t, anyRefListContains(12345, "PRI-1"))

	// runAdd validation errors: no args, reset flags, override without reason-code, plan-only arg.
	require.Error(t, runAdd(NewAddCmd(), nil))

	cmdNoFlags := NewAddCmd()
	cmdNoFlags.ResetFlags()
	require.Error(t, runAdd(cmdNoFlags, []string{"BLI-1"}))

	cmdOverrideNoReason := NewAddCmd()
	require.NoError(t, cmdOverrideNoReason.Flags().Set("override", "true"))
	errNoReason := runAdd(cmdOverrideNoReason, []string{"BLI-1"})
	require.Error(t, errNoReason)
	assert.Contains(t, errNoReason.Error(), "--reason-code")

	require.Error(t, runAdd(NewAddCmd(), []string{"PRI-ONLY-1"}))

	// scaffoldPlanMilestoneGoal failure on 1st (goal), 2nd (plan), and 3rd (milestone) Create calls.
	for _, failAt := range []int{1, 2, 3} {
		cmd := NewAddCmd()
		failStore := &workflowFailingStorage{createFailAt: failAt}
		initTestCmdContext(t, cmd, t.TempDir(), failStore)
		proc, errProc := cli.NewProcessor(cmd)
		require.NoError(t, errProc)
		_, _, _, errScaf := scaffoldPlanMilestoneGoal(proc.OperationContext(), proc, 1)
		require.Error(t, errScaf, "expected failure at create call %d", failAt)
	}
}

func TestGenTracePipeline_HelperAndFallbackBoundaries(t *testing.T) {
	// collectTraceNeighborState with direct test_case_refs and backlog_item_refs on obj.
	obj := map[string]any{
		objects.FieldKeyCriteriaRefs:    []any{"CRIT-1"},
		objects.FieldKeyTestCaseRefs:    []any{"TST-DIRECT-1"},
		objects.FieldKeyBacklogItemRefs: []any{"BLI-DIRECT-1"},
	}
	st := collectTraceNeighborState(obj, nil)
	assert.True(t, st.hasTestCase)
	assert.True(t, st.hasBLI)
	assert.Contains(t, st.existingTestCases, "TST-DIRECT-1")

	// resolveBundleTargetReqID for GOAL- and MIL- with direct requirement_refs.
	bundle := &scenario.Bundle{}
	goalObj := map[string]any{objects.FieldKeyRequirementRefs: []any{"REQ-FROM-GOAL"}}
	assert.Equal(t, "REQ-FROM-GOAL", resolveBundleTargetReqID("GOAL-1", "G", "originated", 1, goalObj, nil, bundle))

	milObj := map[string]any{objects.FieldKeyRequirementRefs: []any{"REQ-FROM-MIL"}}
	assert.Equal(t, "REQ-FROM-MIL", resolveBundleTargetReqID("MIL-1", "M", "originated", 1, milObj, nil, bundle))

	// resolveTraceTargetKind unknown fallback.
	assert.Equal(t, "unknown", resolveTraceTargetKind("BLI-1"))

	// collectTracePipelineNeighbors fallback when GetNeighbors("both") fails + MIL/GOAL helpers.
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	mockPipe := &mockPipelineStorage{
		data: map[string]map[string]any{
			"REQ-MIL-1": {objects.FieldKeyID: "REQ-MIL-1", "_kind": objects.KindRequirement},
		},
	}
	failBoth := &workflowFailingStorage{
		ObjectStorageProvider: mockPipe,
		bothNeighErr:          errors.New("both unsupported"),
		dirNeighbors: map[string][]map[string]any{
			"MIL-FALLBACK:incoming": {{objects.FieldKeyID: "BLI-IN-1", "_kind": objects.KindBacklogItem}},
			"MIL-FALLBACK:outgoing": {{objects.FieldKeyID: "GOAL-OUT-1", "_kind": objects.KindGoal}},
		},
	}
	milNeighbors := collectTracePipelineNeighbors(ctx, failBoth, sec, "MIL-FALLBACK", map[string]any{
		objects.FieldKeyRequirementRefs: []string{"REQ-MIL-1"},
	})
	assert.NotEmpty(t, milNeighbors)

	// collectGoalNeighbors skips non-requirements and empty IDs.
	var goalCollected []map[string]any
	collectGoalNeighbors(ctx, mockPipe, sec, []map[string]any{
		{"_kind": objects.KindBacklogItem, objects.FieldKeyID: "BLI-SKIP"},
		{"_kind": objects.KindRequirement, objects.FieldKeyID: ""},
	}, func(n map[string]any) { goalCollected = append(goalCollected, n) })
	assert.Empty(t, goalCollected)

	// linkGeneratedCriteriaToRequirement warning branch when Update fails + duplicate criterion skipped.
	var warnOut bytes.Buffer
	warnCmd := NewGenTracePipelineCmd()
	warnCmd.SetOut(&warnOut)
	updFailStore := &workflowFailingStorage{
		ObjectStorageProvider: mockPipe,
		updateErr:             errors.New("lifecycle disparity"),
	}
	summary := &scenario.BundleSummary{CreatedCriteriaIDs: []string{"CRIT-EXIST", "CRIT-NEW"}}
	reqObj := map[string]any{
		objects.FieldKeyID:           "REQ-WARN",
		objects.FieldKeyCriteriaRefs: []any{"CRIT-EXIST"},
	}
	linkGeneratedCriteriaToRequirement(ctx, warnCmd, updFailStore, sec, t.TempDir(), "REQ-WARN", reqObj, summary)
	assert.Contains(t, warnOut.String(), "Warning: could not link requirement")

	// promoteDraftObjectsToOriginated on draft-plane object (update success + update failure).
	draftRoot := t.TempDir()
	draftDir := filepath.Join(draftRoot, paths.ProjectDataDir, "drafts", objects.KindCriteria)
	require.NoError(t, fileutil.MkdirAll(draftDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(draftDir, "CRIT-DRAFT-1.yaml"), []byte("id: CRIT-DRAFT-1\n")))
	mockPipe.data["CRIT-DRAFT-1"] = map[string]any{objects.FieldKeyID: "CRIT-DRAFT-1", objects.FieldKeyStatus: "conceptual"}
	promoteDraftObjectsToOriginated(ctx, updFailStore, sec, draftRoot, objects.KindCriteria, []string{"CRIT-DRAFT-1", "CRIT-MISSING"})

	// openTracePipelineStorage with empty test root returns nil.
	t.Setenv(zqkenv.TestRoot().Name(), "")
	assert.Nil(t, openTracePipelineStorage())
}

func TestWorkflowCheckTreeLinkCoachNextVDS_Boundaries(t *testing.T) {
	// 1. Exported RunCheck and RunTree wrappers + tree error paths.
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		ForceRemoveRootOnCleanup: true,
	})
	t.Cleanup(func() {
		if proj.FileStorage != nil {
			err := proj.FileStorage.Shutdown(context.Background())
			assert.NoError(t, err)
		}
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	t.Setenv(zqkenv.TestRoot().Name(), proj.Root)

	var checkBuf bytes.Buffer
	checkCmd := NewCheckCmd()
	checkCmd.SetOut(&checkBuf)
	initTestCmdContext(t, checkCmd, proj.Root, proj.FileStorage)
	require.NoError(t, RunCheck(checkCmd, nil))

	treeCmdNoFlags := NewTreeCmd()
	treeCmdNoFlags.ResetFlags()
	initTestCmdContext(t, treeCmdNoFlags, proj.Root, proj.FileStorage)
	require.Error(t, RunTree(treeCmdNoFlags, nil))

	treeCmdMiss := NewTreeCmd()
	initTestCmdContext(t, treeCmdMiss, proj.Root, proj.FileStorage)
	require.Error(t, RunTree(treeCmdMiss, nil))

	// 2. Link appending alongside existing criteria + Update error path.
	linkStore := &workflowFailingStorage{
		ObjectStorageProvider: &mockLinkStorage{data: map[string]map[string]any{
			"CRIT-L2": {objects.FieldKeyID: "CRIT-L2", objects.FieldKeyKind: objects.KindCriteria},
			"BLI-L2": {
				objects.FieldKeyID:           "BLI-L2",
				objects.FieldKeyKind:         objects.KindBacklogItem,
				objects.FieldKeyCriteriaRefs: []any{"CRIT-EXISTING"},
			},
		}},
		updateErr: errors.New("link update failed"),
	}
	linkCmd := NewLinkCmd()
	initTestCmdContext(t, linkCmd, proj.Root, linkStore)
	errLink := runLinkCommand(linkCmd, []string{"BLI-L2", "CRIT-L2"})
	require.Error(t, errLink)
	assert.Contains(t, errLink.Error(), "failed to update object")

	// 3. Coach buildCoachSystemSummary with active convergence session and non-matching status filtered.
	coachStore := &mockWhatsNextStorage{data: map[string]map[string]any{
		"CVS-COACH-1": {objects.FieldKeyID: "CVS-COACH-1", objects.FieldKeyKind: objects.KindConvergenceSession, objects.FieldKeyStatus: "active"},
		"CVS-COACH-2": {objects.FieldKeyID: "CVS-COACH-2", objects.FieldKeyKind: objects.KindConvergenceSession, objects.FieldKeyStatus: "completed"},
	}}
	coachCmd := NewCoachCmd()
	initTestCmdContext(t, coachCmd, proj.Root, coachStore)
	coachProc, errCoachProc := cli.NewProcessor(coachCmd)
	require.NoError(t, errCoachProc)
	summary := buildCoachSystemSummary(coachProc.OperationContext(), coachProc, coachProc.SecurityContext(), proj.Root)
	assert.Contains(t, summary, "CVS-COACH-1")
	assert.NotContains(t, summary, "CVS-COACH-2")
}

func TestWorkflowNextAndVDS_EdgeBoundaries(t *testing.T) {
	// Next edge cases: countOpenQuestions error, enrichPriorityPlanBacklog >12 goals, writeWorkflowNextOutput default format.
	failCountStore := &workflowFailingStorage{countErr: errors.New("count error")}
	assert.Equal(t, 0, countOpenQuestions(context.Background(), failCountStore))

	manyGoals := make([]any, 15)
	for i := range manyGoals {
		manyGoals[i] = "GOL-" + string(rune('A'+i))
	}
	nextStore := newMemoryWorkflowStore(map[string]any{
		objects.FieldKeyID:       "BLI-MANY-GOALS",
		objects.FieldKeyKind:     objects.KindBacklogItem,
		objects.FieldKeyGoalRefs: manyGoals,
	})
	nextRes := workflowNextResult{}
	enrichPriorityPlanBacklog(context.Background(), nextStore, &nextRes, "PRI-MISSING", &backlogInfo{ID: "BLI-MANY-GOALS"})
	assert.Len(t, nextRes.GoalRefs, workflowGoalRefsDisplayLimit)

	var defBuf bytes.Buffer
	nextCmd := NewNextCmd()
	nextCmd.SetOut(&defBuf)
	require.NoError(t, writeWorkflowNextOutput(nextCmd, workflowNextResult{Decision: decisionNone}))

	// 5. VDS nil report guard and missing project root error paths.
	assert.False(t, reportHasSkippedFailure(nil))
	enterUnrootedWorkflowDir(t)
	vdsCtx := cli.WithStorageProvider(context.Background(), &mockVDSStorage{})

	vdsInitCmd := NewVDSInitCmd()
	vdsInitCmd.SetContext(vdsCtx)
	cli.SetContext(vdsInitCmd, cli.ContextForProjectRoot(""))
	_, errVDSRoot := resolveVDSProjectRoot(vdsInitCmd)
	require.Error(t, errVDSRoot)
	require.Error(t, runVDSInit(vdsInitCmd, nil))

	vdsCheckCmd := NewVDSChecklistCmd()
	vdsCheckCmd.SetContext(vdsCtx)
	cli.SetContext(vdsCheckCmd, cli.ContextForProjectRoot(""))
	require.Error(t, runVDSChecklist(vdsCheckCmd, nil))

	vdsEvalCmd := NewVDSEvaluateCmd()
	vdsEvalCmd.SetContext(vdsCtx)
	cli.SetContext(vdsEvalCmd, cli.ContextForProjectRoot(""))
	require.Error(t, runVDSEvaluate(vdsEvalCmd, nil))

	vdsProjCmd := NewVDSProjectCmd()
	vdsProjCmd.SetContext(vdsCtx)
	cli.SetContext(vdsProjCmd, cli.ContextForProjectRoot(""))
	require.Error(t, runVDSProject(vdsProjCmd, nil))

	// persistVDSReport error when target dir path is blocked by a regular file.
	blockedVDS := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedVDS, paths.ProjectDataDir), []byte("file"), paths.FilePerm600))
	require.Error(t, persistVDSReport(blockedVDS, &vds.Report{}))
}
