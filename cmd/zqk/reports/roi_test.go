package reports

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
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
