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

func TestReportsROI_EmptyProject(t *testing.T) {
	root, _ := setupTestProject(t)

	out, err := executeROICmd(t, root, "--format", "json")
	require.NoError(t, err)

	var report ROISummaryReport
	require.NoError(t, json.Unmarshal([]byte(out), &report), "raw output:\n%s", out)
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

func TestReportsROI_AggregatesKernelAndLocalTelemetry(t *testing.T) {
	root, sp := setupTestProject(t)
	createTestData(t, sp)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	suffix := testUniqueSuffix(t)

	// Seed a resolved technical_debt object.
	storage.CreateCASVisible(t, sp, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            "TDE-ROI-1" + suffix,
		objects.FieldKeyKind:          objects.KindTechnicalDebt,
		objects.FieldKeyTitle:         "Resolved ROI debt",
		objects.FieldKeyStatus:        roiStatusResolved,
		objects.FieldKeySchemaVersion: quickSchemaV2,
	}, roiStatusResolved)

	// Seed zgrep compliance events for token savings.
	require.NoError(t, interceptor.RecordComplianceEvent(root, interceptor.ComplianceEvent{
		Timestamp:            time.Now().UTC().Format(time.RFC3339),
		Kind:                 interceptor.ComplianceKindZgrep,
		Tool:                 "zgrep",
		Compliant:            true,
		CommandLine:          "zgrep --ast --kind struct ROISummaryReport",
		EstimatedTokensSaved: 6000,
	}))
	require.NoError(t, interceptor.RecordComplianceEvent(root, interceptor.ComplianceEvent{
		Timestamp:            time.Now().UTC().Format(time.RFC3339),
		Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
		Tool:                 "grep",
		Compliant:            false,
		CommandLine:          "grep -rn TODO .",
		EstimatedTokensSaved: 4000,
	}))

	// Seed command_metrics.json.
	metricsPath := filepath.Join(root, paths.ProjectDataDir, paths.MetricsDir, paths.CommandMetricsFile)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(metricsPath), paths.DirPerm755))
	store, err := clipkg.NewFileMetricsStore(metricsPath)
	require.NoError(t, err)
	require.NoError(t, store.RecordCommandExecution(&clipkg.CommandMetric{
		Command:  "workflow vds evaluate",
		Success:  true,
		Duration: 25 * time.Millisecond,
	}))
	require.NoError(t, store.RecordCommandExecution(&clipkg.CommandMetric{
		Command:  "test dashboard",
		Success:  false,
		Duration: 40 * time.Millisecond,
	}))
	store.WaitForFlushes()

	// Seed ambient metrics-rollup.json.
	rollupPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, roiAmbientDir, roiRollupFileName)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(rollupPath), paths.DirPerm755))
	rollupBytes, err := json.Marshal(roiAmbientRollup{
		AuditEventsCount:  12,
		GhostRefCount:     1,
		SystemCheckIssues: 2,
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(rollupPath, rollupBytes, paths.FilePerm644))

	t.Run("json", func(t *testing.T) {
		out, execErr := executeROICmd(t, root, "--format", "json", "--since", "7d")
		require.NoError(t, execErr)

		var report ROISummaryReport
		require.NoError(t, json.Unmarshal([]byte(out), &report), "raw:\n%s", out)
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

	t.Run("markdown", func(t *testing.T) {
		out, execErr := executeROICmd(t, root, "--format", "markdown")
		require.NoError(t, execErr)
		assert.Contains(t, out, "## Executive ROI Telemetry Summary")
		assert.Contains(t, out, "| Verified Closures | AST/Criteria-Verified Closures | 2 (100.0%) |")
		assert.Contains(t, out, "| Token Savings | Estimated Tokens Saved | 10000 |")
	})

	t.Run("md_alias", func(t *testing.T) {
		out, execErr := executeROICmd(t, root, "--format", "md")
		require.NoError(t, execErr)
		assert.Contains(t, out, "## Executive ROI Telemetry Summary")
	})

	t.Run("table", func(t *testing.T) {
		out, execErr := executeROICmd(t, root, "--format", "table")
		require.NoError(t, execErr)
		assert.Contains(t, out, "Executive ROI Telemetry Summary")
		assert.Contains(t, out, "AST/Criteria-Verified:")
		assert.Contains(t, out, "Estimated Tokens Saved:       10000")
	})

	t.Run("yaml", func(t *testing.T) {
		out, execErr := executeROICmd(t, root, "--format", "yaml")
		require.NoError(t, execErr)
		var report ROISummaryReport
		require.NoError(t, yaml.Unmarshal([]byte(out), &report), "raw:\n%s", out)
		assert.Equal(t, 10000, report.TokenSavings.EstimatedTokensSaved)
	})
}

func TestReportsROI_NegativeBoundaries(t *testing.T) {
	root, _ := setupTestProject(t)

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
		rollupPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, roiAmbientDir, roiRollupFileName)
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(rollupPath), paths.DirPerm755))
		require.NoError(t, fileutil.Symlink(outside, rollupPath))

		out, err := executeROICmd(t, root, "--format", "json")
		require.NoError(t, err)
		var report ROISummaryReport
		require.NoError(t, json.Unmarshal([]byte(out), &report))
		assert.False(t, report.DefectPrevention.RollupAvailable)
		assert.Equal(t, 0, report.DefectPrevention.RollupAuditEvents)
	})

	t.Run("corrupt_rollup_graceful", func(t *testing.T) {
		rollupPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, roiAmbientDir, roiRollupFileName)
		_ = fileutil.Remove(rollupPath)
		require.NoError(t, fileutil.WriteFile(rollupPath, []byte(`{not-json`), paths.FilePerm644))

		out, err := executeROICmd(t, root, "--format", "json")
		require.NoError(t, err)
		var report ROISummaryReport
		require.NoError(t, json.Unmarshal([]byte(out), &report))
		assert.False(t, report.DefectPrevention.RollupAvailable)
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
