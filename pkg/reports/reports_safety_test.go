package reports

import (
	"context"
	"math"
	"testing"
)

func TestParseReportOptions_RejectsNonFiniteThresholds(t *testing.T) {
	t.Parallel()

	badValues := []any{
		math.NaN(),
		math.Inf(1),
		math.Inf(-1),
		"NaN",
		"+Inf",
		"-Inf",
	}
	for _, bad := range badValues {
		if _, err := ParseReportOptions(map[string]any{"threshold": bad}); err == nil {
			t.Fatalf("expected error for non-finite threshold %v", bad)
		}
	}
}

func TestGenerateReports_DoesNotDowngradeFailedToDegraded(t *testing.T) {
	t.Parallel()

	// QA report with failing tests AND coverage below threshold must stay StatusFailed.
	qaRaw, err := GenerateQASuccessReport(context.Background(), map[string]any{
		"tests_passed": 5,
		"tests_failed": 2,
		"coverage_pct": 40.0,
		"threshold":    90.0,
		"format":       "map",
	})
	if err != nil {
		t.Fatalf("GenerateQASuccessReport failed: %v", err)
	}
	qaMap, ok := qaRaw.(map[string]any)
	if !ok {
		t.Fatalf("expected map result, got %T", qaRaw)
	}
	if qaMap["status"] != StatusFailed {
		t.Fatalf("expected QA report status %q to be preserved, got %q", StatusFailed, qaMap["status"])
	}

	// Telemetry summary with a failed service AND average health score below threshold must stay StatusFailed.
	summaryRaw, err := GenerateTelemetrySummary(context.Background(), []ReportResult{
		{
			ReportType: ReportTypeVitality,
			Status:     StatusFailed,
			Data:       map[string]any{"health_score": 20.0},
		},
	}, WithThreshold(80.0), WithFormat(FormatMap))
	if err != nil {
		t.Fatalf("GenerateTelemetrySummary failed: %v", err)
	}
	summaryMap, ok := summaryRaw.(map[string]any)
	if !ok {
		t.Fatalf("expected map result, got %T", summaryRaw)
	}
	if summaryMap["status"] != StatusFailed {
		t.Fatalf("expected telemetry summary status %q to be preserved, got %q", StatusFailed, summaryMap["status"])
	}
}
