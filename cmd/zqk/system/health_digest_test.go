package system

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runHealthDigestCmdForTest(t *testing.T, root string, nowFn func() time.Time, flags map[string]string) (string, error) {
	t.Helper()
	cmd := NewHealthDigestCmd()
	if nowFn != nil {
		cmd.RunE = func(c *cobra.Command, _ []string) error {
			return runSystemHealthDigestWithNow(c, nowFn)
		}
	}
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	baseCtx := cmd.Context()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(baseCtx, &out))
	for k, v := range flags {
		require.NoError(t, cmd.Flags().Set(k, v))
	}
	err := cmd.RunE(cmd, nil)
	return out.String(), err
}

func TestSystemHealthDigest_EmptyWorkspaceGracefulDegradation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	fixedNow := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return fixedNow }

	// Default table/text output on an empty workspace degrades gracefully and exits 0.
	textOut, err := runHealthDigestCmdForTest(t, root, nowFn, nil)
	require.NoError(t, err)
	assert.Contains(t, textOut, "Workspace Health Digest [DEGRADED]")
	assert.Contains(t, textOut, "Window: 24h")
	assert.Contains(t, textOut, "1. Kernel Alignment")
	assert.Contains(t, textOut, "2. Search ROI Compliance")
	assert.Contains(t, textOut, "3. Rolling LLM Spend")
	assert.Contains(t, textOut, "Warnings:")

	// JSON output on an empty workspace.
	jsonOut, err := runHealthDigestCmdForTest(t, root, nowFn, map[string]string{"format": "json"})
	require.NoError(t, err)
	var digest pkgsystem.HealthDigest
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &digest))
	assert.Equal(t, pkgsystem.HealthStatusDegraded, digest.OverallStatus)
	assert.Equal(t, "24h", digest.WindowLabel)
	assert.False(t, digest.Alignment.Available)
	assert.False(t, digest.SearchROI.Available)
	assert.False(t, digest.LLMSpend.Available)
	assert.Len(t, digest.Warnings, 3)
}

func TestSystemHealthDigest_PopulatedWorkspaceTextJSONAndYAML(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	fixedNow := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return fixedNow }

	// 1. Seed fresh alignment snapshot.
	alignPath := filepath.Join(root, paths.ProjectDataDir, pkgsystem.AlignLatestRelPath)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(alignPath)))
	alignPayload, err := json.Marshal(map[string]any{
		"overall_alignment_score": 96.5,
		"goals_count":             4,
		"measured_at":             fixedNow.Add(-5 * time.Minute).Format(time.RFC3339),
		"goal_work": map[string]any{
			"items_with_goals":    12,
			"items_without_goals": 0,
		},
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(alignPath, alignPayload, paths.FilePerm644))

	// 2. Seed search ROI compliance telemetry (one inside 24h, one older than 24h).
	compliancePath := interceptor.ComplianceLogPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(compliancePath)))
	events := []interceptor.ComplianceEvent{
		{
			Timestamp:            fixedNow.Add(-2 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 "zgrep",
			Compliant:            true,
			EstimatedTokensSaved: 1800,
		},
		{
			Timestamp:            fixedNow.Add(-1 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 "zgrep",
			Compliant:            true,
			EstimatedTokensSaved: 1200,
		},
		{
			Timestamp:            fixedNow.Add(-48 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Tool:                 "grep",
			Compliant:            false,
			EstimatedTokensSaved: 0,
		},
	}
	var compLines []string
	for _, ev := range events {
		b, mErr := json.Marshal(ev)
		require.NoError(t, mErr)
		compLines = append(compLines, string(b))
	}
	require.NoError(t, fileutil.WriteFile(compliancePath, []byte(strings.Join(compLines, "\n")+"\n"), paths.FilePerm644))

	// 3. Seed LLM usage ledger (one inside 24h, one outside 24h).
	ledgerPath := paths.LLMUsageLedgerPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(ledgerPath)))
	recRecent, err := json.Marshal(map[string]any{
		"timestamp":         fixedNow.Add(-30 * time.Minute).Format(time.RFC3339),
		"provider":          "anthropic",
		"model":             "claude-sonnet-4",
		"prompt_tokens":     1500,
		"completion_tokens": 500,
		"total_tokens":      2000,
		"cost_usd":          0.025,
		"status":            "success",
	})
	require.NoError(t, err)
	recStale, err := json.Marshal(map[string]any{
		"timestamp":         fixedNow.Add(-72 * time.Hour).Format(time.RFC3339),
		"provider":          "openai",
		"model":             "gpt-5",
		"prompt_tokens":     9000,
		"completion_tokens": 1000,
		"total_tokens":      10000,
		"cost_usd":          1.25,
		"status":            "error",
		"error":             "timeout",
	})
	require.NoError(t, err)
	ledgerContent := string(recRecent) + "\n" + string(recStale) + "\n"
	require.NoError(t, fileutil.WriteFile(ledgerPath, []byte(ledgerContent), paths.FilePerm644))

	// Verify text output with default --since 24h (excludes 48h/72h records).
	textOut, err := runHealthDigestCmdForTest(t, root, nowFn, map[string]string{"since": "24h"})
	require.NoError(t, err)
	assert.Contains(t, textOut, "Workspace Health Digest [HEALTHY]")
	assert.Contains(t, textOut, "Score:  96.5 / 100 (fresh)")
	assert.Contains(t, textOut, "Compliance:   100.0% (2/2 compliant, 0 intercepted)")
	assert.Contains(t, textOut, "Tokens Saved: ~3000")
	assert.Contains(t, textOut, "Spend:  $0.0250 across 1 run(s)")
	assert.Contains(t, textOut, "anthropic/claude-sonnet-4")

	// Verify JSON output with --since 24h.
	jsonOut, err := runHealthDigestCmdForTest(t, root, nowFn, map[string]string{
		"since":  "24h",
		"format": "json",
	})
	require.NoError(t, err)
	var digest pkgsystem.HealthDigest
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &digest))
	assert.Equal(t, pkgsystem.HealthStatusHealthy, digest.OverallStatus)
	assert.Equal(t, "24h", digest.WindowLabel)
	assert.True(t, digest.Alignment.Available)
	assert.InDelta(t, 96.5, digest.Alignment.Score, 0.01)
	assert.True(t, digest.SearchROI.Available)
	assert.Equal(t, 2, digest.SearchROI.TotalInvocations)
	assert.Equal(t, 3000, digest.SearchROI.EstimatedTokensSaved)
	assert.True(t, digest.LLMSpend.Available)
	assert.Equal(t, 1, digest.LLMSpend.TotalRuns)
	assert.InDelta(t, 0.025, digest.LLMSpend.TotalCostUSD, 0.0001)
	assert.Empty(t, digest.Warnings)

	// Verify YAML output with --since 7d (includes 48h & 72h records).
	yamlOut, err := runHealthDigestCmdForTest(t, root, nowFn, map[string]string{
		"since":  "7d",
		"format": "yaml",
	})
	require.NoError(t, err)
	var yamlDigest pkgsystem.HealthDigest
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlDigest))
	assert.Equal(t, "7d", yamlDigest.WindowLabel)
	assert.Equal(t, 3, yamlDigest.SearchROI.TotalInvocations)
	assert.Equal(t, 2, yamlDigest.LLMSpend.TotalRuns)
	assert.Equal(t, 1, yamlDigest.LLMSpend.ErrorRuns)
}

func TestSystemHealthDigest_InvalidSinceFailsClosed(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	invalidCases := []string{
		"not-a-duration",
		"0h",
		"-24h",
		"0d",
		"-7d",
		"abcd",
	}
	for _, raw := range invalidCases {
		_, err := runHealthDigestCmdForTest(t, root, nil, map[string]string{"since": raw})
		require.Error(t, err, "expected invalid --since %q to fail closed", raw)
		assert.Contains(t, err.Error(), "invalid --since")
	}
}

func seedHealthDigestWorkspace(t *testing.T, root string, fixedNow time.Time, alignScore float64) {
	t.Helper()

	alignPath := filepath.Join(root, paths.ProjectDataDir, pkgsystem.AlignLatestRelPath)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(alignPath)))
	alignPayload, err := json.Marshal(map[string]any{
		"overall_alignment_score": alignScore,
		"goals_count":             4,
		"measured_at":             fixedNow.Add(-5 * time.Minute).Format(time.RFC3339),
		"goal_work": map[string]any{
			"items_with_goals":    12,
			"items_without_goals": 0,
		},
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(alignPath, alignPayload, paths.FilePerm644))

	compliancePath := interceptor.ComplianceLogPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(compliancePath)))
	evBytes, err := json.Marshal(interceptor.ComplianceEvent{
		Timestamp:            fixedNow.Add(-1 * time.Hour).Format(time.RFC3339),
		Kind:                 interceptor.ComplianceKindZgrep,
		Tool:                 "zgrep",
		Compliant:            true,
		EstimatedTokensSaved: 1500,
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(compliancePath, append(evBytes, '\n'), paths.FilePerm644))

	ledgerPath := paths.LLMUsageLedgerPath(root)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(ledgerPath)))
	recBytes, err := json.Marshal(map[string]any{
		"timestamp":         fixedNow.Add(-30 * time.Minute).Format(time.RFC3339),
		"provider":          "anthropic",
		"model":             "claude-sonnet-4",
		"prompt_tokens":     1000,
		"completion_tokens": 500,
		"total_tokens":      1500,
		"cost_usd":          0.02,
		"status":            "success",
	})
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(ledgerPath, append(recBytes, '\n'), paths.FilePerm644))
}

func TestSystemHealthDigest_StrictGateBehavior(t *testing.T) {
	t.Parallel()
	fixedNow := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return fixedNow }

	t.Run("default_without_strict_allows_attention_status", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		seedHealthDigestWorkspace(t, root, fixedNow, 60.0)

		out, err := runHealthDigestCmdForTest(t, root, nowFn, nil)
		require.NoError(t, err)
		assert.Contains(t, out, "Workspace Health Digest [ATTENTION]")
	})

	t.Run("strict_fails_on_attention_after_rendering_report", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		seedHealthDigestWorkspace(t, root, fixedNow, 60.0)

		out, err := runHealthDigestCmdForTest(t, root, nowFn, map[string]string{"strict": "true"})
		require.Error(t, err)
		assert.Contains(t, out, "Workspace Health Digest [ATTENTION]")
		assert.Contains(t, err.Error(), "ATTENTION")
		assert.Contains(t, err.Error(), "warning(s)")

		jsonOut, err := runHealthDigestCmdForTest(t, root, nowFn, map[string]string{
			"strict": "true",
			"format": "json",
		})
		require.Error(t, err)
		var digest pkgsystem.HealthDigest
		require.NoError(t, json.Unmarshal([]byte(jsonOut), &digest))
		assert.Equal(t, pkgsystem.HealthStatusAttention, digest.OverallStatus)
	})

	t.Run("strict_fails_on_degraded_after_rendering_report", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()

		out, err := runHealthDigestCmdForTest(t, root, nowFn, map[string]string{"strict": "true"})
		require.Error(t, err)
		assert.Contains(t, out, "Workspace Health Digest [DEGRADED]")
		assert.Contains(t, err.Error(), "DEGRADED")
		assert.Contains(t, err.Error(), "3 warning(s)")
	})

	t.Run("strict_passes_on_healthy_status", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		seedHealthDigestWorkspace(t, root, fixedNow, 96.5)

		out, err := runHealthDigestCmdForTest(t, root, nowFn, map[string]string{"strict": "true"})
		require.NoError(t, err)
		assert.Contains(t, out, "Workspace Health Digest [HEALTHY]")
	})
}

func TestSystemHealthDigest_MinAlignmentScoreGate(t *testing.T) {
	t.Parallel()
	fixedNow := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return fixedNow }

	t.Run("fails_when_alignment_missing_after_rendering", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()

		out, err := runHealthDigestCmdForTest(t, root, nowFn, map[string]string{"min-alignment-score": "90"})
		require.Error(t, err)
		assert.Contains(t, out, "Workspace Health Digest [DEGRADED]")
		assert.Contains(t, err.Error(), "unavailable")
	})

	t.Run("fails_when_score_below_threshold_after_rendering", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		seedHealthDigestWorkspace(t, root, fixedNow, 85.0)

		out, err := runHealthDigestCmdForTest(t, root, nowFn, map[string]string{"min-alignment-score": "90"})
		require.Error(t, err)
		assert.Contains(t, out, "Score:  85.0 / 100")
		assert.Contains(t, err.Error(), "85.0")
		assert.Contains(t, err.Error(), "90.0")
	})

	t.Run("passes_when_score_meets_or_exceeds_threshold", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		seedHealthDigestWorkspace(t, root, fixedNow, 90.0)

		out, err := runHealthDigestCmdForTest(t, root, nowFn, map[string]string{"min-alignment-score": "90"})
		require.NoError(t, err)
		assert.Contains(t, out, "Workspace Health Digest [HEALTHY]")
	})
}

func TestSystemHealthDigest_MinAlignmentScoreInvalidRangeFailsClosed(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	for _, raw := range []string{"-1", "-0.1", "100.1", "105", "NaN"} {
		out, err := runHealthDigestCmdForTest(t, root, nil, map[string]string{"min-alignment-score": raw})
		require.Error(t, err, "expected invalid --min-alignment-score %q to fail closed", raw)
		assert.Contains(t, err.Error(), "invalid --min-alignment-score")
		assert.Empty(t, out, "validation error should fail before rendering digest")
	}
}
