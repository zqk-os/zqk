package tui

import (
	"context"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
)

// JournalMutation represents a state or audit stream event displayed in TUI tabs.
type JournalMutation struct {
	ID              string   `json:"id"`
	ChangeType      string   `json:"change_type"`
	ObjectRef       string   `json:"object_ref"`
	DiffSummary     string   `json:"diff_summary,omitempty"`
	CreatedAt       int64    `json:"created_at,omitempty"`
	CreatedBy       string   `json:"created_by,omitempty"`
	StreamKind      string   `json:"stream_kind,omitempty"`
	Actor           string   `json:"actor,omitempty"`
	AccountID       string   `json:"account_id,omitempty"`
	Roles           []string `json:"roles,omitempty"`
	PersonaID       string   `json:"persona_id,omitempty"`
	AgentID         string   `json:"agent_id,omitempty"`
	SessionID       string   `json:"session_id,omitempty"`
	HostSessionID   string   `json:"host_session_id,omitempty"`
	ParentSessionID string   `json:"parent_session_id,omitempty"`
	OldPersonaID    string   `json:"old_persona_id,omitempty"`
	NewPersonaID    string   `json:"new_persona_id,omitempty"`
	Operation       string   `json:"operation,omitempty"`
	EntryHash       string   `json:"entry_hash,omitempty"`
	PrevHash        string   `json:"prev_hash,omitempty"`
	Signer          string   `json:"signer,omitempty"`
}

// TSDBTelemetry holds aggregated performance and operational metrics from the kernel TSDB.
type TSDBTelemetry struct {
	TotalPoints   int                 `json:"total_points"`
	TotalFiles    int                 `json:"total_files"`
	DiskSizeBytes int64               `json:"disk_size_bytes"`
	DiskSizeStr   string              `json:"disk_size_str"`
	Measurements  []string            `json:"measurements"`
	JobSummaries  []TSDBJobSummary    `json:"job_summaries"`
	RecentPoints  []TSDBPointView     `json:"recent_points,omitempty"`
	ChunkStats    TSDBChunkStats      `json:"chunk_stats"`
	HygieneStats  TSDBHygieneStats    `json:"hygiene_stats"`
	TopCommands   []TSDBCommandMetric `json:"top_commands,omitempty"`
	KindVolumes   []TSDBKindVolume    `json:"kind_volumes,omitempty"`
	StreamRates   []TSDBStreamRate    `json:"stream_rates,omitempty"`
}

// TSDBHygieneStats represents Layer 4 storage & resource hygiene vitals.
type TSDBHygieneStats struct {
	OpenFileDescriptors int     `json:"open_file_descriptors"`
	MaxFileDescriptors  int     `json:"max_file_descriptors"`
	FDUsagePercent      float64 `json:"fd_usage_percent"`
	TotalStorageFiles   int     `json:"total_storage_files"`
	TotalStorageBytes   int64   `json:"total_storage_bytes"`
	StorageSizeStr      string  `json:"storage_size_str"`
	StaleLocksCount     int     `json:"stale_locks_count"`
	OrphanedTempCount   int     `json:"orphaned_temp_count"`
	DraftObjectsCount   int     `json:"draft_objects_count"`
	Status              string  `json:"status"`
}

// TSDBCommandMetric represents metrics for a single CLI command.
type TSDBCommandMetric struct {
	Command      string  `json:"command"`
	Invocations  int     `json:"invocations"`
	Successes    int     `json:"successes"`
	Failures     int     `json:"failures"`
	AvgLatencyMs float64 `json:"avg_latency_ms"`
	LastSeen     string  `json:"last_seen"`
}

// TSDBKindVolume represents object volume stats for a single kind.
type TSDBKindVolume struct {
	Kind         string `json:"kind"`
	CurrentCount int    `json:"current_count"`
}

// TSDBStreamRate represents mutation rate for an event stream.
type TSDBStreamRate struct {
	StreamName string `json:"stream_name"`
	TotalFiles int    `json:"total_files"`
}

// TSDBJobSummary represents time-series aggregates for a single scheduler job.
type TSDBJobSummary struct {
	JobID          string    `json:"job_id"`
	JobType        string    `json:"job_type"`
	Executions     int       `json:"executions"`
	Successes      int       `json:"successes"`
	Failures       int       `json:"failures"`
	SuccessRate    float64   `json:"success_rate"`
	AvgDurationMs  float64   `json:"avg_duration_ms"`
	MinDurationMs  float64   `json:"min_duration_ms"`
	MaxDurationMs  float64   `json:"max_duration_ms"`
	LastDurationMs float64   `json:"last_duration_ms"`
	LastRunAt      time.Time `json:"last_run_at"`
	Sparkline      string    `json:"sparkline"`
}

// TSDBPointView represents a decoded TSDB data point for inspection.
type TSDBPointView struct {
	Timestamp   time.Time         `json:"timestamp"`
	Measurement string            `json:"measurement"`
	Tags        map[string]string `json:"tags"`
	Fields      map[string]any    `json:"fields"`
	Summary     string            `json:"summary"`
}

// TSDBChunkStats represents statistics on chunked metrics.
type TSDBChunkStats struct {
	TotalChunks int      `json:"total_chunks"`
	DiskBytes   int64    `json:"disk_bytes"`
	DiskSizeStr string   `json:"disk_size_str"`
	SeriesNames []string `json:"series_names"`
}

// LineageNode represents a node in the upward/downward traceability chain.
type LineageNode struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Title  string `json:"title,omitempty"`
}

// LineageChain models the lineage from the Root Object to the Test Case.
type LineageChain struct {
	RootObject   *LineageNode   `json:"root_object,omitempty"`
	Requirements []*LineageNode `json:"requirements,omitempty"`
	BacklogItems []*LineageNode `json:"backlog_items,omitempty"`
	Milestones   []*LineageNode `json:"milestones,omitempty"`
	IsIntact     bool           `json:"is_intact"`
	BrokenReason string         `json:"broken_reason,omitempty"`
}

// UnboundCriterionModel represents a test-related criterion not currently linked to any test_case.
type UnboundCriterionModel struct {
	ID               string        `json:"id"`
	Title            string        `json:"title"`
	Status           string        `json:"status"`
	Category         string        `json:"category"`
	ValidationMethod string        `json:"validation_method,omitempty"`
	Lineage          *LineageChain `json:"lineage,omitempty"`
}

// CriterionState tracks in-memory state of a single criterion.
type CriterionState struct {
	ID            string    `json:"id"`
	Status        string    `json:"status"`
	Description   string    `json:"description,omitempty"`
	LastSatisfied time.Time `json:"last_satisfied,omitempty"`
}

// TestCaseModel represents a test case and its linked criteria for the dashboard.
type TestCaseModel struct {
	ID                 string            `json:"id"`
	Title              string            `json:"title"`
	Status             string            `json:"status"`
	PathOrID           string            `json:"path_or_id,omitempty"`
	Scope              string            `json:"scope,omitempty"`
	Category           string            `json:"category,omitempty"`
	Lineage            *LineageChain     `json:"lineage,omitempty"`
	RequirementRefs    []string          `json:"requirement_refs,omitempty"`
	BacklogItemRefs    []string          `json:"backlog_item_refs,omitempty"`
	GoalRefs           []string          `json:"goal_refs,omitempty"`
	Criteria           []*CriterionState `json:"criteria"`
	RemainingOpenCount int               `json:"remaining_open_count"`
	TotalCriteria      int               `json:"total_criteria"`
	CompletedCriteria  int               `json:"completed_criteria"`
}

// LifecycleEventSummary records recent criteria satisfied events for the live ticker.
type LifecycleEventSummary struct {
	Timestamp   time.Time         `json:"timestamp"`
	EventType   string            `json:"event_type"`
	CriterionID string            `json:"criterion_id,omitempty"`
	ObjectID    string            `json:"object_id,omitempty"`
	Kind        string            `json:"kind,omitempty"`
	Scope       map[string]string `json:"scope,omitempty"`
	Message     string            `json:"message"`
}

// QADashboardPayload holds the loaded or rescanned QA dashboard state consumed by UIModel.
type QADashboardPayload struct {
	TotalTestCases      int                       `json:"total_test_cases"`
	InFlightCount       int                       `json:"in_flight_count"`
	RegressionCount     int                       `json:"regression_count"`
	SatisfiedCriteria   int                       `json:"satisfied_criteria"`
	TotalCriteria       int                       `json:"total_criteria"`
	IntactChains        int                       `json:"intact_chains"`
	TestCases           map[string]*TestCaseModel `json:"test_cases"`
	TestCaseOrder       []string                  `json:"test_case_order"`
	UnboundTestCriteria []*UnboundCriterionModel  `json:"unbound_test_criteria,omitempty"`
	RecentEvents        []LifecycleEventSummary   `json:"recent_events,omitempty"`
}

// StateTelemetryPort provides stream mutations, TSDB telemetry, and event badge formatting
// without requiring pkg/tui to import cmd/zqk/state.
type StateTelemetryPort interface {
	ReadRecentStreamMutations(projectRoot string, limit int, streamKinds ...string) []JournalMutation
	ReadTSDBTelemetry(projectRoot string, since time.Duration, recentLimit int) *TSDBTelemetry
	FormatEventBadge(changeType string) string
}

// SwarmStatusPort provides swarm throughput and status snapshots without importing cmd/zqk/swarm.
type SwarmStatusPort interface {
	BuildSwarmStatus(ctx context.Context, sp storage.ObjectStorageProvider, sec *pkgctx.SecurityContext) (map[string]any, error)
}

// QADashboardPort provides QA test dashboard loading and rescanning without importing cmd/zqk/test.
type QADashboardPort interface {
	LoadQADashboard(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) (*QADashboardPayload, error)
	RescanQADashboard(ctx context.Context, projectRoot string, sp storage.ObjectStorageProvider) (*QADashboardPayload, error)
}

// DataPorts bundles the optional adapters injected by CLI composition roots.
type DataPorts struct {
	State StateTelemetryPort
	Swarm SwarmStatusPort
	QA    QADashboardPort
}

// FormatEventBadge formats a change/event type into a standardized badge.
func FormatEventBadge(changeType string) string {
	ct := strings.ToUpper(strings.TrimSpace(changeType))
	switch ct {
	case "SYSTEM_CONFIG_CHANGE":
		ct = "CONFIG"
	case "COMMAND_EXECUTION":
		ct = "EXEC"
	case "SCHEDULER_JOB_COMPLETED":
		ct = "JOB_DONE"
	case "OBJECT_CREATION":
		ct = "CREATE"
	case "OBJECT_UPDATE":
		ct = "UPDATE"
	case "OBJECT_DELETION":
		ct = "DELETE"
	case "PROCESS_LIFECYCLE":
		ct = "PROC"
	case "AGENT_INSTRUCTION":
		ct = "INSTR"
	default:
		if runes := []rune(ct); len(runes) > 8 {
			ct = string(runes[:8])
		}
	}
	return "⚡ " + ct
}
