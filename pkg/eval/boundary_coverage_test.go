package eval

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCircuitBreaker_FromModelScorecardAndSetBaseline(t *testing.T) {
	sc := FromModelScorecard("run-1", ModelScorecard{
		ModelID:        "claude-sonnet",
		CompositeScore: 4.8,
		LatencyP99Ms:   220.5,
		PassRate:       0.98,
		StabilityIndex: 0.95,
	})
	if sc.RunID != "run-1" || sc.ModelTier != "claude-sonnet" || sc.CompositeScore != 4.8 {
		t.Fatalf("unexpected RegressionScorecard: %#v", sc)
	}

	if _, err := NewQualityCircuitBreaker(QualityCircuitBreakerConfig{}); err == nil {
		t.Fatal("expected error for invalid empty circuit breaker config")
	}

	cb, err := NewQualityCircuitBreaker(DefaultQualityCircuitBreakerConfig())
	if err != nil {
		t.Fatalf("NewQualityCircuitBreaker: %v", err)
	}
	if err := cb.SetBaseline(nil); err == nil {
		t.Fatal("expected error for nil baseline")
	}
	if err := cb.SetBaseline(&RegressionScorecard{CompositeScore: -1}); err == nil {
		t.Fatal("expected error for negative composite score")
	}
	if err := cb.SetBaseline(&sc); err != nil {
		t.Fatalf("SetBaseline failed: %v", err)
	}
	got := cb.Baseline()
	if got == nil || got.RunID != "run-1" || got.CompositeScore != 4.8 {
		t.Fatalf("unexpected stored baseline: %#v", got)
	}
}

func TestLLMScrutiny_HelpersDiscoverLogsAndSaveMetrics(t *testing.T) {
	if stringVal("  hello  ") != "hello" || stringVal(123) != "" {
		t.Fatal("unexpected stringVal results")
	}
	if truncateStr("short", 10) != "short" || truncateStr("abcdefghijkl", 8) != "abcde..." {
		t.Fatal("unexpected truncateStr results")
	}

	providers := map[string]string{
		"claude-3-7":  "anthropic",
		"gpt-5":       "openai",
		"gemini-pro":  "google",
		"qwen-2.5":    "alibaba",
		"deepseek-r1": "deepseek",
		"llama-local": "local/custom",
	}
	for model, want := range providers {
		if got := inferProvider(model); got != want {
			t.Fatalf("inferProvider(%q) = %q, want %q", model, got, want)
		}
	}

	dir := t.TempDir()
	trPath := filepath.Join(dir, "transcript-demo.jsonl")
	lgPath := filepath.Join(dir, "llm-trace-demo.log")
	igPath := filepath.Join(dir, "ignore.txt")
	for _, p := range []string{trPath, lgPath, igPath} {
		if err := fileutil.WriteFile(p, []byte("x\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	found, err := DiscoverLogs(dir, time.Hour, false)
	if err != nil {
		t.Fatalf("DiscoverLogs failed: %v", err)
	}
	if len(found) != 2 {
		t.Fatalf("expected 2 discovered logs, got %v", found)
	}

	// SaveMetrics happy path.
	projRoot := t.TempDir()
	report := ScrutinyReport{
		TotalInteractions: 3,
		ModelsScrutinized: 1,
		Summary:           "ok",
	}
	if err := SaveMetrics(projRoot, report); err != nil {
		t.Fatalf("SaveMetrics failed: %v", err)
	}
	savedPath := filepath.Join(projRoot, paths.ProjectDataDir, paths.MetricsDir, "llm_scrutiny_metrics.json")
	raw, err := fileutil.ReadFile(savedPath)
	if err != nil || !strings.Contains(string(raw), `"total_interactions": 3`) {
		t.Fatalf("expected saved metrics JSON, got err=%v raw=%s", err, string(raw))
	}

	// SaveMetrics error when .zqk is a regular file.
	badRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(badRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := SaveMetrics(badRoot, report); err == nil {
		t.Fatal("expected SaveMetrics error when .zqk is a regular file")
	}
}

func TestRemediation_ListProfilesAndActiveFingerprintCount(t *testing.T) {
	mgr := NewMatrixProfileManager()
	if err := mgr.SaveProfile(nil); err == nil {
		t.Fatal("expected error saving nil profile")
	}
	if err := mgr.SaveProfile(&MatrixProfile{}); err == nil {
		t.Fatal("expected error saving profile with empty name")
	}
	if err := mgr.SaveProfile(&MatrixProfile{Name: "prof-1", Models: []string{"m1"}}); err != nil {
		t.Fatalf("SaveProfile failed: %v", err)
	}
	list := mgr.ListProfiles()
	if len(list) != 1 || list[0].Name != "prof-1" {
		t.Fatalf("unexpected ListProfiles: %#v", list)
	}

	synth := NewRemediationSynthesizer(nil)
	if synth.ActiveFingerprintCount() != 0 {
		t.Fatalf("expected 0 initial fingerprints, got %d", synth.ActiveFingerprintCount())
	}
}
