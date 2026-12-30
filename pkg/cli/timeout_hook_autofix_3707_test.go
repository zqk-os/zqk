package cli

import (
	"testing"
	"time"
)

func TestTimeoutHook_StockAutofixJobsAvoidPremature3xBaselineKills(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	emptyRoot := t.TempDir()
	t.Setenv("ZQK_TEST_ROOT", emptyRoot)

	h := NewTimeoutHook()
	h.SetEnabled(true)
	h.SetMaxTimeout(24 * time.Hour)
	h.metricsStore = &stubTimeoutMetricsStore{
		metrics: map[string]*CommandMetrics{
			"zqk system auto-fix-process-pending": {BaselineDuration: 2 * time.Second},
			"zqk system auto-fix-batch":           {BaselineDuration: 2 * time.Second},
			"zqk system check":                    {BaselineDuration: 2 * time.Second},
			"zqk object list":                     {BaselineDuration: 2 * time.Second},
		},
	}

	// Stock autofix commands without command_timeouts.yaml must use builtin rules and stay exempt from 2m child cap.
	pendingArgs := []string{"system", "auto-fix-process-pending", "--sync-glossary", "--allow-degraded"}
	pendingNorm := h.normalizeCommand("zqk", pendingArgs)
	pendingRes := h.resolveTimeoutForCommand(pendingNorm, pendingArgs)
	if pendingRes.duration < 30*time.Minute {
		t.Fatalf("auto-fix-process-pending duration = %v, want >= 30m", pendingRes.duration)
	}
	if !h.isChildMaxTimeoutExempt(pendingNorm, false) {
		t.Fatal("auto-fix-process-pending should be exempt from childMaxTimeout")
	}

	batchArgs := []string{"system", "auto-fix-batch", "--batch-file", "batch.json"}
	batchNorm := h.normalizeCommand("zqk", batchArgs)
	batchRes := h.resolveTimeoutForCommand(batchNorm, batchArgs)
	if batchRes.duration < 15*time.Minute {
		t.Fatalf("auto-fix-batch duration = %v, want >= 15m", batchRes.duration)
	}
	if !h.isChildMaxTimeoutExempt(batchNorm, false) {
		t.Fatal("auto-fix-batch should be exempt from childMaxTimeout")
	}

	// Metrics fallback for autofix commands must enforce autofixMetricsBaselineMinFloor instead of 3x baseline (6s).
	metricsRes := h.resolveTimeoutFromMetrics("zqk system auto-fix-process-pending", pendingArgs, 24*time.Hour, &CommandMetrics{BaselineDuration: 2 * time.Second})
	if metricsRes.duration < autofixMetricsBaselineMinFloor {
		t.Fatalf("autofix metrics fallback = %v, want >= %v", metricsRes.duration, autofixMetricsBaselineMinFloor)
	}

	// Non-autofix commands still use 3x baseline (floored at MinTimeout).
	otherRes := h.resolveTimeoutFromMetrics("zqk object list", []string{"object", "list"}, 24*time.Hour, &CommandMetrics{BaselineDuration: 5 * time.Second})
	if otherRes.duration != 15*time.Second {
		t.Fatalf("non-autofix 3x baseline = %v, want 15s", otherRes.duration)
	}

	// system check --auto-fix with 0 baseline must still enforce >= 2m minimum.
	checkArgs := []string{"system", "check", "all", "--auto-fix"}
	checkNorm := h.normalizeCommand("zqk", checkArgs)
	checkRes := h.resolveSystemCheckTimeout(checkNorm, checkArgs, 24*time.Hour, 0)
	if checkRes.duration < 2*time.Minute {
		t.Fatalf("system check --auto-fix (baseline=0) = %v, want >= 2m", checkRes.duration)
	}

	// applyChildMaxTimeoutCap must not cap autofix commands down to 2m.
	capped := h.applyChildMaxTimeoutCap(checkNorm, checkArgs, timeoutResolution{duration: 9 * time.Minute}, false)
	if capped.duration != 9*time.Minute {
		t.Fatalf("applyChildMaxTimeoutCap capped system check --auto-fix to %v, want 9m", capped.duration)
	}
}
