package reports

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	flagROISince          = "since"
	flagROIBenchmark      = "benchmark"
	flagROIRepos          = "repos"
	defaultROISinceWindow = "30d"

	roiTokensPerMillion       = 1_000_000.0
	roiDefaultCostPer1MTokens = 3.0

	roiFormatMarkdownFull = "markdown"
	roiStatusActive       = "active"
	roiStatusNoTelemetry  = "no_telemetry"
	roiAmbientDir         = "ambient"
	roiRollupFileName     = "metrics-rollup.json"
	roiFieldQASuccess     = "qa_success"
	roiFieldCompletedAt   = "completed_at"
	roiFieldUpdatedAt     = "updated_at"
	roiStatusResolved     = "resolved"
	roiStatusClosed       = "closed"
	roiStatusMitigated    = "mitigated"
	roiStatusArchived     = "archived"
	roiStatusDeprecated   = "deprecated"
)

// ROIVerifiedClosures captures kernel delivery closure and AST/criteria verification counts.
type ROIVerifiedClosures struct {
	BacklogItemsTotal           int     `json:"backlog_items_total" yaml:"backlog_items_total"`
	BacklogItemsComplete        int     `json:"backlog_items_complete" yaml:"backlog_items_complete"`
	BacklogItemsCompleteInRange int     `json:"backlog_items_complete_in_window" yaml:"backlog_items_complete_in_window"`
	PriorityPlansTotal          int     `json:"priority_plans_total" yaml:"priority_plans_total"`
	PriorityPlansComplete       int     `json:"priority_plans_complete" yaml:"priority_plans_complete"`
	CriteriaTotal               int     `json:"criteria_total" yaml:"criteria_total"`
	CriteriaValidated           int     `json:"criteria_validated" yaml:"criteria_validated"`
	ASTVerifiedClosures         int     `json:"ast_verified_closures" yaml:"ast_verified_closures"`
	ClosureVerificationRatePct  float64 `json:"closure_verification_rate_pct" yaml:"closure_verification_rate_pct"`
}

// ROIDefectPrevention captures defect remediation, active governance gates, and rollup telemetry.
type ROIDefectPrevention struct {
	TechnicalDebtTotal      int  `json:"technical_debt_total" yaml:"technical_debt_total"`
	TechnicalDebtResolved   int  `json:"technical_debt_resolved" yaml:"technical_debt_resolved"`
	ActivePolicies          int  `json:"active_policies" yaml:"active_policies"`
	ActiveValidationRules   int  `json:"active_validation_rules" yaml:"active_validation_rules"`
	CommandInvocationsTotal int  `json:"command_invocations_total" yaml:"command_invocations_total"`
	CommandFailuresCaught   int  `json:"command_failures_caught" yaml:"command_failures_caught"`
	RollupAvailable         bool `json:"rollup_available" yaml:"rollup_available"`
	RollupSystemCheckIssues int  `json:"rollup_system_check_issues" yaml:"rollup_system_check_issues"`
	RollupGhostRefs         int  `json:"rollup_ghost_refs" yaml:"rollup_ghost_refs"`
	RollupAuditEvents       int  `json:"rollup_audit_events" yaml:"rollup_audit_events"`
}

// ROITokenSavings captures zgrep compliance and estimated token budget savings.
type ROITokenSavings struct {
	TelemetryAvailable         bool    `json:"telemetry_available" yaml:"telemetry_available"`
	TotalSearchInvocations     int     `json:"total_search_invocations" yaml:"total_search_invocations"`
	ZgrepCompliantCount        int     `json:"zgrep_compliant_count" yaml:"zgrep_compliant_count"`
	RawSearchNonCompliantCount int     `json:"raw_search_non_compliant_count" yaml:"raw_search_non_compliant_count"`
	ComplianceRatioPct         float64 `json:"compliance_ratio_pct" yaml:"compliance_ratio_pct"`
	EstimatedTokensSaved       int     `json:"estimated_tokens_saved" yaml:"estimated_tokens_saved"`
}

// ROIRepoScorecard captures per-repository ROI token-savings and telemetry status.
type ROIRepoScorecard struct {
	RepoName        string          `json:"repo_name" yaml:"repo_name"`
	RepoPath        string          `json:"repo_path" yaml:"repo_path"`
	TelemetryStatus string          `json:"telemetry_status" yaml:"telemetry_status"`
	TokenSavings    ROITokenSavings `json:"token_savings" yaml:"token_savings"`
}

// ROIBenchmarkScorecard captures the single-repo or multi-repo fleet token-savings scorecard.
type ROIBenchmarkScorecard struct {
	BenchmarkMode              bool                              `json:"benchmark_mode" yaml:"benchmark_mode"`
	ReposTotal                 int                               `json:"repos_total" yaml:"repos_total"`
	ReposWithTelemetry         int                               `json:"repos_with_telemetry" yaml:"repos_with_telemetry"`
	TotalSearchInvocations     int                               `json:"total_search_invocations" yaml:"total_search_invocations"`
	ZgrepCompliantCount        int                               `json:"zgrep_compliant_count" yaml:"zgrep_compliant_count"`
	RawSearchNonCompliantCount int                               `json:"raw_search_non_compliant_count" yaml:"raw_search_non_compliant_count"`
	ComplianceRatioPct         float64                           `json:"compliance_ratio_pct" yaml:"compliance_ratio_pct"`
	EstimatedTokensSaved       int                               `json:"estimated_tokens_saved" yaml:"estimated_tokens_saved"`
	EstimatedCostSavedUSD      float64                           `json:"estimated_cost_saved_usd" yaml:"estimated_cost_saved_usd"`
	CompliantByTool            map[string]int                    `json:"compliant_by_tool,omitempty" yaml:"compliant_by_tool,omitempty"`
	InterceptedByTool          map[string]int                    `json:"intercepted_by_tool,omitempty" yaml:"intercepted_by_tool,omitempty"`
	TopIntercepted             []interceptor.InterceptedToolStat `json:"top_intercepted,omitempty" yaml:"top_intercepted,omitempty"`
	Repos                      []ROIRepoScorecard                `json:"repos,omitempty" yaml:"repos,omitempty"`
}

// ROISummaryReport is the deterministic executive ROI telemetry payload.
type ROISummaryReport struct {
	ReportType       string                 `json:"report_type" yaml:"report_type"`
	TelemetryStatus  string                 `json:"telemetry_status" yaml:"telemetry_status"`
	SinceWindow      string                 `json:"since_window" yaml:"since_window"`
	SinceUTC         string                 `json:"since_utc" yaml:"since_utc"`
	GeneratedAt      string                 `json:"generated_at" yaml:"generated_at"`
	VerifiedClosures ROIVerifiedClosures    `json:"verified_closures" yaml:"verified_closures"`
	DefectPrevention ROIDefectPrevention    `json:"defect_prevention" yaml:"defect_prevention"`
	TokenSavings     ROITokenSavings        `json:"token_savings" yaml:"token_savings"`
	Benchmark        *ROIBenchmarkScorecard `json:"benchmark,omitempty" yaml:"benchmark,omitempty"`
}

type roiAmbientRollup struct {
	AuditEventsCount           int     `json:"audit_events_count"`
	GhostRefCount              int     `json:"ghost_ref_count"`
	SystemCheckIssues          int     `json:"system_check_issues"`
	MeasuredAt                 string  `json:"measured_at"`
	SearchInvocations          int     `json:"search_invocations"`
	ZgrepCompliantCount        int     `json:"zgrep_compliant_count"`
	RawSearchNonCompliantCount int     `json:"raw_search_non_compliant_count"`
	ComplianceRatioPct         float64 `json:"compliance_ratio_pct"`
	EstimatedTokensSaved       int     `json:"estimated_tokens_saved"`
}

// NewROICmd creates the "reports roi" executive ROI telemetry summary command.
func NewROICmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Executive ROI telemetry summary (token savings, AST-verified closures, defect prevention)",
		"Aggregate deterministic ROI telemetry from the Knowledge Kernel CAS and local",
		"operational telemetry stores into a buyer-legible executive report.",
		"",
		"Metrics included:",
		"  - Verified Closures: completed backlog items, priority plans, validated criteria, and AST/criteria-verified closure ratio",
		"  - Defect & Gate Prevention: resolved technical debt, active policies & validation rules, command metrics, and ambient rollup health",
		"  - Token-Budget Savings: zgrep compliance ratio and estimated tokens saved over the lookback window",
	).
		AddExample("Generate an ROI summary for the last 30 days (default)", "%s reports roi").
		AddExample("Generate a Markdown ROI report for executive or PR summaries", "%s reports roi --format markdown --since 30d").
		AddExample("Generate a machine-readable JSON ROI report since an RFC3339 timestamp", "%s reports roi --format json --since 2026-01-01T00:00:00Z").
		AddExample("Generate a fleet token-savings benchmark scorecard across multiple repositories", "%s reports roi --benchmark --repos /path/to/repo1,/path/to/repo2 --format markdown")

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewReportsRoiCommandBuilder(), &cobra.Command{
		Use:  "roi",
		Args: cobra.NoArgs,
		Annotations: map[string]string{
			"mcp.permissions": "read:metrics",
		},
	})
	helpBuilder.ApplyToCommand(cmd)
	cli.BindAsyncProgress(cmd, runROI)

	cmd.Flags().String(flagROISince, defaultROISinceWindow, "Lookback window duration (e.g. 30d, 7d, 24h) or RFC3339 UTC timestamp")
	cli.AddCommonFlags(cmd)

	return cmd
}

type roiObjectLister interface {
	ListKind(ctx context.Context, kind string) ([]map[string]any, error)
}

type processorROILister struct {
	proc *cli.Processor
}

func (l processorROILister) ListKind(ctx context.Context, kind string) ([]map[string]any, error) {
	if l.proc == nil || l.proc.Storage() == nil {
		return nil, nil
	}
	res, err := l.proc.Storage().List(ctx, l.proc.SecurityContext(), l.proc.StorageContext(), storage.ListFilter{
		Kind:  kind,
		Limit: 0,
	})
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unknown object kind") {
			return nil, nil
		}
		return nil, errfmt.Newf("failed to list %s objects", kind).Wrap(err)
	}
	return res.Objects, nil
}

func runROI(cmd *cobra.Command, args []string) error {
	sinceRaw, err := cmd.Flags().GetString(flagROISince)
	if err != nil {
		return errfmt.Newf("failed to read --%s flag", flagROISince).Wrap(err)
	}
	benchmark, err := cmd.Flags().GetBool(flagROIBenchmark)
	if err != nil {
		return errfmt.Newf("failed to read --%s flag", flagROIBenchmark).Wrap(err)
	}
	rawRepos, err := cmd.Flags().GetStringSlice(flagROIRepos)
	if err != nil {
		return errfmt.Newf("failed to read --%s flag", flagROIRepos).Wrap(err)
	}
	repoRoots, err := validateROIRepoPaths(rawRepos)
	if err != nil {
		return err
	}

	now := time.Now().UTC()
	sinceTime, err := interceptor.ParseSinceWindow(sinceRaw, now)
	if err != nil {
		return errfmt.Newf("invalid --since flag: %v", err)
	}

	if len(repoRoots) > 0 {
		projectRoot := resolveROIProjectRoot(cmd)
		report, collectErr := collectROISummaryWithFleet(cmd.Context(), projectRoot, processorROILister{}, sinceRaw, sinceTime, now, benchmark, repoRoots)
		if collectErr != nil {
			return collectErr
		}
		return renderROISummary(cmd, report)
	}

	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		projectRoot := proc.ProjectRoot()
		if projectRoot == "" {
			projectRoot = cli.ResolveProjectRoot(".")
		}
		report, collectErr := collectROISummaryWithFleet(proc.OperationContext(), projectRoot, processorROILister{proc: proc}, sinceRaw, sinceTime, now, benchmark, nil)
		if collectErr != nil {
			return collectErr
		}
		return renderROISummary(cmd, report)
	})(cmd, args)
}

func resolveROIProjectRoot(cmd *cobra.Command) string {
	if cliCtx := cli.GetContext(cmd); cliCtx != nil {
		if root := strings.TrimSpace(cliCtx.ProjectRoot); root != "" {
			return root
		}
	}
	return cli.ResolveProjectRoot(".")
}

func collectROISummary(
	ctx context.Context,
	projectRoot string,
	lister roiObjectLister,
	sinceRaw string,
	sinceTime time.Time,
	now time.Time,
) (ROISummaryReport, error) {
	return collectROISummaryWithFleet(ctx, projectRoot, lister, sinceRaw, sinceTime, now, false, nil)
}

func collectROISummaryWithFleet(
	ctx context.Context,
	projectRoot string,
	lister roiObjectLister,
	sinceRaw string,
	sinceTime time.Time,
	now time.Time,
	benchmark bool,
	repoRoots []string,
) (ROISummaryReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	closures, err := collectROIVerifiedClosures(ctx, lister, sinceTime)
	if err != nil {
		return ROISummaryReport{}, err
	}

	defectPrev, err := collectROIDefectPrevention(ctx, projectRoot, lister)
	if err != nil {
		return ROISummaryReport{}, err
	}

	tokenSavings := collectROITokenSavings(projectRoot, sinceTime)
	var benchmarkScorecard *ROIBenchmarkScorecard
	if benchmark || len(repoRoots) > 0 {
		targetRepos := repoRoots
		if len(targetRepos) == 0 && strings.TrimSpace(projectRoot) != "" {
			targetRepos = []string{projectRoot}
		}
		card := collectROIBenchmarkScorecard(targetRepos, sinceTime, benchmark)
		benchmarkScorecard = &card
		if len(repoRoots) > 0 {
			tokenSavings = ROITokenSavings{
				TelemetryAvailable:         card.ReposWithTelemetry > 0,
				TotalSearchInvocations:     card.TotalSearchInvocations,
				ZgrepCompliantCount:        card.ZgrepCompliantCount,
				RawSearchNonCompliantCount: card.RawSearchNonCompliantCount,
				ComplianceRatioPct:         card.ComplianceRatioPct,
				EstimatedTokensSaved:       card.EstimatedTokensSaved,
			}
		}
	}

	status := roiStatusNoTelemetry
	if closures.BacklogItemsTotal > 0 ||
		closures.PriorityPlansTotal > 0 ||
		closures.CriteriaTotal > 0 ||
		defectPrev.TechnicalDebtTotal > 0 ||
		defectPrev.ActivePolicies > 0 ||
		defectPrev.ActiveValidationRules > 0 ||
		defectPrev.CommandInvocationsTotal > 0 ||
		defectPrev.RollupAvailable ||
		tokenSavings.TelemetryAvailable ||
		(benchmarkScorecard != nil && benchmarkScorecard.ReposWithTelemetry > 0) {
		status = roiStatusActive
	}

	sinceUTC := ""
	if !sinceTime.IsZero() {
		sinceUTC = sinceTime.UTC().Format(time.RFC3339)
	}
	trimmedWindow := strings.TrimSpace(sinceRaw)
	if trimmedWindow == "" {
		trimmedWindow = "all"
	}

	return ROISummaryReport{
		ReportType:       "roi",
		TelemetryStatus:  status,
		SinceWindow:      trimmedWindow,
		SinceUTC:         sinceUTC,
		GeneratedAt:      now.UTC().Format(time.RFC3339),
		VerifiedClosures: closures,
		DefectPrevention: defectPrev,
		TokenSavings:     tokenSavings,
		Benchmark:        benchmarkScorecard,
	}, nil
}

var (
	reROIURLUserInfo    = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)[^/\s@]+@`)
	reROISecretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\b(?:A3T[A-Z0-9]|AKIA|ASIA|AGPA|AIDA|AROA|AIPA|ANPA|ANVA)[A-Z0-9]{16}\b`),
		regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`),
		regexp.MustCompile(`\b(?:sk-(?:proj-|ant-)?[A-Za-z0-9_-]{20,}|zqk_ak_[A-Za-z0-9_-]{12,})\b`),
		regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{8,}`),
		regexp.MustCompile(`(?i)\b(?:token|api[_-]?key|secret|password|passwd|pwd|auth(?:orization)?|credential|private[_-]?key)\s*[:=]\s*[^\s,;'"` + "`" + `]+`),
	}
)

func redactROISecret(input string) string {
	scrubbed := reROIURLUserInfo.ReplaceAllString(input, "${1}<redacted>@")
	return clipkg.RedactSecrets(scrubbed)
}

func hasSecretBearingPath(raw string) bool {
	if reROIURLUserInfo.MatchString(raw) || strings.Contains(raw, "://") {
		return true
	}
	for _, re := range reROISecretPatterns {
		if re.MatchString(raw) {
			return true
		}
	}
	return false
}

func hasPathTraversalSegment(raw string) bool {
	slashed := filepath.ToSlash(raw)
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isSymlinkPath(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := fileutil.Lstat(path)
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeSymlink != 0
}

func validateROIRepoPaths(rawRepos []string) ([]string, error) {
	if len(rawRepos) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(rawRepos))
	out := make([]string, 0, len(rawRepos))
	for _, raw := range rawRepos {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, errfmt.Newf("invalid --%s entry: empty path", flagROIRepos)
		}
		safeLabel := redactROISecret(trimmed)
		if hasSecretBearingPath(trimmed) {
			return nil, errfmt.Newf("invalid --%s path %q: secret-bearing path rejected", flagROIRepos, safeLabel)
		}
		if strings.ContainsAny(trimmed, "*?[]") {
			return nil, errfmt.Newf("invalid --%s path %q: glob patterns are not allowed", flagROIRepos, safeLabel)
		}
		if hasPathTraversalSegment(trimmed) {
			return nil, errfmt.Newf("invalid --%s path %q: path traversal is not allowed", flagROIRepos, safeLabel)
		}
		absPath, err := filepath.Abs(filepath.Clean(trimmed))
		if err != nil {
			return nil, errfmt.Newf("invalid --%s path %q: %v", flagROIRepos, safeLabel, err)
		}
		safeAbs := redactROISecret(absPath)
		info, err := fileutil.Lstat(absPath)
		if err != nil {
			return nil, errfmt.Newf("invalid --%s path %q: %v", flagROIRepos, safeAbs, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, errfmt.Newf("invalid --%s path %q: symlinks are not allowed", flagROIRepos, safeAbs)
		}
		if !info.IsDir() {
			return nil, errfmt.Newf("invalid --%s path %q: must be a directory", flagROIRepos, safeAbs)
		}
		if _, exists := seen[absPath]; exists {
			continue
		}
		seen[absPath] = struct{}{}
		out = append(out, absPath)
	}
	return out, nil
}

func collectROIBenchmarkScorecard(repoRoots []string, sinceTime time.Time, benchmarkMode bool) ROIBenchmarkScorecard {
	card := ROIBenchmarkScorecard{
		BenchmarkMode: benchmarkMode,
		ReposTotal:    len(repoRoots),
		Repos:         make([]ROIRepoScorecard, 0, len(repoRoots)),
	}

	for _, repoRoot := range repoRoots {
		repoSavings, summary := collectRepoTokenSavingsAndCompliance(repoRoot, sinceTime)
		repoStatus := roiStatusNoTelemetry
		if repoSavings.TelemetryAvailable {
			repoStatus = roiStatusActive
			card.ReposWithTelemetry++
		}
		card.TotalSearchInvocations += repoSavings.TotalSearchInvocations
		card.ZgrepCompliantCount += repoSavings.ZgrepCompliantCount
		card.RawSearchNonCompliantCount += repoSavings.RawSearchNonCompliantCount
		card.EstimatedTokensSaved += repoSavings.EstimatedTokensSaved
		mergeRedactedToolCounts(&card.CompliantByTool, summary.CompliantByTool)
		mergeRedactedToolCounts(&card.InterceptedByTool, summary.InterceptedByTool)

		card.Repos = append(card.Repos, ROIRepoScorecard{
			RepoName:        redactROISecret(filepath.Base(repoRoot)),
			RepoPath:        redactROISecret(repoRoot),
			TelemetryStatus: repoStatus,
			TokenSavings:    repoSavings,
		})
	}

	if card.TotalSearchInvocations > 0 {
		card.ComplianceRatioPct = float64(card.ZgrepCompliantCount) * 100.0 / float64(card.TotalSearchInvocations)
	}
	card.EstimatedCostSavedUSD = math.Round(float64(card.EstimatedTokensSaved)*roiDefaultCostPer1MTokens/roiTokensPerMillion*10000.0) / 10000.0
	card.TopIntercepted = buildROITopIntercepted(card.InterceptedByTool)
	return card
}

func collectRepoTokenSavingsAndCompliance(repoRoot string, sinceTime time.Time) (ROITokenSavings, interceptor.ComplianceSummary) {
	if strings.TrimSpace(repoRoot) == "" {
		return ROITokenSavings{}, interceptor.ComplianceSummary{}
	}
	logPath := interceptor.ComplianceLogPath(repoRoot)
	if isSymlinkPath(logPath) {
		return ROITokenSavings{}, interceptor.ComplianceSummary{}
	}
	summary, err := interceptor.SummarizeComplianceSince(repoRoot, sinceTime)
	if err == nil && summary.TotalSearchInvocations > 0 {
		return ROITokenSavings{
			TelemetryAvailable:         true,
			TotalSearchInvocations:     summary.TotalSearchInvocations,
			ZgrepCompliantCount:        summary.ZgrepCompliantCount,
			RawSearchNonCompliantCount: summary.RawSearchNonCompliantCount,
			ComplianceRatioPct:         summary.ComplianceRatioPct,
			EstimatedTokensSaved:       summary.EstimatedTokensSaved,
		}, summary
	}
	return collectROITokenSavings(repoRoot, sinceTime), interceptor.ComplianceSummary{}
}

func mergeRedactedToolCounts(dst *map[string]int, src map[string]int) {
	if len(src) == 0 {
		return
	}
	if *dst == nil {
		*dst = make(map[string]int, len(src))
	}
	for tool, count := range src {
		if count <= 0 {
			continue
		}
		(*dst)[redactROISecret(tool)] += count
	}
}

func buildROITopIntercepted(counts map[string]int) []interceptor.InterceptedToolStat {
	if len(counts) == 0 {
		return nil
	}
	stats := make([]interceptor.InterceptedToolStat, 0, len(counts))
	for tool, count := range counts {
		if count <= 0 {
			continue
		}
		stats = append(stats, interceptor.InterceptedToolStat{Tool: tool, Count: count})
	}
	sort.Slice(stats, func(i, j int) bool {
		if stats[i].Count != stats[j].Count {
			return stats[i].Count > stats[j].Count
		}
		return stats[i].Tool < stats[j].Tool
	})
	return stats
}

func collectROIVerifiedClosures(
	ctx context.Context,
	lister roiObjectLister,
	sinceTime time.Time,
) (ROIVerifiedClosures, error) {
	var out ROIVerifiedClosures

	blis, err := lister.ListKind(ctx, objects.KindBacklogItem)
	if err != nil {
		return out, err
	}
	out.BacklogItemsTotal = len(blis)
	for _, obj := range blis {
		st := strings.ToLower(strings.TrimSpace(stringField(obj, objects.FieldKeyStatus)))
		if st != quickStatusComplete {
			continue
		}
		out.BacklogItemsComplete++
		if isObjectInSinceWindow(obj, sinceTime) {
			out.BacklogItemsCompleteInRange++
		}
		if hasVerifiedClosureProof(obj) {
			out.ASTVerifiedClosures++
		}
	}
	if out.BacklogItemsComplete > 0 {
		out.ClosureVerificationRatePct = float64(out.ASTVerifiedClosures) * 100.0 / float64(out.BacklogItemsComplete)
	}

	plans, err := lister.ListKind(ctx, objects.KindPriorityPlan)
	if err != nil {
		return out, err
	}
	out.PriorityPlansTotal = len(plans)
	for _, obj := range plans {
		if strings.EqualFold(strings.TrimSpace(stringField(obj, objects.FieldKeyStatus)), quickStatusComplete) {
			out.PriorityPlansComplete++
		}
	}

	criteria, err := lister.ListKind(ctx, objects.KindCriteria)
	if err != nil {
		return out, err
	}
	out.CriteriaTotal = len(criteria)
	for _, obj := range criteria {
		if strings.EqualFold(strings.TrimSpace(stringField(obj, objects.FieldKeyStatus)), quickStatusValidated) {
			out.CriteriaValidated++
		}
	}

	return out, nil
}

func collectROIDefectPrevention(
	ctx context.Context,
	projectRoot string,
	lister roiObjectLister,
) (ROIDefectPrevention, error) {
	var out ROIDefectPrevention

	debts, err := lister.ListKind(ctx, objects.KindTechnicalDebt)
	if err != nil {
		return out, err
	}
	out.TechnicalDebtTotal = len(debts)
	for _, obj := range debts {
		if isResolvedDebtStatus(stringField(obj, objects.FieldKeyStatus)) {
			out.TechnicalDebtResolved++
		}
	}

	policies, err := lister.ListKind(ctx, objects.KindPolicy)
	if err != nil {
		return out, err
	}
	for _, obj := range policies {
		if isActiveGovernanceStatus(stringField(obj, objects.FieldKeyStatus)) {
			out.ActivePolicies++
		}
	}

	rules, err := lister.ListKind(ctx, objects.KindValidationRule)
	if err != nil {
		return out, err
	}
	for _, obj := range rules {
		if isActiveGovernanceStatus(stringField(obj, objects.FieldKeyStatus)) {
			out.ActiveValidationRules++
		}
	}

	invocations, failures := readCommandMetricsSummary(projectRoot)
	out.CommandInvocationsTotal = invocations
	out.CommandFailuresCaught = failures

	if rollup, ok := readAmbientRollupSafe(projectRoot); ok {
		out.RollupAvailable = true
		out.RollupSystemCheckIssues = rollup.SystemCheckIssues
		out.RollupGhostRefs = rollup.GhostRefCount
		out.RollupAuditEvents = rollup.AuditEventsCount
	}

	return out, nil
}

func collectROITokenSavings(projectRoot string, sinceTime time.Time) ROITokenSavings {
	summary, err := interceptor.SummarizeComplianceSince(projectRoot, sinceTime)
	if err == nil && summary.TotalSearchInvocations > 0 {
		return ROITokenSavings{
			TelemetryAvailable:         true,
			TotalSearchInvocations:     summary.TotalSearchInvocations,
			ZgrepCompliantCount:        summary.ZgrepCompliantCount,
			RawSearchNonCompliantCount: summary.RawSearchNonCompliantCount,
			ComplianceRatioPct:         summary.ComplianceRatioPct,
			EstimatedTokensSaved:       summary.EstimatedTokensSaved,
		}
	}
	if strings.TrimSpace(projectRoot) != "" && !fileutil.Exists(interceptor.ComplianceLogPath(projectRoot)) {
		if rollup, ok := readAmbientRollupSafe(projectRoot); ok && rollup.SearchInvocations > 0 && isTimestampInSinceWindow(rollup.MeasuredAt, sinceTime) {
			return ROITokenSavings{
				TelemetryAvailable:         true,
				TotalSearchInvocations:     rollup.SearchInvocations,
				ZgrepCompliantCount:        rollup.ZgrepCompliantCount,
				RawSearchNonCompliantCount: rollup.RawSearchNonCompliantCount,
				ComplianceRatioPct:         rollup.ComplianceRatioPct,
				EstimatedTokensSaved:       rollup.EstimatedTokensSaved,
			}
		}
	}
	return ROITokenSavings{}
}

func readCommandMetricsSummary(projectRoot string) (int, int) {
	if strings.TrimSpace(projectRoot) == "" {
		return 0, 0
	}
	metricsPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.MetricsDir, paths.CommandMetricsFile)
	if _, err := fileutil.Lstat(metricsPath); err != nil {
		return 0, 0
	}
	store, err := clipkg.NewFileMetricsStore(metricsPath)
	if err != nil {
		return 0, 0
	}
	allMetrics, err := store.GetAllTimeMetrics()
	if err != nil {
		return 0, 0
	}
	totalInvocations := 0
	totalFailures := 0
	for _, m := range allMetrics {
		if m == nil {
			continue
		}
		totalInvocations += m.InvocationCount
		totalFailures += m.FailureCount
	}
	return totalInvocations, totalFailures
}

func readAmbientRollupSafe(projectRoot string) (roiAmbientRollup, bool) {
	var rollup roiAmbientRollup
	if strings.TrimSpace(projectRoot) == "" {
		return rollup, false
	}
	rollupPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StateDir, roiAmbientDir, roiRollupFileName)
	info, err := fileutil.Lstat(rollupPath)
	if err != nil || info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return rollup, false
	}
	data, err := fileutil.ReadFile(rollupPath)
	if err != nil {
		return rollup, false
	}
	if err := json.Unmarshal(data, &rollup); err != nil {
		return rollup, false
	}
	return rollup, true
}

func stringField(obj map[string]any, key string) string {
	if obj == nil {
		return ""
	}
	v, _ := obj[key].(string)
	return v
}

func hasVerifiedClosureProof(obj map[string]any) bool {
	if obj == nil {
		return false
	}
	if qa, ok := obj[roiFieldQASuccess].(bool); ok && qa {
		return true
	}
	switch refs := obj[objects.FieldKeyCriteriaRefs].(type) {
	case []string:
		return len(refs) > 0
	case []any:
		return len(refs) > 0
	}
	return false
}

func isTimestampInSinceWindow(raw string, sinceTime time.Time) bool {
	if sinceTime.IsZero() {
		return true
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return true
	}
	if ts, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return !ts.UTC().Before(sinceTime.UTC())
	}
	return true
}

func isObjectInSinceWindow(obj map[string]any, sinceTime time.Time) bool {
	if sinceTime.IsZero() {
		return true
	}
	for _, key := range []string{roiFieldCompletedAt, roiFieldUpdatedAt} {
		raw := strings.TrimSpace(stringField(obj, key))
		if raw != "" {
			return isTimestampInSinceWindow(raw, sinceTime)
		}
	}
	return true
}

func isResolvedDebtStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case quickStatusComplete, roiStatusResolved, roiStatusClosed, roiStatusMitigated:
		return true
	default:
		return false
	}
}

func isActiveGovernanceStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case roiStatusArchived, roiStatusDeprecated:
		return false
	default:
		return true
	}
}

func renderROISummary(cmd *cobra.Command, report ROISummaryReport) error {
	formatRaw := strings.ToLower(strings.TrimSpace(string(cli.GetFormat(cmd))))
	switch formatRaw {
	case string(cli.FormatJSON):
		return cli.FormatOutputAs(cmd, cli.FormatJSON, report)
	case string(cli.FormatYAML):
		return cli.FormatOutputAs(cmd, cli.FormatYAML, report)
	case string(cli.FormatMarkdown), roiFormatMarkdownFull:
		return cli.WriteOutput(cmd, []byte(formatROIMarkdown(report)))
	default:
		return cli.WriteOutput(cmd, []byte(formatROITable(report)))
	}
}

func formatROITable(r ROISummaryReport) string {
	var b strings.Builder
	b.WriteString("\nExecutive ROI Telemetry Summary\n")
	b.WriteString("===============================\n\n")
	fmt.Fprintf(&b, "Telemetry Status:             %s\n", r.TelemetryStatus)
	fmt.Fprintf(&b, "Lookback Window:              %s\n", r.SinceWindow)
	if r.SinceUTC != "" {
		fmt.Fprintf(&b, "Window Start (UTC):           %s\n", r.SinceUTC)
	}
	fmt.Fprintf(&b, "Generated At (UTC):           %s\n\n", r.GeneratedAt)

	b.WriteString("Verified Closures\n")
	b.WriteString("-----------------\n")
	fmt.Fprintf(&b, "Completed Backlog Items:      %d / %d (in window: %d)\n",
		r.VerifiedClosures.BacklogItemsComplete, r.VerifiedClosures.BacklogItemsTotal, r.VerifiedClosures.BacklogItemsCompleteInRange)
	fmt.Fprintf(&b, "AST/Criteria-Verified:        %d (%.1f%%)\n",
		r.VerifiedClosures.ASTVerifiedClosures, r.VerifiedClosures.ClosureVerificationRatePct)
	fmt.Fprintf(&b, "Completed Priority Plans:     %d / %d\n",
		r.VerifiedClosures.PriorityPlansComplete, r.VerifiedClosures.PriorityPlansTotal)
	fmt.Fprintf(&b, "Validated Criteria:           %d / %d\n\n",
		r.VerifiedClosures.CriteriaValidated, r.VerifiedClosures.CriteriaTotal)

	b.WriteString("Defect & Gate Prevention\n")
	b.WriteString("------------------------\n")
	fmt.Fprintf(&b, "Technical Debt Resolved:      %d / %d\n",
		r.DefectPrevention.TechnicalDebtResolved, r.DefectPrevention.TechnicalDebtTotal)
	fmt.Fprintf(&b, "Active Governance Policies:   %d\n", r.DefectPrevention.ActivePolicies)
	fmt.Fprintf(&b, "Active Validation Rules:      %d\n", r.DefectPrevention.ActiveValidationRules)
	fmt.Fprintf(&b, "CLI Invocations Tracked:      %d (failures caught: %d)\n",
		r.DefectPrevention.CommandInvocationsTotal, r.DefectPrevention.CommandFailuresCaught)
	if r.DefectPrevention.RollupAvailable {
		fmt.Fprintf(&b, "Ambient Rollup:               issues=%d ghost_refs=%d audit_events=%d\n\n",
			r.DefectPrevention.RollupSystemCheckIssues, r.DefectPrevention.RollupGhostRefs, r.DefectPrevention.RollupAuditEvents)
	} else {
		b.WriteString("Ambient Rollup:               no_telemetry\n\n")
	}

	b.WriteString("Token-Budget Savings (zgrep)\n")
	b.WriteString("----------------------------\n")
	if r.TokenSavings.TelemetryAvailable {
		fmt.Fprintf(&b, "Search Invocations:           %d (compliant: %d, raw: %d)\n",
			r.TokenSavings.TotalSearchInvocations, r.TokenSavings.ZgrepCompliantCount, r.TokenSavings.RawSearchNonCompliantCount)
		fmt.Fprintf(&b, "zgrep Compliance Ratio:       %.1f%%\n", r.TokenSavings.ComplianceRatioPct)
		fmt.Fprintf(&b, "Estimated Tokens Saved:       %d\n", r.TokenSavings.EstimatedTokensSaved)
	} else {
		b.WriteString("Search Invocations:           0 (no_telemetry)\n")
		b.WriteString("Estimated Tokens Saved:       0\n")
	}
	if r.Benchmark != nil {
		formatROIBenchmarkTable(&b, r.Benchmark)
	}
	return b.String()
}

func formatROIBenchmarkTable(b *strings.Builder, bm *ROIBenchmarkScorecard) {
	b.WriteString("\nFleet Token-Savings Scorecard\n")
	b.WriteString("-----------------------------\n")
	fmt.Fprintf(b, "Repos Evaluated:              %d (active: %d)\n", bm.ReposTotal, bm.ReposWithTelemetry)
	fmt.Fprintf(b, "Fleet Search Invocations:     %d (compliant: %d, raw: %d)\n",
		bm.TotalSearchInvocations, bm.ZgrepCompliantCount, bm.RawSearchNonCompliantCount)
	fmt.Fprintf(b, "Fleet Compliance Ratio:       %.1f%%\n", bm.ComplianceRatioPct)
	fmt.Fprintf(b, "Fleet Tokens Saved:           %d ($%.4f @ $3/1M)\n",
		bm.EstimatedTokensSaved, bm.EstimatedCostSavedUSD)
	for _, repo := range bm.Repos {
		fmt.Fprintf(b, "  - %-24s status=%s searches=%d compliant=%d raw=%d ratio=%.1f%% saved=%d\n",
			repo.RepoName, repo.TelemetryStatus,
			repo.TokenSavings.TotalSearchInvocations, repo.TokenSavings.ZgrepCompliantCount,
			repo.TokenSavings.RawSearchNonCompliantCount, repo.TokenSavings.ComplianceRatioPct,
			repo.TokenSavings.EstimatedTokensSaved)
	}
}

func formatROIMarkdown(r ROISummaryReport) string {
	var b strings.Builder
	b.WriteString("## Executive ROI Telemetry Summary\n\n")
	fmt.Fprintf(&b, "- **Telemetry Status:** `%s`\n", r.TelemetryStatus)
	fmt.Fprintf(&b, "- **Lookback Window:** `%s`\n", r.SinceWindow)
	if r.SinceUTC != "" {
		fmt.Fprintf(&b, "- **Window Start (UTC):** `%s`\n", r.SinceUTC)
	}
	fmt.Fprintf(&b, "- **Generated At (UTC):** `%s`\n\n", r.GeneratedAt)

	b.WriteString("| Category | Metric | Value |\n")
	b.WriteString("|---|---|---|\n")
	fmt.Fprintf(&b, "| Verified Closures | Completed Backlog Items | %d / %d (in window: %d) |\n",
		r.VerifiedClosures.BacklogItemsComplete, r.VerifiedClosures.BacklogItemsTotal, r.VerifiedClosures.BacklogItemsCompleteInRange)
	fmt.Fprintf(&b, "| Verified Closures | AST/Criteria-Verified Closures | %d (%.1f%%) |\n",
		r.VerifiedClosures.ASTVerifiedClosures, r.VerifiedClosures.ClosureVerificationRatePct)
	fmt.Fprintf(&b, "| Verified Closures | Completed Priority Plans | %d / %d |\n",
		r.VerifiedClosures.PriorityPlansComplete, r.VerifiedClosures.PriorityPlansTotal)
	fmt.Fprintf(&b, "| Verified Closures | Validated Criteria | %d / %d |\n",
		r.VerifiedClosures.CriteriaValidated, r.VerifiedClosures.CriteriaTotal)
	fmt.Fprintf(&b, "| Defect Prevention | Technical Debt Resolved | %d / %d |\n",
		r.DefectPrevention.TechnicalDebtResolved, r.DefectPrevention.TechnicalDebtTotal)
	fmt.Fprintf(&b, "| Defect Prevention | Active Policies / Rules | %d / %d |\n",
		r.DefectPrevention.ActivePolicies, r.DefectPrevention.ActiveValidationRules)
	fmt.Fprintf(&b, "| Defect Prevention | CLI Invocations / Failures Caught | %d / %d |\n",
		r.DefectPrevention.CommandInvocationsTotal, r.DefectPrevention.CommandFailuresCaught)
	fmt.Fprintf(&b, "| Token Savings | zgrep Compliance Ratio | %.1f%% (%d/%d) |\n",
		r.TokenSavings.ComplianceRatioPct, r.TokenSavings.ZgrepCompliantCount, r.TokenSavings.TotalSearchInvocations)
	fmt.Fprintf(&b, "| Token Savings | Estimated Tokens Saved | %d |\n",
		r.TokenSavings.EstimatedTokensSaved)
	if r.Benchmark != nil {
		formatROIBenchmarkMarkdown(&b, r.Benchmark)
	}
	return b.String()
}

func formatROIBenchmarkMarkdown(b *strings.Builder, bm *ROIBenchmarkScorecard) {
	b.WriteString("\n### Fleet Token-Savings Scorecard\n\n")
	fmt.Fprintf(b, "- **Repos Evaluated:** `%d` (`%d` active)\n", bm.ReposTotal, bm.ReposWithTelemetry)
	fmt.Fprintf(b, "- **Fleet Compliance Ratio:** `%.1f%%` (`%d/%d`)\n",
		bm.ComplianceRatioPct, bm.ZgrepCompliantCount, bm.TotalSearchInvocations)
	fmt.Fprintf(b, "- **Fleet Estimated Tokens Saved:** `%d` (`$%.4f` @ `$3/1M`)\n\n",
		bm.EstimatedTokensSaved, bm.EstimatedCostSavedUSD)

	if len(bm.Repos) > 0 {
		b.WriteString("| Repo | Status | Search Invocations | Compliant | Raw Intercepted | Compliance % | Tokens Saved |\n")
		b.WriteString("|---|---|---|---|---|---|---|\n")
		for _, repo := range bm.Repos {
			fmt.Fprintf(b, "| %s | `%s` | %d | %d | %d | %.1f%% | %d |\n",
				repo.RepoName, repo.TelemetryStatus,
				repo.TokenSavings.TotalSearchInvocations, repo.TokenSavings.ZgrepCompliantCount,
				repo.TokenSavings.RawSearchNonCompliantCount, repo.TokenSavings.ComplianceRatioPct,
				repo.TokenSavings.EstimatedTokensSaved)
		}
	}
}
