package cli

import (
	"strings"
	"testing"
	"time"
)

type stubAnalyzerStore struct {
	all map[string]*CommandMetrics
}

func (s *stubAnalyzerStore) RecordCommandExecution(*CommandMetric) error { return nil }
func (s *stubAnalyzerStore) GetCommandMetrics(cmd string) (*CommandMetrics, error) {
	return s.all[cmd], nil
}
func (s *stubAnalyzerStore) GetAllMetrics() (map[string]*CommandMetrics, error) {
	return s.all, nil
}

func TestMetricsAnalyzer_NilReceiverNilEntriesAndNilAnalysis(t *testing.T) {
	var nilAnalyzer *MetricsAnalyzer
	if _, err := nilAnalyzer.Analyze(); err == nil {
		t.Fatal("nil MetricsAnalyzer.Analyze() expected error")
	}
	if report := nilAnalyzer.GenerateReport(nil); !strings.Contains(report, "Command Metrics Analysis Report") {
		t.Fatalf("GenerateReport(nil) unexpected output: %q", report)
	}

	store := &stubAnalyzerStore{
		all: map[string]*CommandMetrics{
			"nil-entry": nil,
			"b cmd": {
				Command:         "b cmd",
				NormalizedCmd:   "b cmd",
				InvocationCount: 5,
				FailureCount:    3,
				ErrorRate:       60,
				AvgDuration:     45 * time.Second,
			},
			"a cmd": {
				Command:         "a cmd",
				NormalizedCmd:   "a cmd",
				InvocationCount: 10,
				FailureCount:    4,
				ErrorRate:       40,
				AvgDuration:     40 * time.Second,
			},
		},
	}

	analyzer := NewMetricsAnalyzer(store)
	res, err := analyzer.Analyze()
	if err != nil {
		t.Fatalf("Analyze failed: %v", err)
	}
	if len(res.HighFailureRateCommands) != 2 {
		t.Fatalf("expected 2 high-failure commands, got %d", len(res.HighFailureRateCommands))
	}
	// Deterministic sorted key order: "a cmd" before "b cmd"
	if res.HighFailureRateCommands[0].NormalizedCmd != "a cmd" || res.HighFailureRateCommands[1].NormalizedCmd != "b cmd" {
		t.Fatalf("expected deterministic order [a cmd, b cmd], got [%s, %s]",
			res.HighFailureRateCommands[0].NormalizedCmd, res.HighFailureRateCommands[1].NormalizedCmd)
	}

	// GenerateReport must not mutate caller's slice order
	res.HighFailureRateCommands[0].InvocationCount = 1
	res.HighFailureRateCommands[1].InvocationCount = 99
	_ = analyzer.GenerateReport(res)
	if res.HighFailureRateCommands[0].NormalizedCmd != "a cmd" {
		t.Fatal("GenerateReport mutated caller's HighFailureRateCommands slice")
	}
}
