package reports

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
	"gopkg.in/yaml.v3"
)

func executeROICmd(t *testing.T, root string, args ...string) (string, error) {
	t.Helper()
	cmd := NewROICmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func newROIRoot(t *testing.T) string {
	t.Helper()
	root, sp := setupTestProject(t)
	require.NotNil(t, sp)
	return root
}

func roiJSONReport(t *testing.T, root string, args ...string) ROISummaryReport {
	t.Helper()
	out, err := executeROICmd(t, root, append([]string{"--format", "json"}, args...)...)
	require.NoError(t, err)
	var report ROISummaryReport
	require.NoError(t, json.Unmarshal([]byte(out), &report), "raw output:\n%s", out)
	return report
}

func roiRollupPath(t *testing.T, root string) string {
	t.Helper()
	rollupPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, roiAmbientDir, roiRollupFileName)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(rollupPath), paths.DirPerm755))
	return rollupPath
}

func TestReportsROI_EmptyProject(t *testing.T) {
	root := newROIRoot(t)

	report := roiJSONReport(t, root)
	assert.Equal(t, "roi", report.ReportType)
	assert.Equal(t, roiStatusNoTelemetry, report.TelemetryStatus)
	assert.Equal(t, defaultROISinceWindow, report.SinceWindow)
	assert.NotEmpty(t, report.SinceUTC)
	assert.Equal(t, 0, report.VerifiedClosures.BacklogItemsComplete)
	assert.Equal(t, 0, report.VerifiedClosures.ASTVerifiedClosures)
	assert.Equal(t, 0.0, report.VerifiedClosures.ClosureVerificationRatePct)
	assert.Equal(t, 0, report.TokenSavings.EstimatedTokensSaved)
	assert.False(t, report.TokenSavings.TelemetryAvailable)
	assert.False(t, report.DefectPrevention.RollupAvailable)
}

func seedROIResolvedDebt(t *testing.T, sp storage.ObjectStorageProvider) {
	t.Helper()
	storage.CreateCASVisible(t, sp, pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:            "TDE-ROI-1" + testUniqueSuffix(t),
		objects.FieldKeyKind:          objects.KindTechnicalDebt,
		objects.FieldKeyTitle:         "Resolved ROI debt",
		objects.FieldKeyStatus:        roiStatusResolved,
		objects.FieldKeySchemaVersion: quickSchemaV2,
	}, roiStatusResolved)
}

func seedROISearchCompliance(t *testing.T, root string) {
	t.Helper()
	events := []interceptor.ComplianceEvent{
		{Kind: interceptor.ComplianceKindZgrep, Tool: "zgrep", Compliant: true,
			CommandLine: "zgrep --ast --kind struct ROISummaryReport", EstimatedTokensSaved: 6000},
		{Kind: interceptor.ComplianceKindRawSearchIntercepted, Tool: "grep", Compliant: false,
			CommandLine: "grep -rn TODO .", EstimatedTokensSaved: 4000},
	}
	for _, ev := range events {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339)
		require.NoError(t, interceptor.RecordComplianceEvent(root, ev))
	}
}

func seedROICommandMetrics(t *testing.T, root string) {
	t.Helper()
	metricsPath := filepath.Join(root, paths.ProjectDataDir, paths.MetricsDir, paths.CommandMetricsFile)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(metricsPath), paths.DirPerm755))
	store, err := clipkg.NewFileMetricsStore(metricsPath)
	require.NoError(t, err)
	for _, m := range []clipkg.CommandMetric{
		{Command: "workflow vds evaluate", Success: true, Duration: 25 * time.Millisecond},
		{Command: "test dashboard", Success: false, Duration: 40 * time.Millisecond},
	} {
		metric := m
		require.NoError(t, store.RecordCommandExecution(&metric))
	}
	store.WaitForFlushes()
}

func seedROIAmbientRollup(t *testing.T, root string) {
	t.Helper()
	rollupBytes, err := json.Marshal(roiAmbientRollup{AuditEventsCount: 12, GhostRefCount: 1, SystemCheckIssues: 2})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(roiRollupPath(t, root), rollupBytes, paths.FilePerm644))
}

func TestReportsROI_AggregatesKernelAndLocalTelemetry(t *testing.T) {
	root, sp := setupTestProject(t)
	createTestData(t, sp)
	seedROIResolvedDebt(t, sp)
	seedROISearchCompliance(t, root)
	seedROICommandMetrics(t, root)
	seedROIAmbientRollup(t, root)

	t.Run("json", func(t *testing.T) {
		report := roiJSONReport(t, root, "--since", "7d")
		assert.Equal(t, roiStatusActive, report.TelemetryStatus)
		assert.Equal(t, "7d", report.SinceWindow)
		assert.Equal(t, 2, report.VerifiedClosures.BacklogItemsComplete)
		assert.Equal(t, 2, report.VerifiedClosures.ASTVerifiedClosures)
		assert.InDelta(t, 100.0, report.VerifiedClosures.ClosureVerificationRatePct, 0.01)
		assert.GreaterOrEqual(t, report.VerifiedClosures.CriteriaValidated, 1)
		assert.GreaterOrEqual(t, report.DefectPrevention.TechnicalDebtResolved, 1)
		assert.GreaterOrEqual(t, report.DefectPrevention.CommandInvocationsTotal, 2)
		assert.GreaterOrEqual(t, report.DefectPrevention.CommandFailuresCaught, 1)
		assert.True(t, report.DefectPrevention.RollupAvailable)
		assert.Equal(t, 12, report.DefectPrevention.RollupAuditEvents)
		assert.Equal(t, 1, report.DefectPrevention.RollupGhostRefs)
		assert.Equal(t, 2, report.DefectPrevention.RollupSystemCheckIssues)
		assert.True(t, report.TokenSavings.TelemetryAvailable)
		assert.Equal(t, 2, report.TokenSavings.TotalSearchInvocations)
		assert.Equal(t, 10000, report.TokenSavings.EstimatedTokensSaved)
		assert.InDelta(t, 50.0, report.TokenSavings.ComplianceRatioPct, 0.01)
	})

	textCases := map[string]struct {
		format string
		want   []string
	}{
		"markdown": {"markdown", []string{"## Executive ROI Telemetry Summary",
			"| Verified Closures | AST/Criteria-Verified Closures | 2 (100.0%) |",
			"| Token Savings | Estimated Tokens Saved | 10000 |"}},
		"md_alias": {"md", []string{"## Executive ROI Telemetry Summary"}},
		"table": {"table", []string{"Executive ROI Telemetry Summary", "AST/Criteria-Verified:",
			"Estimated Tokens Saved:       10000"}},
	}
	for name, tc := range textCases {
		t.Run(name, func(t *testing.T) {
			out, execErr := executeROICmd(t, root, "--format", tc.format)
			require.NoError(t, execErr)
			for _, want := range tc.want {
				assert.Contains(t, out, want)
			}
		})
	}

	t.Run("yaml", func(t *testing.T) {
		out, execErr := executeROICmd(t, root, "--format", "yaml")
		require.NoError(t, execErr)
		var report ROISummaryReport
		require.NoError(t, yaml.Unmarshal([]byte(out), &report), "raw:\n%s", out)
		assert.Equal(t, 10000, report.TokenSavings.EstimatedTokensSaved)
	})
}

func TestReportsROI_NegativeBoundaries(t *testing.T) {
	root := newROIRoot(t)

	for _, badSince := range []string{"not-a-duration", "-7d", "0h"} {
		t.Run("invalid_since_"+badSince, func(t *testing.T) {
			_, err := executeROICmd(t, root, "--since", badSince)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "invalid --since")
		})
	}

	t.Run("symlink_rollup_ignored", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "outside.json")
		require.NoError(t, fileutil.WriteFile(outside, []byte(`{"audit_events_count":999}`), paths.FilePerm644))
		require.NoError(t, fileutil.Symlink(outside, roiRollupPath(t, root)))

		report := roiJSONReport(t, root)
		assert.False(t, report.DefectPrevention.RollupAvailable)
		assert.Equal(t, 0, report.DefectPrevention.RollupAuditEvents)
	})

	t.Run("corrupt_rollup_graceful", func(t *testing.T) {
		rollupPath := roiRollupPath(t, root)
		require.NoError(t, fileutil.RemoveAll(rollupPath))
		require.NoError(t, fileutil.WriteFile(rollupPath, []byte(`{not-json`), paths.FilePerm644))

		assert.False(t, roiJSONReport(t, root).DefectPrevention.RollupAvailable)
	})

	t.Run("rollup_token_savings_fallback_and_since_window", func(t *testing.T) {
		freshRoot := newROIRoot(t)
		recentTS := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
		payload, err := json.Marshal(roiAmbientRollup{
			AuditEventsCount:     3,
			GhostRefCount:        0,
			SystemCheckIssues:    1,
			MeasuredAt:           recentTS,
			SearchInvocations:    5,
			ZgrepCompliantCount:  4,
			ComplianceRatioPct:   80.0,
			EstimatedTokensSaved: 28000,
		})
		require.NoError(t, err)
		require.NoError(t, fileutil.WriteFile(roiRollupPath(t, freshRoot), payload, paths.FilePerm644))

		report := roiJSONReport(t, freshRoot, "--since", "24h")
		assert.Equal(t, roiStatusActive, report.TelemetryStatus)
		assert.True(t, report.DefectPrevention.RollupAvailable)
		assert.True(t, report.TokenSavings.TelemetryAvailable)
		assert.Equal(t, 5, report.TokenSavings.TotalSearchInvocations)
		assert.Equal(t, 4, report.TokenSavings.ZgrepCompliantCount)
		assert.Equal(t, 28000, report.TokenSavings.EstimatedTokensSaved)

		// Expired measured_at outside --since window must not surface stale token savings.
		oldPayload, err := json.Marshal(roiAmbientRollup{
			MeasuredAt:           time.Now().UTC().Add(-14 * 24 * time.Hour).Format(time.RFC3339),
			SearchInvocations:    5,
			ZgrepCompliantCount:  4,
			ComplianceRatioPct:   80.0,
			EstimatedTokensSaved: 28000,
		})
		require.NoError(t, err)
		require.NoError(t, fileutil.WriteFile(roiRollupPath(t, freshRoot), oldPayload, paths.FilePerm644))
		expired := roiJSONReport(t, freshRoot, "--since", "24h")
		assert.False(t, expired.TokenSavings.TelemetryAvailable)
		assert.Equal(t, 0, expired.TokenSavings.EstimatedTokensSaved)
	})

	t.Run("live_compliance_and_rollup_preserve_ambient_metrics", func(t *testing.T) {
		liveRoot := newROIRoot(t)
		seedROIAmbientRollup(t, liveRoot)
		require.NoError(t, interceptor.RecordComplianceAndRefreshRollup(liveRoot, interceptor.ComplianceEvent{
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 interceptor.ComplianceToolZqkGrep,
			Compliant:            true,
			CommandLine:          "zqk grep --ast --kind struct Engine",
			EstimatedTokensSaved: 7850,
		}))

		report := roiJSONReport(t, liveRoot, "--since", "24h")
		assert.Equal(t, roiStatusActive, report.TelemetryStatus)
		assert.True(t, report.DefectPrevention.RollupAvailable)
		assert.Equal(t, 12, report.DefectPrevention.RollupAuditEvents)
		assert.Equal(t, 1, report.DefectPrevention.RollupGhostRefs)
		assert.Equal(t, 2, report.DefectPrevention.RollupSystemCheckIssues)
		assert.True(t, report.TokenSavings.TelemetryAvailable)
		assert.Equal(t, 1, report.TokenSavings.TotalSearchInvocations)
		assert.Equal(t, 1, report.TokenSavings.ZgrepCompliantCount)
		assert.Equal(t, 7850, report.TokenSavings.EstimatedTokensSaved)
	})
}

func TestReportsROI_ASTAuditorZeroHighMediumViolations(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))

	files := []string{
		filepath.Join(repoRoot, "cmd", "zqk", "reports", "roi.go"),
		filepath.Join(repoRoot, "pkg", "cli", "bldr_cli_cmd_v1", "reports_roi_command_builder.go"),
	}

	auditor := qa.NewASTAuditor()
	for _, f := range files {
		violations, err := auditor.AuditFile(f)
		require.NoError(t, err, "AuditFile(%s)", f)
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", f, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}

func TestReportsROI_BuilderFlagsAndSpec(t *testing.T) {
	t.Parallel()

	builderCmd := bldr_cli_cmd_v1.NewReportsRoiCommandBuilder()
	require.NotNil(t, builderCmd)

	benchFlag := builderCmd.Flags().Lookup(flagROIBenchmark)
	require.NotNil(t, benchFlag, "builder must register --benchmark")
	assert.Equal(t, "bool", benchFlag.Value.Type())
	assert.Equal(t, "false", benchFlag.DefValue)

	reposFlag := builderCmd.Flags().Lookup(flagROIRepos)
	require.NotNil(t, reposFlag, "builder must register --repos")
	assert.Equal(t, "stringSlice", reposFlag.Value.Type())

	roiCmd := NewROICmd()
	require.NotNil(t, roiCmd.Flags().Lookup(flagROIBenchmark))
	require.NotNil(t, roiCmd.Flags().Lookup(flagROIRepos))
	require.NotNil(t, roiCmd.Flags().Lookup(flagROISince))
}

func TestReportsROI_BenchmarkAndMultiRepoFleet(t *testing.T) {
	// Lite workspaces intentionally have NO .zqk/process directory.
	repoAlpha := filepath.Join(t.TempDir(), "alpha-lite")
	repoBeta := filepath.Join(t.TempDir(), "beta-lite")
	repoGamma := filepath.Join(t.TempDir(), "gamma-empty")
	for _, dir := range []string{repoAlpha, repoBeta, repoGamma} {
		require.NoError(t, fileutil.MkdirAll(dir, paths.DirPerm755))
	}

	seedROISearchCompliance(t, repoAlpha) // 2 invocations (1 zgrep=6000, 1 raw grep=4000) -> 10000 saved
	require.NoError(t, interceptor.RecordComplianceEvent(repoBeta, interceptor.ComplianceEvent{
		Timestamp:            time.Now().UTC().Format(time.RFC3339),
		Kind:                 interceptor.ComplianceKindZgrep,
		Tool:                 interceptor.ComplianceToolZqkGrep,
		Compliant:            true,
		CommandLine:          "zqk grep --ast Engine",
		EstimatedTokensSaved: 20000,
	}))

	reposArg := strings.Join([]string{repoAlpha, repoBeta, repoGamma, repoAlpha}, ",")
	t.Run("json_multi_repo_dedup_and_aggregation", func(t *testing.T) {
		report := roiJSONReport(t, repoAlpha, "--benchmark", "--repos", reposArg, "--since", "7d")
		assert.Equal(t, roiStatusActive, report.TelemetryStatus)
		require.NotNil(t, report.Benchmark)
		assert.True(t, report.Benchmark.BenchmarkMode)
		assert.Equal(t, 3, report.Benchmark.ReposTotal)
		assert.Equal(t, 2, report.Benchmark.ReposWithTelemetry)
		assert.Equal(t, 3, report.Benchmark.TotalSearchInvocations)
		assert.Equal(t, 2, report.Benchmark.ZgrepCompliantCount)
		assert.Equal(t, 1, report.Benchmark.RawSearchNonCompliantCount)
		assert.InDelta(t, 66.666, report.Benchmark.ComplianceRatioPct, 0.1)
		assert.Equal(t, 30000, report.Benchmark.EstimatedTokensSaved)
		assert.InDelta(t, 0.09, report.Benchmark.EstimatedCostSavedUSD, 0.0001)
		assert.Equal(t, 30000, report.TokenSavings.EstimatedTokensSaved)
		require.Len(t, report.Benchmark.Repos, 3)
		assert.Equal(t, "alpha-lite", report.Benchmark.Repos[0].RepoName)
		assert.Equal(t, roiStatusActive, report.Benchmark.Repos[0].TelemetryStatus)
		assert.Equal(t, "beta-lite", report.Benchmark.Repos[1].RepoName)
		assert.Equal(t, 20000, report.Benchmark.Repos[1].TokenSavings.EstimatedTokensSaved)
		assert.Equal(t, "gamma-empty", report.Benchmark.Repos[2].RepoName)
		assert.Equal(t, roiStatusNoTelemetry, report.Benchmark.Repos[2].TelemetryStatus)
		require.NotEmpty(t, report.Benchmark.TopIntercepted)
		assert.Equal(t, "grep", report.Benchmark.TopIntercepted[0].Tool)
		assert.Equal(t, 1, report.Benchmark.TopIntercepted[0].Count)
	})

	t.Run("markdown_and_table_deterministic", func(t *testing.T) {
		md1, err := executeROICmd(t, repoAlpha, "--benchmark", "--repos", repoAlpha+","+repoBeta, "--format", "markdown")
		require.NoError(t, err)
		md2, err := executeROICmd(t, repoAlpha, "--benchmark", "--repos", repoAlpha+","+repoBeta, "--format", "markdown")
		require.NoError(t, err)
		assert.Contains(t, md1, "### Fleet Token-Savings Scorecard")
		assert.Contains(t, md1, "| alpha-lite | `active` | 2 | 1 | 1 | 50.0% | 10000 |")
		assert.Contains(t, md1, "| beta-lite | `active` | 1 | 1 | 0 | 100.0% | 20000 |")
		// Normalize wall-clock derived timestamp lines (Window Start (UTC) and Generated At (UTC)) across clock ticks.
		assert.Equal(t, stripVolatileROITimestampLines(md1), stripVolatileROITimestampLines(md2))

		tbl, err := executeROICmd(t, repoAlpha, "--repos", repoAlpha+","+repoBeta, "--format", "table")
		require.NoError(t, err)
		tbl2, err := executeROICmd(t, repoAlpha, "--repos", repoAlpha+","+repoBeta, "--format", "table")
		require.NoError(t, err)
		assert.Contains(t, tbl, "Fleet Token-Savings Scorecard")
		assert.Contains(t, tbl, "Fleet Tokens Saved:           30000")
		assert.Contains(t, tbl, "alpha-lite")
		assert.Contains(t, tbl, "beta-lite")
		assert.Equal(t, stripVolatileROITimestampLines(tbl), stripVolatileROITimestampLines(tbl2))
	})

	t.Run("single_repo_benchmark", func(t *testing.T) {
		root := newROIRoot(t)
		seedROISearchCompliance(t, root)
		report := roiJSONReport(t, root, "--benchmark")
		require.NotNil(t, report.Benchmark)
		assert.True(t, report.Benchmark.BenchmarkMode)
		assert.Equal(t, 1, report.Benchmark.ReposTotal)
		assert.Equal(t, 1, report.Benchmark.ReposWithTelemetry)
		assert.Equal(t, 10000, report.Benchmark.EstimatedTokensSaved)
	})
}

const normalizedROITimestamp = "<UTC_TIMESTAMP>"

type roiTimestampLineRule struct {
	prefix     string
	normalized string
}

var roiTimestampLineRules = []roiTimestampLineRule{
	{prefix: "- **Window Start (UTC):**", normalized: "- **Window Start (UTC):** `" + normalizedROITimestamp + "`"},
	{prefix: "- **Generated At (UTC):**", normalized: "- **Generated At (UTC):** `" + normalizedROITimestamp + "`"},
	{prefix: "Window Start (UTC):", normalized: "Window Start (UTC):           " + normalizedROITimestamp},
	{prefix: "Generated At (UTC):", normalized: "Generated At (UTC):           " + normalizedROITimestamp},
}

// stripVolatileROITimestampLines normalizes wall-clock derived ROI timestamp
// header lines (Window Start (UTC) and Generated At (UTC) in markdown and table
// outputs) without masking report metrics, section headers, or fleet table rows.
func stripVolatileROITimestampLines(s string) string {
	lines := strings.Split(s, "\n")
	normalized := make([]string, 0, len(lines))
	for _, line := range lines {
		replaced := line
		for _, rule := range roiTimestampLineRules {
			if strings.HasPrefix(line, rule.prefix) {
				replaced = rule.normalized
				break
			}
		}
		normalized = append(normalized, replaced)
	}
	return strings.Join(normalized, "\n")
}

func stripGeneratedAtLine(s string) string {
	return stripVolatileROITimestampLines(s)
}

func newTestROIBenchmarkReport(sinceUTC, generatedAt string) ROISummaryReport {
	return ROISummaryReport{
		ReportType:      "roi",
		TelemetryStatus: roiStatusActive,
		SinceWindow:     "30d",
		SinceUTC:        sinceUTC,
		GeneratedAt:     generatedAt,
		VerifiedClosures: ROIVerifiedClosures{
			BacklogItemsComplete:        2,
			BacklogItemsTotal:           3,
			BacklogItemsCompleteInRange: 2,
			ASTVerifiedClosures:         2,
			ClosureVerificationRatePct:  100.0,
			PriorityPlansComplete:       1,
			PriorityPlansTotal:          2,
			CriteriaValidated:           4,
			CriteriaTotal:               5,
		},
		DefectPrevention: ROIDefectPrevention{
			TechnicalDebtResolved:   1,
			TechnicalDebtTotal:      2,
			ActivePolicies:          3,
			ActiveValidationRules:   4,
			CommandInvocationsTotal: 10,
			CommandFailuresCaught:   1,
		},
		TokenSavings: ROITokenSavings{
			TelemetryAvailable:         true,
			TotalSearchInvocations:     3,
			ZgrepCompliantCount:        2,
			RawSearchNonCompliantCount: 1,
			ComplianceRatioPct:         66.7,
			EstimatedTokensSaved:       30000,
		},
		Benchmark: &ROIBenchmarkScorecard{
			BenchmarkMode:              true,
			ReposTotal:                 2,
			ReposWithTelemetry:         2,
			TotalSearchInvocations:     3,
			ZgrepCompliantCount:        2,
			RawSearchNonCompliantCount: 1,
			ComplianceRatioPct:         66.7,
			EstimatedTokensSaved:       30000,
			EstimatedCostSavedUSD:      0.0900,
			Repos: []ROIRepoScorecard{
				{
					RepoName:        "alpha-lite",
					TelemetryStatus: roiStatusActive,
					TokenSavings: ROITokenSavings{
						TelemetryAvailable:         true,
						TotalSearchInvocations:     2,
						ZgrepCompliantCount:        1,
						RawSearchNonCompliantCount: 1,
						ComplianceRatioPct:         50.0,
						EstimatedTokensSaved:       10000,
					},
				},
				{
					RepoName:        "beta-lite",
					TelemetryStatus: roiStatusActive,
					TokenSavings: ROITokenSavings{
						TelemetryAvailable:     true,
						TotalSearchInvocations: 1,
						ZgrepCompliantCount:    1,
						ComplianceRatioPct:     100.0,
						EstimatedTokensSaved:   20000,
					},
				},
			},
		},
	}
}

func TestROIMarkdownTimestampNormalization_ClockSkewBoundary(t *testing.T) {
	t.Parallel()

	base := newTestROIBenchmarkReport("2026-10-25T23:01:37Z", "2026-11-24T23:01:37Z")
	skewed := newTestROIBenchmarkReport("2026-10-25T23:01:38Z", "2026-11-24T23:01:38Z")

	mdBase := formatROIMarkdown(base)
	mdSkewed := formatROIMarkdown(skewed)
	assert.NotEqual(t, mdBase, mdSkewed)
	assert.Equal(t, stripVolatileROITimestampLines(mdBase), stripVolatileROITimestampLines(mdSkewed))
	assert.Equal(t, stripGeneratedAtLine(mdBase), stripGeneratedAtLine(mdSkewed))

	tblBase := formatROITable(base)
	tblSkewed := formatROITable(skewed)
	assert.NotEqual(t, tblBase, tblSkewed)
	assert.Equal(t, stripVolatileROITimestampLines(tblBase), stripVolatileROITimestampLines(tblSkewed))

	mutations := map[string]func(*ROISummaryReport){
		"tokens_saved_metric": func(r *ROISummaryReport) {
			r.TokenSavings.EstimatedTokensSaved = 30001
		},
		"compliance_ratio_metric": func(r *ROISummaryReport) {
			r.TokenSavings.ComplianceRatioPct = 75.0
		},
		"fleet_repo_tokens_saved": func(r *ROISummaryReport) {
			r.Benchmark.Repos[0].TokenSavings.EstimatedTokensSaved = 10001
		},
		"fleet_repo_compliance_pct": func(r *ROISummaryReport) {
			r.Benchmark.Repos[1].TokenSavings.ComplianceRatioPct = 90.0
		},
		"missing_window_start": func(r *ROISummaryReport) {
			r.SinceUTC = ""
		},
	}

	normalizedBaseMD := stripVolatileROITimestampLines(mdBase)
	normalizedBaseTbl := stripVolatileROITimestampLines(tblBase)
	for name, mutate := range mutations {
		t.Run("preserves_real_diff_"+name, func(t *testing.T) {
			t.Parallel()
			changed := newTestROIBenchmarkReport("2026-10-25T23:01:38Z", "2026-11-24T23:01:38Z")
			mutate(&changed)
			assert.NotEqual(t, normalizedBaseMD, stripVolatileROITimestampLines(formatROIMarkdown(changed)))
			assert.NotEqual(t, normalizedBaseTbl, stripVolatileROITimestampLines(formatROITable(changed)))
		})
	}
}

func TestReportsROI_ReposNegativeBoundaries(t *testing.T) {
	root := newROIRoot(t)

	t.Run("rejects_symlink_repo_dir", func(t *testing.T) {
		targetDir := filepath.Join(t.TempDir(), "real-repo")
		require.NoError(t, fileutil.MkdirAll(targetDir, paths.DirPerm755))
		linkDir := filepath.Join(t.TempDir(), "link-repo")
		require.NoError(t, os.Symlink(targetDir, linkDir))

		_, err := executeROICmd(t, root, "--repos", linkDir)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "symlinks are not allowed")
	})

	t.Run("ignores_symlink_compliance_log_inside_repo", func(t *testing.T) {
		repoDir := filepath.Join(t.TempDir(), "symlink-log-repo")
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(interceptor.ComplianceLogPath(repoDir)), paths.DirPerm755))
		outside := filepath.Join(t.TempDir(), "outside.jsonl")
		require.NoError(t, fileutil.WriteFile(outside, []byte(`{"timestamp":"2026-12-18T00:00:00Z","compliant":true,"estimated_tokens_saved":99999}`+"\n"), paths.FilePerm644))
		require.NoError(t, os.Symlink(outside, interceptor.ComplianceLogPath(repoDir)))

		report := roiJSONReport(t, root, "--repos", repoDir)
		require.NotNil(t, report.Benchmark)
		assert.Equal(t, 0, report.Benchmark.EstimatedTokensSaved)
		assert.Equal(t, 0, report.Benchmark.ReposWithTelemetry)
	})

	for name, badRepo := range map[string]string{
		"traversal_relative": "../escape",
		"traversal_nested":   "/tmp/a/../b",
		"glob_star":          "/tmp/repos/*",
		"glob_question":      "/tmp/repo?",
		"glob_bracket":       "/tmp/repo[1]",
	} {
		t.Run("rejects_"+name, func(t *testing.T) {
			_, err := executeROICmd(t, root, "--repos", badRepo)
			require.Error(t, err)
		})
	}

	t.Run("rejects_empty_repo_entry", func(t *testing.T) {
		_, err := executeROICmd(t, root, "--repos", " ")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "empty path")
	})

	t.Run("rejects_non_directory_file", func(t *testing.T) {
		filePath := filepath.Join(t.TempDir(), "not-a-dir.txt")
		require.NoError(t, fileutil.WriteFile(filePath, []byte("hi"), paths.FilePerm644))
		_, err := executeROICmd(t, root, "--repos", filePath)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "must be a directory")
	})

	// Build synthetic secrets at runtime so static payload scanners never see a full token literal.
	ghToken := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz123456"
	apiKey := "sk-proj-" + "abcdefghijklmnopqrstuvwxyz1234"
	urlSecret := "supersecret" + "pass99"
	secretCases := map[string]struct {
		path   string
		secret string
	}{
		"github_pat": {
			path:   "/tmp/repo-" + ghToken,
			secret: ghToken,
		},
		"api_key_kv": {
			path:   "/tmp/repo/token=" + apiKey,
			secret: apiKey,
		},
		"url_userinfo": {
			path:   "https://alice:" + urlSecret + "@github.com/org/repo",
			secret: urlSecret,
		},
	}
	for name, tc := range secretCases {
		t.Run("rejects_and_scrubs_secret_"+name, func(t *testing.T) {
			_, err := executeROICmd(t, root, "--repos", tc.path)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "secret-bearing path rejected")
			assert.NotContains(t, err.Error(), tc.secret)
		})
	}
}
