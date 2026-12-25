package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type failingQAPort struct {
	err error
}

func (p *failingQAPort) LoadQADashboard(_ context.Context, _ string, _ storage.ObjectStorageProvider) (*QADashboardPayload, error) {
	return nil, p.err
}

func (p *failingQAPort) RescanQADashboard(_ context.Context, _ string, _ storage.ObjectStorageProvider) (*QADashboardPayload, error) {
	return nil, p.err
}

func newMapBackedStorage(byKind map[string][]map[string]any, listErr map[string]error, countVal int) *mockStorageProvider {
	return &mockStorageProvider{
		listFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
			if err := listErr[filter.Kind]; err != nil {
				return nil, err
			}
			objs := byKind[filter.Kind]
			return &storage.QueryResult{Objects: objs}, nil
		},
		countFn: func(_ context.Context, _ *pkgctx.SecurityContext, _ storage.ListFilter) (int, error) {
			return countVal, nil
		},
	}
}

func writeTestDataFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := fileutil.WriteFile(path, data, paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestUIModel_EditorProfileEnvAndCycleDefault(t *testing.T) {
	envKey := zqkenv.EditorProfile().Name()

	t.Setenv(envKey, "pro")
	mPro := NewUIModelWithPorts(t.TempDir(), "state", DataPorts{})
	defer mPro.Close()
	if mPro.EditorProfile != ProfilePro {
		t.Fatalf("pro env profile = %q, want %q", mPro.EditorProfile, ProfilePro)
	}

	t.Setenv(envKey, "jedi")
	mJedi := NewUIModelWithPorts(t.TempDir(), "state", DataPorts{})
	defer mJedi.Close()
	if mJedi.EditorProfile != ProfileJedi {
		t.Fatalf("jedi env profile = %q, want %q", mJedi.EditorProfile, ProfileJedi)
	}

	mJedi.EditorProfile = "unknown-profile"
	mJedi.CycleEditorProfile()
	if mJedi.EditorProfile != ProfileNewb {
		t.Fatalf("CycleEditorProfile(unknown) = %q, want %q", mJedi.EditorProfile, ProfileNewb)
	}
}

func TestUIModel_RefreshMutationsAuditDynamicMessageAndTriggerErrors(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	statePort := &stubStatePort{
		mutations: []JournalMutation{
			{ID: "MUT-1", StreamKind: "change_journal_entry", ChangeType: "OBJECT_CREATION", ObjectRef: "backlog_item:BLI-1"},
			{ID: "MUT-2", StreamKind: "change_journal_entry", ChangeType: "OBJECT_UPDATE", ObjectRef: "backlog_item:BLI-2"},
			{ID: "AUD-1", StreamKind: "audit_event", ChangeType: "COMMAND_EXECUTION", ObjectRef: "cmd:a", Actor: "agent-a"},
			{ID: "AUD-2", StreamKind: "audit_event", ChangeType: "COMMAND_EXECUTION", ObjectRef: "cmd:b", CreatedBy: "agent-b"},
		},
	}

	emptyModel := NewUIModel("", "state")
	defer emptyModel.Close()
	emptyModel.RefreshDynamicMessage()
	if emptyModel.GetDynamicMessage() != "" {
		t.Fatalf("expected empty dynamic message for blank root, got %q", emptyModel.GetDynamicMessage())
	}

	chatPath := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "ide-hooks", "agent_chat_channel.jsonl")
	writeTestDataFile(t, chatPath, []byte("\n{\"kind\":\"backlog_item\",\"operation\":\"update\",\"object_id\":\"BLI-404\"}\n\n"))

	m := NewUIModelWithPorts(root, "state", DataPorts{State: statePort})
	defer m.Close()
	m.RefreshMutations()
	if len(m.Mutations) != 2 || m.Mutations[0].ID != "MUT-2" || m.Mutations[1].ID != "MUT-1" {
		t.Fatalf("RefreshMutations reversal failed: %+v", m.Mutations)
	}
	if got := m.GetDynamicMessage(); !strings.Contains(got, "backlog_item update: BLI-404") {
		t.Fatalf("RefreshDynamicMessage fallback = %q", got)
	}

	m.RefreshAuditEvents()
	if len(m.AuditEvents) != 2 || m.AuditEvents[0].ID != "AUD-2" || m.AuditEvents[1].ID != "AUD-1" {
		t.Fatalf("RefreshAuditEvents reversal failed: %+v", m.AuditEvents)
	}

	// Block .zqk/scheduler with a regular file so queue enqueue fails deterministically.
	blockedRoot := t.TempDir()
	writeTestDataFile(t, filepath.Join(blockedRoot, paths.ProjectDataDir, paths.SchedulerDir), []byte("not-a-dir"))
	mBlocked := NewUIModel(blockedRoot, "health")
	defer mBlocked.Close()
	mBlocked.ActionItems = []ActionCenterItem{{Key: "c", Name: "Cache Check", JobID: "SCH-blocked"}}
	if ok := mBlocked.TriggerActionCenter("c"); !ok || !strings.Contains(mBlocked.GetDynamicMessage(), "Trigger queue error") {
		t.Fatalf("TriggerActionCenter error path = (%v, %q)", ok, mBlocked.GetDynamicMessage())
	}
	if ok := mBlocked.TriggerScheduledJob("SCH-blocked", 0); !ok || !strings.Contains(mBlocked.GetDynamicMessage(), "Trigger queue error") {
		t.Fatalf("TriggerScheduledJob error path = (%v, %q)", ok, mBlocked.GetDynamicMessage())
	}
}

func TestUIModel_HealthTrayAndDiagnosticTailBoundaries(t *testing.T) {
	restoreFD := SetFDUsageProbeForTest(nil)
	defer restoreFD()

	badTrayRoot := t.TempDir()
	writeTestDataFile(t, filepath.Join(badTrayRoot, paths.ProjectDataDir, "tray.yaml"), []byte(":::invalid-yaml\n\t["))
	mBadTray := NewUIModel(badTrayRoot, "health")
	defer mBadTray.Close()
	mBadTray.ensureActionItems()
	if len(mBadTray.ActionItems) < 6 {
		t.Fatalf("expected default actions on invalid tray.yaml, got %d", len(mBadTray.ActionItems))
	}

	root := t.TempDir()
	customTray := "version: 1\nentries:\n" +
		"  - name: custom-one\n    description: First custom shortcut\n    argv: [status]\n" +
		"  - name: custom-two\n    description: Second custom shortcut\n    argv: [status]\n" +
		"  - name: custom-three-overflow\n    description: Overflow shortcut\n    argv: [status]\n"
	writeTestDataFile(t, filepath.Join(root, paths.ProjectDataDir, "tray.yaml"), []byte(customTray))
	m := NewUIModel(root, "health")
	defer m.Close()
	m.ensureActionItems()
	if len(m.ActionItems) != 8 {
		t.Fatalf("ActionItems with 3 custom entries = %d, want 8", len(m.ActionItems))
	}

	m.ActionItems[0].IsTriggered = true
	m.ActionItems[0].TriggeredAt = time.Now().Add(-10 * time.Second)
	m.refreshActionItemStatuses()
	if m.ActionItems[0].Status != "completed" {
		t.Fatalf("expired triggered item status = %q, want completed", m.ActionItems[0].Status)
	}

	if st, ok := m.lookupJobDiagnosticStatus("SCH-none"); ok || st != "" {
		t.Fatalf("missing diagnostics file = (%q, %v), want (\"\", false)", st, ok)
	}
	padding := strings.Repeat("{\"job_id\":\"OTHER\",\"status\":\"ignored\"}\n", 7500)
	diagTail := padding + "not-json SCH-tail-test\n{\"job_id\":\"SCH-tail-test\",\"status\":\"mystery\",\"event_type\":\"unknown_ev\"}\n"
	writeTestDataFile(t, filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, "diagnostics.jsonl"), []byte(diagTail))
	if st, ok := m.lookupJobDiagnosticStatus("SCH-tail-test"); ok || st != "" {
		t.Fatalf("unclassified tail diagnostic = (%q, %v), want (\"\", false)", st, ok)
	}
}

func TestUIModel_HealthCacheHygieneAndDaemonStatusBoundaries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	m := NewUIModel(root, "health")
	defer m.Close()

	cachePayload := map[string]any{
		"version": "1",
		"updated": time.Now().Add(-30 * time.Minute),
		"by_kind": map[string]any{
			"backlog_item": map[string]any{
				"path_prefix": "process/backlog_item",
				"entries": []map[string]any{
					{"id": "BLI-2", "path": "BLI-2.yaml", "issues": []map[string]any{{"tier": 2, "category": "lint", "message": "warn two"}}},
					{"id": "BLI-1", "path": "BLI-1.yaml", "issues": []map[string]any{{"tier": 2, "category": "lint", "message": "warn one", "auto_fixable": true}}},
				},
			},
		},
	}
	cacheBytes, err := json.Marshal(cachePayload)
	if err != nil {
		t.Fatalf("marshal cache: %v", err)
	}
	writeTestDataFile(t, filepath.Join(root, paths.ProjectDataDir, paths.CacheDir, paths.ValidationCacheFile), cacheBytes)

	violations, _, t2, _, _, updated := m.loadValidationCacheViolations()
	if len(violations) != 2 || violations[0].ObjectID != "BLI-1" || t2 != 2 {
		t.Fatalf("validation cache sort/counts mismatch: %+v (t2=%d)", violations, t2)
	}
	if freshness := formatCacheFreshness(updated, true); !strings.HasPrefix(freshness, "STALE") {
		t.Fatalf("formatCacheFreshness(30m ago) = %q, want STALE prefix", freshness)
	}
	if resolveHealthOverallStatus(0, 1, 0, true) != "ATTENTION" ||
		resolveHealthOverallStatus(0, 0, 1, true) != "NOTICE" ||
		resolveHealthOverallStatus(0, 0, 0, true) != "HEALTHY" {
		t.Fatal("resolveHealthOverallStatus returned unexpected status for T2/T3/clean cases")
	}

	m.TSDB = &TSDBTelemetry{
		HygieneStats: TSDBHygieneStats{
			OpenFileDescriptors: 12, MaxFileDescriptors: 1024,
			StaleLocksCount: 2, TotalStorageFiles: 44, StorageSizeStr: "2.4 MB",
		},
	}
	stale, known, openFD, maxFD, files, sizeStr := m.resolveHygieneStats()
	if !known || stale != 2 || openFD != 12 || maxFD != 1024 || files != 44 || sizeStr != "2.4 MB" {
		t.Fatalf("resolveHygieneStats(full TSDB) = (%d, %v, %d, %d, %d, %q)", stale, known, openFD, maxFD, files, sizeStr)
	}
	m.TSDB = &TSDBTelemetry{HygieneStats: TSDBHygieneStats{TotalStorageFiles: 18, StorageSizeStr: "512 KB"}}
	if _, known, _, _, files, sizeStr = m.resolveHygieneStats(); known || files != 18 || sizeStr != "512 KB" {
		t.Fatalf("resolveHygieneStats(partial TSDB) = (known=%v, files=%d, size=%q)", known, files, sizeStr)
	}

	for _, tc := range []struct {
		state      overseer.ActualState
		wantStatus string
		wantUptime string
	}{
		{overseer.ActualStateBackoff, "BACKOFF", "--"},
		{overseer.ActualStateCrashed, "CRASHED", "--"},
		{overseer.ActualStateStopped, "STOPPED", "--"},
		{overseer.ActualState("custom"), "UNKNOWN", "N/A"},
	} {
		st, up := formatDaemonStatus(overseer.DaemonStatus{ActualState: tc.state})
		if st != tc.wantStatus || up != tc.wantUptime {
			t.Errorf("formatDaemonStatus(%q) = (%q, %q), want (%q, %q)", tc.state, st, up, tc.wantStatus, tc.wantUptime)
		}
	}

	writeTestDataFile(t, overseer.DefaultRegistryPath(root), []byte("{corrupt-json"))
	if rows, total := loadRegistryDaemonRows(root, "stopped", "STOPPED", "--"); rows != nil || total != 0 {
		t.Fatalf("corrupt registry rows = (%v, %d), want (nil, 0)", rows, total)
	}
}

func buildFullPMTestObjects() map[string][]map[string]any {
	cmdMetrics := make([]map[string]any, 0, 10)
	for i := 0; i < 10; i++ {
		cmdMetrics = append(cmdMetrics, map[string]any{
			objects.FieldKeyID:     fmt.Sprintf("CM-%02d", 10-i),
			"command_name":         fmt.Sprintf("cmd-%d", i),
			"execution_count":      i + 1,
			"duration":             "10ms",
			"last_executed_at":     "2026-01-01T00:00:00Z",
			objects.FieldKeyStatus: "active",
		})
	}
	healthMetrics := make([]map[string]any, 0, 8)
	for i := 0; i < 8; i++ {
		healthMetrics = append(healthMetrics, map[string]any{
			objects.FieldKeyID: fmt.Sprintf("SH-%02d", i),
			"timestamp":        "2026-01-01T12:00:00Z",
			"executions":       i + 2,
			"failures":         0,
		})
	}
	return map[string][]map[string]any{
		objects.KindGoal: {
			{objects.FieldKeyID: "GOAL-2", objects.FieldKeyTitle: "Goal B", objects.FieldKeyStatus: "active"},
			{objects.FieldKeyID: "GOAL-1", objects.FieldKeyTitle: "Goal A", objects.FieldKeyStatus: "active"},
		},
		objects.KindWorkstream: {
			{objects.FieldKeyID: "WS-2", objects.FieldKeyTitle: "WS B", objects.FieldKeyStatus: "active"},
			{objects.FieldKeyID: "WS-1", objects.FieldKeyTitle: "WS A", objects.FieldKeyStatus: "active"},
		},
		objects.KindBacklogItem: {
			{objects.FieldKeyID: "BLI-2", objects.FieldKeyTitle: "Claimed unknown", objects.FieldKeyStatus: "triage", "claimed_by": "seat-1"},
			{objects.FieldKeyID: "BLI-1", objects.FieldKeyTitle: "Unclaimed unknown", objects.FieldKeyStatus: "triage"},
		},
		objects.KindPriorityPlan: {
			{objects.FieldKeyID: "PRI-2", objects.FieldKeyTitle: "Plan B", objects.FieldKeyStatus: "planned"},
			{objects.FieldKeyID: "PRI-1", objects.FieldKeyTitle: "Plan A", objects.FieldKeyStatus: "active"},
		},
		objects.KindRequirement: {
			{objects.FieldKeyID: "REQ-2", objects.FieldKeyTitle: "Req B", objects.FieldKeyStatus: "active"},
			{objects.FieldKeyID: "REQ-1", objects.FieldKeyTitle: "Req A", objects.FieldKeyStatus: "active"},
		},
		objects.KindRiskBlocker: {
			{objects.FieldKeyID: "BLK-2", objects.FieldKeyTitle: "Risk B", objects.FieldKeyStatus: "open", "severity": "high"},
			{objects.FieldKeyID: "BLK-1", objects.FieldKeyTitle: "Risk A", objects.FieldKeyStatus: "open", "severity": "low"},
		},
		objects.KindTechnicalDebt: {
			{objects.FieldKeyID: "TD-2", objects.FieldKeyTitle: "Debt B", objects.FieldKeyStatus: "open", "priority": "P1"},
			{objects.FieldKeyID: "TD-1", objects.FieldKeyTitle: "Debt A", objects.FieldKeyStatus: "open", "priority": "P2"},
		},
		objects.KindCommandMetric:         cmdMetrics,
		objects.KindSchedulerHealthMetric: healthMetrics,
		objects.KindSchedulerJob: {
			{objects.FieldKeyID: "SCH-4", "trigger_type": "event", "event_filter": "object.updated"},
			{objects.FieldKeyID: "SCH-3", "trigger_type": "event"},
			{objects.FieldKeyID: "SCH-2", "trigger_type": "manual"},
			{objects.FieldKeyID: "SCH-1", "interval": "5m"},
			{objects.FieldKeyID: "SCH-0"},
		},
	}
}

func newTestStorageBundle(byKind map[string][]map[string]any, listErr map[string]error, countVal int) (context.Context, *pkgctx.SecurityContext, *mockStorageProvider) {
	return context.Background(), pkgctx.NewSystemSecurityContext(), newMapBackedStorage(byKind, listErr, countVal)
}

func TestUIModel_PMMetricsAndSchedulerSortingAndErrors(t *testing.T) {
	t.Parallel()

	ctx, sec, store := newTestStorageBundle(buildFullPMTestObjects(), nil, 7)

	m := NewUIModelWithPorts(t.TempDir(), "pm", DataPorts{
		QA: &failingQAPort{err: errors.New("qa unavailable")},
	})
	defer m.Close()

	refreshAllModelData(ctx, m, store, sec)
	if len(m.Goals) != 2 || m.Goals[0].ID != "GOAL-1" {
		t.Fatalf("Goals sort mismatch: %+v", m.Goals)
	}
	if len(m.Workstreams) != 2 || m.Workstreams[0].ID != "WS-1" {
		t.Fatalf("Workstreams sort mismatch: %+v", m.Workstreams)
	}
	if m.BacklogSummary.InProgress != 1 || m.BacklogSummary.Planned != 1 {
		t.Fatalf("unknown BLI status tally mismatch: %+v", m.BacklogSummary)
	}
	if len(m.CommandMetrics) != 8 || len(m.SchedulerHealth) != 6 || m.SchedulerHealth[0].Status != "healthy" {
		t.Fatalf("metrics cap/default mismatch: cmd=%d sh=%d", len(m.CommandMetrics), len(m.SchedulerHealth))
	}
	if len(m.SchedulerJobs) != 5 || m.SchedulerJobs[0].ID != "SCH-0" || m.SchedulerJobs[0].Status != "active" {
		t.Fatalf("SchedulerJobs defaults/sort mismatch: %+v", m.SchedulerJobs)
	}

	errStore := newMapBackedStorage(nil, map[string]error{
		objects.KindBacklogItem:  errors.New("bli list failed"),
		objects.KindPriorityPlan: errors.New("plan list failed"),
		objects.KindRequirement:  errors.New("req list failed"),
		objects.KindSchedulerJob: errors.New("job list failed"),
	}, 0)
	mErr := NewUIModel(t.TempDir(), "pm")
	defer mErr.Close()
	mErr.RefreshPM(ctx, errStore, sec)
	mErr.RefreshScheduler(ctx, errStore, sec)
	if len(mErr.SchedulerJobs) != 0 {
		t.Fatalf("expected 0 scheduler jobs on error, got %d", len(mErr.SchedulerJobs))
	}
}

func TestUIModel_QAPayloadAndDetailModalFallbacks(t *testing.T) {
	t.Parallel()

	ctx, sec, store := newTestStorageBundle(nil, nil, 7)

	m := NewUIModel(t.TempDir(), "qa")
	defer m.Close()
	payload := &QADashboardPayload{
		TotalTestCases: 2,
		TestCases: map[string]*TestCaseModel{
			"TST-2": {
				ID:              "TST-2",
				Title:           "Second",
				Status:          objects.ObjectStatusActive,
				Lineage:         &LineageChain{IsIntact: false, BrokenReason: "missing req", BacklogItems: []*LineageNode{{ID: "BLI-10"}}},
				BacklogItemRefs: []string{"BLI-11"},
			},
			"TST-1": {ID: "TST-1", Title: "First", Status: objects.ObjectStatusActive, Lineage: &LineageChain{IsIntact: true}},
		},
		UnboundTestCriteria: []*UnboundCriterionModel{{ID: "CRIT-1", Title: "Unbound", Status: "open"}},
	}
	m.applyQAPayload(ctx, store, sec, payload)
	if len(m.TestCases) != 2 || m.TestCases[0].ID != "TST-1" || m.QASummary.DoDCompliant {
		t.Fatalf("applyQAPayload state mismatch: tcs=%d dod=%v", len(m.TestCases), m.QASummary.DoDCompliant)
	}
	if m.QASummary.VerifiedBLICount != 2 || m.QASummary.TotalBLICount != 7 {
		t.Fatalf("BLI coverage mismatch: verified=%d total=%d", m.QASummary.VerifiedBLICount, m.QASummary.TotalBLICount)
	}

	m.AuditEvents = []JournalMutation{{ID: "AUD-9", CreatedAt: 1700000000, Actor: "fallback-actor", Operation: "update", ObjectRef: "BLI-1"}}
	m.ActiveTab = TabAudit
	m.SelectedIndex = 0
	m.OpenSelectedItemDetail()
	if m.DetailModal == nil || m.DetailModal.Actor != "fallback-actor" {
		t.Fatalf("openAuditDetail fallback actor mismatch: %+v", m.DetailModal)
	}

	m.ActiveTab = TabQA
	m.SelectedIndex = 1
	m.OpenSelectedItemDetail()
	if m.DetailModal == nil || !strings.Contains(strings.Join(m.DetailModal.Lineage, "\n"), "BROKEN") {
		t.Fatalf("openQADetail broken lineage mismatch: %+v", m.DetailModal)
	}
}

func TestTUI_InputViewportAndStateAuditRenderingBoundaries(t *testing.T) {
	t.Parallel()

	m := NewUIModelWithPorts(t.TempDir(), "state", DataPorts{
		State: &stubStatePort{badgePrefix: "CUSTOM:"},
	})
	defer m.Close()

	if handleInput(m, nil) {
		t.Fatal("empty key must not quit")
	}
	m.IsSearching = true
	if handleSearchInput(m, []byte{27, '[', 'A'}) {
		t.Fatal("multi-byte key in search mode must not quit")
	}
	m.IsSearching = false
	handleTopToggleKey(m)
	handleBottomToggleKey(m)

	m.Mutations = []JournalMutation{{ID: "M-1", ObjectRef: "backlog_item:BLI-1", ChangeType: "OBJECT_UPDATE"}}
	m.SelectedIndex = 0
	m.AutoScroll = false
	moveSelectionStep(m, 1)
	if !m.AutoScroll {
		t.Fatal("moving down at last row should re-enable AutoScroll")
	}

	m.ShowHelp = true
	if !strings.Contains(Render(m), "Key bindings") {
		t.Fatal("help overlay missing Key bindings header")
	}
	m.ShowHelp = false

	var b strings.Builder
	m.ActiveTab = 99
	renderActiveTabBody(&b, m)
	if !strings.Contains(b.String(), "State Engine") {
		t.Fatalf("unknown tab did not fall back to State tab: %q", b.String())
	}
	if lines := splitTrimmedLines("one\ntwo"); len(lines) != 2 {
		t.Fatalf("splitTrimmedLines = %v", lines)
	}
	m.Width = 50
	m.Height = 2
	m.SelectedIndex = 50
	clipped := clipRenderToViewport("hdr1\nhdr2\n", strings.Repeat("body-line-"+strings.Repeat("x", 100)+"\n", 20), "ftr1\n", m)
	if len(strings.Split(clipped, "\n")) > 2 {
		t.Fatalf("clipped output exceeded height=2: %q", clipped)
	}

	b.Reset()
	m.SetDynamicMessage("Long notification message that must truncate cleanly")
	renderDynamicMessage(&b, m, 20)
	if b.Len() == 0 {
		t.Fatal("expected narrow dynamic message output")
	}
	b.Reset()
	m.IsSearching = true
	m.SearchBuffer = strings.Repeat("query", 25)
	renderSearchBar(&b, m, 70)
	if !strings.Contains(b.String(), "SEARCH") {
		t.Fatalf("expected truncated search bar output, got %q", b.String())
	}
	m.IsSearching = false
	m.SearchBuffer = ""

	if s, win := sliceJournalStreamWindow(nil, true, 0, 5); s != 0 || win != nil {
		t.Fatalf("empty window = (%d, %v)", s, win)
	}
	if s, win := sliceJournalStreamWindow(m.Mutations, false, 99, 5); s != len(m.Mutations) || len(win) != 0 {
		t.Fatalf("clamped window = (%d, %v)", s, win)
	}
}

func TestTUI_AuditFooterModalHealthMetricsAndQARenderingBoundaries(t *testing.T) {
	t.Parallel()

	m := NewUIModelWithPorts(t.TempDir(), "audit", DataPorts{
		State: &stubStatePort{badgePrefix: "CUSTOM:"},
	})
	defer m.Close()

	var b strings.Builder
	m.SearchQuery = "nomatch-xyz"
	m.Width = 120
	renderStateTab(&b, m)
	if !strings.Contains(b.String(), "No state mutations matching") {
		t.Fatalf("expected filtered empty state tab message: %q", b.String())
	}

	m.Width = 50
	b.Reset()
	renderAuditTab(&b, m)
	if !strings.Contains(b.String(), "No audit events") {
		t.Fatalf("expected filtered empty audit tab message: %q", b.String())
	}
	m.SearchQuery = ""
	m.AuditEvents = []JournalMutation{{ID: "A-1", Actor: "actor-only", Operation: "op"}, {ID: "A-2", Operation: "op"}}
	b.Reset()
	renderAuditTab(&b, m)
	if !strings.Contains(b.String(), "system") || !strings.Contains(b.String(), "actor-only") {
		t.Fatalf("expected fallback actors in audit tab: %q", b.String())
	}

	if nav := selectNewbNavLine(72, "[Keys]"); !strings.Contains(nav, "[Tab]") {
		t.Fatalf("narrow nav line = %q", nav)
	}
	b.Reset()
	m.EditorProfile = ProfileNewb
	m.Width = 70
	renderFooter(&b, m)
	if b.Len() == 0 {
		t.Fatal("expected footer output at width 70")
	}

	m.DetailModal = nil
	if got := renderDetailModal(m); got != "" {
		t.Fatalf("nil DetailModal rendered %q, want empty", got)
	}
	m.Width = 50
	m.Height = 10
	m.DetailModal = &ItemDetailModel{Kind: "state_mutation", ID: "MUT-1", Status: "ok", Title: "Multi", Details: []string{"first\nsecond indented"}}
	if modalOut := renderDetailModal(m); !strings.Contains(modalOut, "second indented") {
		t.Fatalf("expected multiline detail rendering: %q", modalOut)
	}
	m.DetailModal = nil

	if !strings.Contains(resolveFreshnessBadge("STALE (20m ago)"), "WARN") ||
		!strings.Contains(resolveFreshnessBadge("OTHER"), "UNKNOWN") ||
		!strings.Contains(resolveIntegrityBadge("BLOCKED"), "FAIL") ||
		!strings.Contains(resolveIntegrityBadge("NOTICE"), "NOTICE") {
		t.Fatal("health freshness/integrity badge mismatch")
	}

	m.HealthSummary = HealthSummary{OverallStatus: "HEALTHY", CheckFreshness: "FRESH (1m ago)", StorageFiles: 9}
	m.DaemonHealth = []DaemonHealthRow{{Name: "overseer", DesiredState: "running", ActualState: "crashed", Status: "CRASHED"}}
	m.ActionItems = []ActionCenterItem{{Key: "c", Name: "One", JobID: "J1"}, {Key: "a", Name: "Two", JobID: "J2"}, {Key: "w", Name: "Three", JobID: "J3"}, {Key: "d", Name: "Four", JobID: "J4"}, {Key: "p", Name: "Five", JobID: "J5"}}
	m.SearchQuery = "missing-violation"
	m.Width = 50
	m.Height = 42
	b.Reset()
	renderHealthTab(&b, m)
	if !strings.Contains(b.String(), "No integrity violations matching") {
		t.Fatalf("expected filtered violations empty state: %q", b.String())
	}

	m.SearchQuery = ""
	m.Width = 130
	m.Height = 10
	m.HealthViolations = []HealthViolationRow{{Tier: 1, Severity: "BLOCKER", Kind: "goal", ObjectID: "GOAL-1", Message: "broken"}}
	b.Reset()
	renderHealthTab(&b, m)
	if !strings.Contains(b.String(), "GOAL-1") {
		t.Fatalf("expected wide health tab with violation: %q", b.String())
	}
}

func TestTUI_OpsMetricsAndQARenderingBoundaries(t *testing.T) {
	t.Parallel()

	if s, lim := computeSectionWindow(10, 0, 5, 3); s != 0 || lim != 3 {
		t.Fatalf("computeSectionWindow clamp = (%d, %d)", s, lim)
	}
	if s, lim := computeSectionWindow(0, 0, 2, 0); s != 0 || lim != 0 {
		t.Fatalf("computeSectionWindow empty = (%d, %d)", s, lim)
	}
	if got := formatMetricsLatencyTrend("FLAT"); got != "FLAT" {
		t.Fatalf("formatMetricsLatencyTrend(FLAT) = %q", got)
	}

	m := NewUIModel(t.TempDir(), "metrics")
	defer m.Close()
	m.Width = 50
	m.SchedulerHealth = []SchedulerHealthRow{
		{ID: "H1", HeartbeatAt: "--", Executions: 0},
		{ID: "H2", HeartbeatAt: "--", Executions: 0},
		{ID: "H3", HeartbeatAt: "--", Executions: 0},
		{ID: "H4", HeartbeatAt: "--", Executions: 0},
	}
	var b strings.Builder
	renderMetricsTab(&b, m)
	if !strings.Contains(b.String(), "H1") || strings.Contains(b.String(), "H4") {
		t.Fatalf("expected inactive scheduler health capped at 3 rows: %q", b.String())
	}

	m.SearchQuery = "no-such-test"
	m.TestCases = []*TestCaseModel{{ID: "TST-1", Title: "Unit", Status: "active"}}
	m.QASummary = QASummaryRow{TotalTestCases: 2, IntactChains: 1, DoDCompliant: false}
	b.Reset()
	renderQATab(&b, m)
	if !strings.Contains(b.String(), "No test cases matching") {
		t.Fatalf("expected filtered QA empty message: %q", b.String())
	}

	m.SearchQuery = ""
	m.Height = 10
	m.UnboundCriteria = []*UnboundCriterionModel{{ID: "C-1", Status: "open", Title: "Unbound"}}
	m.RecentQAEvents = []LifecycleEventSummary{{Timestamp: time.Now(), Message: "passed"}}
	b.Reset()
	renderQATab(&b, m)
	if !strings.Contains(b.String(), "TST-1") {
		t.Fatalf("expected QA table rendered under tight height: %q", b.String())
	}
}
