package interceptor

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/security/secretpatterns"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// ComplianceKindZgrep marks a compliant zgrep / zqk grep invocation.
	ComplianceKindZgrep = "zgrep_compliant"
	// ComplianceKindRawSearchIntercepted marks a raw grep/rg/git-grep invocation redirected to zgrep.
	ComplianceKindRawSearchIntercepted = "raw_search_intercepted"
	// ComplianceKindRawFindNudge marks a repo-wide raw find invocation that triggered a steering nudge.
	ComplianceKindRawFindNudge = "raw_find_nudge"

	// DefaultEstimatedRawSearchTokens approximates the unbudgeted context bloat of raw shell grep/find.
	DefaultEstimatedRawSearchTokens = 8000
	// DefaultBudgetedSearchTokens is the typical token-budgeted zgrep response size.
	DefaultBudgetedSearchTokens = 2000

	// DefaultComplianceSteeringWindow is the rolling window evaluated for whats-next steering cues.
	DefaultComplianceSteeringWindow = 24 * time.Hour
	// DefaultComplianceSteeringMinPct is the compliance ratio threshold below which a steering cue fires.
	DefaultComplianceSteeringMinPct = 80.0

	// ComplianceToolZqkGrep is the canonical tool identifier recorded for native CLI grep runs.
	ComplianceToolZqkGrep = "zqk grep"
	// ComplianceToolZqkGrepMCP is the canonical tool identifier recorded for MCP zqk_grep calls.
	ComplianceToolZqkGrepMCP = "zqk_grep"

	complianceLogRelFile      = "zgrep_compliance.jsonl"
	ambientStateSubdir        = "ambient"
	metricsRollupRelFile      = "metrics-rollup.json"
	defaultRollupAdminAction  = "monitor: kernel healthy"
	unknownComplianceToolName = "unknown"

	complianceScannerInitBufSize = 64 * 1024
	complianceScannerMaxBufSize  = 2 * 1024 * 1024
	maxSinceWindowDays           = 100000
	maxScaleTokensMatches        = 1000000
)

var (
	complianceWriteMu sync.Mutex
	rollupWriteMu     sync.Mutex
)

// ComplianceEvent records a single code-search compliance observation for ROI telemetry (GH-1220).
type ComplianceEvent struct {
	Timestamp            string `json:"timestamp"`
	Kind                 string `json:"kind"`
	Tool                 string `json:"tool"`
	Compliant            bool   `json:"compliant"`
	CommandLine          string `json:"command_line"`
	RewrittenCommand     string `json:"rewritten_command,omitempty"`
	SteeringNudge        string `json:"steering_nudge,omitempty"`
	EstimatedTokensSaved int    `json:"estimated_tokens_saved"`
}

// InterceptedToolStat pairs an intercepted non-compliant tool name with its observation count.
type InterceptedToolStat struct {
	Tool  string `json:"tool" yaml:"tool"`
	Count int    `json:"count" yaml:"count"`
}

// ComplianceSummary aggregates zgrep vs. raw-search compliance and token savings.
type ComplianceSummary struct {
	TotalSearchInvocations     int                   `json:"total_search_invocations"`
	ZgrepCompliantCount        int                   `json:"zgrep_compliant_count"`
	RawSearchNonCompliantCount int                   `json:"raw_search_non_compliant_count"`
	ComplianceRatioPct         float64               `json:"compliance_ratio_pct"`
	EstimatedTokensSaved       int                   `json:"estimated_tokens_saved"`
	InterceptedByTool          map[string]int        `json:"intercepted_by_tool,omitempty" yaml:"intercepted_by_tool,omitempty"`
	CompliantByTool            map[string]int        `json:"compliant_by_tool,omitempty" yaml:"compliant_by_tool,omitempty"`
	TopIntercepted             []InterceptedToolStat `json:"top_intercepted,omitempty" yaml:"top_intercepted,omitempty"`
}

// DetectZgrepCompliant returns true when commandLine invokes zgrep or `<brand> grep`.
func DetectZgrepCompliant(commandLine string) bool {
	trimmed := strings.TrimSpace(commandLine)
	if trimmed == "" {
		return false
	}
	segments, err := splitPipelineSegments(trimmed)
	if err != nil {
		return false
	}
	for _, seg := range segments {
		exe, idx := extractExecutable(seg.Tokens)
		base := filepath.Base(exe)
		if base == "zgrep" {
			return true
		}
		if (base == DefaultCLICommand || strings.HasPrefix(base, "zqk")) && idx+1 < len(seg.Tokens) && seg.Tokens[idx+1] == GrepSubcommand {
			return true
		}
	}
	return false
}

// DetectRawFindNonCompliance detects repo-scoped `find` commands used for code discovery
// and returns a high-signal steering nudge with an equivalent token-budgeted zgrep command.
func DetectRawFindNonCompliance(commandLine, projectRoot string) (bool, string) {
	trimmed := strings.TrimSpace(commandLine)
	if trimmed == "" {
		return false, ""
	}
	segments, err := splitPipelineSegments(trimmed)
	if err != nil {
		return false, ""
	}
	for _, seg := range segments {
		exe, idx := extractExecutable(seg.Tokens)
		if filepath.Base(exe) != "find" {
			continue
		}
		args := seg.Tokens[idx+1:]
		if len(args) == 0 {
			return true, buildFindSteeringNudge(".")
		}
		target := "."
		tok := args[0]
		if !strings.HasPrefix(tok, "-") && tok != "!" && tok != "(" {
			target = tok
		}
		if isOutsideRepoTarget(target, projectRoot) {
			return false, ""
		}
		return true, buildFindSteeringNudge(target)
	}
	return false, ""
}

func isSystemTempPath(target string) bool {
	cleaned := filepath.Clean(target)
	for _, prefix := range []string{"/tmp", "/var", "/private/tmp"} {
		if cleaned == prefix || strings.HasPrefix(cleaned, prefix+"/") {
			return true
		}
	}
	return false
}

func isOutsideRepoTarget(target, projectRoot string) bool {
	if target == "" || target == "." || !filepath.IsAbs(target) {
		return isSystemTempPath(target)
	}
	if strings.TrimSpace(projectRoot) == "" {
		return isSystemTempPath(target)
	}
	absRoot, errRoot := filepath.Abs(projectRoot)
	absTarget, errTarget := filepath.Abs(target)
	if errRoot != nil || errTarget != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func buildFindSteeringNudge(target string) string {
	return paths.RewriteCanonicalCLIInvocations(
		"Non-compliance steering signal (GH-1220): raw `find` bypasses ZQK's trigram index and token budget. " +
			"Use `zqk grep \"<pattern>\" " + target + " -f compact --max-tokens 2000` (or `zgrep --ast --kind func " + target + "`, `-f json` for structured parsing) for fast trigram-indexed bounded code discovery.",
	)
}

// FormatSteeringNudge returns a concise corrective nudge for intercepted raw search commands.
func FormatSteeringNudge(rewrittenCmd string) string {
	if strings.TrimSpace(rewrittenCmd) == "" {
		return paths.RewriteCanonicalCLIInvocations("Use `zqk grep \"<pattern>\" -f compact --max-tokens 2000` (or `-f json` for structured parsing) instead of raw shell grep/rg.")
	}
	return paths.RewriteCanonicalCLIInvocations(
		"Intercepted search (GH-1220): redirected to token-budgeted zqk grep trigram engine -> " + rewrittenCmd,
	)
}

// ComplianceLogPath returns the project-scoped JSONL telemetry path for zgrep compliance.
func ComplianceLogPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir, complianceLogRelFile)
}

// AmbientMetricsRollupPath returns the project-scoped ambient metrics-rollup.json path.
func AmbientMetricsRollupPath(projectRoot string) string {
	return filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, ambientStateSubdir, metricsRollupRelFile)
}

// IsInitializedProject reports whether projectRoot is a ZQK-initialized repository
// containing both real `.zqk` and `.zqk/process` directories (never symlinks).
func IsInitializedProject(projectRoot string) bool {
	trimmed := strings.TrimSpace(projectRoot)
	if trimmed == "" || !paths.IsValidProjectRoot(trimmed) {
		return false
	}
	for _, dir := range []string{
		filepath.Join(trimmed, paths.ProjectDataDir),
		filepath.Join(trimmed, paths.ProcessDir),
	} {
		info, err := fileutil.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

// ResolveInitializedProjectRoot resolves the initialized ZQK repository root for a search invocation.
// Returns "" for uninitialized brownfield repositories (no `.zqk` or no `.zqk/process`) so native
// `zqk grep` and `zqk_grep` never create `.zqk` artifacts or leak telemetry in brownfield repos.
func ResolveInitializedProjectRoot(candidateRoot, searchPath string) string {
	start := strings.TrimSpace(searchPath)
	switch {
	case start == "" || start == DotPath:
		start = strings.TrimSpace(candidateRoot)
	case !filepath.IsAbs(start):
		base := strings.TrimSpace(candidateRoot)
		if base == "" {
			base = DotPath
		}
		start = filepath.Join(base, start)
	}
	if start == "" {
		return ""
	}
	if absStart, err := filepath.Abs(start); err == nil {
		start = absStart
	} else {
		start = filepath.Clean(start)
	}
	if info, err := fileutil.Lstat(start); err == nil && !info.IsDir() {
		start = filepath.Dir(start)
	}

	dir := start
	for {
		if IsInitializedProject(dir) {
			return dir
		}
		gitEntry := filepath.Join(dir, paths.GitWorktreeMetadataEntry)
		if st, err := fileutil.Lstat(gitEntry); err == nil {
			if !st.IsDir() {
				if ws := paths.FindWorktreeProjectRoot(dir); IsInitializedProject(ws) {
					return ws
				}
			}
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// EstimateComplianceTokensSaved estimates context tokens saved by a token-budgeted zgrep search
// relative to an unbudgeted raw shell grep baseline.
func EstimateComplianceTokensSaved(totalMatches, shownMatches, estimatedTokens int) int {
	if totalMatches <= 0 {
		return 0
	}
	budgeted := estimatedTokens
	if budgeted <= 0 {
		budgeted = DefaultBudgetedSearchTokens
	}
	rawBaseline := int64(DefaultEstimatedRawSearchTokens)
	if totalMatches > shownMatches && shownMatches > 0 && estimatedTokens > 0 && totalMatches <= maxScaleTokensMatches {
		scaled := (int64(totalMatches) * int64(estimatedTokens)) / int64(shownMatches)
		if scaled > rawBaseline {
			rawBaseline = scaled
		}
	}
	saved := rawBaseline - int64(budgeted)
	if saved <= 0 {
		return 0
	}
	return int(saved)
}

// FormatSearchComplianceCommandLine builds a concise, deterministic command line
// summary for native CLI and MCP zgrep compliance telemetry events.
func FormatSearchComplianceCommandLine(tool, modeFlag, astKind, astReceiver, refsSymbol, query, targetPath string) string {
	parts := []string{tool}
	switch {
	case strings.TrimSpace(modeFlag) != "":
		parts = append(parts, strings.TrimSpace(modeFlag))
	case strings.TrimSpace(refsSymbol) != "":
		parts = append(parts, "--refs", strings.TrimSpace(refsSymbol))
	case astKind != "" || astReceiver != "":
		parts = append(parts, "--ast")
	}
	if astKind != "" {
		parts = append(parts, "--kind", astKind)
	}
	if astReceiver != "" {
		parts = append(parts, "--recv", astReceiver)
	}
	if query != "" {
		parts = append(parts, fmt.Sprintf("%q", query))
	}
	if targetPath != "" && targetPath != DotPath {
		parts = append(parts, targetPath)
	}
	return strings.Join(parts, " ")
}

// RecordComplianceAndRefreshRollup records a compliance event and updates `.zqk/state/ambient/metrics-rollup.json`
// only when projectRoot is an initialized ZQK repository. Uninitialized brownfield repos are a no-op.
func RecordComplianceAndRefreshRollup(projectRoot string, ev ComplianceEvent) error {
	if !IsInitializedProject(projectRoot) {
		return nil
	}
	if err := RecordComplianceEvent(projectRoot, ev); err != nil {
		return err
	}
	return RefreshAmbientMetricsRollup(projectRoot)
}

// RefreshAmbientMetricsRollup updates `.zqk/state/ambient/metrics-rollup.json` with live search
// compliance and token-savings telemetry while preserving any existing ambient wave metrics.
// Uninitialized repositories and symlinked rollup targets are safely ignored.
func RefreshAmbientMetricsRollup(projectRoot string) error {
	if !IsInitializedProject(projectRoot) {
		return nil
	}
	rollupWriteMu.Lock()
	defer rollupWriteMu.Unlock()

	summary, err := SummarizeCompliance(projectRoot)
	if err != nil {
		return err
	}

	rollupPath := AmbientMetricsRollupPath(projectRoot)
	var payload map[string]any
	if info, statErr := fileutil.Lstat(rollupPath); statErr == nil {
		if info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		b, readErr := fileutil.ReadFile(rollupPath)
		if readErr != nil {
			return readErr
		}
		if len(bytes.TrimSpace(b)) > 0 {
			if jsonErr := json.Unmarshal(b, &payload); jsonErr != nil {
				return nil
			}
		}
	} else if !fileutil.IsNotExist(statErr) {
		return statErr
	}

	if payload == nil {
		payload = map[string]any{
			"command_errors":        0,
			"scheduler_stuck_count": 0,
			"audit_events_count":    0,
			"ghost_ref_count":       0,
			"system_check_issues":   0,
			"next_admin_action":     defaultRollupAdminAction,
			"ranked_actions":        []string{defaultRollupAdminAction},
		}
	}
	if _, ok := payload["next_admin_action"]; !ok {
		payload["next_admin_action"] = defaultRollupAdminAction
	}
	if _, ok := payload["ranked_actions"]; !ok {
		payload["ranked_actions"] = []string{defaultRollupAdminAction}
	}

	payload["measured_at"] = time.Now().UTC().Format(time.RFC3339)
	payload["search_invocations"] = summary.TotalSearchInvocations
	payload["zgrep_compliant_count"] = summary.ZgrepCompliantCount
	payload["raw_search_non_compliant_count"] = summary.RawSearchNonCompliantCount
	payload["compliance_ratio_pct"] = summary.ComplianceRatioPct
	payload["estimated_tokens_saved"] = summary.EstimatedTokensSaved

	if err := fileutil.EnsureDir(filepath.Dir(rollupPath)); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(rollupPath, encoded, paths.FilePerm644)
}

// RecordComplianceEvent appends a compliance event to `.zqk/logs/zgrep_compliance.jsonl`.
func RecordComplianceEvent(projectRoot string, ev ComplianceEvent) error {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	ev.Tool = secretpatterns.RedactText(ev.Tool)
	ev.CommandLine = secretpatterns.RedactText(ev.CommandLine)
	ev.RewrittenCommand = secretpatterns.RedactText(ev.RewrittenCommand)
	ev.SteeringNudge = secretpatterns.RedactText(ev.SteeringNudge)
	logPath := ComplianceLogPath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(logPath)); err != nil {
		return err
	}
	var lineBuf bytes.Buffer
	if err := json.NewEncoder(&lineBuf).Encode(ev); err != nil {
		return err
	}

	complianceWriteMu.Lock()
	defer complianceWriteMu.Unlock()

	return appendLineToFile(logPath, lineBuf.Bytes())
}

func appendLineToFile(path string, line []byte) error {
	f, err := fileutil.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, paths.FilePerm600)
	if err != nil {
		return err
	}
	if chmodErr := f.Chmod(paths.FilePerm600); chmodErr != nil {
		if closeErr := f.Close(); closeErr != nil {
			return errors.Join(chmodErr, closeErr)
		}
		return chmodErr
	}
	return fileutil.WriteAndClose(f, line)
}

// ParseSinceWindow parses a relative duration ("7d", "24h", "30m") or RFC3339 timestamp
// into a UTC lower-bound timestamp relative to now. An empty input returns the zero Time.
func ParseSinceWindow(raw string, now time.Time) (time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, nil
	}
	if strings.HasSuffix(trimmed, "d") && len(trimmed) > 1 {
		days, err := strconv.Atoi(strings.TrimSuffix(trimmed, "d"))
		if err != nil || days <= 0 || days > maxSinceWindowDays {
			return time.Time{}, fmt.Errorf("invalid --since day duration %q (expected positive integer <= %d like 7d)", raw, maxSinceWindowDays)
		}
		return now.UTC().Add(-time.Duration(days) * 24 * time.Hour), nil
	}
	if dur, err := time.ParseDuration(trimmed); err == nil {
		if dur <= 0 {
			return time.Time{}, fmt.Errorf("invalid --since duration %q (must be positive)", raw)
		}
		return now.UTC().Add(-dur), nil
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return ts.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("invalid --since value %q (use duration like 7d, 24h, or RFC3339 timestamp)", raw)
}

func normalizeComplianceToolName(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return unknownComplianceToolName
	}
	return trimmed
}

func incrementToolCount(dst *map[string]int, tool string, delta int) {
	if delta <= 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[string]int)
	}
	(*dst)[tool] += delta
}

func mergeToolCounts(dst *map[string]int, src map[string]int) {
	if len(src) == 0 {
		return
	}
	for tool, count := range src {
		incrementToolCount(dst, tool, count)
	}
}

func buildTopIntercepted(counts map[string]int) []InterceptedToolStat {
	if len(counts) == 0 {
		return nil
	}
	top := make([]InterceptedToolStat, 0, len(counts))
	for tool, count := range counts {
		top = append(top, InterceptedToolStat{
			Tool:  tool,
			Count: count,
		})
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].Count != top[j].Count {
			return top[i].Count > top[j].Count
		}
		return top[i].Tool < top[j].Tool
	})
	return top
}

// SummarizeCompliance computes aggregate zgrep compliance ratio and estimated token savings.
func SummarizeCompliance(projectRoot string) (ComplianceSummary, error) {
	return SummarizeComplianceSince(projectRoot, time.Time{})
}

// SummarizeComplianceSince computes zgrep compliance metrics for events at or after since.
// When since is zero, all recorded events are included.
func SummarizeComplianceSince(projectRoot string, since time.Time) (ComplianceSummary, error) {
	var summary ComplianceSummary
	if strings.TrimSpace(projectRoot) == "" {
		return summary, nil
	}
	logPath := ComplianceLogPath(projectRoot)
	f, err := fileutil.OpenFile(logPath, os.O_RDONLY, 0)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return summary, nil
		}
		return summary, err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, complianceScannerInitBufSize), complianceScannerMaxBufSize)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev ComplianceEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if !since.IsZero() {
			evTime, tsErr := time.Parse(time.RFC3339, ev.Timestamp)
			if tsErr != nil || evTime.Before(since) {
				continue
			}
		}
		summary.TotalSearchInvocations++
		toolName := normalizeComplianceToolName(ev.Tool)
		if ev.Compliant {
			summary.ZgrepCompliantCount++
			incrementToolCount(&summary.CompliantByTool, toolName, 1)
		} else {
			summary.RawSearchNonCompliantCount++
			incrementToolCount(&summary.InterceptedByTool, toolName, 1)
		}
		summary.EstimatedTokensSaved += ev.EstimatedTokensSaved
	}
	if err := scanner.Err(); err != nil {
		return summary, err
	}
	if summary.TotalSearchInvocations > 0 {
		summary.ComplianceRatioPct = float64(summary.ZgrepCompliantCount) * 100.0 / float64(summary.TotalSearchInvocations)
	}
	summary.TopIntercepted = buildTopIntercepted(summary.InterceptedByTool)
	return summary, nil
}

// SummarizeComplianceMulti aggregates zgrep compliance telemetry across multiple repository roots.
func SummarizeComplianceMulti(projectRoots []string) (ComplianceSummary, error) {
	return SummarizeComplianceMultiSince(projectRoots, time.Time{})
}

// SummarizeComplianceMultiSince aggregates zgrep compliance telemetry across multiple repository roots
// filtered to events at or after since.
func SummarizeComplianceMultiSince(projectRoots []string, since time.Time) (ComplianceSummary, error) {
	var total ComplianceSummary
	for _, root := range projectRoots {
		trimmed := strings.TrimSpace(root)
		if trimmed == "" {
			continue
		}
		sub, err := SummarizeComplianceSince(trimmed, since)
		if err != nil {
			return total, err
		}
		total.TotalSearchInvocations += sub.TotalSearchInvocations
		total.ZgrepCompliantCount += sub.ZgrepCompliantCount
		total.RawSearchNonCompliantCount += sub.RawSearchNonCompliantCount
		total.EstimatedTokensSaved += sub.EstimatedTokensSaved
		mergeToolCounts(&total.InterceptedByTool, sub.InterceptedByTool)
		mergeToolCounts(&total.CompliantByTool, sub.CompliantByTool)
	}
	if total.TotalSearchInvocations > 0 {
		total.ComplianceRatioPct = float64(total.ZgrepCompliantCount) * 100.0 / float64(total.TotalSearchInvocations)
	}
	total.TopIntercepted = buildTopIntercepted(total.InterceptedByTool)
	return total, nil
}

// ComplianceSteeringSignal summarizes rolling zgrep compliance telemetry and an optional
// agent steering cue when raw shell grep/find non-compliance falls below threshold.
type ComplianceSteeringSignal struct {
	Window       string            `json:"window"`
	Summary      ComplianceSummary `json:"summary"`
	NonCompliant bool              `json:"non_compliant"`
	SteeringCue  string            `json:"steering_cue,omitempty"`
}

func formatSteeringWindowLabel(window time.Duration) string {
	if window <= 0 {
		return "all"
	}
	if window%(24*time.Hour) == 0 {
		days := int(window / (24 * time.Hour))
		if days == 1 {
			return "24h"
		}
		return fmt.Sprintf("%dd", days)
	}
	if window%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(window/time.Hour))
	}
	return window.String()
}

// EvaluateComplianceSteering inspects rolling zgrep compliance telemetry for projectRoot
// and returns a steering signal whenever search events exist in the window.
// Returns nil when projectRoot is empty, telemetry cannot be read, or no events exist in the window.
func EvaluateComplianceSteering(projectRoot string, window time.Duration, minRatioPct float64) *ComplianceSteeringSignal {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	if window <= 0 {
		window = DefaultComplianceSteeringWindow
	}
	if minRatioPct <= 0 {
		minRatioPct = DefaultComplianceSteeringMinPct
	}
	since := time.Now().UTC().Add(-window)
	summary, err := SummarizeComplianceSince(projectRoot, since)
	if err != nil || summary.TotalSearchInvocations == 0 {
		return nil
	}
	winLabel := formatSteeringWindowLabel(window)
	sig := &ComplianceSteeringSignal{
		Window:  winLabel,
		Summary: summary,
	}
	if summary.RawSearchNonCompliantCount > 0 && summary.ComplianceRatioPct < minRatioPct {
		sig.NonCompliant = true
		sig.SteeringCue = fmt.Sprintf(
			"zgrep compliance is %.1f%% (%d/%d compliant, %d raw grep/find in last %s; ~%d tokens saved). Prefer '%s' / 'zgrep --ast' over raw grep/rg/find and inspect '%s'.",
			summary.ComplianceRatioPct,
			summary.ZgrepCompliantCount,
			summary.TotalSearchInvocations,
			summary.RawSearchNonCompliantCount,
			winLabel,
			summary.EstimatedTokensSaved,
			paths.CLIInvocation("grep"),
			paths.CLIInvocation("grep --roi --since "+winLabel),
		)
	}
	return sig
}
