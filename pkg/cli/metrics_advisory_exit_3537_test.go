package cli

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

type stubAdvisoryExitErr struct {
	code int
	msg  string
}

func (e stubAdvisoryExitErr) Error() string        { return e.msg }
func (e stubAdvisoryExitErr) ExitCode() int        { return e.code }
func (e stubAdvisoryExitErr) IsAdvisoryExit() bool { return e.code == AdvisoryWarningExitCode }

type stubExitErr struct {
	code int
	msg  string
}

func (e stubExitErr) Error() string { return e.msg }
func (e stubExitErr) ExitCode() int { return e.code }

func newGH3537HookedMetricsStore(t *testing.T, metricsPath, chunksDir string) (*FileMetricsStore, *TimeoutHook) {
	t.Helper()
	store, err := NewFileMetricsStoreWithConfig(metricsPath, chunksDir, 14)
	if err != nil {
		t.Fatalf("NewFileMetricsStoreWithConfig: %v", err)
	}
	hook := NewTimeoutHook()
	hook.SetMetricsStore(store)
	return store, hook
}

func flushGH3537SystemCheckMetrics(t *testing.T, store *FileMetricsStore, hook *TimeoutHook) *CommandMetrics {
	t.Helper()
	hook.Wait()
	store.WaitForFlushes()
	m, err := store.GetCommandMetrics("zqk system check")
	if err != nil || m == nil {
		t.Fatalf("GetCommandMetrics: m=%v err=%v", m, err)
	}
	return m
}

func TestMetricsStore_AdvisoryExit3NotCountedAsFailure_GH3537(t *testing.T) {
	t.Parallel()
	tempDir := t.TempDir()
	metricsPath := filepath.Join(tempDir, "command_metrics.json")
	chunksDir := filepath.Join(tempDir, "command_metrics")

	store, hook := newGH3537HookedMetricsStore(t, metricsPath, chunksDir)

	advisoryErr := stubAdvisoryExitErr{
		code: AdvisoryWarningExitCode,
		msg:  "system check failed with exit code 3: 4 non-blocking warning(s) found",
	}

	for i := 0; i < 19; i++ {
		gotErr := hook.WrapCommand(context.Background(), "zqk", []string{"system", "check"}, func(context.Context) error {
			return advisoryErr
		})
		if !errors.Is(gotErr, advisoryErr) {
			t.Fatalf("run %d: expected advisory error propagated, got %v", i, gotErr)
		}
	}
	m := flushGH3537SystemCheckMetrics(t, store, hook)
	if m.InvocationCount != 19 || m.AdvisoryCount != 19 || m.FailureCount != 0 || m.SuccessCount != 0 {
		t.Fatalf("unexpected counts for advisory-only runs: %+v", m)
	}
	if m.ErrorRate != 0 {
		t.Fatalf("expected 0%% error rate for advisory-only exit 3 runs, got %.1f%%", m.ErrorRate)
	}
	if m.ExitCodes["3"] != 19 {
		t.Fatalf("expected exit_codes[\"3\"]=19, got %+v", m.ExitCodes)
	}
	if m.ErrorClasses[ErrorClassAdvisoryWarning] != 19 {
		t.Fatalf("expected error_classes[%q]=19, got %+v", ErrorClassAdvisoryWarning, m.ErrorClasses)
	}
	if m.AvgDuration <= 0 || m.BaselineDuration <= 0 {
		t.Fatalf("expected positive avg/baseline duration for completed advisory runs, got avg=%v baseline=%v", m.AvgDuration, m.BaselineDuration)
	}

	// Analyzer must not flag advisory-only warning exits as high error rate.
	analysis, err := NewMetricsAnalyzer(store).Analyze()
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	if len(analysis.HighFailureRateCommands) != 0 {
		t.Fatalf("advisory-only exit 3 must not trigger high failure rate issue: %+v", analysis.HighFailureRateCommands)
	}

	// Verify persistence across delta replay and compacted snapshot reload.
	reloadedDelta, err := NewFileMetricsStoreWithConfig(metricsPath, chunksDir, 14)
	if err != nil {
		t.Fatalf("reload from delta log: %v", err)
	}
	mDelta, err := reloadedDelta.GetCommandMetrics("zqk system check")
	if err != nil || mDelta == nil || mDelta.AdvisoryCount != 19 || mDelta.FailureCount != 0 || mDelta.ExitCodes["3"] != 19 {
		t.Fatalf("delta replay lost advisory/exit telemetry: m=%+v err=%v", mDelta, err)
	}

	if err := store.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	reloadedSnap, err := NewFileMetricsStoreWithConfig(metricsPath, chunksDir, 14)
	if err != nil {
		t.Fatalf("reload from compacted snapshot: %v", err)
	}
	mSnap, err := reloadedSnap.GetCommandMetrics("zqk system check")
	if err != nil || mSnap == nil || mSnap.AdvisoryCount != 19 || mSnap.FailureCount != 0 || mSnap.ExitCodes["3"] != 19 || mSnap.ErrorClasses[ErrorClassAdvisoryWarning] != 19 {
		t.Fatalf("snapshot reload lost advisory/exit telemetry: m=%+v err=%v", mSnap, err)
	}
}

func TestMetricsStore_RealFailuresStillCountedWithExitCodeAndClass_GH3537(t *testing.T) {
	t.Parallel()
	tempDir := t.TempDir()
	store, hook := newGH3537HookedMetricsStore(t,
		filepath.Join(tempDir, "command_metrics.json"),
		filepath.Join(tempDir, "command_metrics"),
	)

	if err := hook.WrapCommand(context.Background(), "zqk", []string{"system", "check"}, func(context.Context) error {
		return stubExitErr{code: 1, msg: "object \"BLI-MISSING\" not found"}
	}); err == nil {
		t.Fatal("expected not-found error")
	}
	if err := hook.WrapCommand(context.Background(), "zqk", []string{"system", "check"}, func(context.Context) error {
		return stubExitErr{code: 2, msg: "system check failed with exit code 2: 1 Layer 0 CAS blocker"}
	}); err == nil {
		t.Fatal("expected exit 2 error")
	}
	if err := hook.WrapCommand(context.Background(), "zqk", []string{"system", "check"}, func(context.Context) error {
		return stubExitErr{code: 4, msg: "system check failed with exit code 4: run issue"}
	}); err == nil {
		t.Fatal("expected exit 4 error")
	}
	if err := hook.WrapCommand(context.Background(), "zqk", []string{"system", "check"}, func(context.Context) error {
		return errors.New("unexpected generic failure")
	}); err == nil {
		t.Fatal("expected generic error")
	}
	if err := hook.WrapCommand(context.Background(), "zqk", []string{"system", "check"}, func(context.Context) error {
		return nil
	}); err != nil {
		t.Fatalf("expected clean exit 0, got %v", err)
	}
	m := flushGH3537SystemCheckMetrics(t, store, hook)
	if m.InvocationCount != 5 || m.SuccessCount != 1 || m.FailureCount != 4 || m.AdvisoryCount != 0 {
		t.Fatalf("real failures must still be counted as failures: %+v", m)
	}
	if m.ErrorRate != 80.0 {
		t.Fatalf("expected 80.0%% error rate, got %.1f%%", m.ErrorRate)
	}
	if m.ExitCodes["1"] != 2 || m.ExitCodes["2"] != 1 || m.ExitCodes["4"] != 1 {
		t.Fatalf("unexpected exit_codes breakdown: %+v", m.ExitCodes)
	}
	if m.ErrorClasses[ErrorClassNotFound] != 1 || m.ErrorClasses[ErrorClassIntegrityError] != 1 || m.ErrorClasses[ErrorClassRunError] != 1 || m.ErrorClasses[ErrorClassCommandError] != 1 {
		t.Fatalf("unexpected error_classes breakdown: %+v", m.ErrorClasses)
	}
}

func TestMergeCommandMetrics_PreservesAdvisoryAndExitBreakdowns_GH3537(t *testing.T) {
	t.Parallel()
	dst := map[string]*CommandMetrics{
		"zqk system check": {
			InvocationCount: 2,
			AdvisoryCount:   1,
			FailureCount:    1,
			ExitCodes:       map[string]int{"3": 1, "2": 1},
			ErrorClasses:    map[string]int{ErrorClassAdvisoryWarning: 1, ErrorClassIntegrityError: 1},
		},
	}
	src := map[string]*CommandMetrics{
		"zqk system check": {
			InvocationCount: 2,
			AdvisoryCount:   2,
			FailureCount:    0,
			ExitCodes:       map[string]int{"3": 2},
			ErrorClasses:    map[string]int{ErrorClassAdvisoryWarning: 2},
		},
		"zqk object get": {
			InvocationCount: 1,
			FailureCount:    1,
			ExitCodes:       map[string]int{"1": 1},
			ErrorClasses:    map[string]int{ErrorClassNotFound: 1},
		},
	}

	mergeCommandMetrics(dst, src)

	got := dst["zqk system check"]
	if got.InvocationCount != 4 || got.AdvisoryCount != 3 || got.FailureCount != 1 || got.ErrorRate != 25.0 {
		t.Fatalf("unexpected merged counts/rate: %+v", got)
	}
	if got.ExitCodes["3"] != 3 || got.ExitCodes["2"] != 1 {
		t.Fatalf("unexpected merged exit_codes: %+v", got.ExitCodes)
	}
	if got.ErrorClasses[ErrorClassAdvisoryWarning] != 3 || got.ErrorClasses[ErrorClassIntegrityError] != 1 {
		t.Fatalf("unexpected merged error_classes: %+v", got.ErrorClasses)
	}

	// Mutating src nested maps must not alias dst nested maps.
	src["zqk object get"].ExitCodes["1"] = 99
	if dst["zqk object get"].ExitCodes["1"] != 1 {
		t.Fatalf("expected deep copy of ExitCodes map on merge, got %+v", dst["zqk object get"].ExitCodes)
	}
}
