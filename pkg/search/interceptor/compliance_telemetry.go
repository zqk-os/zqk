package interceptor

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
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

	complianceLogRelFile      = "zgrep_compliance.jsonl"
	unknownComplianceToolName = "unknown"

	complianceScannerInitBufSize = 64 * 1024
	complianceScannerMaxBufSize  = 2 * 1024 * 1024
	maxSinceWindowDays           = 100000
)

var complianceWriteMu sync.Mutex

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
		for _, tok := range args {
			if strings.HasPrefix(tok, "-") || tok == "!" || tok == "(" {
				break
			}
			target = tok
			break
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

// RecordComplianceEvent appends a compliance event to `.zqk/logs/zgrep_compliance.jsonl`.
func RecordComplianceEvent(projectRoot string, ev ComplianceEvent) error {
	if strings.TrimSpace(projectRoot) == "" {
		return nil
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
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
	f, err := fileutil.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, paths.FilePerm644)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(line)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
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
	defer func() { _ = f.Close() }()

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
