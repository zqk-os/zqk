package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
	pkgskill "github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/strutil"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func emptyRootCheck(name string) Check {
	return Check{
		Name:   name,
		Status: StatusFail,
		Detail: "project root is empty",
	}
}

// CheckDaemonsFunc inspects overseer health and stale daemon binaries.
func CheckDaemonsFunc(ctx context.Context, projectRoot string) Check {
	if strings.TrimSpace(projectRoot) == "" {
		return emptyRootCheck(CheckDaemons)
	}
	ctx = concurrency.ContextOrBackground(ctx)
	currentBin := overseer.CurrentBinaryFingerprint()
	probeCtx, cancel := context.WithTimeout(ctx, OverseerIPCTimeout)
	probe := overseer.ProbeOverseerStatus(probeCtx, projectRoot, "")
	cancel()

	if probe.State == overseer.OverseerStateUnverifiable {
		return Check{
			Name:   CheckDaemons,
			Status: StatusUnknown,
			Detail: fmt.Sprintf("unknown: cannot inspect overseer from this environment (%s)", probe.InspectionReason),
		}
	}

	staleSeen := make(map[string]struct{})
	var staleNames []string
	recordStale := func(name string) {
		if _, exists := staleSeen[name]; !exists {
			staleSeen[name] = struct{}{}
			staleNames = append(staleNames, name)
		}
	}

	var notRunning []string
	runningCount := 0
	supervisedSeen := make(map[string]struct{})
	if probe.State == overseer.OverseerStateRunning {
		if probe.IPCError != "" {
			return Check{
				Name:        CheckDaemons,
				Status:      StatusWarn,
				Detail:      fmt.Sprintf("overseer IPC status query failed: %s", probe.IPCError),
				Remediation: paths.CLIUsage("daemon", "recycle"),
			}
		}
		runningCount, notRunning = inspectSupervisedDaemons(projectRoot, probe.Daemons, currentBin, supervisedSeen, recordStale)
	}

	if activePIDs, err := singleton.ActiveDaemonPIDs(projectRoot); err == nil {
		collectUnsupervisedStaleDaemons(projectRoot, activePIDs, supervisedSeen, currentBin, recordStale)
	}

	sort.Strings(staleNames)
	sort.Strings(notRunning)
	return buildDaemonVerdict(probe, staleNames, notRunning, runningCount)
}

func inspectSupervisedDaemons(
	projectRoot string,
	daemons []overseer.DaemonStatus,
	currentBin overseer.BinaryFingerprint,
	supervisedSeen map[string]struct{},
	recordStale func(string),
) (runningCount int, notRunning []string) {
	for i := range daemons {
		overseer.EnrichDaemonStatus(projectRoot, &daemons[i], currentBin)
		d := daemons[i]
		supervisedSeen[d.Name] = struct{}{}
		if d.StaleBinary {
			recordStale(d.Name)
		}
		if d.DesiredState == overseer.DesiredStateEnabled {
			if d.ActualState == overseer.ActualStateRunning {
				runningCount++
			} else {
				notRunning = append(notRunning, d.Name)
			}
		}
	}
	return runningCount, notRunning
}

func collectUnsupervisedStaleDaemons(
	projectRoot string,
	activePIDs map[string]int,
	supervisedSeen map[string]struct{},
	currentBin overseer.BinaryFingerprint,
	recordStale func(string),
) {
	for name := range activePIDs {
		if _, ok := supervisedSeen[name]; ok {
			continue
		}
		st := overseer.DaemonStatus{
			Name:        name,
			ActualState: overseer.ActualStateStopped,
		}
		overseer.EnrichDaemonStatus(projectRoot, &st, currentBin)
		if st.StaleBinary {
			recordStale(name)
		}
	}
}

func buildDaemonVerdict(probe overseer.OverseerProbeResult, staleNames, notRunning []string, runningCount int) Check {
	if len(staleNames) > 0 {
		return Check{
			Name:        CheckDaemons,
			Status:      StatusFail,
			Detail:      fmt.Sprintf("%d daemon(s) running on stale binary: %s", len(staleNames), strings.Join(staleNames, ", ")),
			Remediation: paths.CLIUsage("daemon", "recycle"),
		}
	}
	if probe.State != overseer.OverseerStateRunning {
		return Check{
			Name:        CheckDaemons,
			Status:      StatusWarn,
			Detail:      "overseer daemon is not running",
			Remediation: paths.CLIUsage("daemon", "recycle"),
		}
	}
	if len(notRunning) > 0 {
		return Check{
			Name:        CheckDaemons,
			Status:      StatusWarn,
			Detail:      fmt.Sprintf("%d enabled daemon(s) not running: %s", len(notRunning), strings.Join(notRunning, ", ")),
			Remediation: paths.CLIUsage("daemon", "recycle"),
		}
	}
	detail := fmt.Sprintf("overseer running; %d enabled daemon(s) healthy on current binary", runningCount)
	if probe.Source == "heartbeat_file" {
		detail = fmt.Sprintf("overseer running (verified via heartbeat file, pid=%d); %d enabled daemon(s) healthy on current binary", probe.OverseerPID, runningCount)
	}
	return Check{
		Name:   CheckDaemons,
		Status: StatusPass,
		Detail: detail,
	}
}

// SelectMCPHost chooses the project-local MCP host config to validate.
func SelectMCPHost(projectRoot, mcpJSON, cursorMCP string) string {
	detected := nodesovereignty.DetectActiveHost(projectRoot)
	switch detected {
	case nodesovereignty.HostCursor:
		if fileutil.IsRegularFile(cursorMCP) {
			return nodesovereignty.HostCursor
		}
		if fileutil.IsRegularFile(mcpJSON) {
			return nodesovereignty.HostClaudeCode
		}
		return nodesovereignty.HostCursor
	case nodesovereignty.HostClaudeCode, nodesovereignty.HostAntigravity:
		if fileutil.IsRegularFile(mcpJSON) {
			return detected
		}
		if fileutil.IsRegularFile(cursorMCP) {
			return nodesovereignty.HostCursor
		}
		return detected
	default:
		if fileutil.IsRegularFile(mcpJSON) {
			return nodesovereignty.HostClaudeCode
		}
		if fileutil.IsRegularFile(cursorMCP) {
			return nodesovereignty.HostCursor
		}
		return ""
	}
}

// CheckMCPFunc validates project-local MCP static configuration (probes=0).
func CheckMCPFunc(ctx context.Context, projectRoot string) Check {
	if strings.TrimSpace(projectRoot) == "" {
		return emptyRootCheck(CheckMCP)
	}
	ctx = concurrency.ContextOrBackground(ctx)
	mcpJSON := filepath.Join(projectRoot, ".mcp.json")
	cursorMCP := filepath.Join(projectRoot, ".cursor", "mcp.json")
	if !fileutil.IsRegularFile(mcpJSON) && !fileutil.IsRegularFile(cursorMCP) {
		return Check{
			Name:        CheckMCP,
			Status:      StatusWarn,
			Detail:      "project-local MCP config (.mcp.json) not found",
			Remediation: paths.CLIUsage("mcp", "doctor"),
		}
	}

	report, err := mcp.RunDoctor(ctx, mcp.DoctorOptions{
		ProjectRoot:  projectRoot,
		Host:         SelectMCPHost(projectRoot, mcpJSON, cursorMCP),
		Probes:       0,
		ProbesSet:    true,
		ProbeTimeout: MCPProbeTimeout,
	})
	if err != nil {
		return Check{
			Name:        CheckMCP,
			Status:      StatusFail,
			Detail:      fmt.Sprintf("MCP doctor failed: %v", err),
			Remediation: paths.CLIUsage("mcp", "doctor"),
		}
	}
	if !report.OK {
		var failedDetails []string
		for _, chk := range report.Checks {
			if chk.Status == StatusFail {
				failedDetails = append(failedDetails, fmt.Sprintf("%s: %s", chk.Name, chk.Detail))
			}
		}
		detail := "MCP configuration check reported failures"
		if len(failedDetails) > 0 {
			detail = strings.Join(failedDetails, "; ")
		}
		return Check{
			Name:        CheckMCP,
			Status:      StatusFail,
			Detail:      detail,
			Remediation: paths.CLIUsage("mcp", "doctor"),
		}
	}
	return Check{
		Name:   CheckMCP,
		Status: StatusPass,
		Detail: fmt.Sprintf("MCP static config valid (%s; config-only check, probes=0 — run `%s` for live stdio probes)", report.ConfigPath, paths.CLIUsage("mcp", "doctor")),
	}
}

// CheckSkillsFunc verifies cryptographic seals on workspace skill packs.
func CheckSkillsFunc(_ context.Context, projectRoot string) Check {
	if strings.TrimSpace(projectRoot) == "" {
		return emptyRootCheck(CheckSkills)
	}
	summary, err := pkgskill.VerifyWorkspaceSkillSeals(projectRoot)
	if err != nil {
		return Check{
			Name:        CheckSkills,
			Status:      StatusFail,
			Detail:      fmt.Sprintf("read skills directory failed: %v", err),
			Remediation: paths.CLIUsage("skill", "verify", "--all"),
		}
	}
	if !summary.DirFound {
		return Check{
			Name:        CheckSkills,
			Status:      StatusWarn,
			Detail:      fmt.Sprintf("skills directory %s not found", filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir)),
			Remediation: paths.CLIUsage("skill", "verify", "--all"),
		}
	}
	if len(summary.SkillNames) == 0 {
		return Check{
			Name:        CheckSkills,
			Status:      StatusWarn,
			Detail:      fmt.Sprintf("no skill packs found under %s", filepath.Join(paths.ProjectDataDir, paths.SkillsSubdir)),
			Remediation: paths.CLIUsage("skill", "verify", "--all"),
		}
	}
	if len(summary.Failed) > 0 {
		return Check{
			Name:        CheckSkills,
			Status:      StatusFail,
			Detail:      fmt.Sprintf("%d of %d skill(s) failed seal verification: %s", len(summary.Failed), len(summary.SkillNames), strings.Join(summary.FailedNames, ", ")),
			Remediation: paths.CLIUsage("skill", "verify", "--all"),
		}
	}
	return Check{
		Name:   CheckSkills,
		Status: StatusPass,
		Detail: fmt.Sprintf("all %d workspace skill(s) verified", len(summary.SkillNames)),
	}
}

type alignCachePayload struct {
	AlignmentScore *float64 `json:"alignment_score"`
	ComputedAt     string   `json:"computed_at"`
	Alignment      *struct {
		AlignmentScore *float64 `json:"alignment_score"`
	} `json:"alignment"`
}

func alignCacheMeasuredAt(computedAt string, fallback time.Time) time.Time {
	if raw := strings.TrimSpace(computedAt); raw != "" {
		if ts, err := time.Parse(time.RFC3339Nano, raw); err == nil {
			return ts
		}
	}
	return fallback
}

// CheckAlignmentFunc checks freshness and score of the ambient alignment cache.
func CheckAlignmentFunc(_ context.Context, projectRoot string) Check {
	if strings.TrimSpace(projectRoot) == "" {
		return emptyRootCheck(CheckAlignment)
	}
	cachePath := filepath.Join(projectRoot, paths.ProjectDataDir, pkgsystem.AlignLatestRelPath)
	info, err := fileutil.Stat(cachePath)
	if err != nil {
		return Check{
			Name:        CheckAlignment,
			Status:      StatusWarn,
			Detail:      "alignment cache (.zqk/state/ambient/align-latest.json) not found",
			Remediation: paths.CLIUsage("system", "align"),
		}
	}
	raw, err := fileutil.ReadFile(cachePath)
	if err != nil {
		return Check{
			Name:        CheckAlignment,
			Status:      StatusWarn,
			Detail:      fmt.Sprintf("failed to read alignment cache: %v", err),
			Remediation: paths.CLIUsage("system", "align"),
		}
	}
	var payload alignCachePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return Check{
			Name:        CheckAlignment,
			Status:      StatusWarn,
			Detail:      "alignment cache is malformed JSON",
			Remediation: paths.CLIUsage("system", "align"),
		}
	}
	var score float64
	switch {
	case payload.AlignmentScore != nil:
		score = *payload.AlignmentScore
	case payload.Alignment != nil && payload.Alignment.AlignmentScore != nil:
		score = *payload.Alignment.AlignmentScore
	default:
		return Check{
			Name:        CheckAlignment,
			Status:      StatusWarn,
			Detail:      "alignment cache missing alignment_score field",
			Remediation: paths.CLIUsage("system", "align"),
		}
	}

	measuredAt := alignCacheMeasuredAt(payload.ComputedAt, info.ModTime())
	age := time.Since(measuredAt)
	if age < 0 {
		age = 0
	}
	if age > AlignmentMaxAge {
		return Check{
			Name:        CheckAlignment,
			Status:      StatusWarn,
			Detail:      fmt.Sprintf("alignment cache is stale (%s old; score %.1f%%)", age.Truncate(time.Minute), score),
			Remediation: paths.CLIUsage("system", "align"),
		}
	}
	if score < AlignmentMinScore {
		return Check{
			Name:        CheckAlignment,
			Status:      StatusWarn,
			Detail:      fmt.Sprintf("alignment score %.1f%% is below %.0f%% threshold", score, AlignmentMinScore),
			Remediation: paths.CLIUsage("system", "align"),
		}
	}
	return Check{
		Name:   CheckAlignment,
		Status: StatusPass,
		Detail: fmt.Sprintf("alignment score %.1f%% (fresh)", score),
	}
}

// CheckHygieneFunc checks stale locks, orphaned temp files, and readable in-project auditor keys.
func CheckHygieneFunc(ctx context.Context, projectRoot string) Check {
	if strings.TrimSpace(projectRoot) == "" {
		return emptyRootCheck(CheckHygiene)
	}
	ctx = concurrency.ContextOrBackground(ctx)
	telemetry, err := resourcehygiene.InspectIOResources(ctx, projectRoot)
	if err != nil {
		return Check{
			Name:        CheckHygiene,
			Status:      StatusWarn,
			Detail:      fmt.Sprintf("resource hygiene inspection failed: %v", err),
			Remediation: paths.CLIUsage("system", "resource-hygiene", "--dry-run"),
		}
	}
	var issues []string
	var remediations []string
	if telemetry.StaleLocksCount > 0 || telemetry.OrphanedTempCount > 0 {
		issues = append(issues, fmt.Sprintf("%d stale lock(s), %d orphaned temp file(s)", telemetry.StaleLocksCount, telemetry.OrphanedTempCount))
		remediations = append(remediations, paths.CLIUsage("system", "resource-hygiene"))
	}
	if isReadableInProjectAuditorPrivKey(projectRoot) {
		issues = append(issues, fmt.Sprintf("signing key %s exists inside project root and is readable by the current account", filepath.Join(paths.ProjectDataDir, "keystore", "auditor.priv")))
		remediations = append(remediations, fmt.Sprintf("run `%s` (or `%s`) to move auditor.priv outside the project directory (~/.config/zqk/auditor.priv) and keep only auditor.pub in .zqk/keystore/", paths.CLIUsage("keystore", "migrate-auditor"), paths.CLIUsage("system", "doctor", "--migrate-auditor-key")))
	}
	if len(issues) > 0 {
		return Check{
			Name:        CheckHygiene,
			Status:      StatusWarn,
			Detail:      strings.Join(issues, "; "),
			Remediation: strings.Join(remediations, "; "),
		}
	}
	return Check{
		Name:   CheckHygiene,
		Status: StatusPass,
		Detail: "no stale locks or orphaned temp files",
	}
}

func isReadableInProjectAuditorPrivKey(projectRoot string) bool {
	privPath := filepath.Join(projectRoot, paths.ProjectDataDir, "keystore", "auditor.priv")
	if !fileutil.IsRegularFile(privPath) {
		return false
	}
	f, err := fileutil.Open(privPath)
	if err != nil {
		return false
	}
	if cerr := f.Close(); cerr != nil {
		return false
	}
	return true
}

// CheckDiskFunc probes available workspace disk space.
func CheckDiskFunc(_ context.Context, projectRoot string) Check {
	if strings.TrimSpace(projectRoot) == "" {
		return emptyRootCheck(CheckDisk)
	}
	report, err := pkgsystem.ProbeDiskSpace(projectRoot, pkgsystem.DefaultDiskSpaceThresholds())
	if err != nil {
		return Check{
			Name:   CheckDisk,
			Status: StatusWarn,
			Detail: fmt.Sprintf("unable to probe workspace disk space: %v", err),
		}
	}
	return MapDiskReportToCheck(report)
}

// MapDiskReportToCheck translates a disk-space probe report into a doctor Check.
func MapDiskReportToCheck(report pkgsystem.DiskSpaceReport) Check {
	status := StatusWarn
	switch report.Status {
	case pkgsystem.DiskStatusPass:
		status = StatusPass
	case pkgsystem.DiskStatusWarn:
		status = StatusWarn
	case pkgsystem.DiskStatusFail:
		status = StatusFail
	}
	return Check{
		Name:        CheckDisk,
		Status:      status,
		Detail:      report.Detail,
		Remediation: report.Remediation,
	}
}

// CheckBrokerWithProbe invokes the injected broker probe and maps its report to a Check verdict.
func CheckBrokerWithProbe(ctx context.Context, projectRoot string, probe BrokerProbeFunc) Check {
	if strings.TrimSpace(projectRoot) == "" {
		return emptyRootCheck(CheckBroker)
	}
	if probe == nil {
		return Check{
			Name:   CheckBroker,
			Status: StatusUnknown,
			Detail: "broker probe not configured",
		}
	}
	return EvaluateBrokerProbeResult(probe(concurrency.ContextOrBackground(ctx), projectRoot))
}

// EvaluateBrokerProbeResult converts a BrokerProbeResult into a doctor Check verdict.
func EvaluateBrokerProbeResult(report BrokerProbeResult) Check {
	if len(report.Failures) > 0 {
		return Check{
			Name:        CheckBroker,
			Status:      StatusFail,
			Detail:      strings.Join(report.Failures, "; "),
			Remediation: paths.CLIUsage("broker", "doctor"),
		}
	}
	if !report.SocketExists {
		return Check{
			Name:   CheckBroker,
			Status: StatusPass,
			Detail: fmt.Sprintf("broker not configured (socket absent; %s; audit chain verified)", report.GrantsDetail),
		}
	}
	if len(report.Warnings) > 0 {
		return Check{
			Name:        CheckBroker,
			Status:      StatusWarn,
			Detail:      strings.Join(report.Warnings, "; "),
			Remediation: paths.CLIUsage("broker", "doctor"),
		}
	}
	return Check{
		Name:   CheckBroker,
		Status: StatusPass,
		Detail: fmt.Sprintf("broker listening (%s; audit chain verified)", report.GrantsDetail),
	}
}

// CheckFeedFunc inspects the agent feed log and bridge dead-letter queue.
func CheckFeedFunc(_ context.Context, projectRoot string) Check {
	if strings.TrimSpace(projectRoot) == "" {
		return emptyRootCheck(CheckFeed)
	}
	var failures []string
	var warnings []string
	var remediations []string

	tailRes, tailErr := agentfeed.TailEvents(projectRoot, agentfeed.TailFilter{
		Limit: 1,
		Since: agentfeed.MaxTailLookback,
	})
	if tailErr != nil {
		failures = append(failures, fmt.Sprintf("agent feed unreadable: %v", tailErr))
		remediations = append(remediations, paths.CLIUsage("feed", "doctor"))
	} else if tailRes.CorruptLines > 0 || tailRes.OversizeLine > 0 {
		failures = append(failures, fmt.Sprintf("agent feed has %d corrupt and %d oversize line(s)", tailRes.CorruptLines, tailRes.OversizeLine))
		remediations = append(remediations, paths.CLIUsage("feed", "doctor"))
	}

	dlqPath := bridge.DefaultDLQPath(projectRoot)
	bridgeStatus := bridge.InspectBridgeStatus(dlqPath, nil)
	if !bridgeStatus.Healthy {
		errDetail := strings.TrimSpace(bridgeStatus.DLQError)
		if errDetail == "" {
			errDetail = "bridge DLQ inspection failed"
		}
		failures = append(failures, fmt.Sprintf("bridge DLQ error: %s", errDetail))
		remediations = append(remediations, paths.CLIUsage("feed", "bridge", "dlq-list"))
	} else if bridgeStatus.DLQCount > 0 {
		warnings = append(warnings, fmt.Sprintf("bridge DLQ has %d pending dead-letter message(s)", bridgeStatus.DLQCount))
		remediations = append(remediations, paths.CLIUsage("feed", "bridge", "dlq-list"))
	}

	if len(failures) > 0 {
		issues := append(failures, warnings...)
		return Check{
			Name:        CheckFeed,
			Status:      StatusFail,
			Detail:      strings.Join(issues, "; "),
			Remediation: strings.Join(strutil.DedupeStrings(remediations), "; "),
		}
	}
	if len(warnings) > 0 {
		return Check{
			Name:        CheckFeed,
			Status:      StatusWarn,
			Detail:      strings.Join(warnings, "; "),
			Remediation: strings.Join(strutil.DedupeStrings(remediations), "; "),
		}
	}
	if !tailRes.FeedExists {
		return Check{
			Name:   CheckFeed,
			Status: StatusPass,
			Detail: "agent feed log not initialized; bridge healthy (dlq_depth=0)",
		}
	}
	return Check{
		Name:   CheckFeed,
		Status: StatusPass,
		Detail: fmt.Sprintf("agent feed healthy (%d event(s) scanned); bridge healthy (dlq_depth=0)", tailRes.Scanned),
	}
}
