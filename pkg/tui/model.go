package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// Editor profile constants for human experience levels.
const (
	ProfileNewb = "newb"
	ProfilePro  = "pro"
	ProfileJedi = "jedi"
)

// Tab identifier constants.
const (
	TabState     = 0
	TabAudit     = 1
	TabSwarm     = 2
	TabPM        = 3
	TabMetrics   = 4
	TabScheduler = 5
	TabQA        = 6
	TabHealth    = 7
	TotalTabs    = 8

	// Backward compatibility aliases
	TabSeismograph = TabState
	TabObjects     = TabPM
	TabTest        = TabQA
	TabSystem      = TabHealth
	TabAction      = TabHealth
)

// HealthViolationRow represents an active validation violation loaded from cache.
type HealthViolationRow struct {
	Tier        int    `json:"tier"`
	Severity    string `json:"severity"`
	Kind        string `json:"kind"`
	ObjectID    string `json:"object_id"`
	Category    string `json:"category"`
	Message     string `json:"message"`
	AutoFixable bool   `json:"auto_fixable"`
	Path        string `json:"path"`
}

// InboxItemRow represents an unacknowledged correspondence item or interrupt envelope in TUI.
type InboxItemRow struct {
	ID        string `json:"id"`
	Type      string `json:"type"` // "correspondence" or "tde_envelope"
	Sender    string `json:"sender"`
	Target    string `json:"target"`
	Summary   string `json:"summary"`
	Timestamp string `json:"timestamp"`
	Status    string `json:"status"`
}

// ActionCenterItem represents a triggerable action shortcut backed by the tray and scheduler.
type ActionCenterItem struct {
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	JobID       string    `json:"job_id"`
	IsTriggered bool      `json:"is_triggered"`
	Status      string    `json:"status,omitempty"` // "idle", "enqueued", "processing", "completed", "failed"
	TriggeredAt time.Time `json:"triggered_at,omitempty"`
}

// DaemonHealthRow captures the operational status of a supervised background daemon.
type DaemonHealthRow struct {
	Name         string `json:"name"`
	DesiredState string `json:"desired_state"`
	ActualState  string `json:"actual_state"`
	PID          int    `json:"pid"`
	PGID         int    `json:"pgid"`
	RestartCount int    `json:"restart_count"`
	Uptime       string `json:"uptime"`
	Status       string `json:"status"` // "HEALTHY", "STOPPED", "BACKOFF", "CRASHED"
}

// HealthSummary captures system integrity and hygiene indicators.
type HealthSummary struct {
	LastChecked      time.Time `json:"last_checked"`
	CheckFreshness   string    `json:"check_freshness"`
	OverallStatus    string    `json:"overall_status"`
	TotalViolations  int       `json:"total_violations"`
	Tier1Count       int       `json:"tier1_count"`
	Tier2Count       int       `json:"tier2_count"`
	Tier3Count       int       `json:"tier3_count"`
	AutoFixableCount int       `json:"auto_fixable_count"`
	StaleLocksCount  int       `json:"stale_locks_count"`
	StaleLocksKnown  bool      `json:"stale_locks_known,omitempty"`
	StorageFiles     int       `json:"storage_files"`
	StorageSizeStr   string    `json:"storage_size_str"`
	OpenFileDesc     int       `json:"open_file_desc"`
	MaxFileDesc      int       `json:"max_file_desc"`
	OverseerRunning  bool      `json:"overseer_running"`
	OverseerState    string    `json:"overseer_state,omitempty"`
	DaemonsRunning   int       `json:"daemons_running"`
	DaemonsTotal     int       `json:"daemons_total"`
}

// SchedulerJobRow captures a job's operational state for display.
type SchedulerJobRow struct {
	ID            string
	Title         string
	Description   string
	Category      string
	JobType       string
	TriggerType   string
	ExecutionMode string
	MaxRuntimeSec int
	Schedule      string
	LastRunAt     string
	NextRunAt     string
	Status        string
	Command       string
	CommandArgs   []string
	LastError     string
}

// PMGoalRow represents a strategic program goal.
type PMGoalRow struct {
	ID     string
	Title  string
	Status string
	Metric string
	Target string
}

// PMPlanRow represents a priority plan boundary.
type PMPlanRow struct {
	ID          string
	Title       string
	Status      string
	Workstreams []string
	BLICount    int
}

// PMWorkstreamRow represents a domain workstream lane.
type PMWorkstreamRow struct {
	ID     string
	Title  string
	Status string
}

// PMBacklogSummary captures the counts across work unit states.
type PMBacklogSummary struct {
	Total      int
	Draft      int
	Planned    int
	InProgress int
	Blocked    int
	Completed  int
	Done       int
	Approved   int
	Claimed    int
	Unclaimed  int
}

// PMBacklogRow represents a single work unit.
type PMBacklogRow struct {
	ID        string
	Title     string
	Status    string
	Priority  string
	ClaimedBy string
	PlanRef   string
}

// PMRequirementRow represents a requirement node.
type PMRequirementRow struct {
	ID     string
	Title  string
	Status string
}

// PMBlockerRow represents an active risk or blocker.
type PMBlockerRow struct {
	ID       string
	Title    string
	Severity string
	Status   string
	Impact   string
}

// PMDebtRow represents a technical debt item.
type PMDebtRow struct {
	ID       string
	Title    string
	Category string
	Status   string
	Priority string
}

// CommandMetricRow captures telemetry on CLI command invocations.
type CommandMetricRow struct {
	ID          string
	CommandName string
	ExecCount   int
	AvgDuration string
	LastRunAt   string
	Status      string
}

// SchedulerHealthRow captures scheduler health telemetry.
type SchedulerHealthRow struct {
	ID          string
	HeartbeatAt string
	Status      string
	Executions  int
	Failures    int
}

// FileLockMetricRow captures concurrency and lock contention metrics.
type FileLockMetricRow struct {
	ID         string
	TargetKind string
	Contention int
	Duration   string
	Status     string
}

// QualityMetricRow captures code quality and audit aggregation metrics.
type QualityMetricRow struct {
	ID         string
	MetricType string
	Value      string
	Status     string
	Window     string
}

// ResourceHygieneRow captures resource and CAS storage indicators.
type ResourceHygieneRow struct {
	ProcessObjectCount int
	KindCount          int
	StreamFileCount    int
	ActiveStreams      int
}

// ItemDetailModel encapsulates a detailed object view for full-screen drill-down inspection.
type ItemDetailModel struct {
	Kind       string            `json:"kind"`
	ID         string            `json:"id"`
	Status     string            `json:"status"`
	Title      string            `json:"title"`
	Timestamp  string            `json:"timestamp,omitempty"`
	Actor      string            `json:"actor,omitempty"`
	Summary    string            `json:"summary,omitempty"`
	Details    []string          `json:"details,omitempty"`
	Lineage    []string          `json:"lineage,omitempty"`
	Criteria   []string          `json:"criteria,omitempty"`
	Metadata   map[string]string `json:"metadata,omitempty"`
	RawPayload string            `json:"raw_payload,omitempty"`
}

// QASummaryRow captures high-level test dashboard and traceability health.
type QASummaryRow struct {
	TotalTestCases    int
	InFlightCount     int
	RegressionCount   int
	SatisfiedCriteria int
	TotalCriteria     int
	IntactChains      int
	UnboundCriteria   int
	VerifiedBLICount  int
	TotalBLICount     int
	DoDCompliant      bool
}

// UIModel encapsulates the dynamic state of the Mission Control TUI.
type UIModel struct {
	ProjectRoot  string
	ActiveTab    int
	ScrollOffset int // 0 means bottom / newest (or top depending on view)
	AutoScroll   bool
	Width        int
	Height       int
	Storage      storage.ObjectStorageProvider
	SecCtx       *pkgctx.SecurityContext
	Ports        DataPorts

	// Interactive Selection Cursor & Drill-Down Inspection Modal
	SelectedIndex int
	DetailModal   *ItemDetailModel
	ShowHelp      bool

	// Tab 1: State stream (change journal, instructions, lifecycle)
	Mutations []JournalMutation

	// Tab 2: High-volume audit events stream
	AuditEvents []JournalMutation

	// Tab 3: Swarm status
	SwarmData map[string]any

	// Tab 4: Process & Program Management (PM Cascade)
	MissionTitle   string
	VisionTitle    string
	Goals          []PMGoalRow
	PriorityPlans  []PMPlanRow
	Workstreams    []PMWorkstreamRow
	BacklogSummary PMBacklogSummary
	RecentBacklog  []PMBacklogRow
	Requirements   []PMRequirementRow
	Blockers       []PMBlockerRow
	TechnicalDebt  []PMDebtRow

	// Tab 5: Metrics & Telemetry
	CommandMetrics  []CommandMetricRow
	SchedulerHealth []SchedulerHealthRow
	LockMetrics     []FileLockMetricRow
	QualityMetrics  []QualityMetricRow
	Hygiene         ResourceHygieneRow
	TSDB            *TSDBTelemetry

	// Tab 6: Background Scheduler
	SchedulerJobs []SchedulerJobRow

	// Tab 7: QA & Lineage Traceability
	QASummary       QASummaryRow
	TestCases       []*TestCaseModel
	UnboundCriteria []*UnboundCriterionModel
	RecentQAEvents  []LifecycleEventSummary

	// Tab 8: System Integrity Radar & Action Center
	HealthSummary    HealthSummary
	HealthViolations []HealthViolationRow
	ActionItems      []ActionCenterItem
	DaemonHealth     []DaemonHealthRow

	// Dynamic ambient message banner (Line 6, viewable on any tab)
	DynamicMessage string

	// Swarm & Operator Inbox
	InboxItems []InboxItemRow

	// Human Editor Experience Profile: "newb" (full help/legend/banners), "pro" (compact header/footer), "jedi" (zen mode - full table view)
	EditorProfile string

	// Inline interactive search filter
	IsSearching  bool
	SearchBuffer string
	SearchQuery  string

	// Discovered kinds and counts
	ObjectCounts map[string]int
	LastUpdated  time.Time

	// Lifecycle and synchronization for refresh and delayed scheduled-job timers
	refreshMu     sync.Mutex
	timerMu       sync.Mutex
	pendingTimers []*time.Timer
	pendingWG     sync.WaitGroup
	closed        bool
}

// NewUIModel constructs an initialized UIModel without external CLI ports.
func NewUIModel(projectRoot string, initialTab string) *UIModel {
	return NewUIModelWithPorts(projectRoot, initialTab, DataPorts{})
}

// NewUIModelWithPorts constructs an initialized UIModel with injected external data ports.
func NewUIModelWithPorts(projectRoot string, initialTab string, ports DataPorts) *UIModel {
	tab := TabState
	switch strings.ToLower(initialTab) {
	case "audit", "audits", "events":
		tab = TabAudit
	case "swarm", "agent", "agents":
		tab = TabSwarm
	case "pm", "process", "admin", "backlog", "plans", "plan", "objects":
		tab = TabPM
	case "metrics", "telemetry", "metric", "tsdb", "timeseries":
		tab = TabMetrics
	case "scheduler", "sched", "jobs", "job":
		tab = TabScheduler
	case "qa", "test", "tests", "tui-test", "lineage", "dod":
		tab = TabQA
	case "health", "system", "action", "action-center", "integrity", "radar":
		tab = TabHealth
	case "state", "seismograph", "stream":
		tab = TabState
	}

	profile := ProfileNewb
	if envProfile := zqkenv.EditorProfile().Get(); envProfile != "" {
		switch strings.ToLower(envProfile) {
		case ProfilePro:
			profile = ProfilePro
		case ProfileJedi:
			profile = ProfileJedi
		}
	}

	return &UIModel{
		ProjectRoot:   projectRoot,
		ActiveTab:     tab,
		AutoScroll:    true,
		EditorProfile: profile,
		Ports:         ports,
		ObjectCounts:  make(map[string]int),
		LastUpdated:   time.Now(),
	}
}

// CycleEditorProfile toggles the human editor experience level between newb, pro, and jedi.
func (m *UIModel) CycleEditorProfile() {
	switch m.EditorProfile {
	case ProfileNewb, "":
		m.EditorProfile = ProfilePro
		m.SetDynamicMessage("⚡ Profile switched to: PRO (compact header & footer)")
	case ProfilePro:
		m.EditorProfile = ProfileJedi
		m.SetDynamicMessage("⚡ Profile switched to: JEDI (zen mode — maximum data view)")
	case ProfileJedi:
		m.EditorProfile = ProfileNewb
		m.SetDynamicMessage("⚡ Profile switched to: NEWB (full header, footer & hints)")
	default:
		m.EditorProfile = ProfileNewb
	}
}

// SetEditorProfile safely assigns the editor profile to a valid preset.
func (m *UIModel) SetEditorProfile(profile string) {
	switch strings.ToLower(profile) {
	case ProfilePro:
		m.EditorProfile = ProfilePro
	case ProfileJedi:
		m.EditorProfile = ProfileJedi
	default:
		m.EditorProfile = ProfileNewb
	}
}

// ProfileSpacingBonus returns the vertical row budget bonus gained from compact or collapsed views.
func (m *UIModel) ProfileSpacingBonus() int {
	switch m.EditorProfile {
	case ProfileJedi:
		return 10
	case ProfilePro:
		return 5
	default:
		return 0
	}
}

// RefreshActiveTab refreshes only the data required by the currently active tab.
// This prevents thrashing storage and filesystem telemetry on inactive tabs.
func (m *UIModel) RefreshActiveTab(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	if m == nil {
		return
	}
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()

	switch m.ActiveTab {
	case TabState:
		m.RefreshMutations()
	case TabAudit:
		m.RefreshAuditEvents()
	case TabSwarm:
		if sp != nil && sec != nil {
			m.RefreshSwarm(ctx, sp, sec)
		}
	case TabPM:
		if sp != nil && sec != nil {
			m.RefreshPM(ctx, sp, sec)
		}
	case TabMetrics:
		if sp != nil && sec != nil {
			m.RefreshMetrics(ctx, sp, sec)
		}
	case TabScheduler:
		if sp != nil && sec != nil {
			m.RefreshScheduler(ctx, sp, sec)
		}
	case TabQA:
		m.RefreshQA(ctx, sp, sec)
	case TabHealth:
		m.RefreshHealth()
	}
}

// RefreshMutations re-reads recent state events from the non-audit streams.
func (m *UIModel) RefreshMutations() {
	if m.ProjectRoot == "" || m.Ports.State == nil {
		return
	}
	muts := m.Ports.State.ReadRecentStreamMutations(m.ProjectRoot, 200, "change_journal_entry", "agent_instruction", "process_lifecycle")
	for i, j := 0, len(muts)-1; i < j; i, j = i+1, j-1 {
		muts[i], muts[j] = muts[j], muts[i]
	}
	m.Mutations = muts
	// Refresh operator and agent inbox items
	m.RefreshInbox()
	// If dynamic message is empty, auto-populate from latest mutation, agent instruction, or chat feed
	if m.GetDynamicMessage() == "" {
		m.RefreshDynamicMessage()
	}
	m.LastUpdated = time.Now()
}

// RefreshDynamicMessage refreshes the ambient Line 6 dynamic message notification pipeline from
// recent agent chat events, kernel state mutations, or active scheduler triggers.
func (m *UIModel) RefreshDynamicMessage() {
	if m.ProjectRoot == "" {
		return
	}
	// Check agent chat channel for recent kernel events
	chatFile := filepath.Join(m.ProjectRoot, paths.ProjectDataDir, paths.LogsDir, "ide-hooks", "agent_chat_channel.jsonl")
	if data, err := fileutil.ReadFile(chatFile); err == nil {
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		for i := len(lines) - 1; i >= 0; i-- {
			line := strings.TrimSpace(lines[i])
			if line == "" {
				continue
			}
			var entry struct {
				Type      string `json:"type"`
				Operation string `json:"operation"`
				Kind      string `json:"kind"`
				ObjectID  string `json:"object_id"`
				Message   string `json:"message"`
			}
			if err := json.Unmarshal([]byte(line), &entry); err == nil && entry.ObjectID != "" {
				if entry.Message != "" {
					msg := entry.Message
					if idx := strings.Index(msg, "Object "); idx != -1 {
						msg = msg[idx:]
					}
					m.SetDynamicMessage("⚡ " + msg)
					return
				}
				m.SetDynamicMessage(fmt.Sprintf("⚡ %s %s: %s", entry.Kind, entry.Operation, entry.ObjectID))
				return
			}
		}
	}
	// Fallback to latest mutation if available
	if len(m.Mutations) > 0 {
		latest := m.Mutations[len(m.Mutations)-1]
		summary := latest.DiffSummary
		if summary == "" {
			summary = latest.ChangeType
		}
		m.SetDynamicMessage(fmt.Sprintf("⚡ %s │ %s", latest.ObjectRef, summary))
	}
}

// RefreshAuditEvents re-reads high-volume operational audit events.
func (m *UIModel) RefreshAuditEvents() {
	if m.ProjectRoot == "" || m.Ports.State == nil {
		return
	}
	auds := m.Ports.State.ReadRecentStreamMutations(m.ProjectRoot, 200, "audit_event")
	for i, j := 0, len(auds)-1; i < j; i, j = i+1, j-1 {
		auds[i], auds[j] = auds[j], auds[i]
	}
	m.AuditEvents = auds
	m.LastUpdated = time.Now()
}

// RefreshSwarm queries the storage provider for swarm metrics.
func (m *UIModel) RefreshSwarm(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) {
	if sp == nil || m.Ports.Swarm == nil {
		return
	}
	data, err := m.Ports.Swarm.BuildSwarmStatus(ctx, sp, sec)
	if err == nil && data != nil {
		if sw, ok := data["swarm"].(map[string]any); ok {
			m.SwarmData = sw
		}
	}
}

// RefreshObjects gathers object counts directly from process directories.
func (m *UIModel) RefreshObjects() {
	if m.ProjectRoot == "" {
		return
	}
	procDir := filepath.Join(m.ProjectRoot, paths.ProcessDir)
	entries, err := fileutil.ReadDir(procDir)
	if err != nil {
		return
	}

	counts := make(map[string]int)
	totalObjects := 0
	for _, e := range entries {
		if e.IsDir() {
			kDir := filepath.Join(procDir, e.Name())
			files, fErr := fileutil.ReadDir(kDir)
			if fErr == nil {
				c := 0
				for _, f := range files {
					if !f.IsDir() && !strings.HasPrefix(f.Name(), ".") &&
						(strings.HasSuffix(f.Name(), ".yaml") || strings.HasSuffix(f.Name(), ".yml") || strings.HasSuffix(f.Name(), ".json")) {
						c++
					}
				}
				if c > 0 {
					counts[e.Name()] = c
					totalObjects += c
				}
			}
		}
	}
	m.ObjectCounts = counts
	m.Hygiene.ProcessObjectCount = totalObjects
	m.Hygiene.KindCount = len(counts)

	// Stream files count
	streamsRoot := filepath.Join(m.ProjectRoot, paths.ProjectDataDir, paths.StreamsDir)
	sEntries, sErr := fileutil.ReadDir(streamsRoot)
	if sErr == nil {
		sFileCount := 0
		activeStreams := 0
		for _, se := range sEntries {
			if se.IsDir() {
				activeStreams++
				sf, sfErr := fileutil.ReadDir(filepath.Join(streamsRoot, se.Name()))
				if sfErr != nil {
					logging.LogSwallowedError(sfErr)
					continue
				}
				sFileCount += len(sf)
			}
		}
		m.Hygiene.StreamFileCount = sFileCount
		m.Hygiene.ActiveStreams = activeStreams
	}
}

// TriggerActionCenter executes an action by enqueuing its native scheduler job into the JobTriggerQueue.
func (m *UIModel) TriggerActionCenter(key string) bool {
	if m.ProjectRoot == "" {
		return false
	}
	var target *ActionCenterItem
	for i := range m.ActionItems {
		if strings.EqualFold(m.ActionItems[i].Key, key) {
			target = &m.ActionItems[i]
			break
		}
	}
	if target == nil {
		return false
	}

	// Enqueue via native scheduler trigger queue (< 1ms, atomic file lock)
	tq := schedulerpkg.NewJobTriggerQueue(m.ProjectRoot)
	err := tq.EnqueueTriggerRequest(target.JobID)
	if err != nil {
		m.SetDynamicMessage(fmt.Sprintf(strutil.GlyphFailure+" Trigger queue error for %s: %v", target.Name, err))
		return true
	}

	target.IsTriggered = true
	target.Status = "enqueued"
	target.TriggeredAt = time.Now()
	m.SetDynamicMessage(fmt.Sprintf("⚡ Enqueued [%s] to scheduler trigger queue (%s)", target.Name, target.JobID))
	return true
}

func (m *UIModel) withTimerLock(fn func()) {
	if m == nil {
		return
	}
	m.timerMu.Lock()
	defer m.timerMu.Unlock()
	fn()
}

// WaitPendingActions blocks until all in-flight asynchronous timer/action callbacks
// tracked by the UIModel have finished executing.
func (m *UIModel) WaitPendingActions() {
	if m == nil {
		return
	}
	m.pendingWG.Wait()
}

// Close cancels any pending delayed trigger timers, marks the model closed so
// background timer callbacks cannot touch model state after shutdown, and waits
// for any already-running callbacks to drain.
func (m *UIModel) Close() {
	if m == nil {
		return
	}
	m.withTimerLock(func() {
		m.closed = true
		for _, t := range m.pendingTimers {
			if t != nil && t.Stop() {
				m.pendingWG.Done()
			}
		}
		m.pendingTimers = nil
	})
	m.pendingWG.Wait()
}

// GetDynamicMessage returns the current dynamic ambient banner safely.
func (m *UIModel) GetDynamicMessage() string {
	var msg string
	m.withTimerLock(func() {
		msg = m.DynamicMessage
	})
	return msg
}

// SetDynamicMessage updates the dynamic ambient banner safely.
func (m *UIModel) SetDynamicMessage(msg string) {
	m.withTimerLock(func() {
		m.DynamicMessage = msg
	})
}

// TriggerScheduledJob enqueues a scheduled job into the JobTriggerQueue immediately or with a delay.
func (m *UIModel) TriggerScheduledJob(jobID string, delaySeconds int) bool {
	projectRoot := m.ProjectRoot
	if projectRoot == "" || jobID == "" {
		return false
	}
	tq := schedulerpkg.NewJobTriggerQueue(projectRoot)
	if delaySeconds <= 0 {
		err := tq.EnqueueTriggerRequest(jobID)
		if err != nil {
			m.SetDynamicMessage(fmt.Sprintf(strutil.GlyphFailure+" Trigger queue error for %s: %v", jobID, err))
			return true
		}
		m.SetDynamicMessage(fmt.Sprintf("⚡ Enqueued [%s] to scheduler trigger queue (immediate)", jobID))
		return true
	}

	m.timerMu.Lock()
	if m.closed {
		m.timerMu.Unlock()
		return false
	}
	m.DynamicMessage = fmt.Sprintf(strutil.GlyphPending+" Scheduled [%s] to trigger in %d seconds...", jobID, delaySeconds)
	m.pendingWG.Add(1)
	var timer *time.Timer
	timer = time.AfterFunc(time.Duration(delaySeconds)*time.Second, func() {
		defer m.pendingWG.Done()
		m.timerMu.Lock()
		if m.closed {
			m.timerMu.Unlock()
			return
		}
		for i, pending := range m.pendingTimers {
			if pending == timer {
				m.pendingTimers = append(m.pendingTimers[:i], m.pendingTimers[i+1:]...)
				break
			}
		}
		m.timerMu.Unlock()

		tqInner := schedulerpkg.NewJobTriggerQueue(projectRoot)
		err := tqInner.EnqueueTriggerRequest(jobID)

		m.timerMu.Lock()
		defer m.timerMu.Unlock()
		if m.closed {
			return
		}
		if err != nil {
			m.DynamicMessage = fmt.Sprintf(strutil.GlyphFailure+" Delayed trigger failed for %s: %v", jobID, err)
		} else {
			m.DynamicMessage = fmt.Sprintf(strutil.GlyphSuccess+" Delayed trigger enqueued [%s] to scheduler queue", jobID)
		}
	})
	m.pendingTimers = append(m.pendingTimers, timer)
	m.timerMu.Unlock()
	return true
}
