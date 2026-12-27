package cli

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func runTimeoutHookExpectingMsg(t *testing.T, args []string, fn func(context.Context) error, wants []string) {
	t.Helper()
	hook := NewTimeoutHook()
	hook.SetEnabled(true)

	ctx := pkgctx.NewSystemContext()
	err := hook.WrapCommandWithContext(ctx, "zqk", args, nil, fn)
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
	msg := err.Error()
	for _, want := range wants {
		if !strings.Contains(msg, want) {
			t.Errorf("timeout error missing %q:\n%s", want, msg)
		}
	}
}

func waitForDeadlineRelease(t *testing.T) func(context.Context) error {
	t.Helper()
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	return func(execCtx context.Context) error {
		<-release
		return execCtx.Err()
	}
}

func TestTimeoutHook_ErrorReportsSourceAndFixHint_ExplicitFlag(t *testing.T) {
	t.Chdir(t.TempDir())
	runTimeoutHookExpectingMsg(t, []string{"object", "list", "--timeout", "150ms"}, waitForDeadlineRelease(t), []string{
		"command timed out after 150ms",
		"source: --timeout flag",
		"fix:",
		"--timeout 1m30s",
		"command_timeouts.yaml",
		`"object list"`,
	})
}

func TestTimeoutHook_ErrorReportsSourceAndFixHint_EnvOverride(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("ZQK_PRECOMMIT_TIMEOUT", "1") // 1 second

	hook := NewTimeoutHook()
	hook.SetEnabled(true)

	// Verify parseTimeoutFlagWithSource attributes env override accurately.
	d, set, fromEnv := hook.parseTimeoutFlagWithSource(nil, []string{"object", "list"})
	if !set || !fromEnv || d != time.Second {
		t.Fatalf("parseTimeoutFlagWithSource = (%v, %v, %v), want (1s, true, true)", d, set, fromEnv)
	}

	res := hook.applyUserTimeoutOverrideWithResolution(
		timeoutResolution{duration: 5 * time.Minute, source: timeoutSourceFallbackDefault},
		d, set, fromEnv, "zqk object list",
	)
	if res.source != timeoutSourceExplicitEnv {
		t.Fatalf("source = %v, want %v", res.source, timeoutSourceExplicitEnv)
	}

	err := formatTimeoutError(res.duration, res, "zqk object list")
	msg := err.Error()
	for _, want := range []string{
		"command timed out after 1s",
		"source: ZQK_PRECOMMIT_TIMEOUT env var",
		"fix:",
		"--timeout 1m30s",
		`"object list"`,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("env timeout error missing %q:\n%s", want, msg)
		}
	}
}

func TestTimeoutHook_ErrorReportsSourceAndFixHint_ConfigRule(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	tmpDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll .zqk: %v", err)
	}
	cfgDir := filepath.Join(tmpDir, paths.ConfigDir)
	if err := fileutil.MkdirAll(cfgDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll config: %v", err)
	}
	yamlCfg := "rules:\n  - pattern: \"custom slowcmd\"\n    timeout: \"150ms\"\n"
	if err := fileutil.WriteFile(filepath.Join(cfgDir, paths.CommandTimeoutsConfigFile), []byte(yamlCfg), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	t.Setenv("ZQK_TEST_ROOT", tmpDir)

	runTimeoutHookExpectingMsg(t, []string{"custom", "slowcmd", "BLI-123"}, waitForDeadlineRelease(t), []string{
		"command timed out after 150ms",
		`command_timeouts.yaml rule (pattern "custom slowcmd")`,
		"fix:",
		"--timeout 1m30s",
		`rule matching "custom slowcmd"`,
	})
}

func TestTimeoutHook_ErrorReportsSourceAndFixHint_BuiltinAndFallbackAndChildCap(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	tmpDir := t.TempDir()
	t.Setenv("ZQK_TEST_ROOT", tmpDir)
	t.Chdir(tmpDir)

	hook := NewTimeoutHook()
	hook.SetEnabled(true)
	hook.SetMaxTimeout(30 * time.Minute)

	// 1. Built-in default rule attribution (no config/command_timeouts.yaml in tmpDir)
	builtinRes := hook.resolveTimeoutForCommand("zqk object promote <arg>", []string{"object", "promote", "BLI-1"})
	if builtinRes.source != timeoutSourceBuiltinRule || builtinRes.rulePattern != "object promote" {
		t.Fatalf("builtinRes = %+v, want builtin_rule pattern 'object promote'", builtinRes)
	}
	builtinErr := formatTimeoutError(builtinRes.duration, builtinRes, "zqk object promote <arg>")
	if !strings.Contains(builtinErr.Error(), `built-in default rule (pattern "object promote")`) {
		t.Errorf("expected builtin rule attribution, got: %v", builtinErr)
	}
	if !strings.Contains(builtinErr.Error(), `pattern "object promote"`) || !strings.Contains(builtinErr.Error(), "command_timeouts.yaml") {
		t.Errorf("expected actionable rule fix hint, got: %v", builtinErr)
	}

	// 2. Fallback automatic default attribution (no config, no builtin, no metrics)
	fallbackRes := hook.resolveTimeoutForCommand("zqk unknown subcmd", []string{"unknown", "subcmd"})
	if fallbackRes.source != timeoutSourceFallbackDefault {
		t.Fatalf("fallbackRes.source = %v, want %v", fallbackRes.source, timeoutSourceFallbackDefault)
	}
	fallbackErr := formatTimeoutError(fallbackRes.duration, fallbackRes, "zqk unknown subcmd")
	for _, want := range []string{
		"source: automatic default fallback (no matching rule in config/command_timeouts.yaml)",
		`add a rule matching "unknown subcmd" in config/command_timeouts.yaml`,
	} {
		if !strings.Contains(fallbackErr.Error(), want) {
			t.Errorf("fallback error missing %q:\n%s", want, fallbackErr)
		}
	}

	// 3. Metrics baseline attribution
	metricsHook := &TimeoutHook{
		enabled:    true,
		maxTimeout: 5 * time.Minute,
		metricsStore: &stubTimeoutMetricsStore{
			metrics: map[string]*CommandMetrics{
				"zqk unknown subcmd": {BaselineDuration: 5 * time.Second},
			},
		},
	}
	metricsRes := metricsHook.resolveTimeoutForCommand("zqk unknown subcmd", nil)
	if metricsRes.source != timeoutSourceMetricsBaseline {
		t.Fatalf("metricsRes.source = %v, want %v", metricsRes.source, timeoutSourceMetricsBaseline)
	}
	metricsErr := formatTimeoutError(metricsRes.duration, metricsRes, "zqk unknown subcmd")
	if !strings.Contains(metricsErr.Error(), "source: automatic metrics baseline fallback") {
		t.Errorf("expected metrics baseline attribution, got: %v", metricsErr)
	}

	// 4. Child-max cap attribution & CommandTimeoutError contract (exit code 124 + DeadlineExceeded)
	cappedRes := timeoutResolution{
		duration:    2 * time.Minute,
		source:      timeoutSourceChildMaxCap,
		rulePattern: "object bulk delete",
		detail:      "capped from 5m0s via command_timeouts.yaml rule (pattern \"object bulk delete\")",
	}
	cappedErr := formatTimeoutError(cappedRes.duration, cappedRes, "zqk object bulk delete <arg>")
	if !errors.Is(cappedErr, context.DeadlineExceeded) {
		t.Errorf("expected CommandTimeoutError to unwrap to context.DeadlineExceeded")
	}
	var exitCoder interface{ ExitCode() int }
	if !errors.As(cappedErr, &exitCoder) || exitCoder.ExitCode() != 124 {
		t.Errorf("expected CommandTimeoutError.ExitCode() == 124, got %v", cappedErr)
	}
	for _, want := range []string{
		"command timed out after 2m0s",
		"child-max cap",
		"child_max_timeout_exempt",
		`pattern "object bulk delete"`,
	} {
		if !strings.Contains(cappedErr.Error(), want) {
			t.Errorf("child-max cap error missing %q:\n%s", want, cappedErr)
		}
	}
}

func TestTimeoutHook_ShortWriteDefaults_ShippedAndBuiltin(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	emptyRoot := t.TempDir()
	t.Setenv("ZQK_TEST_ROOT", emptyRoot)

	// 1. Built-in defaults when config/command_timeouts.yaml is absent
	builtinHook := NewTimeoutHook()
	builtinHook.SetEnabled(true)
	builtinHook.SetMaxTimeout(24 * time.Hour)

	expected := []struct {
		args        []string
		minTimeout  time.Duration
		minIdle     time.Duration
		wantExempt  bool
		wantPattern string
	}{
		{args: []string{"object", "create", "backlog_item"}, minTimeout: 60 * time.Second, minIdle: 60 * time.Second, wantExempt: false, wantPattern: "object create"},
		{args: []string{"object", "update", "BLI-1"}, minTimeout: 2 * time.Minute, minIdle: 5 * time.Minute, wantExempt: false, wantPattern: "object update"},
		{args: []string{"object", "promote", "BLI-1"}, minTimeout: 5 * time.Minute, minIdle: 5 * time.Minute, wantExempt: true, wantPattern: "object promote"},
		{args: []string{"object", "ref", "add", "BLI-1", "REQ-1"}, minTimeout: 5 * time.Minute, minIdle: 5 * time.Minute, wantExempt: true, wantPattern: "object ref"},
		{args: []string{"test", "dashboard", "--check-dod"}, minTimeout: 4 * time.Hour, minIdle: 1 * time.Hour, wantExempt: true, wantPattern: "test dashboard"},
	}

	for _, tc := range expected {
		norm := builtinHook.normalizeCommand("zqk", tc.args)
		res := builtinHook.resolveTimeoutForCommand(norm, tc.args)
		if res.duration < tc.minTimeout {
			t.Errorf("builtin timeout(%v) = %v, want >= %v", tc.args, res.duration, tc.minTimeout)
		}
		if res.rulePattern != tc.wantPattern {
			t.Errorf("builtin rulePattern(%v) = %q, want %q", tc.args, res.rulePattern, tc.wantPattern)
		}
		idle := builtinHook.getIdleShutdownDuration(norm, 10*time.Second)
		if idle < tc.minIdle {
			t.Errorf("builtin idle(%v) = %v, want >= %v", tc.args, idle, tc.minIdle)
		}
		if gotExempt := builtinHook.isChildMaxTimeoutExempt(norm, false); gotExempt != tc.wantExempt {
			t.Errorf("builtin childMaxTimeoutExempt(%v, false) = %v, want %v", tc.args, gotExempt, tc.wantExempt)
		}
	}
	if !builtinHook.isChildMaxTimeoutExempt("zqk object update <arg>", true) {
		t.Error("expected builtin 'object update' with explicit --timeout to be exempt from child-max cap")
	}

	// 2. Shipped config/command_timeouts.yaml rules match >= expected durations
	cfg := loadShippedCommandTimeouts(t)
	for _, tc := range expected {
		norm := builtinHook.normalizeCommand("zqk", tc.args)
		rule := findMatchingRule(norm, &cfg)
		if rule == nil {
			t.Fatalf("shipped config/command_timeouts.yaml missing rule for %q", norm)
		}
		to := parseRuleDuration(t, "timeout", rule.Pattern, rule.Timeout)
		if to < tc.minTimeout {
			t.Errorf("shipped rule %q timeout = %v, want >= %v", rule.Pattern, to, tc.minTimeout)
		}
		idle := parseRuleDuration(t, "idle_shutdown_duration", rule.Pattern, rule.IdleShutdownDuration)
		if idle < tc.minIdle {
			t.Errorf("shipped rule %q idle_shutdown_duration = %v, want >= %v", rule.Pattern, idle, tc.minIdle)
		}
	}

	// Confirm IsParentZqk check compiles and works alongside helper tests.
	if process.IsParentZqk() {
		t.Log("running under parent CLI process")
	}
}

func TestTimeoutHook_CapturesCooperativePartialStateOnTimeout(t *testing.T) {
	t.Chdir(t.TempDir())
	runTimeoutHookExpectingMsg(t, []string{"object", "promote", "GOAL-1", "GOAL-2", "--timeout", "150ms"}, func(execCtx context.Context) error {
		<-execCtx.Done()
		return errors.New("promotion completed with errors:\nGOAL-2: skipped due to context timeout (current status: originated)\nfinal object states:\n  - GOAL-1: proposed\n  - GOAL-2: originated")
	}, []string{
		"command timed out after 150ms",
		"final object states:",
		"GOAL-1: proposed",
		"GOAL-2: originated",
	})
}

func TestTimeoutHookDiagnostics_ASTAuditorZeroHighMediumViolations(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
	files := []string{
		filepath.Join(repoRoot, "pkg", "cli", "timeout_hook_execution.go"),
		filepath.Join(repoRoot, "pkg", "cli", "timeout_hook_timeout_calculation.go"),
		filepath.Join(repoRoot, "pkg", "cli", "timeout_hook_diagnostics_gh3005_test.go"),
		filepath.Join(repoRoot, "pkg", "cli", "timeout_hook_agent_boot_3575_test.go"),
	}

	auditor := qa.NewASTAuditor()
	for _, f := range files {
		violations, err := auditor.AuditFile(f)
		if err != nil {
			t.Fatalf("AuditFile(%s): %v", f, err)
		}
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", f, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
