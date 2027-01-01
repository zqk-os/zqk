package cli

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"

	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/stampmemo"
)

type builtinCommandTimeoutRule struct {
	fragment                        string
	timeout                         time.Duration
	idleShutdown                    time.Duration
	childMaxTimeoutExempt           bool
	childMaxTimeoutExemptIfExplicit bool
}

const (
	// agentExecuteCommandFragment identifies native LLM execution invocations so they
	// never fall back to the 10s idle watchdog, 2m child cap, or short metrics baseline
	// when config/command_timeouts.yaml is absent in a consumer repository.
	agentExecuteCommandFragment     = "agent execute"
	agentExecuteDefaultTimeout      = 4 * time.Hour
	agentExecuteDefaultIdleShutdown = 5 * time.Minute

	// agentLaunchCommandFragment identifies `zqk agent launch` open-source model
	// harness runs; local models can think for minutes between tool calls, so the
	// idle window is wider than agent execute's.
	agentLaunchCommandFragment     = "agent launch"
	agentLaunchDefaultTimeout      = 4 * time.Hour
	agentLaunchDefaultIdleShutdown = 30 * time.Minute

	// agentCapWaitCommandFragment identifies `zqk agent cap wait` invocations so they
	// never fall back to the 10s idle watchdog, 2m child cap, or short metrics baseline
	// when config/command_timeouts.yaml is absent in a consumer repository.
	agentCapWaitCommandFragment     = "agent cap wait"
	agentCapWaitDefaultTimeout      = 4 * time.Hour
	agentCapWaitDefaultIdleShutdown = 4 * time.Hour

	// opsLevelUpCommandFragment identifies `zqk ops level-up` invocations so they
	// never fall back to the 10s idle watchdog or 2m child cap in consumer repos
	// without config/command_timeouts.yaml while waiting on an LLM critique.
	opsLevelUpCommandFragment     = "ops level-up"
	opsLevelUpDefaultTimeout      = 30 * time.Minute
	opsLevelUpDefaultIdleShutdown = 30 * time.Minute

	// schedulerWaitCommandFragment identifies `zqk scheduler wait` invocations so
	// they never fall back to the 10s idle watchdog or 2m child cap in fresh consumer
	// repos without config/command_timeouts.yaml, allowing the 5m default wait timeout.
	schedulerWaitCommandFragment     = "scheduler wait"
	schedulerWaitDefaultTimeout      = 10 * time.Minute
	schedulerWaitDefaultIdleShutdown = 10 * time.Minute

	// systemResourceHygieneCommandFragment identifies `zqk system resource-hygiene`
	// invocations (including hourly SCH-resource-hygiene sweeps over ~44k+ files) so they
	// never fall back to the ~10-11s metrics baseline clamp or 10s idle watchdog.
	systemResourceHygieneCommandFragment     = "system resource-hygiene"
	systemResourceHygieneDefaultTimeout      = 3 * time.Minute
	systemResourceHygieneDefaultIdleShutdown = 3 * time.Minute

	// feedServeCommandFragment identifies `zqk feed serve` (and alias `zqk agent feed serve`)
	// invocations so they never fall back to the 10s idle watchdog or 2m childMaxTimeout cap.
	feedServeCommandFragment      = "feed serve"
	agentFeedServeCommandFragment = "agent feed serve"
	feedServeDefaultTimeout       = 4 * time.Hour
	feedServeDefaultIdleShutdown  = 4 * time.Hour

	// feedWatchCommandFragment identifies `zqk feed watch` (and alias `zqk agent feed watch`)
	// invocations so explicit --timeout values bypass the 2m childMaxTimeout cap (#3808).
	feedWatchCommandFragment      = "feed watch"
	agentFeedWatchCommandFragment = "agent feed watch"
	feedWatchDefaultTimeout       = 4 * time.Hour
	feedWatchDefaultIdleShutdown  = 4 * time.Hour
	feedWatchOuterTailSlack       = 5 * time.Second

	// feedSteer/feedWake fragments allow explicit --timeout past the 2m childMaxTimeout cap
	// when waiting on peer acks (#3808).
	feedSteerCommandFragment        = "feed steer"
	agentFeedSteerCommandFragment   = "agent feed steer"
	feedWakeCommandFragment         = "feed wake"
	agentFeedWakeCommandFragment    = "agent feed wake"
	feedPeerWaitDefaultTimeout      = 2 * time.Minute
	feedPeerWaitDefaultIdleShutdown = 2 * time.Minute

	// agentBootCommandFragment and goCommandFragment identify `zqk agent boot` and its
	// top-level alias `zqk go`. Boot composes whats-next, feed correspondence, and skill
	// seal verification without emitting output, so under host load the 10s idle watchdog
	// cancelled it mid-verification ("skill seal verification failed ... context canceled", #3575).
	agentBootCommandFragment     = "agent boot"
	goCommandFragment            = "go"
	agentBootDefaultTimeout      = 5 * time.Minute
	agentBootDefaultIdleShutdown = 5 * time.Minute

	// agentPrepareContextCommandFragment identifies `zqk agent prepare-context`, which runs the
	// same skill seal verification as boot and needs the same idle window (#3575).
	agentPrepareContextCommandFragment     = "agent prepare-context"
	agentPrepareContextDefaultTimeout      = 2 * time.Minute
	agentPrepareContextDefaultIdleShutdown = 2 * time.Minute

	// Stock autofix commands (`zqk system auto-fix-process-pending`, `zqk system auto-fix-batch`)
	// must never fall back to the 3x-baseline metrics timeout or 2m childMaxTimeout cap
	// when config/command_timeouts.yaml is absent or on busy hosts (#3707).
	systemAutoFixProcessPendingFragment = "system auto-fix-process-pending"
	systemAutoFixBatchFragment          = "system auto-fix-batch"
	autofixMetricsBaselineMinFloor      = 10 * time.Minute

	// evalHarnessCommandFragment identifies `zqk eval harness`, where --timeout bounds each
	// individual arm (default 5m) rather than the entire multi-arm evaluation pass (#3785).
	evalHarnessCommandFragment     = "eval harness"
	evalHarnessDefaultTimeout      = 4 * time.Hour
	evalHarnessDefaultIdleShutdown = 4 * time.Hour
)

// builtinCommandTimeoutRules provides compiled-in fallback rules for long-running
// and LLM-waiting commands when config/command_timeouts.yaml is absent in consumer repos.
var builtinCommandTimeoutRules = []builtinCommandTimeoutRule{
	{
		fragment:              agentExecuteCommandFragment,
		timeout:               agentExecuteDefaultTimeout,
		idleShutdown:          agentExecuteDefaultIdleShutdown,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              agentLaunchCommandFragment,
		timeout:               agentLaunchDefaultTimeout,
		idleShutdown:          agentLaunchDefaultIdleShutdown,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              agentCapWaitCommandFragment,
		timeout:               agentCapWaitDefaultTimeout,
		idleShutdown:          agentCapWaitDefaultIdleShutdown,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              opsLevelUpCommandFragment,
		timeout:               opsLevelUpDefaultTimeout,
		idleShutdown:          opsLevelUpDefaultIdleShutdown,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              "observer populate",
		timeout:               30 * time.Minute,
		idleShutdown:          30 * time.Minute,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              "eval llm-scrutiny",
		timeout:               3 * time.Minute,
		idleShutdown:          2 * time.Minute,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              evalHarnessCommandFragment,
		timeout:               evalHarnessDefaultTimeout,
		idleShutdown:          evalHarnessDefaultIdleShutdown,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              "marketing swarm generate",
		timeout:               15 * time.Minute,
		idleShutdown:          15 * time.Minute,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              schedulerWaitCommandFragment,
		timeout:               schedulerWaitDefaultTimeout,
		idleShutdown:          schedulerWaitDefaultIdleShutdown,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              systemResourceHygieneCommandFragment,
		timeout:               systemResourceHygieneDefaultTimeout,
		idleShutdown:          systemResourceHygieneDefaultIdleShutdown,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              "object create",
		timeout:               60 * time.Second,
		idleShutdown:          60 * time.Second,
		childMaxTimeoutExempt: false,
	},
	{
		fragment:                        "object update",
		timeout:                         2 * time.Minute,
		idleShutdown:                    5 * time.Minute,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:                        "object promote",
		timeout:                         5 * time.Minute,
		idleShutdown:                    5 * time.Minute,
		childMaxTimeoutExempt:           true,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:                        "object ref",
		timeout:                         5 * time.Minute,
		idleShutdown:                    5 * time.Minute,
		childMaxTimeoutExempt:           true,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:                        "plan prune",
		timeout:                         5 * time.Minute,
		idleShutdown:                    5 * time.Minute,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:              "test dashboard",
		timeout:               4 * time.Hour,
		idleShutdown:          1 * time.Hour,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:                        feedServeCommandFragment,
		timeout:                         feedServeDefaultTimeout,
		idleShutdown:                    feedServeDefaultIdleShutdown,
		childMaxTimeoutExempt:           true,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:                        agentFeedServeCommandFragment,
		timeout:                         feedServeDefaultTimeout,
		idleShutdown:                    feedServeDefaultIdleShutdown,
		childMaxTimeoutExempt:           true,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:                        agentFeedWatchCommandFragment,
		timeout:                         feedWatchDefaultTimeout,
		idleShutdown:                    feedWatchDefaultIdleShutdown,
		childMaxTimeoutExempt:           true,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:                        feedWatchCommandFragment,
		timeout:                         feedWatchDefaultTimeout,
		idleShutdown:                    feedWatchDefaultIdleShutdown,
		childMaxTimeoutExempt:           true,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:                        agentFeedSteerCommandFragment,
		timeout:                         feedPeerWaitDefaultTimeout,
		idleShutdown:                    feedPeerWaitDefaultIdleShutdown,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:                        feedSteerCommandFragment,
		timeout:                         feedPeerWaitDefaultTimeout,
		idleShutdown:                    feedPeerWaitDefaultIdleShutdown,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:                        agentFeedWakeCommandFragment,
		timeout:                         feedPeerWaitDefaultTimeout,
		idleShutdown:                    feedPeerWaitDefaultIdleShutdown,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:                        feedWakeCommandFragment,
		timeout:                         feedPeerWaitDefaultTimeout,
		idleShutdown:                    feedPeerWaitDefaultIdleShutdown,
		childMaxTimeoutExemptIfExplicit: true,
	},
	{
		fragment:              agentBootCommandFragment,
		timeout:               agentBootDefaultTimeout,
		idleShutdown:          agentBootDefaultIdleShutdown,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              goCommandFragment,
		timeout:               agentBootDefaultTimeout,
		idleShutdown:          agentBootDefaultIdleShutdown,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:     agentPrepareContextCommandFragment,
		timeout:      agentPrepareContextDefaultTimeout,
		idleShutdown: agentPrepareContextDefaultIdleShutdown,
	},
	{
		fragment:              systemAutoFixProcessPendingFragment,
		timeout:               60 * time.Minute,
		idleShutdown:          5 * time.Minute,
		childMaxTimeoutExempt: true,
	},
	{
		fragment:              systemAutoFixBatchFragment,
		timeout:               30 * time.Minute,
		idleShutdown:          5 * time.Minute,
		childMaxTimeoutExempt: true,
	},
}

func containsArg(args []string, target string) bool {
	for _, arg := range args {
		if arg == target {
			return true
		}
	}
	return false
}

func isAutoFixCommand(normalizedCmd string, args []string) bool {
	return matchesCommandPrefix(normalizedCmd, systemAutoFixProcessPendingFragment) ||
		matchesCommandPrefix(normalizedCmd, systemAutoFixBatchFragment) ||
		hasCommandFlag(normalizedCmd, "--auto-fix") ||
		containsArg(args, "--auto-fix")
}

func findBuiltinCommandTimeoutRule(normalizedCmd string) (builtinCommandTimeoutRule, bool) {
	for _, r := range builtinCommandTimeoutRules {
		if matchesCommandPrefix(normalizedCmd, r.fragment) {
			return r, true
		}
	}
	return builtinCommandTimeoutRule{}, false
}

// matchesTimeoutRulePattern matches a command_timeouts.yaml rule pattern against normalizedCmd
// on command-prefix token boundaries while preserving trailing-hyphen subcommand prefix rules
// (e.g. "system generate-") and "<arg>" placeholders (e.g. "<arg> write-result").
func matchesTimeoutRulePattern(normalizedCmd, pattern string) bool {
	patTokens := strings.Fields(pattern)
	if len(patTokens) == 0 {
		return false
	}
	cmdTokens := commandPathTokens(normalizedCmd)
	if len(cmdTokens) < len(patTokens) {
		return false
	}
	for i, pt := range patTokens {
		if i == len(patTokens)-1 && strings.HasSuffix(pt, "-") {
			if !strings.HasPrefix(cmdTokens[i], pt) {
				return false
			}
			continue
		}
		if cmdTokens[i] != pt {
			return false
		}
	}
	return true
}

// BuiltinCommandTimeoutPatterns returns the compiled-in command pattern fragments
// that have built-in timeout and idle-shutdown fallbacks when config/command_timeouts.yaml
// is absent or does not define an override.
func BuiltinCommandTimeoutPatterns() []string {
	patterns := make([]string, 0, len(builtinCommandTimeoutRules))
	for _, r := range builtinCommandTimeoutRules {
		patterns = append(patterns, r.fragment)
	}
	return patterns
}

func builtinDefaultTimeout(normalizedCmd string) (time.Duration, bool) {
	if r, ok := findBuiltinCommandTimeoutRule(normalizedCmd); ok && r.timeout > 0 {
		return r.timeout, true
	}
	return 0, false
}

func builtinDefaultIdleShutdown(normalizedCmd string) (time.Duration, bool) {
	if r, ok := findBuiltinCommandTimeoutRule(normalizedCmd); ok && r.idleShutdown > 0 {
		return r.idleShutdown, true
	}
	return 0, false
}

func isBuiltinChildMaxTimeoutExempt(normalizedCmd string) bool {
	r, ok := findBuiltinCommandTimeoutRule(normalizedCmd)
	return ok && r.childMaxTimeoutExempt
}

func isBuiltinChildMaxTimeoutExemptWithExplicit(normalizedCmd string, timeoutExplicitlySet bool) bool {
	r, ok := findBuiltinCommandTimeoutRule(normalizedCmd)
	if !ok {
		return false
	}
	return r.childMaxTimeoutExempt || (r.childMaxTimeoutExemptIfExplicit && timeoutExplicitlySet)
}

type timeoutSourceKind string

const (
	timeoutSourceExplicitFlag           timeoutSourceKind = "explicit_flag"
	timeoutSourceExplicitEnv            timeoutSourceKind = "explicit_env"
	timeoutSourceExplicitAutoFixMinimum timeoutSourceKind = "auto_fix_minimum"
	timeoutSourceCommandOverride        timeoutSourceKind = "command_override"
	timeoutSourceConfigRule             timeoutSourceKind = "config_rule"
	timeoutSourceBuiltinRule            timeoutSourceKind = "builtin_rule"
	timeoutSourceMCPConfig              timeoutSourceKind = "mcp_config"
	timeoutSourceMetricsBaseline        timeoutSourceKind = "metrics_baseline"
	timeoutSourceSystemCheckDynamic     timeoutSourceKind = "system_check_dynamic"
	timeoutSourceFallbackDefault        timeoutSourceKind = "fallback_default"
	timeoutSourceAggressiveRetention    timeoutSourceKind = "aggressive_retention"
	timeoutSourceSchedulerStopWait      timeoutSourceKind = "scheduler_stop_wait"
	timeoutSourceChildMaxCap            timeoutSourceKind = "child_max_cap"
)

type timeoutResolution struct {
	duration    time.Duration
	source      timeoutSourceKind
	rulePattern string
	configFile  string
	detail      string
}

func defaultCommandTimeoutsDisplayPath() string {
	return filepath.ToSlash(filepath.Join(paths.ConfigDir, paths.CommandTimeoutsConfigFile))
}

func projectDataCommandTimeoutsDisplayPath() string {
	return filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.CommandTimeoutsConfigFile))
}

// CommandTimeoutError describes a command deadline expiration with effective duration,
// timeout resolution source, optional partial batch state, and actionable remediation guidance.
type CommandTimeoutError struct {
	Command      string
	Duration     time.Duration
	Resolution   timeoutResolution
	Message      string
	PartialState string
}

// Error returns the formatted timeout error message including partial state if captured.
func (e *CommandTimeoutError) Error() string {
	if e == nil {
		return "command timed out"
	}
	if e.PartialState != "" {
		return e.Message + "\n" + e.PartialState
	}
	return e.Message
}

// ExitCode returns 124 (the standard timeout exit code).
func (e *CommandTimeoutError) ExitCode() int {
	return 124
}

// Unwrap returns context.DeadlineExceeded so errors.Is matches standard deadline checks.
func (e *CommandTimeoutError) Unwrap() error {
	return context.DeadlineExceeded
}

// sourceDescription returns a human-readable attribution for how the effective timeout was chosen.
func (r timeoutResolution) sourceDescription() string {
	cfgFile := r.configFile
	if cfgFile == "" {
		cfgFile = defaultCommandTimeoutsDisplayPath()
	}
	switch r.source {
	case timeoutSourceExplicitFlag:
		return "--timeout flag"
	case timeoutSourceExplicitEnv:
		return "ZQK_PRECOMMIT_TIMEOUT env var"
	case timeoutSourceExplicitAutoFixMinimum:
		if r.detail != "" {
			return fmt.Sprintf("system check --auto-fix minimum (%s)", r.detail)
		}
		return "system check --auto-fix minimum"
	case timeoutSourceCommandOverride:
		return "per-command override"
	case timeoutSourceConfigRule:
		return fmt.Sprintf("%s rule (pattern %q)", cfgFile, r.rulePattern)
	case timeoutSourceBuiltinRule:
		return fmt.Sprintf("built-in default rule (pattern %q)", r.rulePattern)
	case timeoutSourceMCPConfig:
		mcpPath := filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.MCPDir, paths.MCPConfigFile))
		if r.detail != "" {
			return fmt.Sprintf("%s (%s)", mcpPath, r.detail)
		}
		return fmt.Sprintf("%s (mcp_server.idle_timeout)", mcpPath)
	case timeoutSourceMetricsBaseline:
		if r.detail != "" {
			return fmt.Sprintf("automatic metrics baseline fallback (no matching rule in %s; %s)", cfgFile, r.detail)
		}
		return fmt.Sprintf("automatic metrics baseline fallback (no matching rule in %s)", cfgFile)
	case timeoutSourceSystemCheckDynamic:
		if r.detail != "" {
			return fmt.Sprintf("system check dynamic calculation (%s)", r.detail)
		}
		return "system check dynamic calculation"
	case timeoutSourceAggressiveRetention:
		return "aggressive retention-tolerance default"
	case timeoutSourceSchedulerStopWait:
		return "scheduler stop --wait adjustment"
	case timeoutSourceChildMaxCap:
		if r.detail != "" {
			return fmt.Sprintf("non-parent child-max cap (%s)", r.detail)
		}
		return "non-parent child-max cap"
	default:
		if r.detail != "" {
			return fmt.Sprintf("automatic default fallback (no matching rule in %s; %s)", cfgFile, r.detail)
		}
		return fmt.Sprintf("automatic default fallback (no matching rule in %s)", cfgFile)
	}
}

// suggestTimeoutRulePattern derives a clean config/command_timeouts.yaml pattern from normalizedCmd.
func suggestTimeoutRulePattern(normalizedCmd string) string {
	tokens := strings.Fields(normalizedCmd)
	if len(tokens) == 0 {
		return ""
	}
	start := 0
	firstBase := strings.ToLower(filepath.Base(tokens[0]))
	if firstBase == paths.CLICommandNameDefault || firstBase == "zcom" {
		start = 1
	}
	var patternTokens []string
	for i := start; i < len(tokens) && len(patternTokens) < 3; i++ {
		tok := tokens[i]
		if tok == "<arg>" || strings.HasPrefix(tok, "-") {
			break
		}
		patternTokens = append(patternTokens, tok)
	}
	if len(patternTokens) == 0 && len(tokens) > start {
		return tokens[start]
	}
	return strings.Join(patternTokens, " ")
}

// suggestedRaiseDuration computes a concrete, larger timeout duration for remediation hints.
func suggestedRaiseDuration(current time.Duration) time.Duration {
	if current < 45*time.Second {
		return 90 * time.Second
	}
	doubled := current * 2
	if doubled%time.Second != 0 {
		doubled = doubled.Round(time.Second)
	}
	if doubled <= current {
		return current + 30*time.Second
	}
	return doubled
}

// formatTimeoutError formats a command timeout error with effective duration, source attribution, and fix hint.
func formatTimeoutError(timeout time.Duration, res timeoutResolution, normalizedCmd string) error {
	pat := res.rulePattern
	if pat == "" {
		pat = suggestTimeoutRulePattern(normalizedCmd)
	}
	cfgFile := res.configFile
	if cfgFile == "" {
		cfgFile = defaultCommandTimeoutsDisplayPath()
	}
	altCfgFile := projectDataCommandTimeoutsDisplayPath()
	nextTimeout := suggestedRaiseDuration(timeout)
	var fixHint string
	switch res.source {
	case timeoutSourceChildMaxCap:
		if pat != "" {
			fixHint = fmt.Sprintf("raise it with --timeout %s and set child_max_timeout_exempt: true (or child_max_timeout_exempt_if_explicit: true) on pattern %q in %s",
				nextTimeout, pat, cfgFile)
		} else {
			fixHint = fmt.Sprintf("raise it with --timeout %s and set child_max_timeout_exempt: true in %s",
				nextTimeout, cfgFile)
		}
	case timeoutSourceConfigRule:
		fixHint = fmt.Sprintf("raise it with --timeout %s or increase timeout on rule matching %q in %s",
			nextTimeout, pat, cfgFile)
	case timeoutSourceExplicitFlag, timeoutSourceExplicitEnv:
		if pat != "" {
			fixHint = fmt.Sprintf("raise --timeout %s or configure a rule matching %q in %s (or %s)",
				nextTimeout, pat, cfgFile, altCfgFile)
		} else {
			fixHint = fmt.Sprintf("raise --timeout %s or configure %s (or %s)", nextTimeout, cfgFile, altCfgFile)
		}
	default:
		if pat != "" {
			fixHint = fmt.Sprintf("raise it with --timeout %s or add a rule matching %q in %s (or %s)",
				nextTimeout, pat, cfgFile, altCfgFile)
		} else {
			fixHint = fmt.Sprintf("raise it with --timeout %s or add a rule to %s (or %s)",
				nextTimeout, cfgFile, altCfgFile)
		}
	}
	msg := fmt.Sprintf("command timed out after %v: %s (source: %s; fix: %s)",
		timeout, normalizedCmd, res.sourceDescription(), fixHint)
	return &CommandTimeoutError{
		Command:    normalizedCmd,
		Duration:   timeout,
		Resolution: res,
		Message:    msg,
	}
}

// commandTimeoutsConfig is the on-disk format for command timeout overrides.
type commandTimeoutsConfig struct {
	DefaultMax string               `yaml:"default_max"`
	Rules      []commandTimeoutRule `yaml:"rules"`
	sourceFile string               `yaml:"-"`
}

type commandTimeoutRule struct {
	Pattern string `yaml:"pattern"`
	Timeout string `yaml:"timeout"`

	// ChildMaxTimeoutExempt skips the childMaxTimeout cap (2m) for this command when
	// the parent process is not zqk. Use for commands that are long-running by design
	// (e.g. test run --all).
	ChildMaxTimeoutExempt bool `yaml:"child_max_timeout_exempt,omitempty"`

	// ChildMaxTimeoutExemptIfExplicit skips the childMaxTimeout cap only when the user
	// explicitly passed --timeout on the command line. Use for commands where a long run
	// is only expected when the caller opted in (e.g. system check).
	ChildMaxTimeoutExemptIfExplicit bool `yaml:"child_max_timeout_exempt_if_explicit,omitempty"`

	// IdleShutdownDuration overrides the default idle watchdog window for this command.
	// Parsed as a Go duration string (e.g. "2m", "5m"). Empty means use the default (10s).
	IdleShutdownDuration string `yaml:"idle_shutdown_duration,omitempty"`
}

// getTimeoutForCommand gets the timeout for a command based on rules and metrics.
// args are passed for dynamic calculation (e.g., system check needs object count estimation).
func (h *TimeoutHook) getTimeoutForCommand(normalizedCmd string, args []string) time.Duration {
	return h.resolveTimeoutForCommand(normalizedCmd, args).duration
}

// resolveTimeoutForCommand resolves the effective timeout and its exact source for a command.
func (h *TimeoutHook) resolveTimeoutForCommand(normalizedCmd string, args []string) timeoutResolution {
	if h == nil {
		return timeoutResolution{duration: 0, source: timeoutSourceFallbackDefault}
	}
	var commandTimeoutsCopy map[string]time.Duration
	var maxTimeout time.Duration
	var metricsStore MetricsStore
	if lockErr := concurrency.RunInRLockWithLogger(
		&h.mu, LockNameTimeoutHookGetTimeoutCopy, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			commandTimeoutsCopy = make(map[string]time.Duration, len(h.commandTimeouts))
			if h.commandTimeouts != nil {
				maps.Copy(commandTimeoutsCopy, h.commandTimeouts)
			}
			maxTimeout = h.maxTimeout
			metricsStore = h.metricsStore
			return nil
		},
	); lockErr != nil && h.logger != nil {
		h.logger.LogWarning("Failed to lock timeout hook for command resolution", logging.Error(lockErr))
	}

	if timeout, exists := commandTimeoutsCopy[normalizedCmd]; exists {
		return timeoutResolution{duration: timeout, source: timeoutSourceCommandOverride}
	}
	if match := h.matchCommandTimeoutsConfig(normalizedCmd, maxTimeout); match.ok {
		return timeoutResolution{
			duration:    match.duration,
			source:      timeoutSourceConfigRule,
			rulePattern: match.pattern,
			configFile:  match.configFile,
		}
	}
	if rule, ok := findBuiltinCommandTimeoutRule(normalizedCmd); ok && rule.timeout > 0 {
		timeout := rule.timeout
		if maxTimeout > 0 && timeout > maxTimeout {
			timeout = maxTimeout
		}
		return timeoutResolution{
			duration:    timeout,
			source:      timeoutSourceBuiltinRule,
			rulePattern: rule.fragment,
		}
	}
	if res, handled := h.resolveMCPCommandTimeout(normalizedCmd); handled {
		return res
	}
	if metricsStore == nil {
		return timeoutResolution{duration: maxTimeout, source: timeoutSourceFallbackDefault}
	}

	metrics, err := metricsStore.GetCommandMetrics(normalizedCmd)
	if err != nil || metrics == nil {
		return timeoutResolution{duration: maxTimeout, source: timeoutSourceFallbackDefault}
	}
	return h.resolveTimeoutFromMetrics(normalizedCmd, args, maxTimeout, metrics)
}

// EffectiveTimeoutForCommand resolves the effective timeout duration and human-readable source
// description for the given command and arguments without executing it.
func (h *TimeoutHook) EffectiveTimeoutForCommand(command string, args []string) (time.Duration, string) {
	if h == nil {
		return 0, ""
	}
	normalizedCmd := h.normalizeCommand(command, args)
	res := h.resolveTimeoutForCommand(normalizedCmd, args)
	return res.duration, res.sourceDescription()
}

// ValidateMCPCommandConfig fails closed when a long-lived MCP command is configured with an
// invalid or negative mcp_server.idle_timeout value in .zqk/mcp/config.yaml.
func (h *TimeoutHook) ValidateMCPCommandConfig(normalizedCmd string) error {
	if h == nil || !isMCPLongLivedCommand(normalizedCmd) {
		return nil
	}
	return h.loadMCPIdleMemo().parseErr
}

func (h *TimeoutHook) resolveMCPCommandTimeout(normalizedCmd string) (timeoutResolution, bool) {
	if !isMCPLongLivedCommand(normalizedCmd) {
		return timeoutResolution{}, false
	}
	memo := h.loadMCPIdleMemo()
	if memo.parseErr != nil {
		if h.logger != nil {
			h.logger.LogWarning("Invalid mcp_server.idle_timeout in MCP config",
				logging.String("command", normalizedCmd),
				logging.String("idle_timeout", memo.raw),
				logging.Error(memo.parseErr))
		}
		// Never fall through to the ~10-11s CLI metrics baseline on invalid config.
		// ValidateMCPCommandConfig fails closed before starting the MCP command.
		return timeoutResolution{
			duration: h.getTimeoutConfig().InfiniteTimeout,
			source:   timeoutSourceMCPConfig,
			detail:   fmt.Sprintf("invalid idle_timeout %q", memo.raw),
		}, true
	}
	if memo.disabled {
		if h.logger != nil {
			h.logger.LogDebug("MCP idle timeout is disabled (idle_timeout: \"0\")",
				logging.String("command", normalizedCmd))
		}
		return timeoutResolution{
			duration: h.getTimeoutConfig().InfiniteTimeout,
			source:   timeoutSourceMCPConfig,
			detail:   "idle_timeout=0",
		}, true
	}
	if memo.timeout > 0 {
		if h.logger != nil {
			h.logger.LogDebug("Using MCP config idle timeout",
				logging.String("command", normalizedCmd),
				logging.String("timeout", memo.timeout.String()))
		}
		return timeoutResolution{
			duration: memo.timeout,
			source:   timeoutSourceMCPConfig,
		}, true
	}
	// Safe default when mcp_server.idle_timeout is omitted or config is absent:
	// long-lived MCP commands (including stdio `mcp serve`) must never fall through
	// to the ~10-11s CLI metrics baseline fallback. Stdin EOF and OS signals govern lifecycle.
	if h.logger != nil {
		h.logger.LogDebug("MCP idle_timeout unset; defaulting to disabled (infinite) to prevent premature stdio shutdown",
			logging.String("command", normalizedCmd))
	}
	return timeoutResolution{
		duration: h.getTimeoutConfig().InfiniteTimeout,
		source:   timeoutSourceMCPConfig,
		detail:   "default: disabled (unset)",
	}, true
}

func (h *TimeoutHook) resolveTimeoutFromMetrics(normalizedCmd string, args []string, maxTimeout time.Duration, metrics *CommandMetrics) timeoutResolution {
	if metrics.BaselineDuration <= 0 {
		if matchesCommandPrefix(normalizedCmd, "system check") {
			return h.resolveSystemCheckTimeout(normalizedCmd, args, maxTimeout, 0)
		}
		return timeoutResolution{duration: maxTimeout, source: timeoutSourceFallbackDefault}
	}

	timeout := metrics.BaselineDuration * 3
	if timeout > maxTimeout {
		return timeoutResolution{
			duration: maxTimeout,
			source:   timeoutSourceMetricsBaseline,
			detail:   fmt.Sprintf("capped to max %v", maxTimeout),
		}
	}
	if matchesCommandPrefix(normalizedCmd, "system check") {
		return h.resolveSystemCheckTimeout(normalizedCmd, args, maxTimeout, metrics.BaselineDuration)
	}

	if isAutoFixCommand(normalizedCmd, args) {
		floor := autofixMetricsBaselineMinFloor
		if maxTimeout > 0 && floor > maxTimeout {
			floor = maxTimeout
		}
		if timeout < floor {
			return timeoutResolution{
				duration: floor,
				source:   timeoutSourceMetricsBaseline,
				detail:   fmt.Sprintf("autofix floor %v (3x baseline %v)", floor, metrics.BaselineDuration),
			}
		}
	}

	config := h.getTimeoutConfig()
	if !matchesCommandPrefix(normalizedCmd, "mcp serve") {
		maxReasonableTimeout := config.DefaultTimeoutBounds.MaxReasonableTimeout
		if maxTimeout < maxReasonableTimeout {
			maxReasonableTimeout = maxTimeout
		}
		if timeout > maxReasonableTimeout {
			return timeoutResolution{
				duration: maxReasonableTimeout,
				source:   timeoutSourceMetricsBaseline,
				detail:   fmt.Sprintf("3x baseline %v clamped to %v", metrics.BaselineDuration, maxReasonableTimeout),
			}
		}
	}
	minTimeout := config.DefaultTimeoutBounds.MinTimeout
	if timeout < minTimeout {
		return timeoutResolution{
			duration: minTimeout,
			source:   timeoutSourceMetricsBaseline,
			detail:   fmt.Sprintf("3x baseline %v floored at %v", metrics.BaselineDuration, minTimeout),
		}
	}
	return timeoutResolution{
		duration: timeout,
		source:   timeoutSourceMetricsBaseline,
		detail:   fmt.Sprintf("3x baseline %v", metrics.BaselineDuration),
	}
}

func (h *TimeoutHook) resolveSystemCheckTimeout(normalizedCmd string, args []string, maxTimeout, baseline time.Duration) timeoutResolution {
	config := h.getTimeoutConfig()
	estimatedObjectCount := h.estimateObjectCountForSystemCheck(args)

	volumeScaledTimeout := time.Duration(estimatedObjectCount) * 10 * time.Millisecond
	if volumeScaledTimeout < 30*time.Second {
		volumeScaledTimeout = 30 * time.Second
	}

	workerCount := config.SystemCheckTimeoutConfig.WorkerCount
	if workerCount <= 0 {
		workerCount = 1
	}
	estimatedTime := time.Duration(estimatedObjectCount) * config.SystemCheckTimeoutConfig.BaseTimePerObject / time.Duration(workerCount)
	timeout := time.Duration(float64(estimatedTime)*config.SystemCheckTimeoutConfig.SafetyMargin) + config.SystemCheckTimeoutConfig.Overhead
	if volumeScaledTimeout > timeout {
		timeout = volumeScaledTimeout
	}

	detail := "volume-scaled default"
	if baseline > 0 {
		detail = fmt.Sprintf("baseline=%v", baseline)
		if baselineTimeout := baseline * 3; baselineTimeout > timeout {
			timeout = baselineTimeout
		}
	}
	if hasCommandFlag(normalizedCmd, "--auto-fix") || containsArg(args, "--auto-fix") {
		minAutoFixTimeout := 2 * time.Minute
		if timeout < minAutoFixTimeout {
			timeout = minAutoFixTimeout
		}
	}

	if timeout < config.SystemCheckTimeoutConfig.MinTimeout {
		timeout = config.SystemCheckTimeoutConfig.MinTimeout
	}
	if minReasonable := time.Duration(config.SystemCheckTimeoutConfig.MinReasonableMinutes) * time.Minute; minReasonable > 0 && timeout < minReasonable {
		timeout = minReasonable
	}
	if timeout > config.SystemCheckTimeoutConfig.MaxTimeout {
		timeout = config.SystemCheckTimeoutConfig.MaxTimeout
	}
	if timeout > maxTimeout {
		timeout = maxTimeout
	}
	return timeoutResolution{
		duration: timeout,
		source:   timeoutSourceSystemCheckDynamic,
		detail:   detail,
	}
}

// loadCommandTimeoutsConfig reads config/command_timeouts.yaml. Returns nil if missing.
// commandTimeouts is keyed by project root. Stamp is the timeouts YAML pair.
var commandTimeouts stampmemo.Table[*commandTimeoutsConfig]

func (h *TimeoutHook) loadCommandTimeoutsConfig() *commandTimeoutsConfig {
	if h == nil {
		return nil
	}
	projectRoot := h.findProjectRoot()
	if projectRoot == emptyValue {
		return nil
	}
	candidates := []struct {
		abs     string
		display string
	}{
		{
			abs:     filepath.Join(projectRoot, paths.ConfigDir, paths.CommandTimeoutsConfigFile),
			display: defaultCommandTimeoutsDisplayPath(),
		},
		{
			abs:     filepath.Join(projectRoot, paths.ProjectDataDir, paths.CommandTimeoutsConfigFile),
			display: projectDataCommandTimeoutsDisplayPath(),
		},
	}
	files := []string{candidates[0].abs, candidates[1].abs}
	cfg, loadErr := commandTimeouts.Load(projectRoot, stampmemo.OfAll(files...), func() (*commandTimeoutsConfig, error) {
		for _, cand := range candidates {
			data, err := fileutil.ReadFile(cand.abs)
			if err != nil {
				continue
			}
			var parsed commandTimeoutsConfig
			if yaml.Unmarshal(data, &parsed) != nil {
				continue
			}
			parsed.sourceFile = cand.display
			return &parsed, nil
		}
		return nil, nil
	})
	if loadErr != nil {
		return nil
	}
	return cfg
}

// findMatchingRule returns the first rule whose pattern matches normalizedCmd on command-prefix
// token boundaries, regardless of whether Timeout is set. Returns nil if no rule matches.
func findMatchingRule(normalizedCmd string, cfg *commandTimeoutsConfig) *commandTimeoutRule {
	if cfg == nil {
		return nil
	}
	for i := range cfg.Rules {
		rule := &cfg.Rules[i]
		if rule.Pattern != emptyValue && matchesTimeoutRulePattern(normalizedCmd, rule.Pattern) {
			return rule
		}
	}
	return nil
}

type timeoutRuleMatch struct {
	duration   time.Duration
	pattern    string
	configFile string
	ok         bool
}

// getTimeoutFromCommandTimeoutsConfig returns a timeout if the normalized command matches any rule
// in config/command_timeouts.yaml. First match wins. Returns 0 if no match.
func (h *TimeoutHook) getTimeoutFromCommandTimeoutsConfig(normalizedCmd string, maxTimeout time.Duration) time.Duration {
	return h.matchCommandTimeoutsConfig(normalizedCmd, maxTimeout).duration
}

// matchCommandTimeoutsConfig returns the matched timeout duration, rule pattern, and source file.
func (h *TimeoutHook) matchCommandTimeoutsConfig(normalizedCmd string, maxTimeout time.Duration) timeoutRuleMatch {
	if h == nil {
		return timeoutRuleMatch{}
	}
	cfg := h.loadCommandTimeoutsConfig()
	if cfg == nil {
		return timeoutRuleMatch{}
	}
	for i := range cfg.Rules {
		rule := &cfg.Rules[i]
		if rule.Pattern == emptyValue || rule.Timeout == emptyValue {
			continue
		}
		if !matchesTimeoutRulePattern(normalizedCmd, rule.Pattern) {
			continue
		}
		d, err := time.ParseDuration(rule.Timeout)
		if err != nil || d <= 0 {
			continue
		}
		if maxTimeout > 0 && d > maxTimeout {
			d = maxTimeout
		}
		return timeoutRuleMatch{
			duration:   d,
			pattern:    rule.Pattern,
			configFile: cfg.sourceFile,
			ok:         true,
		}
	}
	return timeoutRuleMatch{}
}

// isChildMaxTimeoutExempt reports whether the command should bypass the childMaxTimeout cap
// (applied when the parent process is not zqk). The result depends on:
//   - ChildMaxTimeoutExempt: always exempt (e.g. test run --all)
//   - ChildMaxTimeoutExemptIfExplicit: exempt only when the caller passed --timeout explicitly
func (h *TimeoutHook) isChildMaxTimeoutExempt(normalizedCmd string, timeoutExplicitlySet bool) bool {
	if isBuiltinChildMaxTimeoutExemptWithExplicit(normalizedCmd, timeoutExplicitlySet) {
		return true
	}
	if h == nil {
		return false
	}
	cfg := h.loadCommandTimeoutsConfig()
	rule := findMatchingRule(normalizedCmd, cfg)
	if rule == nil {
		return false
	}
	return rule.ChildMaxTimeoutExempt || (rule.ChildMaxTimeoutExemptIfExplicit && timeoutExplicitlySet)
}

// getIdleShutdownDuration returns the idle watchdog window for the command, falling back to
// defaultDuration when no rule matches or no IdleShutdownDuration is configured.
func (h *TimeoutHook) getIdleShutdownDuration(normalizedCmd string, defaultDuration time.Duration) time.Duration {
	res := h.resolveIdleShutdownDuration(normalizedCmd, defaultDuration)
	return res.duration
}

// resolveIdleShutdownDuration returns the idle watchdog duration and its exact configuration source.
func (h *TimeoutHook) resolveIdleShutdownDuration(normalizedCmd string, defaultDuration time.Duration) timeoutResolution {
	fallback := func() timeoutResolution {
		if rule, ok := findBuiltinCommandTimeoutRule(normalizedCmd); ok && rule.idleShutdown > 0 {
			return timeoutResolution{
				duration:    rule.idleShutdown,
				source:      timeoutSourceBuiltinRule,
				rulePattern: rule.fragment,
			}
		}
		return timeoutResolution{
			duration: defaultDuration,
			source:   timeoutSourceFallbackDefault,
		}
	}
	if h == nil {
		return fallback()
	}
	cfg := h.loadCommandTimeoutsConfig()
	rule := findMatchingRule(normalizedCmd, cfg)
	if rule == nil || rule.IdleShutdownDuration == emptyValue {
		return fallback()
	}
	d, err := time.ParseDuration(rule.IdleShutdownDuration)
	if err != nil || d <= 0 {
		return fallback()
	}
	return timeoutResolution{
		duration:    d,
		source:      timeoutSourceConfigRule,
		rulePattern: rule.Pattern,
		configFile:  cfg.sourceFile,
	}
}

// findProjectRoot walks up from cwd until it finds a directory containing .zqk; returns "" if not found.
func (h *TimeoutHook) findProjectRoot() string {
	return paths.ResolveProjectRoot(".")
}

// mcpIdleMemo is the stampmemo value for loadMCPIdleMemo / getMCPIdleTimeout.
type mcpIdleMemo struct {
	timeout  time.Duration
	disabled bool
	raw      string
	parseErr error
}

var mcpIdleTimeouts stampmemo.Table[mcpIdleMemo] // keyed by project root; stamp is .zqk/mcp/config.yaml

func (h *TimeoutHook) loadMCPIdleMemo() mcpIdleMemo {
	if h == nil {
		return mcpIdleMemo{}
	}
	projectRoot := h.findProjectRoot()
	if projectRoot == emptyValue {
		return mcpIdleMemo{}
	}
	configPath := paths.MCPConfigPath(projectRoot)
	memo, loadErr := mcpIdleTimeouts.Load(projectRoot, stampmemo.Of(configPath), func() (mcpIdleMemo, error) {
		data, err := fileutil.ReadFile(configPath)
		if err != nil {
			if !fileutil.IsNotExist(err) {
				logging.LogSwallowedError(err)
			}
			return mcpIdleMemo{}, nil
		}
		var config struct {
			MCPServer struct {
				IdleTimeout string `yaml:"idle_timeout"`
			} `yaml:"mcp_server"`
		}
		if unmarshalErr := yaml.Unmarshal(data, &config); unmarshalErr != nil {
			logging.LogSwallowedError(unmarshalErr)
			return mcpIdleMemo{parseErr: fmt.Errorf("invalid %s: %w", filepath.ToSlash(filepath.Join(paths.ProjectDataDir, paths.MCPDir, paths.MCPConfigFile)), unmarshalErr)}, nil
		}
		raw := strings.TrimSpace(config.MCPServer.IdleTimeout)
		if raw == emptyValue {
			return mcpIdleMemo{}, nil
		}
		if raw == "0" {
			return mcpIdleMemo{disabled: true, raw: raw}, nil
		}
		d, err := time.ParseDuration(raw)
		if err != nil {
			logging.LogSwallowedError(err)
			return mcpIdleMemo{
				raw:      raw,
				parseErr: fmt.Errorf("invalid mcp_server.idle_timeout %q: %w (use a Go duration like \"30m\" or \"0\" to disable)", raw, err),
			}, nil
		}
		if d < 0 {
			return mcpIdleMemo{
				raw:      raw,
				parseErr: fmt.Errorf("invalid mcp_server.idle_timeout %q: must be non-negative (use a Go duration like \"30m\" or \"0\" to disable)", raw),
			}, nil
		}
		if d == 0 {
			return mcpIdleMemo{disabled: true, raw: raw}, nil
		}
		return mcpIdleMemo{timeout: d, raw: raw}, nil
	})
	if loadErr != nil {
		return mcpIdleMemo{}
	}
	return memo
}

// getMCPIdleTimeout reads the MCP server config and returns the configured idle timeout
// Returns (0, false) if config not found, timeout not configured, or value invalid
// Returns (0, true) if timeout is explicitly disabled (idle_timeout: "0")
// Returns (duration, false) if timeout is configured with a positive duration
// This avoids circular dependencies by reading the config file directly
func (h *TimeoutHook) getMCPIdleTimeout() (time.Duration, bool) {
	memo := h.loadMCPIdleMemo()
	if memo.parseErr != nil {
		return 0, false
	}
	return memo.timeout, memo.disabled
}

// estimateObjectCountForSystemCheck estimates the number of objects to process
// based on command arguments. This is used for dynamic timeout calculation.
func (h *TimeoutHook) estimateObjectCountForSystemCheck(args []string) int {
	// Count specific IDs provided (e.g., "zqk system check BLI-001 BLI-002")
	// IDs typically match pattern: [A-Z]+-\d+
	idCount := 0
	for _, arg := range args {
		// Skip flags
		if strings.HasPrefix(arg, "--") || strings.HasPrefix(arg, "-") {
			continue
		}
		// Check if it looks like an ID (e.g., BLI-001, AUD-123)
		if len(arg) > 4 && arg[3] == '-' {
			// Check if it's a valid ID pattern (letters, dash, digits)
			hasLetters := false
			hasDigits := false
			for i, r := range arg {
				if i < 3 && (r >= 'A' && r <= 'Z') {
					hasLetters = true
				}
				if i > 3 && r >= '0' && r <= '9' {
					hasDigits = true
				}
			}
			if hasLetters && hasDigits {
				idCount++
			}
		}
	}

	// If specific IDs provided, use that count
	if idCount > 0 {
		return idCount
	}

	// Check if a specific kind is provided (e.g., "zqk system check backlog_item")
	// Kinds are typically lowercase with underscores
	for _, arg := range args {
		if strings.HasPrefix(arg, "--") || strings.HasPrefix(arg, "-") {
			continue
		}
		// If it's not "all" and doesn't look like an ID, assume it's a kind
		if arg != "all" && !strings.Contains(arg, "-") && strings.Contains(arg, "_") {
			// Single kind - use conservative estimate (e.g., 1000 objects per kind)
			return 1000
		}
	}

	// No specific IDs or kind - assume checking all objects
	// Use a conservative estimate based on typical project size
	// This is a fallback - the actual count will be discovered during execution
	return 5000
}

// getBaselineDuration gets the baseline duration for a command (for logging)
func (h *TimeoutHook) getBaselineDuration(normalizedCmd string) time.Duration {
	if h == nil {
		return 0
	}
	var d time.Duration
	if lockErr := concurrency.RunInRLockWithLogger(
		&h.mu, LockNameTimeoutHookBaselineDuration, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if h.metricsStore == nil {
				return nil
			}
			metrics, err := h.metricsStore.GetCommandMetrics(normalizedCmd)
			if err != nil || metrics == nil {
				logging.LogSwallowedError(err)
				return nil
			}
			d = metrics.BaselineDuration
			return nil
		},
	); lockErr != nil && h.logger != nil {
		h.logger.LogWarning("Failed to lock timeout hook for baseline lookup", logging.Error(lockErr))
	}
	return d
}
