package system

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/search/interceptor"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func writeTestAlignmentSnapshot(t *testing.T, root string, payload map[string]any, modTime time.Time) string {
	t.Helper()
	alignPath := filepath.Join(root, paths.ProjectDataDir, AlignLatestRelPath)
	if err := fileutil.EnsureDir(filepath.Dir(alignPath)); err != nil {
		t.Fatalf("ensure align dir: %v", err)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal align snapshot: %v", err)
	}
	if err := fileutil.WriteFile(alignPath, data, paths.FilePerm644); err != nil {
		t.Fatalf("write align snapshot: %v", err)
	}
	if !modTime.IsZero() {
		if err := fileutil.Chtimes(alignPath, modTime, modTime); err != nil {
			t.Fatalf("chtimes align snapshot: %v", err)
		}
	}
	return alignPath
}

func writeTestComplianceLog(t *testing.T, root string, events []interceptor.ComplianceEvent) string {
	t.Helper()
	logPath := interceptor.ComplianceLogPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(logPath)); err != nil {
		t.Fatalf("ensure compliance log dir: %v", err)
	}
	var lines []string
	for _, ev := range events {
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatalf("marshal compliance event: %v", err)
		}
		lines = append(lines, string(b))
	}
	content := strings.Join(lines, "\n") + "\n"
	if err := fileutil.WriteFile(logPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write compliance log: %v", err)
	}
	return logPath
}

func writeTestUsageLedger(t *testing.T, root string, rawLines []string) string {
	t.Helper()
	ledgerPath := paths.LLMUsageLedgerPath(root)
	if err := fileutil.EnsureDir(filepath.Dir(ledgerPath)); err != nil {
		t.Fatalf("ensure ledger dir: %v", err)
	}
	content := strings.Join(rawLines, "\n") + "\n"
	if err := fileutil.WriteFile(ledgerPath, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write usage ledger: %v", err)
	}
	return ledgerPath
}

func mustMarshalLine(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal line: %v", err)
	}
	return string(b)
}

func TestBuildHealthDigest_EmptyProjectRootError(t *testing.T) {
	_, err := BuildHealthDigest(HealthDigestOptions{ProjectRoot: "   "})
	if err == nil {
		t.Fatalf("expected error for empty project root, got nil")
	}
}

func TestBuildHealthDigest_EmptyWorkspaceGracefulDegradation(t *testing.T) {
	root := t.TempDir()
	fixedNow := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	digest, err := BuildHealthDigest(HealthDigestOptions{
		ProjectRoot: root,
		Now:         func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("unexpected error for empty workspace: %v", err)
	}
	if digest.Window != DefaultHealthDigestWindow {
		t.Fatalf("expected default window %v, got %v", DefaultHealthDigestWindow, digest.Window)
	}
	if digest.WindowLabel != "24h" {
		t.Fatalf("expected window label 24h, got %q", digest.WindowLabel)
	}
	if !digest.GeneratedAt.Equal(fixedNow) {
		t.Fatalf("expected GeneratedAt %v, got %v", fixedNow, digest.GeneratedAt)
	}
	if digest.Alignment.Available {
		t.Fatalf("expected Alignment.Available=false")
	}
	if digest.SearchROI.Available {
		t.Fatalf("expected SearchROI.Available=false")
	}
	if digest.LLMSpend.Available {
		t.Fatalf("expected LLMSpend.Available=false")
	}
	if digest.OverallStatus != HealthStatusDegraded {
		t.Fatalf("expected OverallStatus=%q, got %q", HealthStatusDegraded, digest.OverallStatus)
	}
	if len(digest.Warnings) != 3 {
		t.Fatalf("expected 3 non-fatal warnings, got %d: %v", len(digest.Warnings), digest.Warnings)
	}
}

func TestBuildHealthDigest_PopulatedHealthyWorkspaceAndWindowFiltering(t *testing.T) {
	root := t.TempDir()
	fixedNow := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	// Fresh alignment snapshot (10m old, score 95.5)
	writeTestAlignmentSnapshot(t, root, map[string]any{
		"overall_alignment_score": 95.5,
		"goals_count":             4,
		"goal_work": map[string]any{
			"total_work_items":    20,
			"items_with_goals":    19,
			"items_without_goals": 1,
		},
	}, fixedNow.Add(-10*time.Minute))

	// Compliance telemetry: 4 compliant + 1 intercepted inside 24h (80% -> healthy),
	// plus 2 old non-compliant events outside 24h window that must be excluded.
	writeTestComplianceLog(t, root, []interceptor.ComplianceEvent{
		{
			Timestamp:            fixedNow.Add(-48 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Tool:                 "grep",
			Compliant:            false,
			EstimatedTokensSaved: 0,
		},
		{
			Timestamp:            fixedNow.Add(-30 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindRawFindNudge,
			Tool:                 "find",
			Compliant:            false,
			EstimatedTokensSaved: 0,
		},
		{
			Timestamp:            fixedNow.Add(-2 * time.Hour).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 "zgrep",
			Compliant:            true,
			EstimatedTokensSaved: 6000,
		},
		{
			Timestamp:            fixedNow.Add(-90 * time.Minute).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 "zgrep",
			Compliant:            true,
			EstimatedTokensSaved: 6000,
		},
		{
			Timestamp:            fixedNow.Add(-45 * time.Minute).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 "zgrep",
			Compliant:            true,
			EstimatedTokensSaved: 6000,
		},
		{
			Timestamp:            fixedNow.Add(-30 * time.Minute).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindZgrep,
			Tool:                 "zgrep",
			Compliant:            true,
			EstimatedTokensSaved: 6000,
		},
		{
			Timestamp:            fixedNow.Add(-15 * time.Minute).Format(time.RFC3339),
			Kind:                 interceptor.ComplianceKindRawSearchIntercepted,
			Tool:                 "rg",
			Compliant:            false,
			EstimatedTokensSaved: 4000,
		},
	})

	// LLM usage ledger: 10 runs inside 24h (9 success, 1 error -> 10.0% error rate, at threshold),
	// plus 1 old error outside 24h that must be excluded.
	ledgerLines := []string{
		mustMarshalLine(t, digestUsageRecord{
			Timestamp:        fixedNow.Add(-36 * time.Hour).Format(time.RFC3339),
			Provider:         "anthropic",
			Model:            "claude-sonnet",
			PromptTokens:     1000,
			CompletionTokens: 500,
			CostUSD:          0.50,
			Status:           "failed",
			Error:            "old timeout",
		}),
	}
	for i := 0; i < 9; i++ {
		ledgerLines = append(ledgerLines, mustMarshalLine(t, digestUsageRecord{
			Timestamp:        fixedNow.Add(-time.Duration(i+1) * time.Hour).Format(time.RFC3339),
			Provider:         "openai",
			Model:            "gpt-5",
			PromptTokens:     1000,
			CompletionTokens: 200,
			CostUSD:          0.02,
			Status:           "success",
		}))
	}
	ledgerLines = append(ledgerLines, mustMarshalLine(t, digestUsageRecord{
		Timestamp:        fixedNow.Add(-20 * time.Minute).Format(time.RFC3339),
		Provider:         "anthropic",
		Model:            "claude-sonnet",
		PromptTokens:     500,
		CompletionTokens: 100,
		CostUSD:          0.01,
		Status:           "failed",
		Error:            "rate limit",
	}))
	writeTestUsageLedger(t, root, ledgerLines)

	digest, err := BuildHealthDigest(HealthDigestOptions{
		ProjectRoot: root,
		Since:       24 * time.Hour,
		Now:         func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if digest.OverallStatus != HealthStatusHealthy {
		t.Fatalf("expected OverallStatus=%q, got %q (warnings=%v)", HealthStatusHealthy, digest.OverallStatus, digest.Warnings)
	}
	if len(digest.Warnings) != 0 {
		t.Fatalf("expected 0 warnings, got %v", digest.Warnings)
	}

	// Verify Alignment
	if !digest.Alignment.Available || digest.Alignment.Stale {
		t.Fatalf("expected fresh available alignment, got %+v", digest.Alignment)
	}
	if digest.Alignment.Score != 95.5 || digest.Alignment.GoalsCount != 4 || digest.Alignment.ItemsWithGoals != 19 || digest.Alignment.GapsCount != 1 {
		t.Fatalf("unexpected alignment metrics: %+v", digest.Alignment)
	}

	// Verify Search ROI
	if !digest.SearchROI.Available {
		t.Fatalf("expected SearchROI.Available=true")
	}
	if digest.SearchROI.TotalInvocations != 5 || digest.SearchROI.CompliantCount != 4 || digest.SearchROI.NonCompliantCount != 1 {
		t.Fatalf("unexpected search ROI counts: %+v", digest.SearchROI)
	}
	if digest.SearchROI.ComplianceRatePct != 80.0 || digest.SearchROI.EstimatedTokensSaved != 28000 {
		t.Fatalf("unexpected search ROI rate/tokens: %+v", digest.SearchROI)
	}
	if len(digest.SearchROI.TopIntercepted) != 1 || digest.SearchROI.TopIntercepted[0].Tool != "rg" {
		t.Fatalf("unexpected top intercepted: %+v", digest.SearchROI.TopIntercepted)
	}

	// Verify LLM Spend
	if !digest.LLMSpend.Available {
		t.Fatalf("expected LLMSpend.Available=true")
	}
	if digest.LLMSpend.TotalRuns != 10 || digest.LLMSpend.SuccessRuns != 9 || digest.LLMSpend.ErrorRuns != 1 {
		t.Fatalf("unexpected LLM run counts: %+v", digest.LLMSpend)
	}
	if digest.LLMSpend.ErrorRatePct != 10.0 {
		t.Fatalf("expected ErrorRatePct=10.0, got %.2f", digest.LLMSpend.ErrorRatePct)
	}
	if digest.LLMSpend.TotalTokens != 11400 || digest.LLMSpend.TotalCostUSD != 0.19 {
		t.Fatalf("unexpected LLM totals: tokens=%d cost=%.6f", digest.LLMSpend.TotalTokens, digest.LLMSpend.TotalCostUSD)
	}
	if len(digest.LLMSpend.ByProviderModel) != 2 || digest.LLMSpend.ByProviderModel[0].Model != "gpt-5" {
		t.Fatalf("unexpected ByProviderModel ordering: %+v", digest.LLMSpend.ByProviderModel)
	}
}

func TestBuildHealthDigest_DegradedAndAttentionScenarios(t *testing.T) {
	fixedNow := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

	seedHealthyROI := func(t *testing.T, root string) {
		writeTestComplianceLog(t, root, []interceptor.ComplianceEvent{
			{
				Timestamp:            fixedNow.Add(-1 * time.Hour).Format(time.RFC3339),
				Kind:                 interceptor.ComplianceKindZgrep,
				Tool:                 "zgrep",
				Compliant:            true,
				EstimatedTokensSaved: 6000,
			},
		})
	}
	seedHealthyLLM := func(t *testing.T, root string) {
		writeTestUsageLedger(t, root, []string{
			mustMarshalLine(t, digestUsageRecord{
				Timestamp:        fixedNow.Add(-1 * time.Hour).Format(time.RFC3339),
				Provider:         "openai",
				Model:            "gpt-5",
				PromptTokens:     500,
				CompletionTokens: 100,
				CostUSD:          0.01,
				Status:           "success",
			}),
		})
	}
	seedHealthyAlignment := func(t *testing.T, root string) {
		writeTestAlignmentSnapshot(t, root, map[string]any{
			"alignment": map[string]any{
				"alignment_score": 96.0,
				"goal_work": map[string]any{
					"items_with_goals":    10,
					"items_without_goals": 0,
				},
			},
		}, fixedNow.Add(-5*time.Minute))
	}

	t.Run("stale alignment transitions to degraded", func(t *testing.T) {
		root := t.TempDir()
		writeTestAlignmentSnapshot(t, root, map[string]any{
			"overall_alignment_score": 95.0,
			"goals_count":             3,
		}, fixedNow.Add(-2*time.Hour))
		seedHealthyROI(t, root)
		seedHealthyLLM(t, root)

		digest, err := BuildHealthDigest(HealthDigestOptions{
			ProjectRoot: root,
			Now:         func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !digest.Alignment.Stale {
			t.Fatalf("expected Alignment.Stale=true")
		}
		if digest.OverallStatus != HealthStatusDegraded {
			t.Fatalf("expected OverallStatus=%q, got %q", HealthStatusDegraded, digest.OverallStatus)
		}
		if len(digest.Warnings) == 0 || !strings.Contains(digest.Warnings[0], "stale") {
			t.Fatalf("expected stale warning, got %v", digest.Warnings)
		}
	})

	t.Run("low zgrep compliance transitions to degraded", func(t *testing.T) {
		root := t.TempDir()
		seedHealthyAlignment(t, root)
		seedHealthyLLM(t, root)
		writeTestComplianceLog(t, root, []interceptor.ComplianceEvent{
			{Timestamp: fixedNow.Add(-30 * time.Minute).Format(time.RFC3339), Tool: "zgrep", Compliant: true, EstimatedTokensSaved: 6000},
			{Timestamp: fixedNow.Add(-25 * time.Minute).Format(time.RFC3339), Tool: "zgrep", Compliant: true, EstimatedTokensSaved: 6000},
			{Timestamp: fixedNow.Add(-20 * time.Minute).Format(time.RFC3339), Tool: "zgrep", Compliant: true, EstimatedTokensSaved: 6000},
			{Timestamp: fixedNow.Add(-15 * time.Minute).Format(time.RFC3339), Tool: "grep", Compliant: false},
			{Timestamp: fixedNow.Add(-10 * time.Minute).Format(time.RFC3339), Tool: "rg", Compliant: false},
		})

		digest, err := BuildHealthDigest(HealthDigestOptions{
			ProjectRoot: root,
			Now:         func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if digest.SearchROI.ComplianceRatePct != 60.0 {
			t.Fatalf("expected ComplianceRatePct=60.0, got %.2f", digest.SearchROI.ComplianceRatePct)
		}
		if digest.OverallStatus != HealthStatusDegraded {
			t.Fatalf("expected OverallStatus=%q, got %q", HealthStatusDegraded, digest.OverallStatus)
		}
		if len(digest.Warnings) == 0 || !strings.Contains(digest.Warnings[0], "search ROI compliance") {
			t.Fatalf("expected compliance warning, got %v", digest.Warnings)
		}
	})

	t.Run("high LLM error rate transitions to attention", func(t *testing.T) {
		root := t.TempDir()
		seedHealthyAlignment(t, root)
		seedHealthyROI(t, root)
		writeTestUsageLedger(t, root, []string{
			mustMarshalLine(t, digestUsageRecord{
				Timestamp: fixedNow.Add(-30 * time.Minute).Format(time.RFC3339),
				Provider:  "openai", Model: "gpt-5", PromptTokens: 100, CompletionTokens: 50, CostUSD: 0.01, Status: "success",
			}),
			mustMarshalLine(t, digestUsageRecord{
				Timestamp: fixedNow.Add(-20 * time.Minute).Format(time.RFC3339),
				Provider:  "openai", Model: "gpt-5", PromptTokens: 100, CompletionTokens: 0, CostUSD: 0.01, Status: "failed", Error: "500",
			}),
			mustMarshalLine(t, digestUsageRecord{
				Timestamp: fixedNow.Add(-10 * time.Minute).Format(time.RFC3339),
				Provider:  "openai", Model: "gpt-5", PromptTokens: 100, CompletionTokens: 0, CostUSD: 0.01, Status: "timeout",
			}),
			"not-valid-json-line",
		})

		digest, err := BuildHealthDigest(HealthDigestOptions{
			ProjectRoot: root,
			Now:         func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if digest.LLMSpend.MalformedLines != 1 {
			t.Fatalf("expected MalformedLines=1, got %d", digest.LLMSpend.MalformedLines)
		}
		if digest.LLMSpend.ErrorRatePct != 66.67 {
			t.Fatalf("expected ErrorRatePct=66.67, got %.2f", digest.LLMSpend.ErrorRatePct)
		}
		if digest.OverallStatus != HealthStatusAttention {
			t.Fatalf("expected OverallStatus=%q, got %q", HealthStatusAttention, digest.OverallStatus)
		}
		if len(digest.Warnings) < 2 {
			t.Fatalf("expected malformed line + error rate warnings, got %v", digest.Warnings)
		}
	})
}

func TestFormatHealthDigestText_Deterministic(t *testing.T) {
	if got := FormatHealthDigestText(nil); got != "" {
		t.Fatalf("expected empty string for nil digest, got %q", got)
	}

	fixedNow := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	d := &HealthDigest{
		GeneratedAt:   fixedNow,
		Window:        24 * time.Hour,
		WindowLabel:   "24h",
		OverallStatus: HealthStatusDegraded,
		Alignment: AlignmentDigest{
			Available:         true,
			Stale:             true,
			Score:             84.5,
			GoalsCount:        3,
			ItemsWithGoals:    17,
			ItemsWithoutGoals: 3,
			GapsCount:         3,
			MeasuredAt:        "2026-12-05T10:00:00Z",
			Age:               2 * time.Hour,
		},
		SearchROI: SearchROIDigest{
			Available:            true,
			TotalInvocations:     10,
			CompliantCount:       7,
			NonCompliantCount:    3,
			ComplianceRatePct:    70.0,
			EstimatedTokensSaved: 42000,
			TopIntercepted: []interceptor.InterceptedToolStat{
				{Tool: "rg", Count: 2},
				{Tool: "find", Count: 1},
			},
		},
		LLMSpend: LLMSpendDigest{
			Available:        true,
			TotalRuns:        4,
			SuccessRuns:      4,
			ErrorRuns:        0,
			ErrorRatePct:     0.0,
			PromptTokens:     4000,
			CompletionTokens: 1000,
			TotalTokens:      5000,
			TotalCostUSD:     0.1234,
			ByProviderModel: []LLMSpendProviderStat{
				{
					Provider:     "openai",
					Model:        "gpt-5",
					TotalRuns:    4,
					SuccessRuns:  4,
					TotalTokens:  5000,
					TotalCostUSD: 0.1234,
				},
			},
		},
		Warnings: []string{
			"alignment snapshot is stale (age 2h0m0s > 30m0s)",
			"search ROI compliance 70.0% is below 80% (7/10 compliant)",
		},
	}

	got := FormatHealthDigestText(d)
	expectedSubstrings := []string{
		"Workspace Health Digest [DEGRADED]",
		"Window: 24h | Generated: 2026-12-05T12:00:00Z",
		"1. Kernel Alignment",
		"Score:  84.5 / 100 (stale (2h0m0s old))",
		"Goals:  3 active | Aligned: 17 | Gaps: 3",
		"2. Search ROI Compliance",
		"Compliance:   70.0% (7/10 compliant, 3 intercepted)",
		"Tokens Saved: ~42000",
		"Intercepted:  rg=2, find=1",
		"3. Rolling LLM Spend",
		"Spend:  $0.1234 across 4 run(s) (4 ok, 0 error, 0.0% error rate)",
		"Tokens: 5000 total (4000 prompt, 1000 completion)",
		"Top Model: openai/gpt-5 (5000 tokens, $0.1234)",
		"Warnings:",
		" - alignment snapshot is stale (age 2h0m0s > 30m0s)",
		" - search ROI compliance 70.0% is below 80% (7/10 compliant)",
	}
	for _, want := range expectedSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("FormatHealthDigestText output missing %q\nFull output:\n%s", want, got)
		}
	}

	// Ensure deterministic repeated rendering.
	if got2 := FormatHealthDigestText(d); got != got2 {
		t.Fatalf("FormatHealthDigestText is not deterministic:\n%s\nvs\n%s", got, got2)
	}
}

func TestCollectLLMSpendDigest_MissingLedgerSuggestsAgentUsage(t *testing.T) {
	tmpDir := t.TempDir()
	digest, warnings := collectLLMSpendDigest(tmpDir, time.Now().Add(-24*time.Hour))
	if digest.Available {
		t.Fatalf("expected Available=false when ledger does not exist")
	}
	if len(warnings) == 0 {
		t.Fatalf("expected missing-ledger warning")
	}
	joined := strings.Join(warnings, "\n")
	if !strings.Contains(joined, "agent usage") {
		t.Errorf("expected warning to reference 'agent usage', got: %s", joined)
	}
	if strings.Contains(joined, "swarm usage") {
		t.Errorf("warning must not reference nonexistent 'swarm usage', got: %s", joined)
	}
}
