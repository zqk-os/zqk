package eval

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEvalCoverage_CircuitBreakerBaselineAndScorecard(t *testing.T) {
	sc := FromModelScorecard("run-1", ModelScorecard{
		ModelID:        "gemini-pro",
		CompositeScore: 92.5,
		LatencyP99Ms:   120,
		PassRate:       0.98,
		StabilityIndex: 0.95,
	})
	if sc.RunID != "run-1" || sc.ModelTier != "gemini-pro" || sc.CompositeScore != 92.5 {
		t.Fatalf("unexpected RegressionScorecard: %+v", sc)
	}

	// Invalid config triggers NewQualityCircuitBreaker error path
	if _, err := NewQualityCircuitBreaker(QualityCircuitBreakerConfig{}); err == nil {
		t.Fatal("expected error for invalid QualityCircuitBreakerConfig")
	}

	cfg := DefaultQualityCircuitBreakerConfig()
	cb, err := NewQualityCircuitBreaker(cfg)
	if err != nil {
		t.Fatalf("NewQualityCircuitBreaker: %v", err)
	}
	if err := cb.SetBaseline(nil); err == nil {
		t.Fatal("SetBaseline(nil) expected error")
	}
	if err := cb.SetBaseline(&RegressionScorecard{CompositeScore: -1}); err == nil {
		t.Fatal("SetBaseline(negative) expected error")
	}
	if err := cb.SetBaseline(&sc); err != nil {
		t.Fatalf("SetBaseline(valid): %v", err)
	}
	got := cb.Baseline()
	if got == nil || got.RunID != "run-1" {
		t.Fatalf("Baseline() = %+v, want run-1", got)
	}
}

func TestEvalCoverage_RemediationDispatcherAndSynthesizerHelpers(t *testing.T) {
	mgr := NewMatrixProfileManager()
	if err := mgr.SaveProfile(nil); err == nil {
		t.Fatal("SaveProfile(nil) expected error")
	}
	if err := mgr.SaveProfile(&MatrixProfile{}); err == nil {
		t.Fatal("SaveProfile(empty name) expected error")
	}
	if err := mgr.SaveProfile(&MatrixProfile{
		Name:      "smoke-matrix",
		Templates: []string{"t1"},
		Models:    []string{"gemini-pro"},
		Targets:   []string{"pkg/cli"},
	}); err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	if list := mgr.ListProfiles(); len(list) != 1 || list[0].Name != "smoke-matrix" {
		t.Fatalf("ListProfiles() = %+v, want 1 profile", list)
	}

	synth := NewRemediationSynthesizer(func(context.Context, RemediationItem) error { return nil })
	if synth.ActiveFingerprintCount() != 0 {
		t.Fatalf("initial ActiveFingerprintCount = %d, want 0", synth.ActiveFingerprintCount())
	}
	if _, err := synth.Synthesize(context.Background(), FailurePayload{
		ScenarioID:   "sc-1",
		ModelName:    "gemini-pro",
		ErrorMessage: "timeout waiting for daemon",
		Category:     CategoryTimeout,
	}); err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if synth.ActiveFingerprintCount() != 1 {
		t.Fatalf("ActiveFingerprintCount after synthesize = %d, want 1", synth.ActiveFingerprintCount())
	}
}

func TestEvalCoverage_LLMScrutinyHelpersAndSaveMetrics(t *testing.T) {
	if got := stringVal("  hello  "); got != "hello" {
		t.Fatalf("stringVal(string) = %q, want hello", got)
	}
	if got := stringVal(123); got != "" {
		t.Fatalf("stringVal(int) = %q, want empty", got)
	}

	providerCases := map[string]string{
		"claude-3-opus":  "anthropic",
		"gpt-4o":         "openai",
		"gemini-2.5-pro": "google",
		"flash-lite":     "google",
		"qwen-2.5":       "alibaba",
		"deepseek-r1":    "deepseek",
		"llama-3-local":  "local/custom",
	}
	for model, want := range providerCases {
		if got := inferProvider(model); got != want {
			t.Errorf("inferProvider(%q) = %q, want %q", model, got, want)
		}
	}

	if got := truncateStr("short", 10); got != "short" {
		t.Fatalf("truncateStr short = %q", got)
	}
	if got := truncateStr("this is a long string", 10); got != "this is..." {
		t.Fatalf("truncateStr long = %q", got)
	}

	root := t.TempDir()
	report := ScrutinyReport{
		GeneratedAt:       time.Now().UTC(),
		TotalInteractions: 3,
	}
	if err := SaveMetrics(root, report); err != nil {
		t.Fatalf("SaveMetrics: %v", err)
	}
	outPath := filepath.Join(root, paths.ProjectDataDir, paths.MetricsDir, "llm_scrutiny_metrics.json")
	if _, err := fileutil.Stat(outPath); err != nil {
		t.Fatalf("expected saved metrics file at %s: %v", outPath, err)
	}

	// DiscoverLogs in a temp dir with transcript + llm-trace files
	logsDir := filepath.Join(root, "logs")
	if err := fileutil.MkdirAll(logsDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(logsDir, "transcript.jsonl"), []byte("{}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile transcript: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(logsDir, "llm-trace-1.log"), []byte("trace\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile trace: %v", err)
	}
	discovered, err := DiscoverLogs(logsDir, time.Hour, false)
	if err != nil || len(discovered) != 2 {
		t.Fatalf("DiscoverLogs(%s) = (%v, %v), want 2 files", logsDir, discovered, err)
	}
}
