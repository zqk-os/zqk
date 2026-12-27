package whatsnext

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/appledouble"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/git"
	"github.com/zqk-os/zqk/pkg/interactionpolicy"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/objects/koi"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// DraftPlaneStewardWarn matches system-check draft-plane backlog warning (≥50).
const DraftPlaneStewardWarn = 50

const stewardProjectionPrefix = "KERNEL STEWARD:"

// MaxEmployedWorkflowHints caps ambient workflow rows on the whats-next hot path.
const MaxEmployedWorkflowHints = 8

// MaxEmployedWorkflowSummaryLen truncates workflow description for ambient JSON.
const MaxEmployedWorkflowSummaryLen = 160

// Seat operating modes for whats-next (POL-AGENT-TPM-PROCESS-ADMIN-001).
const (
	SeatModeTPMProcessAdmin = "tpm_process_admin"
	SeatModePeerExecution   = "peer_execution"
)

// AlignLatestRelativePath is where TPM cadence persists `zqk system align --format json`.
const AlignLatestRelativePath = "state/ambient/align-latest.json"

// SystemCheckCacheTTL defines the maximum age for cached system-check JSON
// snapshots before whats-next treats them as stale instead of live truth.
// Matches interactionpolicy.AlignFreshMax (30 minutes).
const SystemCheckCacheTTL = 30 * time.Minute

// studioPackStewardEnabled mirrors MCP pack-tool opt-in: default stranger/community
// whats-next must not project CAP/MMORCH/align-cache ontology into agent_instruction.
// TRACK: OPEN_CORE_PUBLIC_RELEASE_HYGIENE — stranger whats-next residual
func studioPackStewardEnabled() bool {
	return !zqkenv.IsCommunityEdition &&
		(zqkenv.EnableStudioPackTools().Get() == "1" || zqkenv.StudioDogfood().Get() == "1")
}

// KernelAmbience is the cheap thought-projector slice for whats-next:
// last compact system-check cache + live draft-plane inventory + employed workflows.
// Does not run system check (too heavy for the composite hot path).
// TRACK: ambient verification on whats-next.
type KernelAmbience struct {
	Available          bool                        `json:"available"`
	CacheStale         bool                        `json:"cache_stale,omitempty"`
	NoActivePlan       bool                        `json:"no_active_plan,omitempty"`
	BlockingIssues     int                         `json:"blocking_issues"`
	Warnings           int                         `json:"warnings"`
	TotalIssues        int                         `json:"total_issues"`
	TotalObjects       int                         `json:"total_objects,omitempty"`
	ObjectComplianceOK bool                        `json:"object_compliance_ok"`
	GhostRefCount      int                         `json:"ghost_ref_count"`
	MeasuredAt         string                      `json:"measured_at,omitempty"`
	SourcePath         string                      `json:"source_path,omitempty"`
	DraftPlaneTotal    int                         `json:"draft_plane_total"`
	DraftPlaneByKind   map[string]int              `json:"draft_plane_by_kind,omitempty"`
	EmployedWorkflows  []EmployedWorkflowHint      `json:"employed_workflows,omitempty"`
	StrategicAlignment *StrategicAlignmentSnapshot `json:"strategic_alignment,omitempty"`
	SeatMode           string                      `json:"seat_mode,omitempty"`
	StewardFocus       string                      `json:"steward_focus,omitempty"`
	// BranchAhead is local commits not on the tracked upstream (TPM push-ahead gland).
	BranchAhead int `json:"branch_ahead,omitempty"`
	// BranchBehind is upstream commits on origin/main not in HEAD (Gate 0b POL-WORKFLOW-003).
	BranchBehind      int                    `json:"branch_behind,omitempty"`
	Note              string                 `json:"note,omitempty"`
	TopIssueClusters  []IssueCluster         `json:"top_issue_clusters,omitempty"`
	MetricsRollup     *MetricsRollupSnapshot `json:"metrics_rollup,omitempty"`
	StaleTestCatalyst *StaleTestCatalyst     `json:"stale_test_catalyst,omitempty"`
	StaleAgentTask    *StaleAgentTask        `json:"stale_agent_task,omitempty"`
	RemedyHint        string                 `json:"remedy_hint,omitempty"`
	RemedyRecipes     []string               `json:"remedy_recipes,omitempty"`
	// NodeSovereignty surfaces seated-root vs MCP/env hijacks (multi-root LaunchAgents).
	NodeSovereignty *nodesovereignty.Report `json:"node_sovereignty,omitempty"`
	// ExternalIssues holds the cached external tracker open-issue summary (zero network I/O).
	ExternalIssues *ExternalIssuesSnapshot `json:"external_issues,omitempty"`
	// StaleDaemons lists local daemon locks whose mtime predates the running binary.
	StaleDaemons []string `json:"stale_daemons,omitempty"`
	// SyncSpecsNeeded flags when project specs lag behind the current binary's schema.
	SyncSpecsNeeded bool `json:"sync_specs_needed,omitempty"`
}

// StaleAgentTask holds information and command hints for stalled in-progress agent tasks.
type StaleAgentTask struct {
	TaskID      string `json:"task_id"`
	PlanID      string `json:"plan_id,omitempty"`
	ClaimedBy   string `json:"claimed_by,omitempty"`
	CommandHint string `json:"command_hint"`
}

// StaleTestCatalyst holds single-click test execution hints for stalled in-progress items.
type StaleTestCatalyst struct {
	BacklogItemID string `json:"backlog_item_id"`
	TestCaseID    string `json:"test_case_id"`
	CommandHint   string `json:"command_hint"`
}

// MetricsRollupSnapshot contains the aggregated metrics from ambient wave.
type MetricsRollupSnapshot struct {
	CommandErrors              int                                  `json:"command_errors"`
	SchedulerStuckCount        int                                  `json:"scheduler_stuck_count"`
	AuditEventsCount           int                                  `json:"audit_events_count"`
	GhostRefCount              int                                  `json:"ghost_ref_count"`
	SystemCheckIssues          int                                  `json:"system_check_issues"`
	NextAdminAction            string                               `json:"next_admin_action"`
	RankedActions              []string                             `json:"ranked_actions"`
	MeasuredAt                 string                               `json:"measured_at"`
	HighFailureRateCommands    int                                  `json:"high_failure_rate_commands,omitempty"`
	SlowCommands               int                                  `json:"slow_commands,omitempty"`
	FrequentTimeouts           int                                  `json:"frequent_timeouts,omitempty"`
	ChurnIndicators            int                                  `json:"churn_indicators,omitempty"`
	TestBundleEvidence         string                               `json:"test_bundle_evidence,omitempty"`
	TopErrorClusters           []IssueCluster                       `json:"top_error_clusters,omitempty"`
	TopWarnClusters            []IssueCluster                       `json:"top_warn_clusters,omitempty"`
	IOResourceTelemetry        *resourcehygiene.IOResourceTelemetry `json:"io_resource_telemetry,omitempty"`
	SearchInvocations          int                                  `json:"search_invocations,omitempty"`
	ZgrepCompliantCount        int                                  `json:"zgrep_compliant_count,omitempty"`
	RawSearchNonCompliantCount int                                  `json:"raw_search_non_compliant_count,omitempty"`
	ComplianceRatioPct         float64                              `json:"compliance_ratio_pct,omitempty"`
	EstimatedTokensSaved       int                                  `json:"estimated_tokens_saved,omitempty"`
}

// IssueCluster represents a rollup of similar system-check issues.
type IssueCluster struct {
	Message string `json:"message"`
	Count   int    `json:"count"`
}

// StrategicAlignmentSnapshot is a cached `zqk system align` result (not a live full scan).
type StrategicAlignmentSnapshot struct {
	Available         bool    `json:"available"`
	AlignmentScore    float64 `json:"alignment_score,omitempty"`
	GoalsCount        int     `json:"goals_count,omitempty"`
	ItemsWithGoals    int     `json:"items_with_goals,omitempty"`
	ItemsWithoutGoals int     `json:"items_without_goals,omitempty"`
	ItemsParked       int     `json:"items_parked,omitempty"`
	ActiveVision      string  `json:"active_vision,omitempty"`
	SourcePath        string  `json:"source_path,omitempty"`
	MeasuredAt        string  `json:"measured_at,omitempty"`
	Note              string  `json:"note,omitempty"`
}

// EmployedWorkflowHint keeps active/plan-linked workflows fresh in agent context.
type EmployedWorkflowHint struct {
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Summary string `json:"summary,omitempty"`
	Source  string `json:"source,omitempty"` // plan_ref | related | active
}

type checkSummaryFile struct {
	Summary struct {
		TotalObjects          int `json:"total_objects"`
		TotalIssues           int `json:"total_issues"`
		BlockingIssues        int `json:"blocking_issues"`
		Warnings              int `json:"warnings"`
		GhostRefCount         int `json:"ghost_ref_count"`
		PendingAutofixBatches int `json:"pending_autofix_batches"`
	} `json:"summary"`
	ResultsByKind map[string][]struct {
		ID     string `json:"id"`
		Path   string `json:"path"`
		Issues []struct {
			Tier     int    `json:"tier"`
			Category string `json:"category"`
			Message  string `json:"message"`
		} `json:"issues,omitempty"`
	} `json:"results_by_kind,omitempty"`
}

func preferredCheckSummaryPaths(projectRoot string) []string {
	return []string{
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.PreCommitDir, "system-check.json"),
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir, "system-check-autofix-dangling.json"),
		filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir, "system-check.json"),
	}
}

// LoadKernelAmbience reads cached system-check summary + live draft-plane counts.
func LoadKernelAmbience(projectRoot string) KernelAmbience {
	return loadKernelAmbienceAt(projectRoot, time.Now().UTC())
}

func loadKernelAmbienceAt(projectRoot string, now time.Time) KernelAmbience {
	inv := storage.InventoryObjectDraftPlane(projectRoot)
	amb := KernelAmbience{
		Available:        false,
		DraftPlaneTotal:  inv.Total,
		DraftPlaneByKind: inv.ByKind,
		Note:             paths.RewriteCanonicalCLIInvocations("No compact system-check JSON found; run zqk system check --format json -o .zqk/logs/system-check.json"),
	}

	if src, file, fi := findLatestCheckSummary(projectRoot); src != "" {
		applyCheckSummaryToAmbience(&amb, src, file, fi, now)
	}

	EnrichStrategicAlignment(&amb, projectRoot)
	EnrichMetricsRollup(&amb, projectRoot)
	EnrichAutoRemedy(&amb, projectRoot)
	enrichExternalIssuesAt(&amb, projectRoot, now, ExternalIssuesCacheTTL)
	EnrichStaleDaemons(&amb, projectRoot)
	EnrichStaleSpecs(&amb, projectRoot)
	facade := git.NewFacade(projectRoot)
	if n := facade.CountAheadUpstream(); n > 0 {
		amb.BranchAhead = n
	}
	if n := facade.CountBehindOriginMain(); n > 0 {
		amb.BranchBehind = n
	}
	amb.StewardFocus = ProjectStewardFocus(amb, "")
	sov := nodesovereignty.Assess(projectRoot)
	amb.NodeSovereignty = &sov
	return amb
}

func findLatestCheckSummary(projectRoot string) (string, checkSummaryFile, fileutil.FileInfo) {
	var (
		src  string
		file checkSummaryFile
		fi   fileutil.FileInfo
	)
	for _, p := range preferredCheckSummaryPaths(projectRoot) {
		st, err := fileutil.Lstat(p)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		b, err := fileutil.ReadFile(p)
		if err != nil {
			continue
		}
		var parsed checkSummaryFile
		if err := json.Unmarshal(b, &parsed); err != nil {
			continue
		}
		if parsed.Summary.TotalObjects == 0 {
			continue
		}
		if fi == nil || st.ModTime().After(fi.ModTime()) {
			src = p
			file = parsed
			fi = st
		}
	}
	return src, file, fi
}

func applyCheckSummaryToAmbience(amb *KernelAmbience, src string, file checkSummaryFile, fi fileutil.FileInfo, now time.Time) {
	measuredAt := ""
	stale := false
	var age time.Duration
	if fi != nil {
		modTime := fi.ModTime().UTC()
		measuredAt = modTime.Format(time.RFC3339)
		age = now.Sub(modTime)
		if age > SystemCheckCacheTTL {
			stale = true
		}
	}
	if stale {
		amb.Available = false
		amb.CacheStale = true
		amb.MeasuredAt = measuredAt
		amb.SourcePath = src
		amb.Note = paths.RewriteCanonicalCLIInvocations(fmt.Sprintf(
			"System-check cache is stale (age=%s > %s); run zqk system check --format json -o .zqk/logs/system-check.json to refresh",
			age.Round(time.Minute), SystemCheckCacheTTL,
		))
		return
	}

	s := file.Summary
	amb.Available = true
	amb.BlockingIssues = s.BlockingIssues
	amb.Warnings = s.Warnings
	amb.TotalIssues = s.TotalIssues
	amb.TotalObjects = s.TotalObjects
	amb.ObjectComplianceOK = s.BlockingIssues == 0 && s.PendingAutofixBatches == 0
	amb.GhostRefCount = s.GhostRefCount
	amb.MeasuredAt = measuredAt
	amb.SourcePath = src
	amb.Note = "Instance validation from last system-check cache + live draft-plane walk — not a fresh full check"
	amb.TopIssueClusters = extractTopIssueClusters(file, 3)
}

func extractTopIssueClusters(file checkSummaryFile, limit int) []IssueCluster {
	clusterMap := make(map[string]int)
	for _, items := range file.ResultsByKind {
		for _, item := range items {
			for _, issue := range item.Issues {
				msg := strings.TrimSpace(issue.Message)
				if msg != "" {
					clusterMap[msg]++
				}
			}
		}
	}
	var clusters []IssueCluster
	for msg, count := range clusterMap {
		clusters = append(clusters, IssueCluster{Message: msg, Count: count})
	}
	sort.Slice(clusters, func(i, j int) bool {
		return clusters[i].Count > clusters[j].Count
	})
	if len(clusters) > limit {
		clusters = clusters[:limit]
	}
	return clusters
}

// EnrichAutoRemedy checks for active remedy recipes (stale locks, orphaned tmp files)
func EnrichAutoRemedy(amb *KernelAmbience, projectRoot string) {
	if amb == nil || projectRoot == "" {
		return
	}
	engine := pkgsystem.NewDiagnosticsRemedyEngine(projectRoot)
	plans, err := engine.Diagnose(context.Background(), nil)
	if err == nil && len(plans) > 0 {
		var fixableCount int
		for _, p := range plans {
			if p.AutoApply {
				fixableCount++
			}
			if p.Command != "" {
				amb.RemedyRecipes = append(amb.RemedyRecipes, fmt.Sprintf("%s: %s (run: %s)", p.Title, p.Description, p.Command))
			} else {
				amb.RemedyRecipes = append(amb.RemedyRecipes, fmt.Sprintf("%s: %s", p.Title, p.Description))
			}
		}
		if fixableCount > 0 {
			amb.RemedyHint = paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("remedy required: %d auto-fixable issue(s) detected — run zqk system check --auto-remedy", fixableCount))
		}
	}
}

// EnrichMetricsRollup loads the metrics rollup from state/ambient/metrics-rollup.json
func EnrichMetricsRollup(amb *KernelAmbience, projectRoot string) {
	if amb == nil || strings.TrimSpace(projectRoot) == "" {
		return
	}
	path := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, "ambient", "metrics-rollup.json")
	st, err := fileutil.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	if b, err := fileutil.ReadFile(path); err == nil {
		var rollup MetricsRollupSnapshot
		if err := json.Unmarshal(b, &rollup); err == nil {
			amb.MetricsRollup = &rollup
		}
	}
}

// EnrichStaleDaemons compares the running executable's mtime against local daemon
// lock mtimes in .zqk/state/daemon_locks/*.lock, skipping locks owned by foreign roots.
func EnrichStaleDaemons(amb *KernelAmbience, projectRoot string) {
	if amb == nil || strings.TrimSpace(projectRoot) == "" {
		return
	}
	exePath, err := fileutil.Executable()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return
	}
	exeStat, err := fileutil.Stat(exePath)
	if err != nil || exeStat.IsDir() {
		return
	}
	enrichStaleDaemonsWithBinModTime(amb, projectRoot, exeStat.ModTime().UTC())
}

func enrichStaleDaemonsWithBinModTime(amb *KernelAmbience, projectRoot string, binModTime time.Time) {
	if amb == nil || strings.TrimSpace(projectRoot) == "" || binModTime.IsZero() {
		return
	}
	locksDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, "daemon_locks")
	entries, err := fileutil.ReadDir(locksDir)
	if err != nil || len(entries) == 0 {
		return
	}
	seen := make(map[string]struct{})
	for _, entry := range entries {
		if entry.IsDir() || appledouble.IsSidecarFileName(entry.Name()) || !strings.HasSuffix(entry.Name(), ".lock") {
			continue
		}
		lockPath := filepath.Join(locksDir, entry.Name())
		info, err := fileutil.Lstat(lockPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if !info.ModTime().UTC().Before(binModTime) {
			continue
		}
		b, readErr := fileutil.ReadFile(lockPath)
		var lockRoot, lockDaemon string
		if readErr == nil {
			lockRoot, lockDaemon = parseDaemonLockMetadata(b)
		}
		if lockRoot != "" && !sameProjectRoot(projectRoot, lockRoot) {
			continue
		}
		daemonName := lockDaemon
		if daemonName == "" {
			daemonName = strings.TrimSuffix(entry.Name(), ".lock")
		}
		daemonName = strings.TrimSpace(daemonName)
		if daemonName != "" {
			seen[daemonName] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return
	}
	stale := make([]string, 0, len(seen))
	for name := range seen {
		stale = append(stale, name)
	}
	sort.Strings(stale)
	amb.StaleDaemons = stale
}

func parseDaemonLockMetadata(data []byte) (projectRoot string, daemonName string) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "", ""
	}
	if trimmed[0] == '{' {
		var parsed struct {
			ProjectRoot string `json:"project_root"`
			Daemon      string `json:"daemon"`
			DaemonName  string `json:"daemon_name"`
		}
		if err := json.Unmarshal(trimmed, &parsed); err == nil {
			name := strings.TrimSpace(parsed.Daemon)
			if name == "" {
				name = strings.TrimSpace(parsed.DaemonName)
			}
			return strings.TrimSpace(parsed.ProjectRoot), name
		}
	}
	for _, line := range strings.Split(string(trimmed), "\n") {
		idx := strings.IndexByte(line, ':')
		if idx <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:idx]))
		val := strings.TrimSpace(line[idx+1:])
		switch key {
		case "project_root":
			projectRoot = val
		case "daemon", "daemon_name":
			if daemonName == "" {
				daemonName = val
			}
		}
	}
	return projectRoot, daemonName
}

func sameProjectRoot(a, b string) bool {
	ca := filepath.Clean(strings.TrimSpace(a))
	cb := filepath.Clean(strings.TrimSpace(b))
	if ca == cb {
		return true
	}
	ea, errA := filepath.EvalSymlinks(ca)
	eb, errB := filepath.EvalSymlinks(cb)
	if errA == nil && errB == nil && filepath.Clean(ea) == filepath.Clean(eb) {
		return true
	}
	return false
}

// EnrichStaleSpecs checks whether the project's scheduler_job spec includes
// cap_heartbeat; when absent, flags SyncSpecsNeeded so operators sync specs.
func EnrichStaleSpecs(amb *KernelAmbience, projectRoot string) {
	if amb == nil || strings.TrimSpace(projectRoot) == "" {
		return
	}
	specPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.SpecsSubdir, "objects", "kernel", "scheduler_job.yaml")
	st, err := fileutil.Lstat(specPath)
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	b, err := fileutil.ReadFile(specPath)
	if err != nil {
		return
	}
	if !bytes.Contains(b, []byte("cap_heartbeat")) {
		amb.SyncSpecsNeeded = true
	}
}

// EnrichStrategicAlignment loads TPM-persisted align JSON (cheap; no live BLI walk).
func EnrichStrategicAlignment(amb *KernelAmbience, projectRoot string) {
	if amb == nil || strings.TrimSpace(projectRoot) == "" {
		return
	}
	path := filepath.Join(projectRoot, paths.ProjectDataDir, AlignLatestRelativePath)
	st, err := fileutil.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		note := "no strategic alignment snapshot"
		if studioPackStewardEnabled() {
			note = paths.RewriteCanonicalCLIInvocations("no align cache — TPM: zqk system align --format json -o .zqk/state/ambient/align-latest.json")
		}
		amb.StrategicAlignment = &StrategicAlignmentSnapshot{
			Available: false,
			Note:      note,
		}
		return
	}
	b, err := fileutil.ReadFile(path)
	if err != nil {
		note := "strategic alignment snapshot unreadable"
		if studioPackStewardEnabled() {
			note = "align cache unreadable"
		}
		amb.StrategicAlignment = &StrategicAlignmentSnapshot{Available: false, Note: note}
		return
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		note := "strategic alignment snapshot JSON invalid"
		if studioPackStewardEnabled() {
			note = "align cache JSON invalid"
		}
		amb.StrategicAlignment = &StrategicAlignmentSnapshot{Available: false, Note: note}
		return
	}
	snap := &StrategicAlignmentSnapshot{
		Available:  true,
		SourcePath: path,
		MeasuredAt: st.ModTime().UTC().Format(time.RFC3339),
		Note:       paths.RewriteCanonicalCLIInvocations("from zqk system align cache — peers trust whats-next priority_plan; TPM refreshes align + active_order"),
	}
	snap.AlignmentScore = firstFloat(raw, "overall_alignment_score", "alignment_score")
	if snap.AlignmentScore == 0 {
		if nested, ok := raw["alignment"].(map[string]any); ok {
			snap.AlignmentScore = firstFloat(nested, "alignment_score", "overall_alignment_score")
		}
	}
	snap.GoalsCount = firstInt(raw, "goals_count")
	snap.ActiveVision = firstString(raw, "active_vision")
	if gw, ok := raw["goal_work"].(map[string]any); ok {
		snap.ItemsWithGoals = firstInt(gw, "items_with_goals")
		snap.ItemsWithoutGoals = firstInt(gw, "items_without_goals")
		snap.ItemsParked = firstInt(gw, "items_parked")
	} else if nested, ok := raw["alignment"].(map[string]any); ok {
		if gw, ok := nested["goal_work"].(map[string]any); ok {
			snap.ItemsWithGoals = firstInt(gw, "items_with_goals")
			snap.ItemsWithoutGoals = firstInt(gw, "items_without_goals")
			snap.ItemsParked = firstInt(gw, "items_parked")
		}
	}
	amb.StrategicAlignment = snap
}

// IsTPMProcessAdminSeat reports seats that must not absorb peer whats-next execution.
func IsTPMProcessAdminSeat(agentID string) bool {
	return IsTPMProcessAdminSeatIn("", agentID)
}

// IsTPMProcessAdminSeatIn uses seating duty/wake when projectRoot is set.
// Without seating, only peer-tpm-* / tpm tokens qualify — not vendor product names.
func IsTPMProcessAdminSeatIn(projectRoot, agentID string) bool {
	id := strings.ToLower(strings.TrimSpace(agentID))
	if id == "" {
		return false
	}
	if strings.HasPrefix(id, "peer-tpm-") || id == "tpm" || strings.HasSuffix(id, "-tpm") {
		return true
	}
	if strings.TrimSpace(projectRoot) == "" {
		return false
	}
	f, err := agentfeed.LoadPeerSeats(projectRoot)
	if err != nil {
		return false
	}
	rec, ok := f.Seats[strings.TrimSpace(agentID)]
	if !ok {
		return false
	}
	if agentfeed.NormalizeSeatDuty(rec.Duty) == agentfeed.SeatKindCoordinator {
		return true
	}
	return agentfeed.NormalizeWakeMembrane(rec.Wake) == agentfeed.WakeMembraneMCP
}

// ApplySeatOperatingMode sets seat_mode and reprojects steward focus for TPM vs peer.
func ApplySeatOperatingMode(amb *KernelAmbience, agentID, correspondenceHint string) {
	ApplySeatOperatingModeIn(amb, "", agentID, correspondenceHint)
}

// ApplySeatOperatingModeIn is seating-aware when projectRoot is set.
func ApplySeatOperatingModeIn(amb *KernelAmbience, projectRoot, agentID, correspondenceHint string) {
	if amb == nil {
		return
	}
	if IsTPMProcessAdminSeatIn(projectRoot, agentID) {
		amb.SeatMode = SeatModeTPMProcessAdmin
	} else {
		amb.SeatMode = SeatModePeerExecution
	}
	amb.StewardFocus = ProjectStewardFocus(*amb, correspondenceHint)
}

// EnrichKernelAmbienceWithWorkflows attaches active/plan-linked workflows so agents
// keep employed WFL contracts in context (not only health metrics).
func EnrichKernelAmbienceWithWorkflows(ctx context.Context, sp storage.ObjectStorageProvider, amb *KernelAmbience, primaryPlanID string, activePlanIDs []string) {
	if amb == nil || sp == nil {
		return
	}
	hints := LoadEmployedWorkflowHints(ctx, sp, primaryPlanID, activePlanIDs)
	amb.EmployedWorkflows = hints
	amb.StewardFocus = ProjectStewardFocus(*amb, "")
	if len(hints) > 0 && amb.Available {
		amb.Note = strings.TrimSpace(amb.Note + "; employed_workflows keep active WFL contracts fresh in context")
	} else if len(hints) > 0 && amb.Note == "" {
		amb.Note = "employed_workflows from active workflow objects + plan refs"
	}
}

// EnrichKernelAmbienceWithStaleTasks scans for stale in_progress agent tasks and enriches ambience.
func EnrichKernelAmbienceWithStaleTasks(ctx context.Context, sp storage.ObjectStorageProvider, amb *KernelAmbience, now time.Time) {
	if amb == nil || sp == nil {
		return
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		ByStatus(objects.KindAgentTask, objects.ObjectStatusInProgress).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyPriorityPlanRef, objects.FieldKeyClaimedBy, objects.FieldKeyUpdatedAt, objects.FieldKeyCreatedAt).
		Build())
	if err != nil || len(res.Objects) == 0 {
		// Check if an in_progress priority_plan has stalled with zero active tasks
		planRes, pErr := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
			ByStatus(objects.KindPriorityPlan, objects.ObjectStatusInProgress).
			IncludeFields(objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyUpdatedAt).
			Build())
		if pErr == nil && len(planRes.Objects) > 0 {
			topPlan := planRes.Objects[0]
			planID := koi.ID(topPlan)
			planTitle := koi.GetString(topPlan, objects.FieldKeyTitle)
			amb.StaleAgentTask = &StaleAgentTask{
				PlanID:      planID,
				CommandHint: paths.CLIUsage("agent", "orchestrate", planID),
			}
			stalledMsg := fmt.Sprintf("stalled swarm detected: plan %s (%s) is in_progress with 0 active tasks", planID, planTitle)
			if amb.Note != "" {
				amb.Note = fmt.Sprintf("%s; %s", amb.Note, stalledMsg)
			} else {
				amb.Note = stalledMsg
			}
		}
		return
	}

	staleThreshold := 15 * time.Minute
	staleItems := interactionpolicy.DetectStaleAgentTasks(res.Objects, now, staleThreshold)
	if len(staleItems) > 0 {
		topStale := staleItems[0]
		planRef := ""
		claimedBy := ""
		for _, obj := range res.Objects {
			if koi.ID(obj) == topStale.TaskID {
				planRef = koi.GetString(obj, objects.FieldKeyPriorityPlanRef)
				claimedBy = koi.GetString(obj, objects.FieldKeyClaimedBy)
				break
			}
		}
		cmdHint := paths.CLIUsage("agent", "recover")
		if planRef != "" {
			cmdHint = paths.CLIUsage("agent", "recover", planRef)
		}
		amb.StaleAgentTask = &StaleAgentTask{
			TaskID:      topStale.TaskID,
			PlanID:      planRef,
			ClaimedBy:   claimedBy,
			CommandHint: cmdHint,
		}
		if amb.Note != "" {
			amb.Note = fmt.Sprintf("%s; %d stale in_progress agent_task(s) detected", amb.Note, len(staleItems))
		} else {
			amb.Note = fmt.Sprintf("%d stale in_progress agent_task(s) detected", len(staleItems))
		}
	}
}

func firstFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v
		case float32:
			return float64(v)
		case int:
			return float64(v)
		case int64:
			return float64(v)
		case json.Number:
			f, err := v.Float64()
			if err != nil {
				return 0
			}
			return f
		}
	}
	return 0
}

func firstInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return int(v)
		case int:
			return v
		case int64:
			return int(v)
		case json.Number:
			i, err := v.Int64()
			if err != nil {
				return 0
			}
			return int(i)
		}
	}
	return 0
}

func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok {
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
	}
	return ""
}

// LoadEmployedWorkflowHints lists active workflows, preferring those linked from the
// current / active priority plans (workflow_ref + related_object_refs).
func LoadEmployedWorkflowHints(ctx context.Context, sp storage.ObjectStorageProvider, primaryPlanID string, activePlanIDs []string) []EmployedWorkflowHint {
	if sp == nil {
		return nil
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	storageCtx := pkgctx.GetStorageContext()

	preferred := map[string]string{} // id -> source
	collectPlanWorkflowRefs := func(planID string) {
		planID = strings.TrimSpace(planID)
		if planID == "" {
			return
		}
		obj, err := sp.Read(ctx, secCtx, planID)
		if err != nil || obj == nil {
			return
		}
		if ref, _ := obj[objects.FieldKeyWorkflowRef].(string); strings.HasPrefix(strings.TrimSpace(ref), "WFL-") {
			preferred[strings.TrimSpace(ref)] = "plan_ref"
		}
		for _, ref := range stringSliceField(obj[objects.FieldKeyRelatedObjectRefs]) {
			if strings.HasPrefix(ref, "WFL-") {
				if _, ok := preferred[ref]; !ok {
					preferred[ref] = "related"
				}
			}
		}
	}
	collectPlanWorkflowRefs(primaryPlanID)
	for _, id := range activePlanIDs {
		if id != primaryPlanID {
			collectPlanWorkflowRefs(id)
		}
	}

	res, err := sp.List(ctx, secCtx, storageCtx, storage.DefaultQueryFactory.
		ByStatus(objects.KindWorkflow, objects.ObjectStatusActive).
		IncludeFields(objects.FieldKeyID, objects.FieldKeyStatus, objects.FieldKeyTitle, objects.FieldKeyName, objects.FieldKeyDescription).
		Build())
	if err != nil || len(res.Objects) == 0 {
		return nil
	}

	type cand struct {
		hint  EmployedWorkflowHint
		rank  int // lower = better
		title string
	}
	var cands []cand
	for _, obj := range res.Objects {
		id := strings.TrimSpace(koi.ID(obj))
		if id == "" || isFixtureWorkflow(obj, id) {
			continue
		}
		if !koi.IsStatus(obj, objects.ObjectStatusActive) {
			continue
		}
		title := koi.Title(obj)
		if title == "" {
			title = koi.GetString(obj, objects.FieldKeyName)
		}
		summary := workflowSummaryTruncation.Apply(firstNonEmptyLine(koi.GetString(obj, objects.FieldKeyDescription)), MaxEmployedWorkflowSummaryLen)
		src := "active"
		rank := 100
		if s, ok := preferred[id]; ok {
			src = s
			if s == "plan_ref" {
				rank = 0
			} else {
				rank = 10
			}
		} else if isCoreOperationalWorkflow(id) {
			rank = 20
		}
		cands = append(cands, cand{
			hint:  EmployedWorkflowHint{ID: id, Title: strings.TrimSpace(title), Summary: summary, Source: src},
			rank:  rank,
			title: strings.TrimSpace(title),
		})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].rank != cands[j].rank {
			return cands[i].rank < cands[j].rank
		}
		return cands[i].hint.ID < cands[j].hint.ID
	})
	if len(cands) > MaxEmployedWorkflowHints {
		cands = cands[:MaxEmployedWorkflowHints]
	}
	out := make([]EmployedWorkflowHint, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.hint)
	}
	return out
}

func isFixtureWorkflow(obj map[string]any, id string) bool {
	if id == "WFL-001" || strings.HasSuffix(id, "-FIXTURE") {
		return true
	}
	title, _ := obj[objects.FieldKeyTitle].(string)
	return strings.Contains(strings.ToLower(title), "fixture")
}

func isCoreOperationalWorkflow(id string) bool {
	switch id {
	case "WFL-MULTI-AGENT-WORK-CLAIM",
		"WFL-SUBAGENT-DISPATCH",
		"WFL-AGENT-BOOTSTRAP":
		return true
	case "WFL-TPM-AGY-MESH-001",
		"WFL-MMORCH-OPERATIONAL-RUNBOOK":
		// Studio pack operational WFLs stay off stranger whats-next ambience.
		return studioPackStewardEnabled()
	default:
		return false
	}
}

func stringSliceField(v any) []string {
	switch t := v.(type) {
	case []string:
		out := make([]string, 0, len(t))
		for _, s := range t {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(t))
		for _, x := range t {
			s, _ := x.(string)
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

var workflowSummaryTruncation = strutil.Truncation{Marker: strutil.Ellipsis, MarkerWithinLimit: true, KeepWhenUnlimited: true}

// ProjectStewardFocus is the TPM thought projector: what kernel health demands next.
// correspondenceHint is optional (ack_then_continue / await_peer_ack_keep_working).
func ProjectStewardFocus(amb KernelAmbience, correspondenceHint string) string {
	var parts []string
	if seatPart := seatFocusPrompt(amb); seatPart != "" {
		parts = append(parts, seatPart)
	}
	if amb.BranchAhead > 0 {
		parts = append(parts, fmt.Sprintf(
			"branch_ahead=%d — push seated integration/pri-* trunk before groom-ahead or align",
			amb.BranchAhead,
		))
	}
	if alignPart := strategicAlignmentFocusPart(amb.StrategicAlignment); alignPart != "" {
		parts = append(parts, alignPart)
	}
	parts = appendKernelHealthFocusParts(parts, amb, correspondenceHint)
	parts = appendOperationalFocusParts(parts, amb)

	if len(parts) == 0 {
		if amb.Available && amb.ObjectComplianceOK && amb.DraftPlaneTotal == 0 {
			if amb.NoActivePlan {
				return "kernel compliance cache clean + draft plane empty — no active priority_plan (runway depth 0); groom/shape next priority_plan or await operator intent"
			}
			return "kernel compliance cache clean + draft plane empty — advance active PRI BLIs to terminal with evidence"
		}
		return ""
	}
	return strings.Join(parts, "; ")
}

func seatFocusPrompt(amb KernelAmbience) string {
	switch amb.SeatMode {
	case SeatModeTPMProcessAdmin:
		return tpmSeatFocusPrompt(amb)
	case SeatModePeerExecution:
		return peerSeatFocusPrompt(amb)
	default:
		return ""
	}
}

func tpmSeatFocusPrompt(amb KernelAmbience) string {
	if studioPackStewardEnabled() {
		return "TPM seat: process administration only (POL-AGENT-TPM-INTAKE-FIREWALL-001) — objectify chat reports to TD/BLI; delegate P0s to worker swarms; maintain active_order, shovel-ready columns, align cache; do NOT write code, run tests, or claim peer BLIs"
	}
	if amb.NoActivePlan {
		return "operator seat: no active priority_plan (runway depth 0); groom/shape next priority_plan or await operator intent"
	}
	return "operator seat: keep the active priority_plan healthy; claim and complete open BLIs with evidence; do not invent pack orchestration theater"
}

func peerSeatFocusPrompt(amb KernelAmbience) string {
	if amb.NoActivePlan {
		return "peer seat: no active priority_plan (runway depth 0); groom/shape next priority_plan or await operator intent"
	}
	if studioPackStewardEnabled() {
		return "peer seat: execute the whats-next priority_plan the system proposes; claim BLIs; prepare-context + orchestrate/subagent scale-up (WFL-SUBAGENT-DISPATCH); hourglass on handoffs"
	}
	return "peer seat: execute the whats-next priority_plan; claim BLIs; prepare-context before helpers; land evidence on handoffs"
}

func strategicAlignmentFocusPart(align *StrategicAlignmentSnapshot) string {
	if align == nil {
		return ""
	}
	if align.Available {
		sa := interactionpolicy.StratplanAmbient{
			AlignOK:         true,
			AlignMeasuredAt: align.MeasuredAt,
			AlignScore:      align.AlignmentScore,
			GoalGaps:        align.ItemsWithoutGoals,
		}
		interactionpolicy.FinalizeAlignFreshness(&sa, time.Now().UTC())
		if sa.AlignFresh {
			return fmt.Sprintf(
				"align score %.1f %s age=%s goal_gaps=%d — do not remint align; if the next grooming priority_plan is already shaped, hourglass the lead in_progress PRI (do not re-get it)",
				sa.AlignScore, "fresh", sa.AlignAge, sa.GoalGaps,
			)
		}
		return paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("align score %.1f STALE age=%s gaps=%d — persist zqk system align --format json -o .zqk/state/ambient/align-latest.json; trust active_order only after refresh against mission/vision/strat", sa.AlignScore, sa.AlignAge, sa.GoalGaps))
	}
	return strings.TrimSpace(align.Note)
}

func draftPlaneFocusPart(amb KernelAmbience) string {
	if amb.DraftPlaneTotal >= DraftPlaneStewardWarn {
		switch amb.SeatMode {
		case SeatModePeerExecution:
			return fmt.Sprintf(
				"draft plane %d (≥%d) — promote/fix sticks; NEVER draft sweep apply (need RBAC %s)",
				amb.DraftPlaneTotal, DraftPlaneStewardWarn, pkgctx.PermissionDeleteObjectDraftPlane,
			)
		default:
			return fmt.Sprintf(
				"draft plane %d (≥%d) — classify; promote intentional; sweep apply only with RBAC %s (POL-AGENT-DRAFT-SWEEP-TPM-001)",
				amb.DraftPlaneTotal, DraftPlaneStewardWarn, pkgctx.PermissionDeleteObjectDraftPlane,
			)
		}
	}
	if amb.DraftPlaneTotal > 0 {
		switch amb.SeatMode {
		case SeatModePeerExecution:
			return fmt.Sprintf(
				"draft plane %d — promote intentional drafts; sweep apply forbidden without RBAC %s",
				amb.DraftPlaneTotal, pkgctx.PermissionDeleteObjectDraftPlane,
			)
		default:
			return fmt.Sprintf(
				"draft plane %d — classify; promote intentional; sweep apply via RBAC %s (not seat-name strings)",
				amb.DraftPlaneTotal, pkgctx.PermissionDeleteObjectDraftPlane,
			)
		}
	}
	return ""
}

func appendKernelHealthFocusParts(parts []string, amb KernelAmbience, correspondenceHint string) []string {
	if amb.Available && amb.BlockingIssues > 0 {
		parts = append(parts, fmt.Sprintf(
			"%d blocking system-check issues — triage those (false-complete PRIs, dangling refs) before wake/CAP theater",
			amb.BlockingIssues,
		))
	}
	if amb.GhostRefCount > 0 {
		parts = append(parts, paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("heal-dangling required: %d GhostRefs detected — run `zqk system check autofix dangling`", amb.GhostRefCount)))
	}
	if draftPart := draftPlaneFocusPart(amb); draftPart != "" {
		parts = append(parts, draftPart)
	}
	if !amb.Available {
		if amb.CacheStale {
			parts = append(parts, paths.RewriteCanonicalCLIInvocations("system-check cache is stale — run zqk system check --format json -o .zqk/logs/system-check.json before claiming kernel healthy"))
		} else {
			parts = append(parts, paths.RewriteCanonicalCLIInvocations("no system-check cache — run zqk system check --format json -o .zqk/logs/system-check.json before claiming kernel healthy"))
		}
	}
	if amb.BranchBehind > 0 {
		parts = append(parts, fmt.Sprintf(
			strutil.GlyphFailureEmoji+" STALE BRANCH BASE (POL-WORKFLOW-003): behind origin/main by %d commit(s) — run git fetch origin && git merge --no-edit origin/main (on main: git merge --ff-only origin/main) before executing or pushing; never rebase or force-push",
			amb.BranchBehind,
		))
	}
	switch strings.TrimSpace(correspondenceHint) {
	case "ack_then_continue":
		parts = append(parts, "inbox unacked: feed ack as YOUR exact --agent-id (peer_seats.json), then whats-next --agent-id <you>; never echo nonces into IDE chat")
	case "await_peer_ack_keep_working":
		parts = append(parts, "outbox awaiting peer_ack: do not remint the same wake; keep working other kernel items; TPM must ack own inbox first")
	}
	if len(amb.TopIssueClusters) > 0 {
		var clusterStrs []string
		for _, c := range amb.TopIssueClusters {
			clusterStrs = append(clusterStrs, fmt.Sprintf("%dx %s", c.Count, c.Message))
		}
		parts = append(parts, fmt.Sprintf("top issues to triage: %s", strings.Join(clusterStrs, " | ")))
	}
	return parts
}

func appendOperationalFocusParts(parts []string, amb KernelAmbience) []string {
	if n := len(amb.EmployedWorkflows); n > 0 {
		ids := make([]string, 0, n)
		for _, w := range amb.EmployedWorkflows {
			if w.ID != "" {
				ids = append(ids, w.ID)
			}
		}
		parts = append(parts, paths.RewriteCanonicalCLIInvocations(fmt.Sprintf("employed workflows (%d): %s — keep contracts fresh via kernel_ambience.employed_workflows / zqk object get <WFL>", n, strings.Join(ids, ", "))))
	}
	if amb.MetricsRollup != nil {
		if amb.MetricsRollup.NextAdminAction != "" {
			parts = append(parts, fmt.Sprintf("metrics wave action: %s", amb.MetricsRollup.NextAdminAction))
		}
		if len(amb.MetricsRollup.TopErrorClusters) > 0 || len(amb.MetricsRollup.TopWarnClusters) > 0 {
			parts = append(parts, fmt.Sprintf(
				"human-log clusters: errors=%d warns=%d (ranked in metrics_rollup)",
				len(amb.MetricsRollup.TopErrorClusters),
				len(amb.MetricsRollup.TopWarnClusters),
			))
		}
	}
	if amb.RemedyHint != "" {
		parts = append(parts, amb.RemedyHint)
	}
	if amb.ExternalIssues != nil && amb.ExternalIssues.Available && !amb.ExternalIssues.CacheStale && amb.ExternalIssues.OpenCount > 0 {
		if amb.NoActivePlan {
			parts = append(parts, paths.RewriteCanonicalCLIInvocations(fmt.Sprintf(
				"open_issues: %d (bugs: %d, security: %d) — triage open issues into the next priority_plan (zqk new bli / zqk new technical_debt) before declaring runway starvation",
				amb.ExternalIssues.OpenCount,
				amb.ExternalIssues.BugCount,
				amb.ExternalIssues.SecurityCount,
			)))
		} else {
			parts = append(parts, paths.RewriteCanonicalCLIInvocations(fmt.Sprintf(
				"open_issues: %d (bugs: %d, security: %d) — triage during CAP grooming (zqk new bli / zqk new technical_debt)",
				amb.ExternalIssues.OpenCount,
				amb.ExternalIssues.BugCount,
				amb.ExternalIssues.SecurityCount,
			)))
		}
	}
	if len(amb.StaleDaemons) > 0 {
		parts = append(parts, paths.RewriteCanonicalCLIInvocations(fmt.Sprintf(
			"stale_daemons: [%s] — run zqk daemon restart to cycle onto latest binary",
			strings.Join(amb.StaleDaemons, ", "),
		)))
	}
	if amb.SyncSpecsNeeded {
		parts = append(parts, paths.RewriteCanonicalCLIInvocations(
			"sync_specs_needed: true — run zqk system sync-specs",
		))
	}
	return parts
}

// PrependStewardProjection puts the thought projector ahead of ATK/onboarding prompts
// so assigned work cannot hide kernel health. Idempotent if already prefixed.
func PrependStewardProjection(instruction, focus string) string {
	return PrependStewardProjectionForSeat(instruction, focus, "")
}

// PrependStewardProjectionForSeat varies seat cues (TPM process admin vs peer execution).
// TRACK: OPEN_CORE_PUBLIC_RELEASE_HYGIENE — stranger whats-next residual
func PrependStewardProjectionForSeat(instruction, focus, seatMode string) string {
	focus = strings.TrimSpace(focus)
	if focus == "" {
		return instruction
	}
	noActivePlan := strings.Contains(strings.ToLower(focus), "no active priority_plan")
	var seatCue string
	if studioPackStewardEnabled() {
		seatCue = paths.RewriteCanonicalCLIInvocations("Seat: always pass --agent-id matching peer_seats.json (opaque seat id, not a vendor nickname). " +
			"COMMS-CHECK / STEWARD: zqk feed ack --agent-id <you> --in-reply-to <AFE>; echo nonce via " +
			"zqk feed steer --to-agent-id <coordinator seat> --await-peer-ack (not IDE chat). " +
			"Workflows: honor kernel_ambience.employed_workflows (mesh/subagent/bootstrap) — do not drift from active WFL contracts.\n\n")
		switch seatMode {
		case SeatModeTPMProcessAdmin:
			seatCue = "TPM: process admin only — if align-latest.json is stale (>30m) persist a new align cache; if fresh, do not remint align. Shape an unshaped grooming priority_plan; if it is already shaped, hourglass the lead in_progress PRI and classify draft plane. " +
				"Set priority_plan.active_order to match mission/vision/strategic_plan; hourglass steer peers to pull whats-next — do not agent orchestrate their PRI. " + seatCue
		case SeatModePeerExecution:
			if noActivePlan {
				seatCue = paths.RewriteCanonicalCLIInvocations("Peer: run zqk workflow whats-next --agent-id <you> --format json; no active priority_plan (runway depth 0) — groom/shape next priority_plan or await operator intent; ") +
					"draft plane: promote/fix only — never draft sweep apply without RBAC delete:object_draft_plane. " + seatCue
			} else {
				seatCue = paths.RewriteCanonicalCLIInvocations("Peer: run zqk workflow whats-next --agent-id <you> --format json; execute the proposed priority_plan/BLIs; ") +
					"prepare-context then orchestrate/subagent scale-up; agent next --on-validation-failure wake; " +
					"draft plane: promote/fix only — never draft sweep apply without RBAC delete:object_draft_plane. " + seatCue
			}
		}
	} else {
		// Stranger / community default: pack-free continuity (no CAP/MMORCH/align-cache theater).
		if noActivePlan {
			seatCue = paths.RewriteCanonicalCLIInvocations(
				"Seat: run zqk workflow whats-next --format json; no active priority_plan (runway depth 0) — groom/shape next priority_plan or await operator intent. " +
					"Workflows: honor kernel_ambience.employed_workflows (mesh/subagent/bootstrap) — do not drift from active WFL contracts.\n\n",
			)
		} else {
			seatCue = paths.RewriteCanonicalCLIInvocations(
				"Seat: run zqk workflow whats-next --format json; claim open BLIs on the proposed plan; " +
					"prepare-context before helpers; land evidence before marking work complete. " +
					"Workflows: honor kernel_ambience.employed_workflows (mesh/subagent/bootstrap) — do not drift from active WFL contracts.\n\n",
			)
			switch seatMode {
			case SeatModeTPMProcessAdmin:
				seatCue = "Operator: keep the active priority_plan shovel-ready; prefer whats-next over inventing new plans. " + seatCue
			case SeatModePeerExecution:
				seatCue = paths.RewriteCanonicalCLIInvocations("Peer: run zqk workflow whats-next --format json; execute the proposed priority_plan/BLIs; ") + seatCue
			}
		}
	}
	block := stewardProjectionPrefix + " " + focus + "\n\n" + seatCue
	if strings.HasPrefix(strings.TrimSpace(instruction), stewardProjectionPrefix) {
		return instruction
	}
	if strings.TrimSpace(instruction) == "" {
		return strings.TrimSpace(block)
	}
	return block + instruction
}
