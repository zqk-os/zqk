package whatsnext

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/accumulator"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type testStoreCtx = pkgctx.StorageContext

type boundaryCoverageStorage struct {
	storage.ObjectStorageProvider
	listFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, filter storage.ListFilter) (*storage.QueryResult, error)
	readFn func(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error)
}

func (s *boundaryCoverageStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, _ *testStoreCtx, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.listFn != nil {
		return s.listFn(ctx, secCtx, filter)
	}
	return &storage.QueryResult{}, nil
}

func (s *boundaryCoverageStorage) Read(ctx context.Context, secCtx *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readFn != nil {
		return s.readFn(ctx, secCtx, id)
	}
	return nil, fileutil.ErrNotExist
}

// TestCoverageElevation_CAPCycleAndExternalIssues exercises CAP cycle fallback
// branches, journal absence/corruption, and external issues default TTL/bad JSON.
func TestCoverageElevation_CAPCycleAndExternalIssues(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	assert.False(t, CapCycleTamperDetected(root))
	_, ok := RestoreCAPStageFromJournal(root)
	assert.False(t, ok)

	stateDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir)
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))

	// Blank and unknown stage files fall back to CapStages[0].
	require.NoError(t, fileutil.WriteFile(capCyclePath(root), []byte("   \n"), paths.FilePerm600))
	assert.Equal(t, CapStages[0], PeekCAPStage(root))
	require.NoError(t, fileutil.WriteFile(capCyclePath(root), []byte("cap_stage_unknown"), paths.FilePerm600))
	assert.Equal(t, CapStages[0], PeekCAPStage(root))

	// Empty journal and invalid-only journal return ok=false.
	require.NoError(t, fileutil.WriteFile(capAdvanceJournalPath(root), []byte{}, paths.FilePerm600))
	_, ok = LastCapAdvanceJournalEntry(root)
	assert.False(t, ok)
	require.NoError(t, fileutil.WriteFile(capAdvanceJournalPath(root), []byte("\n{bad-json}\n\n"), paths.FilePerm600))
	_, ok = LastCapAdvanceJournalEntry(root)
	assert.False(t, ok)

	// AdvanceCAPStageWithSource defaults blank source and swallows journal error when journal path is a dir.
	require.NoError(t, fileutil.Remove(capAdvanceJournalPath(root)))
	require.NoError(t, fileutil.Mkdir(capAdvanceJournalPath(root), paths.DirPerm755))
	next := AdvanceCAPStageWithSource(root, CapStages[0], "CVS-1", "", nil, "   ")
	assert.Equal(t, CapStages[1], next)

	// EnsureCAPStage handles blocked state directory gracefully.
	blocked := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(blocked, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(blocked, paths.ProjectDataDir, paths.StateDir), []byte("x"), paths.FilePerm600))
	EnsureCAPStage(blocked, CapStages[1])

	// External issues: ttl <= 0 uses default TTL; malformed JSON returns nil.
	ambientDir := filepath.Join(root, paths.ProjectDataDir, "state", "ambient")
	require.NoError(t, fileutil.MkdirAll(ambientDir, paths.DirPerm755))
	issuesPath := filepath.Join(root, paths.ProjectDataDir, ExternalIssuesLatestRelativePath)
	require.NoError(t, fileutil.WriteFile(issuesPath, []byte("{bad"), paths.FilePerm600))
	assert.Nil(t, loadExternalIssuesSnapshotAt(root, time.Now().UTC(), 0))
}

// TestCoverageElevation_FillHumanLogAndLLMSpend exercises stale-task/catalyst
// fill items, human-log cluster ranking/truncation/empty digest, and LLM spend
// default window + status error classification.
func TestCoverageElevation_FillHumanLogAndLLMSpend(t *testing.T) {
	t.Parallel()

	// CompileFillItem: StaleAgentTask and StaleTestCatalyst priority branches.
	fTask := CompileFillItem(&KernelAmbience{
		Available: true,
		StaleAgentTask: &StaleAgentTask{
			TaskID:      "ATK-9",
			CommandHint: "zqk agent recover PRI-1",
		},
	})
	require.NotNil(t, fTask)
	assert.Equal(t, FillKindStaleAgentTask, fTask.Kind)

	fCat := CompileFillItem(&KernelAmbience{
		Available: true,
		StaleTestCatalyst: &StaleTestCatalyst{
			BacklogItemID: "BLI-9",
			TestCaseID:    "TST-9",
			CommandHint:   "zqk test run TST-9",
		},
	})
	require.NotNil(t, fCat)
	assert.Equal(t, FillKindStaleTestCatalyst, fCat.Kind)

	// HumanLogClusters: blank normalized message skipped, job_id-only generic message,
	// >MaxHumanLogClusters truncation, and empty digest formatting.
	assert.Equal(t, "", FormatHumanLogClusterDigest(HumanLogClusters{}))
	root := t.TempDir()
	logDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	require.NoError(t, fileutil.MkdirAll(logDir, paths.DirPerm755))
	logContent := strings.Join([]string{
		"2026-01-01T00:00:00Z [error] key=val",
		"2026-01-01T00:00:01Z [error] Operation failed job_id=JOB-42",
		"2026-01-01T00:00:02Z [error] alpha failure",
		"2026-01-01T00:00:03Z [error] beta failure",
		"2026-01-01T00:00:04Z [error] gamma failure",
		"2026-01-01T00:00:05Z [error] delta failure",
	}, "\n") + "\n"
	logFile := filepath.Join(logDir, paths.LogEventsPrefix+"human.log")
	require.NoError(t, fileutil.WriteFile(logFile, []byte(logContent), paths.FilePerm600))
	clusters := ParseHumanLogClusters(root)
	assert.Len(t, clusters.Errors, MaxHumanLogClusters)

	// LLMSpend: default window/now + status="timeout" error classification.
	ledgerPath := paths.LLMUsageLedgerPath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(ledgerPath), paths.DirPerm755))
	entry := llmUsageLedgerEntry{
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
		Model:       "gpt-test",
		TotalTokens: 100,
		CostUSD:     0.01,
		Status:      "timeout",
	}
	raw, err := json.Marshal(entry)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(ledgerPath, append(raw, '\n'), paths.FilePerm600))
	summary := EvaluateLLMSpendWindow(root, 0, time.Time{})
	require.NotNil(t, summary)
	assert.Equal(t, 1, summary.ErrorRuns)
}

// TestCoverageElevation_KernelAmbienceCoreBranches exercises check summary
// filtering, top issue cluster sorting/truncation, symlink root matching, seat
// duty/wake detection, stale tasks, and employed workflow ranking/truncation.
func TestCoverageElevation_KernelAmbienceCoreBranches(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	logsDir := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir)
	preDir := filepath.Join(root, paths.ProjectDataDir, paths.PreCommitDir)
	require.NoError(t, fileutil.MkdirAll(logsDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(preDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(preDir, "system-check.json"), []byte("{bad"), paths.FilePerm600))
	require.NoError(t, fileutil.WriteFile(filepath.Join(logsDir, "system-check-autofix-dangling.json"), []byte(`{"summary":{"total_objects":0}}`), paths.FilePerm600))
	src, _, fi := findLatestCheckSummary(root)
	assert.Empty(t, src)
	assert.Nil(t, fi)

	// extractTopIssueClusters sorts and truncates above limit.
	var cf checkSummaryFile
	cf.ResultsByKind = map[string][]struct {
		ID     string `json:"id"`
		Path   string `json:"path"`
		Issues []struct {
			Tier     int    `json:"tier"`
			Category string `json:"category"`
			Message  string `json:"message"`
		} `json:"issues,omitempty"`
	}{
		"bli": {{
			ID: "BLI-1",
			Issues: []struct {
				Tier     int    `json:"tier"`
				Category string `json:"category"`
				Message  string `json:"message"`
			}{
				{Message: "m1"}, {Message: "m2"}, {Message: "m2"},
				{Message: "m3"}, {Message: "m3"}, {Message: "m3"},
				{Message: "m4"},
			},
		}},
	}
	top := extractTopIssueClusters(cf, 3)
	require.Len(t, top, 3)
	assert.Equal(t, "m3", top[0].Message)

	// sameProjectRoot via symlink.
	linkPath := filepath.Join(t.TempDir(), "root-link")
	require.NoError(t, fileutil.Symlink(root, linkPath))
	assert.True(t, sameProjectRoot(root, linkPath))

	// IsTPMProcessAdminSeatIn with coordinator duty, mcp wake, and corrupt seats file.
	seatsPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "mesh", "peer_seats.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(seatsPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(seatsPath, []byte(`{"seats":{"seat-coord":{"duty":"coordinator"},"seat-mcp":{"duty":"peer","wake":"mcp"}}}`), paths.FilePerm600))
	assert.True(t, IsTPMProcessAdminSeatIn(root, "seat-coord"))
	assert.True(t, IsTPMProcessAdminSeatIn(root, "seat-mcp"))

	badSeatsRoot := t.TempDir()
	badSeatsPath := filepath.Join(badSeatsRoot, paths.ProjectDataDir, paths.StateDir, "mesh", "peer_seats.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(badSeatsPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(badSeatsPath, []byte("{corrupt"), paths.FilePerm600))
	assert.False(t, IsTPMProcessAdminSeatIn(badSeatsRoot, "seat-x"))

	// Invalid json.Number in firstFloat / firstInt.
	assert.Equal(t, 0.0, firstFloat(map[string]any{"k": json.Number("bad")}, "k"))
	assert.Equal(t, 0, firstInt(map[string]any{"k": json.Number("bad")}, "k"))
}

// TestCoverageElevation_KernelAmbienceWorkflowsAndStaleTasks exercises
// EnrichKernelAmbienceWithWorkflows, LoadEmployedWorkflowHints ranking/truncation,
// EnrichKernelAmbienceWithStaleTasks stalled-swarm & empty-note branches, and
// ProjectStewardFocus remaining branches.
func TestCoverageElevation_KernelAmbienceWorkflowsAndStaleTasks(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	EnrichKernelAmbienceWithWorkflows(ctx, nil, nil, "", nil)
	EnrichKernelAmbienceWithStaleTasks(ctx, nil, nil, time.Now().UTC())

	// Stalled swarm: 0 active agent_tasks + 1 in_progress priority_plan (empty and non-empty Note).
	stalledSP := &boundaryCoverageStorage{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			if filter.Kind == objects.KindPriorityPlan {
				return &storage.QueryResult{Objects: []map[string]any{{
					objects.FieldKeyID:    "PRI-STALL-1",
					objects.FieldKeyTitle: "Stalled Plan",
				}}}, nil
			}
			return &storage.QueryResult{}, nil
		},
	}
	ambEmpty := &KernelAmbience{}
	EnrichKernelAmbienceWithStaleTasks(ctx, stalledSP, ambEmpty, time.Now().UTC())
	require.NotNil(t, ambEmpty.StaleAgentTask)
	assert.Contains(t, ambEmpty.Note, "stalled swarm detected")

	ambWithNote := &KernelAmbience{Note: "existing"}
	EnrichKernelAmbienceWithStaleTasks(ctx, stalledSP, ambWithNote, time.Now().UTC())
	assert.Contains(t, ambWithNote.Note, "existing; stalled swarm detected")

	// Stale agent_task with empty amb.Note.
	oldTS := time.Now().UTC().Add(-45 * time.Minute).Format(time.RFC3339)
	staleTaskSP := &boundaryCoverageStorage{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			if filter.Kind == objects.KindAgentTask {
				return &storage.QueryResult{Objects: []map[string]any{{
					objects.FieldKeyID:              "ATK-OLD-1",
					objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
					objects.FieldKeyPriorityPlanRef: "PRI-1",
					objects.FieldKeyUpdatedAt:       oldTS,
				}}}, nil
			}
			return &storage.QueryResult{}, nil
		},
	}
	ambStale := &KernelAmbience{}
	EnrichKernelAmbienceWithStaleTasks(ctx, staleTaskSP, ambStale, time.Now().UTC())
	require.NotNil(t, ambStale.StaleAgentTask)
	assert.Contains(t, ambStale.Note, "stale in_progress agent_task")

	// LoadEmployedWorkflowHints: related_object_refs, fixture skip, inactive skip,
	// name fallback, core workflow rank, and >MaxEmployedWorkflowHints truncation.
	wfObjs := []map[string]any{
		{objects.FieldKeyID: "WFL-001", objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyTitle: "Fixture"},
		{objects.FieldKeyID: "WFL-INACTIVE", objects.FieldKeyStatus: "draft", objects.FieldKeyTitle: "Draft"},
		{objects.FieldKeyID: "WFL-REL-1", objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyName: "Named Fallback"},
		{objects.FieldKeyID: "WFL-SUBAGENT-DISPATCH", objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyTitle: "Subagent"},
	}
	for i := 1; i <= MaxEmployedWorkflowHints+2; i++ {
		wfObjs = append(wfObjs, map[string]any{
			objects.FieldKeyID:     "WFL-EXTRA-" + string(rune('A'+i)),
			objects.FieldKeyStatus: objects.ObjectStatusActive,
			objects.FieldKeyTitle:  "Extra",
		})
	}
	wfSP := &boundaryCoverageStorage{
		readFn: func(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
			return map[string]any{
				objects.FieldKeyID:                id,
				objects.FieldKeyRelatedObjectRefs: []string{"WFL-REL-1"},
			}, nil
		},
		listFn: func(context.Context, *pkgctx.SecurityContext, storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: wfObjs}, nil
		},
	}
	ambWF := &KernelAmbience{}
	EnrichKernelAmbienceWithWorkflows(ctx, wfSP, ambWF, "PRI-1", []string{"PRI-1", "PRI-2"})
	assert.Len(t, ambWF.EmployedWorkflows, MaxEmployedWorkflowHints)
	assert.Equal(t, "WFL-REL-1", ambWF.EmployedWorkflows[0].ID)
	assert.Equal(t, "Named Fallback", ambWF.EmployedWorkflows[0].Title)
	assert.Contains(t, ambWF.Note, "employed_workflows")
}

// TestCoverageElevation_StewardFocusAndStudioPack exercises ProjectStewardFocus
// and PrependStewardProjectionForSeat edge branches (no-active-plan clean cache,
// stale align, peer high draft plane, branch behind, await_peer_ack, remedy hint,
// and studio pack mode).
func TestCoverageElevation_StewardFocusAndStudioPack(t *testing.T) {
	// Clean compliance cache with NoActivePlan=true and empty fallback when ObjectComplianceOK=false.
	cleanNoPlan := ProjectStewardFocus(KernelAmbience{Available: true, ObjectComplianceOK: true, NoActivePlan: true}, "")
	assert.Contains(t, cleanNoPlan, "no active priority_plan")
	assert.Equal(t, "", ProjectStewardFocus(KernelAmbience{Available: true, ObjectComplianceOK: false}, ""))

	// Stale alignment, peer high draft plane, branch behind, await_peer_ack, remedy hint.
	staleAlign := ProjectStewardFocus(KernelAmbience{
		Available:       true,
		SeatMode:        SeatModePeerExecution,
		DraftPlaneTotal: DraftPlaneStewardWarn,
		BranchBehind:    3,
		RemedyHint:      "remedy required: 1 issue",
		StrategicAlignment: &StrategicAlignmentSnapshot{
			Available:      true,
			AlignmentScore: 82.0,
			MeasuredAt:     time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339),
		},
	}, "await_peer_ack_keep_working")
	assert.Contains(t, staleAlign, "STALE")
	assert.Contains(t, staleAlign, "NEVER draft sweep apply")
	assert.Contains(t, staleAlign, "STALE BRANCH BASE")
	assert.Contains(t, staleAlign, "outbox awaiting peer_ack")
	assert.Contains(t, staleAlign, "remedy required")

	// Studio pack mode branches when not community edition.
	t.Setenv("ZQK_ENABLE_STUDIO_PACK_TOOLS", "1")
	tpmProj := PrependStewardProjectionForSeat("work", "focus", SeatModeTPMProcessAdmin)
	assert.NotEmpty(t, tpmProj)
	peerProj := PrependStewardProjectionForSeat("work", "no active priority_plan", SeatModePeerExecution)
	assert.NotEmpty(t, peerProj)
	tmp := t.TempDir()
	amb := &KernelAmbience{}
	EnrichStrategicAlignment(amb, tmp)
	alignPath := filepath.Join(tmp, paths.ProjectDataDir, AlignLatestRelativePath)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(alignPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(alignPath, []byte("{bad"), paths.FilePerm600))
	EnrichStrategicAlignment(amb, tmp)
}

// TestCoverageElevation_MaterializedViewCoreAndErrors exercises comparePlanNodes,
// rankPlanStatus, EvaluatePhiHunger, EvaluatePhiDispatch, ScanFromStorage errors,
// ApplyLifecycleEvent task/CVS mutations, and BuildPayloadLocked filters.
func TestCoverageElevation_MaterializedViewCoreAndErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()

	// excludeStarterPlanIfRealExists skips cancelled plans; comparePlanNodes tie-breaks.
	plans := []*PlanNode{
		{ID: defaultAlphaPriorityPlanID, Title: "Starter", Status: objects.ObjectStatusActive},
		{ID: "PRI-CANC", Title: "Cancelled", Status: "cancelled"},
	}
	assert.Len(t, excludeStarterPlanIfRealExists(plans), 2)
	assert.True(t, comparePlanNodes(&PlanNode{ID: "A", Status: objects.ObjectStatusInProgress, ActiveOrder: 0}, &PlanNode{ID: "B", Status: objects.ObjectStatusInProgress, ActiveOrder: 1}))
	assert.False(t, comparePlanNodes(&PlanNode{ID: "A", Status: objects.ObjectStatusActive, ActiveOrder: 0}, &PlanNode{ID: "B", Status: objects.ObjectStatusActive, ActiveOrder: 1}))
	assert.True(t, comparePlanNodes(&PlanNode{ID: "A", Status: objects.ObjectStatusActive, ActiveOrder: 1}, &PlanNode{ID: "B", Status: objects.ObjectStatusActive, ActiveOrder: 0}))
	assert.True(t, comparePlanNodes(&PlanNode{ID: "A", Status: objects.ObjectStatusActive, ActiveOrder: 2}, &PlanNode{ID: "B", Status: objects.ObjectStatusActive, ActiveOrder: 2}))
	assert.Equal(t, 6, rankPlanStatus("mystery"))

	instDone, cueDone := EvaluatePhiHunger(map[string]int{"completed": 2}, nil)
	assert.Equal(t, "shutdown", instDone)
	assert.Empty(t, cueDone)
	instPlanned, cuePlanned := EvaluatePhiHunger(map[string]int{"planned": 1}, nil)
	assert.Equal(t, "continue", instPlanned)
	assert.Empty(t, cuePlanned)

	dispatch := EvaluatePhiDispatch([]*TaskNode{{ID: "T1", AssigneePersonaRef: "PER-1", Status: objects.ObjectStatusComplete}})
	assert.Empty(t, dispatch)

	// ScanFromStorage error propagation for plans, backlogs, sessions, and tasks.
	view := NewWhatsNextMaterializedView(t.TempDir())
	planErrSP := &boundaryCoverageStorage{listFn: func(context.Context, *pkgctx.SecurityContext, storage.ListFilter) (*storage.QueryResult, error) {
		return nil, errors.New("plan list err")
	}}
	require.Error(t, view.ScanFromStorageWithSecurity(ctx, planErrSP, sec))

	bliErrSP := &boundaryCoverageStorage{listFn: func(_ context.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (*storage.QueryResult, error) {
		if f.Kind == objects.KindPriorityPlan {
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: ""},
				{objects.FieldKeyID: "PRI-F", objects.FieldKeyTitle: "Float Order", objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyActiveOrder: float64(2)},
			}}, nil
		}
		return nil, errors.New("bli list err")
	}}
	require.Error(t, view.ScanFromStorageWithSecurity(ctx, bliErrSP, sec))

	softErrSP := &boundaryCoverageStorage{listFn: func(_ context.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (*storage.QueryResult, error) {
		switch f.Kind {
		case objects.KindPriorityPlan:
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "PRI-1", objects.FieldKeyTitle: "P", objects.FieldKeyStatus: objects.ObjectStatusActive}}}, nil
		case objects.KindBacklogItem:
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: ""}}}, nil
		default:
			return nil, errors.New("soft err")
		}
	}}
	require.NoError(t, view.ScanFromStorageWithSecurity(ctx, softErrSP, sec))

	// ApplyLifecycleEvent nil, new/existing AgentTask, new/existing ConvergenceSession.
	view.ApplyLifecycleEvent(nil)
	view.ApplyLifecycleEvent(&lifecycle.LifecycleEvent{EventType: lifecycle.EventTypeStatusTransition, Kind: objects.KindAgentTask, ID: "ATK-1", ToStatus: objects.ObjectStatusProposed})
	view.ApplyLifecycleEvent(&lifecycle.LifecycleEvent{EventType: lifecycle.EventTypeStatusTransition, Kind: objects.KindAgentTask, ID: "ATK-1", ToStatus: objects.ObjectStatusInProgress})
	view.ApplyLifecycleEvent(&lifecycle.LifecycleEvent{EventType: lifecycle.EventTypeStatusTransition, Kind: objects.KindAgentTask, ID: "ATK-2", ToStatus: objects.ObjectStatusProposed})
	view.ApplyLifecycleEvent(&lifecycle.LifecycleEvent{EventType: lifecycle.EventTypeStatusTransition, Kind: objects.KindConvergenceSession, ID: "CVS-1", ToStatus: objects.ObjectStatusActive})
	view.ApplyLifecycleEvent(&lifecycle.LifecycleEvent{EventType: lifecycle.EventTypeStatusTransition, Kind: objects.KindConvergenceSession, ID: "CVS-1", ToStatus: "paused"})
	view.ApplyLifecycleEvent(&lifecycle.LifecycleEvent{EventType: lifecycle.EventTypeStatusTransition, Kind: objects.KindConvergenceSession, ID: "CVS-2", ToStatus: objects.ObjectStatusActive})

	view.hasNonStarterStrategic = true
	view.plans[defaultAlphaPriorityPlanID] = &PlanNode{ID: defaultAlphaPriorityPlanID, Title: "Starter", Status: objects.ObjectStatusActive}
	view.plans["PRI-NOTITLE"] = &PlanNode{ID: "PRI-NOTITLE", Title: "", Status: objects.ObjectStatusActive}
	payload := view.BuildPayloadLocked()
	assert.Len(t, payload.Tasks, 2)
	assert.Len(t, payload.ConvergenceSessions, 2)
}

// TestCoverageElevation_MaterializedViewRecoveryAndWAL exercises SaveToLiteFile
// fallback errors, IsCachedPlanStale halted/float branches, GetOrRecoverPayload
// ActivePlans fallback, TriggerAsyncRebuild error path, WaitForReconcile timeout,
// nil-receiver WAL subscriber guards, and fallback WAL polling.
func TestCoverageElevation_MaterializedViewRecoveryAndWAL(t *testing.T) {
	ctx := context.Background()

	// SaveToLiteFile with engine=nil and blocked .zqk/state dir.
	blocked := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(blocked, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(blocked, paths.ProjectDataDir, paths.StateDir), []byte("file"), paths.FilePerm600))
	noEng := NewWhatsNextMaterializedView(blocked)
	noEng.engine = nil
	require.Error(t, noEng.SaveToLiteFile())

	// IsCachedPlanStale: halted status + blank ID & float64 active_order in list.
	haltedSP := &boundaryCoverageStorage{
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyID: "PRI-H", objects.FieldKeyStatus: "halted"}, nil
		},
	}
	assert.True(t, IsCachedPlanStale(ctx, haltedSP, &WhatsNextPriorityPlan{ID: "PRI-H", Status: objects.ObjectStatusActive}))

	floatOrderSP := &boundaryCoverageStorage{
		readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
			return map[string]any{objects.FieldKeyID: "PRI-2", objects.FieldKeyStatus: objects.ObjectStatusActive}, nil
		},
		listFn: func(context.Context, *pkgctx.SecurityContext, storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: ""},
				{objects.FieldKeyID: "PRI-1", objects.FieldKeyTitle: "First", objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyActiveOrder: float64(1)},
				{objects.FieldKeyID: "PRI-2", objects.FieldKeyTitle: "Second", objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyActiveOrder: float64(2)},
			}}, nil
		},
	}
	assert.True(t, IsCachedPlanStale(ctx, floatOrderSP, &WhatsNextPriorityPlan{ID: "PRI-2", Status: objects.ObjectStatusActive}))

	// GetOrRecoverPayload with nil LeadPlan and completed ActivePlans[0] + nil storage.
	recRoot := t.TempDir()
	litePath := WhatsNextLiteFilePath(recRoot)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(litePath), paths.DirPerm755))
	envData, err := json.Marshal(accumulator.Envelope[*WhatsNextLitePayload]{
		SchemaVersion:  MaterializedViewSchemaVersion,
		MaterializedAt: time.Now().UTC(),
		Payload: &WhatsNextLitePayload{
			SchemaVersion: MaterializedViewSchemaVersion,
			ActivePlans: []WhatsNextPriorityPlan{
				{ID: "PRI-DONE", Title: "Done", Status: objects.ObjectStatusComplete},
				{ID: "PRI-OPEN", Title: "Open", Status: objects.ObjectStatusActive},
			},
		},
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(litePath, envData, paths.FilePerm600))
	recovered, err := GetOrRecoverPayload(ctx, nil, recRoot, DefaultStalenessTolerance)
	require.NoError(t, err)
	assert.True(t, recovered.Stale)
	require.Len(t, recovered.ActivePlans, 1)

	// TriggerAsyncRebuild error path + WaitForReconcile(0) when reconciling.
	WaitForReconcile(2 * time.Second)
	failSP := &boundaryCoverageStorage{listFn: func(context.Context, *pkgctx.SecurityContext, storage.ListFilter) (*storage.QueryResult, error) {
		return nil, errors.New("scan fail")
	}}
	assert.True(t, TriggerAsyncRebuild(t.TempDir(), failSP))
	assert.True(t, WaitForReconcile(2*time.Second))

	atomic.StoreUint32(&isReconciling, 1)
	assert.False(t, WaitForReconcile(0))
	atomic.StoreUint32(&isReconciling, 0)
}

// TestCoverageElevation_MaterializedViewWALFallback exercises nil-receiver WAL
// subscriber guards, engine=nil fallback polling, and accumulator registry init.
func TestCoverageElevation_MaterializedViewWALFallback(t *testing.T) {
	ctx := context.Background()

	var nilView *WhatsNextMaterializedView
	nilView.StartBackgroundWALSubscriber(ctx, nil)
	nilView.WaitBackgroundWALSubscribers()

	walRoot := t.TempDir()
	wal, err := lifecycle.NewLifecycleEventWAL(walRoot)
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := wal.Close(); closeErr != nil {
			t.Errorf("close wal: %v", closeErr)
		}
	})
	require.NoError(t, wal.Append(&lifecycle.LifecycleEvent{EventType: lifecycle.EventTypeStatusTransition, Kind: objects.KindPriorityPlan, ID: "PRI-W1", ToStatus: objects.ObjectStatusActive}))
	require.NoError(t, wal.Sync())

	fbView := NewWhatsNextMaterializedView(walRoot)
	fbView.engine = nil
	subCtx, subCancel := context.WithCancel(ctx)
	updCh := make(chan struct{}, 2)
	fbView.StartBackgroundWALSubscriber(subCtx, updCh)
	select {
	case <-updCh:
	case <-time.After(2 * time.Second):
		subCancel()
		fbView.WaitBackgroundWALSubscribers()
		t.Fatal("fallback WAL subscriber did not deliver update")
	}
	subCancel()
	fbView.WaitBackgroundWALSubscribers()

	regCtx, regCancel := context.WithCancel(ctx)
	subs := accumulator.StartAllSubscribers(regCtx, t.TempDir())
	regCancel()
	accumulator.WaitAllSubscribers(subs)
}

// TestCoverageElevation_TelemetryFeedbackBoundaries exercises remaining error
// and defaulting branches in telemetry_feedback.go.
func TestCoverageElevation_TelemetryFeedbackBoundaries(t *testing.T) {
	t.Parallel()

	// Negative duration fails Validate inside ParsePipelineTelemetryBytes.
	_, err := ParsePipelineTelemetryBytes([]byte(`{"duration_ms":-5}`))
	require.ErrorIs(t, err, ErrNegativeDuration)

	// Missing schema defaults; DurationMs populates Duration.
	parsed, err := ParsePipelineTelemetryBytes([]byte(`{"run_id":"r1","duration_ms":2500}`))
	require.NoError(t, err)
	assert.Equal(t, PipelineTelemetrySchema, parsed.Schema)
	assert.Equal(t, 2500*time.Millisecond, parsed.Duration)

	// IngestPipelineTelemetry fails when state dir path is a regular file.
	blocked := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(blocked, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(paths.StateDirPath(blocked), []byte("x"), paths.FilePerm600))
	require.Error(t, IngestPipelineTelemetry(blocked, &PipelineTelemetrySummary{RunID: "r2", Status: StatusPassed}))

	// EvaluatePipelineConvergenceCue: passed without ActionAdvanceCycle -> "", failed with empty category/action -> defaults.
	assert.Equal(t, "", EvaluatePipelineConvergenceCue(&PipelineTelemetrySummary{Status: StatusPassed, RecommendedAction: ActionNone}))
	cue := EvaluatePipelineConvergenceCue(&PipelineTelemetrySummary{RunID: "r3", Status: StatusFailed, FailedSteps: 2})
	assert.Contains(t, cue, "pipeline failure")
	assert.Contains(t, cue, ActionTriageFailures)
}

// TestCoverageElevation_WhatsNextHelpersAndStarterFallback exercises uncovered
// helpers in whatsnext.go: IsStarterOnboardingPlanID, security ctx resolution,
// HasNonStarterStrategicObjects, FindExplicitPlanObject strategic fallback,
// filterStarterPlanCandidates, fallbackStarterPlan, scoring, and error paths.
func TestCoverageElevation_WhatsNextHelpersAndStarterFallback(t *testing.T) {
	t.Parallel()

	assert.True(t, IsStarterOnboardingPlanID(" "+defaultAlphaPriorityPlanID+" "))
	assert.False(t, IsStarterOnboardingPlanID("PRI-OTHER"))

	customSec := pkgctx.NewSystemSecurityContext()
	ctxWithSec := pkgctx.WithSecurityContext(context.Background(), customSec)
	assert.Equal(t, customSec, resolveWhatsNextSecurityContext(ctxWithSec))

	assert.False(t, HasNonStarterStrategicObjects(ctxWithSec, nil))
	errSP := &boundaryCoverageStorage{listFn: func(context.Context, *pkgctx.SecurityContext, storage.ListFilter) (*storage.QueryResult, error) {
		return nil, errors.New("list err")
	}}
	assert.False(t, HasNonStarterStrategicObjects(ctxWithSec, errSP))

	cancelledSP := &boundaryCoverageStorage{listFn: func(_ context.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (*storage.QueryResult, error) {
		if f.Kind == objects.KindGoal {
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "GOAL-CANC", objects.FieldKeyStatus: "cancelled"}}}, nil
		}
		return &storage.QueryResult{}, nil
	}}
	assert.False(t, HasNonStarterStrategicObjects(ctxWithSec, cancelledSP))

	// FindExplicitPlanObject falls back to strategic_plan ById query.
	stratSP := &boundaryCoverageStorage{listFn: func(_ context.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (*storage.QueryResult, error) {
		if f.Kind == objects.KindStrategicPlan {
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "STRAT-1", objects.FieldKeyTitle: "S", objects.FieldKeyStatus: objects.ObjectStatusActive}}}, nil
		}
		return &storage.QueryResult{}, nil
	}}
	obj, ok := FindExplicitPlanObject(ctxWithSec, stratSP, customSec, "STRAT-1", nil)
	require.True(t, ok)
	assert.Equal(t, "STRAT-1", obj[objects.FieldKeyID])

	// filterStarterPlanCandidates explicit starter + non-starter discovery.
	starterOnly := []map[string]any{{objects.FieldKeyID: defaultAlphaPriorityPlanID}}
	kept, keptReal := filterStarterPlanCandidates(starterOnly, defaultAlphaPriorityPlanID, false)
	assert.Len(t, kept, 1)
	assert.False(t, keptReal)
	mixed := []map[string]any{{objects.FieldKeyID: defaultAlphaPriorityPlanID}, {objects.FieldKeyID: "PRI-REAL"}}
	filtered, hasReal := filterStarterPlanCandidates(mixed, "", false)
	assert.True(t, hasReal)
	assert.Len(t, filtered, 1)

	// fallbackStarterPlan: complete -> empty; active w/ 0 BLIs -> empty; active w/ 1 BLI -> selected.
	doneStarterSP := &boundaryCoverageStorage{readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
		return map[string]any{objects.FieldKeyID: defaultAlphaPriorityPlanID, objects.FieldKeyStatus: objects.ObjectStatusComplete}, nil
	}}
	id, summ := fallbackStarterPlan(ctxWithSec, doneStarterSP, nil)
	assert.Empty(t, id)
	assert.Nil(t, summ)

	emptyStarterSP := &boundaryCoverageStorage{readFn: func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
		return map[string]any{objects.FieldKeyID: defaultAlphaPriorityPlanID, objects.FieldKeyStatus: objects.ObjectStatusActive}, nil
	}}
	id, summ = fallbackStarterPlan(ctxWithSec, emptyStarterSP, nil)
	assert.Empty(t, id)
	assert.Nil(t, summ)

	fueledStarterSP := &boundaryCoverageStorage{
		readFn: emptyStarterSP.readFn,
		listFn: func(context.Context, *pkgctx.SecurityContext, storage.ListFilter) (*storage.QueryResult, error) {
			return &storage.QueryResult{Objects: []map[string]any{{
				objects.FieldKeyID:              "BLI-1",
				objects.FieldKeyPriorityPlanRef: defaultAlphaPriorityPlanID,
				objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
			}}}, nil
		},
	}
	id, summ = fallbackStarterPlan(ctxWithSec, fueledStarterSP, nil)
	assert.Equal(t, defaultAlphaPriorityPlanID, id)
	require.NotNil(t, summ)
}

// TestCoverageElevation_WhatsNextScoringAndStorageErrors exercises scoring
// edge cases, SelectBestCandidatePlan nil fallback, persona/backlog error paths,
// and listActiveOrPausedConvergenceSessions errors.
func TestCoverageElevation_WhatsNextScoringAndStorageErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	assert.Nil(t, SelectBestCandidatePlan(nil, 0, []map[string]any{{objects.FieldKeyStatus: objects.ObjectStatusComplete}}))
	assert.Equal(t, 0, residualTheaterLeadPenaltyFor(nil))
	assert.Nil(t, GetAgentPersonaIDs(ctx, nil, ""))

	errSP := &boundaryCoverageStorage{listFn: func(context.Context, *pkgctx.SecurityContext, storage.ListFilter) (*storage.QueryResult, error) {
		return nil, errors.New("boom")
	}}
	assert.Equal(t, 0, countOpenLinkedBLIs(ctx, errSP, "PRI-1", nil))
	assert.Equal(t, 0, countLinkedBLIs(ctx, errSP, "PRI-1"))
	assert.Empty(t, countBacklogByStatus(ctx, errSP, "PRI-1", nil, nil))
	assert.Nil(t, listActiveOrPausedConvergenceSessions(ctx, errSP))

	// scoreAndSelectWhatsNextPlan skips empty IDs and non-execution-ready plans when executionReady=true.
	sp := &boundaryCoverageStorage{listFn: func(_ context.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (*storage.QueryResult, error) {
		switch f.Kind {
		case objects.KindBacklogItem:
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: "BLI-1", objects.FieldKeyPriorityPlanRef: "PRI-EXEC", objects.FieldKeyStatus: objects.ObjectStatusPlanned, objects.FieldKeyPersonaRefs: []string{"PER-OTHER"}},
				{objects.FieldKeyID: "BLI-2", objects.FieldKeyPriorityPlanRef: "PRI-EXEC", objects.FieldKeyStatus: objects.ObjectStatusBlocked, objects.FieldKeyPersonaRefs: []string{"PER-ME"}},
				{objects.FieldKeyID: "BLI-3", objects.FieldKeyPriorityPlanRef: "PRI-EXEC", objects.FieldKeyStatus: objects.ObjectStatusPlanned, objects.FieldKeyPersonaRefs: []string{"PER-ME"}},
				{objects.FieldKeyID: "BLI-4", objects.FieldKeyPriorityPlanRef: "PRI-EXEC", objects.FieldKeyStatus: ""},
			}}, nil
		case objects.KindPersona:
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: "PER-EMPTY", objects.FieldKeyRole: ""}}}, nil
		case objects.KindConvergenceSession:
			return &storage.QueryResult{Objects: []map[string]any{{objects.FieldKeyID: ""}}}, nil
		}
		return &storage.QueryResult{}, nil
	}}

	cands := []map[string]any{
		{objects.FieldKeyID: ""},
		{objects.FieldKeyID: "PRI-EXEC", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyTitle: "Exec", objects.FieldKeyStatus: objects.ObjectStatusInProgress},
		{objects.FieldKeyID: "PRI-GROOM", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyTitle: "Groom", objects.FieldKeyStatus: objects.ObjectStatusGrooming},
	}
	bestID, _, active := scoreAndSelectWhatsNextPlan(ctx, sp, cands, []string{"PER-ME"})
	assert.Equal(t, "PRI-EXEC", bestID)
	assert.Len(t, active, 2)

	counts := countBacklogByStatus(ctx, sp, "PRI-EXEC", nil, nil)
	assert.Equal(t, 1, counts["unknown"])
	assert.Empty(t, listActiveOrPausedConvergenceSessions(ctx, sp))

	secCtx := pkgctx.NewSystemSecurityContext()
	secCtx.Roles = []string{"engineer"}
	assert.Empty(t, GetAgentPersonaIDs(pkgctx.WithSecurityContext(ctx, secCtx), sp, ""))
	assert.Nil(t, GetAgentPersonaIDs(pkgctx.WithSecurityContext(ctx, secCtx), errSP, ""))

	// resolvePersonaIDs via peer_seats.json.
	root := t.TempDir()
	seatsPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "mesh", "peer_seats.json")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(seatsPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(seatsPath, []byte(`{"seats":{"seat-dev":{"persona_ref":"PER-SEAT-DEV"}}}`), paths.FilePerm600))
	assert.Equal(t, []string{"PER-SEAT-DEV"}, resolvePersonaIDs(ctx, sp, root, "", "seat-dev"))
}

// TestCoverageElevation_ExecuteMeasureAndTelemetry exercises Execute with
// convergence measure subprocess execution (valid JSON with next_action, invalid
// JSON, non-zero exit with stderr, and no-session skip) plus LLMSpend and
// multi-plan Execute enrichment.
func TestCoverageElevation_ExecuteMeasureAndTelemetry(t *testing.T) {
	origResolve := resolveZQKCLIExecutable
	t.Cleanup(func() { resolveZQKCLIExecutable = origResolve })

	binDir := t.TempDir()
	okScript := filepath.Join(binDir, "ok_zqk.sh")
	require.NoError(t, fileutil.WriteFile(okScript, []byte("#!/bin/sh\nprintf '%s\\n' '{\"convergence_session_id\":\"CVS-1\",\"suggested_convergence_session_fields\":{\"next_action\":\"promote\"}}'\n"), 0o755))

	badJSONScript := filepath.Join(binDir, "bad_json.sh")
	require.NoError(t, fileutil.WriteFile(badJSONScript, []byte("#!/bin/sh\nprintf '%s\\n' '{not-json'\n"), 0o755))

	failScript := filepath.Join(binDir, "fail_zqk.sh")
	require.NoError(t, fileutil.WriteFile(failScript, []byte("#!/bin/sh\nprintf '%s\\n' 'measure failed' >&2\nexit 1\n"), 0o755))

	root := t.TempDir()
	ledgerPath := paths.LLMUsageLedgerPath(root)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(ledgerPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(ledgerPath, []byte(`{"timestamp":"`+time.Now().UTC().Format(time.RFC3339)+`","model":"m1","total_tokens":50,"cost_usd":0.01}`+"\n"), paths.FilePerm600))

	sp := &boundaryCoverageStorage{listFn: func(_ context.Context, _ *pkgctx.SecurityContext, f storage.ListFilter) (*storage.QueryResult, error) {
		switch f.Kind {
		case objects.KindPriorityPlan:
			if f.Filters[objects.FieldKeyStatus] == objects.ObjectStatusInProgress {
				return &storage.QueryResult{Objects: []map[string]any{
					{objects.FieldKeyID: "PRI-1", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyTitle: "Plan 1", objects.FieldKeyStatus: objects.ObjectStatusInProgress},
					{objects.FieldKeyID: "PRI-2", objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyTitle: "Plan 2", objects.FieldKeyStatus: objects.ObjectStatusInProgress},
				}}, nil
			}
		case objects.KindConvergenceSession:
			return &storage.QueryResult{Objects: []map[string]any{
				{objects.FieldKeyID: "CVS-1", objects.FieldKeyTitle: "Data Cell Session", objects.FieldKeyStatus: objects.ObjectStatusActive},
			}}, nil
		}
		return &storage.QueryResult{}, nil
	}}

	// 1. Default session auto-selected + valid JSON with next_action + LLMSpend populated.
	resolveZQKCLIExecutable = func() (string, error) { return okScript, nil }
	out, err := Execute(context.Background(), sp, root, &QueryRequest{})
	require.NoError(t, err)
	require.NotNil(t, out.MeasureCompressed)
	assert.Equal(t, "promote", out.MeasureCompressed["next_action_suggested"])
	require.NotNil(t, out.LLMSpend)
	WaitForReconcile(2 * time.Second)

	// 2. Explicit SessionID + invalid JSON -> MeasureError set.
	resolveZQKCLIExecutable = func() (string, error) { return badJSONScript, nil }
	outBad, err := Execute(context.Background(), sp, root, &QueryRequest{SessionID: "CVS-EXP"})
	require.NoError(t, err)
	assert.NotEmpty(t, outBad.MeasureError)
	WaitForReconcile(2 * time.Second)

	// 3. Subprocess exit error with stderr.
	resolveZQKCLIExecutable = func() (string, error) { return failScript, nil }
	_, err = RunSchedulerConvergenceMeasureJSON(root, "CVS-EXP")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "measure failed")

	// 4. SkipMeasure=false with no session -> MeasureSkipReason set.
	outNoSess := &WhatsNextOut{}
	populateConvergenceMeasure(root, &QueryRequest{}, nil, outNoSess)
	assert.Contains(t, outNoSess.MeasureSkipReason, "no --session-id")
}
