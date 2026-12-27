package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// loadShippedCommandTimeouts reads the repo's config/command_timeouts.yaml, which is the default
// consulted when a project has no config/command_timeouts.yaml of its own.
func loadShippedCommandTimeouts(t *testing.T) commandTimeoutsConfig {
	t.Helper()
	path := filepath.Join("..", "..", "config", paths.CommandTimeoutsConfigFile)
	raw, err := fileutil.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var cfg commandTimeoutsConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	if len(cfg.Rules) == 0 {
		t.Fatalf("%s declared no rules", path)
	}
	return cfg
}

func parseRuleDuration(t *testing.T, field, pattern, value string) time.Duration {
	t.Helper()
	if value == "" {
		return 0
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		t.Fatalf("rule %q has unparseable %s %q: %v", pattern, field, value, err)
	}
	return d
}

// TestCommandTimeouts_generalFallbackIsNotStricterThanTheSpecificRuleItCatches pins the
// consequence of first-match-wins substring matching: when a specific pattern is followed by a
// general one that is a substring of it, the general rule is the fallback for every invocation of
// the same command that happens not to spell the specific flag. If that fallback is *stricter*,
// then work of identical cost is killed sooner purely because of how the request was written.
//
// This is not hypothetical. A specific flag rule that is looser than its general fallback
// kills identical-cost work sooner when the flag is omitted.
//
// A pattern cannot count packages, so it cannot tell a large scan from a small one. The only
// sound rule is that the fallback may not be tighter than the specific case it shadows.
func TestCommandTimeouts_generalFallbackIsNotStricterThanTheSpecificRuleItCatches(t *testing.T) {
	cfg := loadShippedCommandTimeouts(t)

	for i, specific := range cfg.Rules {
		for _, general := range cfg.Rules[i+1:] {
			// Only compare rules for the same command family, where the later pattern is a
			// strict generalization of the earlier one and thus shadows it as the fallback.
			if general.Pattern == specific.Pattern || !strings.Contains(specific.Pattern, general.Pattern) {
				continue
			}

			specificTimeout := parseRuleDuration(t, "timeout", specific.Pattern, specific.Timeout)
			generalTimeout := parseRuleDuration(t, "timeout", general.Pattern, general.Timeout)
			if generalTimeout < specificTimeout {
				t.Errorf("fallback %q allows %v but the specific %q it shadows allows %v; "+
					"an invocation doing the same work is killed sooner for omitting a flag",
					general.Pattern, generalTimeout, specific.Pattern, specificTimeout)
			}

			if specific.ChildMaxTimeoutExempt && !general.ChildMaxTimeoutExempt {
				t.Errorf("specific %q is exempt from the child-max-timeout cap but fallback %q is not; "+
					"the cap would apply to the same work when invoked without that flag",
					specific.Pattern, general.Pattern)
			}

			specificIdle := parseRuleDuration(t, "idle_shutdown_duration", specific.Pattern, specific.IdleShutdownDuration)
			generalIdle := parseRuleDuration(t, "idle_shutdown_duration", general.Pattern, general.IdleShutdownDuration)
			if generalIdle < specificIdle {
				t.Errorf("specific %q gets a %v idle window but fallback %q gets %v; "+
					"the same bulk writes would trip the idle watchdog when invoked without that flag",
					specific.Pattern, specificIdle, general.Pattern, generalIdle)
			}
		}
	}
}

// TestCommandTimeouts_scanTestsRulesAgreeOnScale anchors the specific case above so the
// regression that motivated the invariant stays named even if the rules are reorganized.
func TestCommandTimeouts_testRunRulesAgreeOnScale(t *testing.T) {
	cfg := loadShippedCommandTimeouts(t)

	var found []commandTimeoutRule
	for _, r := range cfg.Rules {
		if strings.Contains(r.Pattern, "test run") {
			found = append(found, r)
		}
	}
	if len(found) == 0 {
		t.Fatal("no test run timeout rule found; test run would fall back to default_max")
	}

	want := found[0]
	for _, got := range found[1:] {
		if got.Timeout != want.Timeout {
			t.Errorf("test run rules disagree on timeout: %q=%s vs %q=%s (same family must agree on scale)",
				want.Pattern, want.Timeout, got.Pattern, got.Timeout)
		}
		if got.ChildMaxTimeoutExempt != want.ChildMaxTimeoutExempt {
			t.Errorf("test run rules disagree on child_max_timeout_exempt: %q=%v vs %q=%v",
				want.Pattern, want.ChildMaxTimeoutExempt, got.Pattern, got.ChildMaxTimeoutExempt)
		}
		if got.IdleShutdownDuration != want.IdleShutdownDuration {
			t.Errorf("test run rules disagree on idle_shutdown_duration: %q=%s vs %q=%s",
				want.Pattern, want.IdleShutdownDuration, got.Pattern, got.IdleShutdownDuration)
		}
	}
}

func TestCommandTimeouts_agentSwarmRulesAgreeOnScale(t *testing.T) {
	cfg := loadShippedCommandTimeouts(t)

	swarmPatterns := []string{"agent orchestrate", "agent sync-loop", "agent execute"}
	for _, pat := range swarmPatterns {
		rule := findMatchingRule(pat, &cfg)
		if rule == nil {
			t.Fatalf("no timeout rule found for swarm command pattern %q", pat)
		}
		to := parseRuleDuration(t, "timeout", pat, rule.Timeout)
		if to < 4*time.Hour {
			t.Errorf("swarm command pattern %q has timeout %v, want >= 4h", pat, to)
		}
		idle := parseRuleDuration(t, "idle_shutdown_duration", pat, rule.IdleShutdownDuration)
		if pat == "agent execute" {
			if idle > 10*time.Minute {
				t.Errorf("swarm command pattern %q must fail fast on idle, got %v, want <= 10m", pat, idle)
			}
		} else {
			if idle < 4*time.Hour {
				t.Errorf("swarm command pattern %q has idle_shutdown_duration %v, want >= 4h", pat, idle)
			}
		}
		if !rule.ChildMaxTimeoutExempt {
			t.Errorf("swarm command pattern %q must have child_max_timeout_exempt=true", pat)
		}
	}
}

func TestCommandTimeouts_ambientDaemonMatchesEstablishedDaemonPattern(t *testing.T) {
	cfg := loadShippedCommandTimeouts(t)

	rule := findMatchingRule("ambient daemon", &cfg)
	if rule == nil {
		t.Fatal("no timeout rule found for 'ambient daemon'")
	}
	to := parseRuleDuration(t, "timeout", "ambient daemon", rule.Timeout)
	if to < 4*time.Hour {
		t.Errorf("ambient daemon has timeout %v, want >= 4h", to)
	}
	idle := parseRuleDuration(t, "idle_shutdown_duration", "ambient daemon", rule.IdleShutdownDuration)
	if idle != 15*time.Minute {
		t.Errorf("ambient daemon has idle_shutdown_duration %v, want 15m", idle)
	}
	if !rule.ChildMaxTimeoutExempt {
		t.Errorf("ambient daemon must have child_max_timeout_exempt=true")
	}
}

func TestCommandTimeouts_grepRulesAllowLargeRepoStatsAndReindex(t *testing.T) {
	cfg := loadShippedCommandTimeouts(t)

	for _, pat := range []string{"zgrep", "grep"} {
		rule := findMatchingRule("zqk "+pat+" --stats", &cfg)
		if rule == nil {
			t.Fatalf("no timeout rule found for %q", pat)
		}
		to := parseRuleDuration(t, "timeout", pat, rule.Timeout)
		if to < 2*time.Minute {
			t.Errorf("%q has timeout %v, want >= 2m for large-repo --stats/--reindex", pat, to)
		}
		idle := parseRuleDuration(t, "idle_shutdown_duration", pat, rule.IdleShutdownDuration)
		if idle < 2*time.Minute {
			t.Errorf("%q has idle_shutdown_duration %v, want >= 2m", pat, idle)
		}
	}
}

func TestCommandTimeouts_daemonTopAllowsMultiSamplePolling(t *testing.T) {
	cfg := loadShippedCommandTimeouts(t)

	rule := findMatchingRule("zqk daemon top --count 10 --interval 2s", &cfg)
	if rule == nil {
		t.Fatal("no timeout rule found for 'daemon top'")
	}
	to := parseRuleDuration(t, "timeout", "daemon top", rule.Timeout)
	if to < 5*time.Minute {
		t.Errorf("daemon top has timeout %v, want >= 5m for multi-sample polling", to)
	}
	idle := parseRuleDuration(t, "idle_shutdown_duration", "daemon top", rule.IdleShutdownDuration)
	if idle < 2*time.Minute {
		t.Errorf("daemon top has idle_shutdown_duration %v, want >= 2m", idle)
	}
}

func TestCommandTimeouts_evalScrutinyAndReleasePreflight(t *testing.T) {
	cfg := loadShippedCommandTimeouts(t)

	for _, cmd := range []string{
		"zqk eval llm-scrutiny -f yaml",
		"zqk ci release-preflight --version v0.11.11 --check-all",
	} {
		rule := findMatchingRule(cmd, &cfg)
		if rule == nil {
			t.Fatalf("no timeout rule found for %q", cmd)
		}
		to := parseRuleDuration(t, "timeout", cmd, rule.Timeout)
		if to < 3*time.Minute {
			t.Errorf("%q has timeout %v, want >= 3m", cmd, to)
		}
		idle := parseRuleDuration(t, "idle_shutdown_duration", cmd, rule.IdleShutdownDuration)
		if idle < 2*time.Minute {
			t.Errorf("%q has idle_shutdown_duration %v, want >= 2m", cmd, idle)
		}
	}
}

func TestCommandTimeouts_systemAlignAllowsGraphScan(t *testing.T) {
	cfg := loadShippedCommandTimeouts(t)

	for _, cmd := range []string{
		"zqk system align --format json -o .zqk/state/ambient/align-latest.json",
		"zqk system doctor --fix",
		"zqk mcp doctor -f yaml",
	} {
		rule := findMatchingRule(cmd, &cfg)
		if rule == nil {
			t.Fatalf("no timeout rule found for %q", cmd)
		}
		to := parseRuleDuration(t, "timeout", cmd, rule.Timeout)
		if to < 2*time.Minute {
			t.Errorf("%q has timeout %v, want >= 2m", cmd, to)
		}
		idle := parseRuleDuration(t, "idle_shutdown_duration", cmd, rule.IdleShutdownDuration)
		if idle < 2*time.Minute {
			t.Errorf("%q has idle_shutdown_duration %v, want >= 2m", cmd, idle)
		}
	}
}

func TestCommandTimeouts_diskMaintenanceOutlivesCacheWalks(t *testing.T) {
	cfg := loadShippedCommandTimeouts(t)

	for _, cmd := range []string{
		"zqk system disk-maintenance --dry-run --ignore-threshold",
		"zqk system disk-maintenance --only worktrees -f json",
	} {
		rule := findMatchingRule(cmd, &cfg)
		if rule == nil {
			t.Fatalf("no timeout rule found for %q", cmd)
		}
		if to := parseRuleDuration(t, "timeout", cmd, rule.Timeout); to < 10*time.Minute {
			t.Errorf("%q has timeout %v, want >= 10m", cmd, to)
		}
		if idle := parseRuleDuration(t, "idle_shutdown_duration", cmd, rule.IdleShutdownDuration); idle < 10*time.Minute {
			t.Errorf("%q has idle_shutdown_duration %v, want >= 10m", cmd, idle)
		}
		if !rule.ChildMaxTimeoutExempt {
			t.Errorf("%q must be exempt from the non-zqk parent child max timeout", cmd)
		}
	}
}

func writeShippedCommandTimeoutsProject(t *testing.T) string {
	t.Helper()
	shippedRaw, err := fileutil.ReadFile(filepath.Join("..", "..", "config", paths.CommandTimeoutsConfigFile))
	if err != nil {
		t.Fatalf("read shipped command_timeouts.yaml: %v", err)
	}
	tmpRoot := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(tmpRoot, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir .zqk: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(tmpRoot, paths.ConfigDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir config: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(tmpRoot, paths.ConfigDir, paths.CommandTimeoutsConfigFile), shippedRaw, paths.FilePerm644); err != nil {
		t.Fatalf("write command_timeouts.yaml: %v", err)
	}
	return tmpRoot
}

func newShippedCommandTimeoutsHook(t *testing.T, projectRoot string) *TimeoutHook {
	t.Helper()
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", projectRoot)
	hook := NewTimeoutHook()
	hook.SetEnabled(true)
	hook.SetMaxTimeout(30 * time.Minute)
	return hook
}

func TestCommandTimeouts_planPruneHonorsExplicitTimeoutExemption(t *testing.T) {
	cfg := loadShippedCommandTimeouts(t)

	const cmd = "zqk plan prune --base origin/main"
	rule := findMatchingRule(cmd, &cfg)
	if rule == nil {
		t.Fatalf("no timeout rule found for %q in config/command_timeouts.yaml", cmd)
	}
	if rule.Pattern != "plan prune" {
		t.Errorf("matched pattern = %q, want %q", rule.Pattern, "plan prune")
	}
	to := parseRuleDuration(t, "timeout", rule.Pattern, rule.Timeout)
	if to < 5*time.Minute {
		t.Errorf("plan prune timeout = %v, want >= 5m", to)
	}
	idle := parseRuleDuration(t, "idle_shutdown_duration", rule.Pattern, rule.IdleShutdownDuration)
	if idle < 5*time.Minute {
		t.Errorf("plan prune idle_shutdown_duration = %v, want >= 5m", idle)
	}
	if !rule.ChildMaxTimeoutExemptIfExplicit {
		t.Errorf("plan prune rule must set child_max_timeout_exempt_if_explicit=true")
	}

	// Verify TimeoutHook enforces child_max_timeout_exempt_if_explicit for both
	// shipped config/command_timeouts.yaml and built-in fallback (consumer repos).
	tmpWithCfg := writeShippedCommandTimeoutsProject(t)
	hook := newShippedCommandTimeoutsHook(t, tmpWithCfg)
	norm := hook.normalizeCommand("zqk", []string{"plan", "prune", "--base", "origin/main"})

	if hook.isChildMaxTimeoutExempt(norm, false) {
		t.Errorf("isChildMaxTimeoutExempt(%q, false) = true, want false when --timeout is not explicit", norm)
	}
	if !hook.isChildMaxTimeoutExempt(norm, true) {
		t.Errorf("isChildMaxTimeoutExempt(%q, true) = false, want true when --timeout is explicit", norm)
	}

	// Built-in fallback (no config/command_timeouts.yaml present).
	t.Setenv("ZQK_TEST_ROOT", t.TempDir())
	if hook.isChildMaxTimeoutExempt(norm, false) {
		t.Errorf("builtin isChildMaxTimeoutExempt(%q, false) = true, want false", norm)
	}
	if !hook.isChildMaxTimeoutExempt(norm, true) {
		t.Errorf("builtin isChildMaxTimeoutExempt(%q, true) = false, want true", norm)
	}
}

func TestCommandTimeouts_objectReadCommandsHaveExplicit60sBudgets(t *testing.T) {
	cfg := loadShippedCommandTimeouts(t)

	cases := []struct {
		pattern string
		args    []string
	}{
		{pattern: "object get", args: []string{"object", "get", "BLI-123", "--format", "json"}},
		{pattern: "object show", args: []string{"object", "show", "BLI-123", "--format", "json"}},
		{pattern: "object list", args: []string{"object", "list", "backlog_item", "--limit", "50"}},
	}

	// Static floor: shipped config/command_timeouts.yaml defines explicit >=60s rules.
	for _, tc := range cases {
		sample := "zqk " + strings.Join(tc.args, " ")
		rule := findMatchingRule(sample, &cfg)
		if rule == nil {
			t.Fatalf("no timeout rule found for %q in config/command_timeouts.yaml", sample)
		}
		if rule.Pattern != tc.pattern {
			t.Errorf("matched pattern for %q = %q, want %q", sample, rule.Pattern, tc.pattern)
		}
		if to := parseRuleDuration(t, "timeout", rule.Pattern, rule.Timeout); to < 60*time.Second {
			t.Errorf("rule %q timeout = %v, want >= 60s", rule.Pattern, to)
		}
		if idle := parseRuleDuration(t, "idle_shutdown_duration", rule.Pattern, rule.IdleShutdownDuration); idle < 60*time.Second {
			t.Errorf("rule %q idle_shutdown_duration = %v, want >= 60s", rule.Pattern, idle)
		}
	}

	// Operational proof: fast metrics baseline does not clamp object read commands to the 10s floor.
	tmpRoot := writeShippedCommandTimeoutsProject(t)
	hook := newShippedCommandTimeoutsHook(t, tmpRoot)
	metricsMap := make(map[string]*CommandMetrics, len(cases))
	for _, tc := range cases {
		norm := hook.normalizeCommand("zqk", tc.args)
		metricsMap[norm] = &CommandMetrics{BaselineDuration: 100 * time.Millisecond}
	}
	hook.SetMetricsStore(&stubTimeoutMetricsStore{metrics: metricsMap})

	for _, tc := range cases {
		norm := hook.normalizeCommand("zqk", tc.args)
		res := hook.resolveTimeoutForCommand(norm, tc.args)
		if res.source != timeoutSourceConfigRule {
			t.Errorf("resolveTimeoutForCommand(%q).source = %v, want %v", norm, res.source, timeoutSourceConfigRule)
		}
		if res.rulePattern != tc.pattern {
			t.Errorf("resolveTimeoutForCommand(%q).rulePattern = %q, want %q", norm, res.rulePattern, tc.pattern)
		}
		if res.duration < 60*time.Second {
			t.Errorf("resolveTimeoutForCommand(%q).duration = %v, want >= 60s", norm, res.duration)
		}
		if idle := hook.getIdleShutdownDuration(norm, 10*time.Second); idle < 60*time.Second {
			t.Errorf("getIdleShutdownDuration(%q) = %v, want >= 60s", norm, idle)
		}
	}

	// Negative boundary: unrelated object subcommand does not match read timeout rules.
	if rule := findMatchingRule("zqk object nonexistent-subcmd", &cfg); rule != nil {
		t.Errorf("unexpected rule %q matched unrelated command", rule.Pattern)
	}
}
