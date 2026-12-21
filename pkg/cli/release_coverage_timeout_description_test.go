package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestReleaseCoverageTimeoutSourceDescriptions(t *testing.T) {
	cases := []struct {
		resolution timeoutResolution
		contains   string
	}{
		{timeoutResolution{source: timeoutSourceExplicitFlag}, "--timeout flag"},
		{timeoutResolution{source: timeoutSourceExplicitEnv}, "ZQK_PRECOMMIT_TIMEOUT env var"},
		{timeoutResolution{source: timeoutSourceExplicitAutoFixMinimum}, "system check --auto-fix minimum"},
		{timeoutResolution{source: timeoutSourceExplicitAutoFixMinimum, detail: "floor"}, "system check --auto-fix minimum (floor)"},
		{timeoutResolution{source: timeoutSourceCommandOverride}, "per-command override"},
		{timeoutResolution{source: timeoutSourceConfigRule, configFile: "timeouts.yaml", rulePattern: "object *"}, `timeouts.yaml rule (pattern "object *")`},
		{timeoutResolution{source: timeoutSourceBuiltinRule, rulePattern: "system *"}, `built-in default rule (pattern "system *")`},
		{timeoutResolution{source: timeoutSourceMCPConfig}, "mcp_server.idle_timeout"},
		{timeoutResolution{source: timeoutSourceMCPConfig, detail: "custom"}, "(custom)"},
		{timeoutResolution{source: timeoutSourceMetricsBaseline}, "automatic metrics baseline fallback"},
		{timeoutResolution{source: timeoutSourceMetricsBaseline, detail: "3x baseline"}, "3x baseline"},
		{timeoutResolution{source: timeoutSourceSystemCheckDynamic}, "system check dynamic calculation"},
		{timeoutResolution{source: timeoutSourceSystemCheckDynamic, detail: "volume"}, "system check dynamic calculation (volume)"},
		{timeoutResolution{source: timeoutSourceAggressiveRetention}, "aggressive retention-tolerance default"},
		{timeoutResolution{source: timeoutSourceSchedulerStopWait}, "scheduler stop --wait adjustment"},
		{timeoutResolution{source: timeoutSourceChildMaxCap}, "non-parent child-max cap"},
		{timeoutResolution{source: timeoutSourceChildMaxCap, detail: "parent"}, "non-parent child-max cap (parent)"},
		{timeoutResolution{source: timeoutSourceFallbackDefault}, "automatic default fallback"},
		{timeoutResolution{source: timeoutSourceFallbackDefault, detail: "default"}, "default)"},
	}
	for _, tc := range cases {
		if got := tc.resolution.sourceDescription(); !strings.Contains(got, tc.contains) {
			t.Errorf("source %q description = %q, want it to contain %q", tc.resolution.source, got, tc.contains)
		}
	}
}

func TestReleaseCoverageCommandTimeoutError(t *testing.T) {
	var nilErr *CommandTimeoutError
	if got := nilErr.Error(); got != "command timed out" {
		t.Errorf("nil error = %q", got)
	}
	err := &CommandTimeoutError{Message: "object list timed out", PartialState: "partial output"}
	if got := err.Error(); got != "object list timed out\npartial output" {
		t.Errorf("error with partial state = %q", got)
	}
	if got := (&CommandTimeoutError{Message: "timed out"}).Error(); got != "timed out" {
		t.Errorf("error without partial state = %q", got)
	}
	if err.ExitCode() != 124 {
		t.Errorf("exit code = %d", err.ExitCode())
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Error("timeout error should unwrap to context deadline exceeded")
	}
}

func TestReleaseCoverageResolveSystemCheckTimeout(t *testing.T) {
	hook := &TimeoutHook{}
	result := hook.resolveSystemCheckTimeout("system check", []string{"BLI-001", "BLI-002"}, time.Hour, 0)
	if result.source != timeoutSourceSystemCheckDynamic {
		t.Errorf("source = %q", result.source)
	}
	if result.duration <= 0 || result.duration > time.Hour {
		t.Errorf("duration = %v", result.duration)
	}
	if result.detail != "volume-scaled default" {
		t.Errorf("detail = %q", result.detail)
	}

	baseline := hook.resolveSystemCheckTimeout("system check --auto-fix", nil, time.Hour, time.Minute)
	if !strings.Contains(baseline.detail, "baseline=") {
		t.Errorf("baseline detail = %q", baseline.detail)
	}
	if baseline.duration < 2*time.Minute && baseline.duration < time.Hour {
		t.Errorf("auto-fix duration = %v, want at least 2m unless capped", baseline.duration)
	}

	capped := hook.resolveSystemCheckTimeout("system check", nil, time.Second, 0)
	if capped.duration != time.Second {
		t.Errorf("capped duration = %v, want 1s", capped.duration)
	}
}
