package cli

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestFileMetricsStoreDateTraversalRejected(t *testing.T) {
	dir := t.TempDir()
	store, err := NewFileMetricsStore(filepath.Join(dir, "metrics.json"))
	if err != nil {
		t.Fatalf("NewFileMetricsStore: %v", err)
	}

	badDates := []string{
		"",
		"   ",
		"../../etc/passwd",
		"../secret",
		"2026-13-45",
		"20260101/../evil",
	}
	for _, d := range badDates {
		if _, err := store.GetMetricsForDate(d); err == nil {
			t.Fatalf("GetMetricsForDate(%q) = nil error, want error", d)
		}
	}

	if err := store.RecordCommandExecution(&CommandMetric{
		Command:       "system check",
		NormalizedCmd: "system check",
		Timestamp:     time.Now().UTC(),
		Success:       true,
	}); err != nil {
		t.Fatalf("RecordCommandExecution: %v", err)
	}
	if err := store.RollDay("../../escape"); err == nil {
		t.Fatalf("RollDay(traversal) = nil error, want error")
	}
}

func TestFileMetricsStoreNilAndNullJSONEntrySafety(t *testing.T) {
	var nilStore *FileMetricsStore
	if err := nilStore.RecordCommandExecution(&CommandMetric{}); err == nil {
		t.Fatalf("nilStore.RecordCommandExecution should fail")
	}
	if err := nilStore.Save(); err == nil {
		t.Fatalf("nilStore.Save should fail")
	}
	if err := nilStore.RollDay("2026-01-01"); err == nil {
		t.Fatalf("nilStore.RollDay should fail")
	}
	if got, err := nilStore.GetAllMetrics(); err != nil || len(got) != 0 {
		t.Fatalf("nilStore.GetAllMetrics = (%v, %v), want empty", got, err)
	}

	// Zero-value store without atomic.Value initialized must not panic.
	zeroStore := &FileMetricsStore{}
	if got, err := zeroStore.GetCommandMetrics("any"); err != nil || got != nil {
		t.Fatalf("zeroStore.GetCommandMetrics = (%v, %v), want (nil, nil)", got, err)
	}
	if err := zeroStore.RecordCommandExecution(nil); err == nil {
		t.Fatalf("RecordCommandExecution(nil) should fail")
	}

	// JSON file containing null metric entries must not panic on Load/Save/Merge.
	dir := t.TempDir()
	metricsPath := filepath.Join(dir, "metrics.json")
	payload := `{"metrics":{"valid":{"command":"status","normalized_cmd":"status","invocation_count":2},"null_entry":null},"window_date":"` + time.Now().UTC().Format("2006-01-02") + `"}`
	if err := fileutil.WriteFileAtomic(metricsPath, []byte(payload), paths.FilePerm644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	store, err := NewFileMetricsStore(metricsPath)
	if err != nil {
		t.Fatalf("NewFileMetricsStore with null entry: %v", err)
	}
	all, err := store.GetAllMetrics()
	if err != nil {
		t.Fatalf("GetAllMetrics: %v", err)
	}
	if len(all) != 1 || all["valid"] == nil {
		t.Fatalf("GetAllMetrics = %#v, want only 'valid'", all)
	}

	dst := map[string]*CommandMetrics{"nil_dst": nil}
	mergeCommandMetrics(dst, map[string]*CommandMetrics{"nil_src": nil, "nil_dst": {InvocationCount: 1}})
	if dst["nil_dst"] == nil || dst["nil_dst"].InvocationCount != 1 {
		t.Fatalf("mergeCommandMetrics failed to replace nil dst entry: %#v", dst)
	}
}

func TestMetricsAnalyzerNilAndNoMutationSafety(t *testing.T) {
	var nilAnalyzer *MetricsAnalyzer
	if _, err := nilAnalyzer.Analyze(); err == nil {
		t.Fatalf("nilAnalyzer.Analyze() should fail")
	}

	analyzer := NewMetricsAnalyzer(nil)
	report := analyzer.GenerateReport(nil)
	if report == "" {
		t.Fatalf("GenerateReport(nil) should return summary markdown")
	}

	analysis := &AnalysisResult{
		HighFailureRateCommands: []CommandIssue{
			{NormalizedCmd: "cmd-b", InvocationCount: 5, Severity: "low", Value: 15.0},
			{NormalizedCmd: "cmd-a", InvocationCount: 20, Severity: "high", Value: 60.0},
		},
		ImprovementSuggestions: []Suggestion{
			{Command: "cmd-b", Priority: "low", Type: "error_handling"},
			{Command: "cmd-a", Priority: "high", Type: "error_handling"},
		},
	}
	_ = analyzer.GenerateReport(analysis)
	if analysis.HighFailureRateCommands[0].NormalizedCmd != "cmd-b" {
		t.Fatalf("GenerateReport mutated caller HighFailureRateCommands slice order")
	}
	if analysis.ImprovementSuggestions[0].Command != "cmd-b" {
		t.Fatalf("GenerateReport mutated caller ImprovementSuggestions slice order")
	}
}
