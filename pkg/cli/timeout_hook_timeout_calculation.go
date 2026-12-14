package cli

import (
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
	fragment              string
	timeout               time.Duration
	idleShutdown          time.Duration
	childMaxTimeoutExempt bool
}

const (
	// agentExecuteCommandFragment identifies native LLM execution invocations so they
	// never fall back to the 10s idle watchdog, 2m child cap, or short metrics baseline
	// when config/command_timeouts.yaml is absent in a consumer repository.
	agentExecuteCommandFragment     = "agent execute"
	agentExecuteDefaultTimeout      = 4 * time.Hour
	agentExecuteDefaultIdleShutdown = 5 * time.Minute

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
}

func findBuiltinCommandTimeoutRule(normalizedCmd string) (builtinCommandTimeoutRule, bool) {
	for _, r := range builtinCommandTimeoutRules {
		if strings.Contains(normalizedCmd, r.fragment) {
			return r, true
		}
	}
	return builtinCommandTimeoutRule{}, false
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

// commandTimeoutsConfig is the on-disk format for command timeout overrides.
type commandTimeoutsConfig struct {
	DefaultMax string               `yaml:"default_max"`
	Rules      []commandTimeoutRule `yaml:"rules"`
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

// getTimeoutForCommand gets the timeout for a command based on metrics
// args are passed for dynamic calculation (e.g., system check needs object count estimation)
func (h *TimeoutHook) getTimeoutForCommand(normalizedCmd string, args []string) time.Duration {
	if h == nil {
		return 0
	}
	var commandTimeoutsCopy map[string]time.Duration
	var maxTimeout time.Duration
	var metricsStore MetricsStore
	_ = concurrency.RunInRLockWithLogger(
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
	)

	// Check for command-specific timeout first (highest priority) using snapshot from lock.
	if timeout, exists := commandTimeoutsCopy[normalizedCmd]; exists {
		return timeout
	}

	// Pattern-based timeouts from config/command_timeouts.yaml
	if timeout := h.getTimeoutFromCommandTimeoutsConfig(normalizedCmd, maxTimeout); timeout > 0 {
		return timeout
	}

	// Built-in fallbacks for long-running agent commands when config/command_timeouts.yaml is absent
	// (e.g. consumer repos): prevents short metrics baselines from clamping to the 10s floor.
	if fallbackTimeout, ok := builtinDefaultTimeout(normalizedCmd); ok {
		if maxTimeout > 0 && fallbackTimeout > maxTimeout {
			return maxTimeout
		}
		return fallbackTimeout
	}

	// MCP long-lived processes: timeout from .zqk/mcp/config.yaml (mcp_server.idle_timeout),
	// not command_timeouts.yaml. Includes mcp daemon/proxy (TCP ship path), not only mcp serve.
	if strings.Contains(normalizedCmd, "mcp serve") ||
		strings.Contains(normalizedCmd, "mcp daemon") ||
		strings.Contains(normalizedCmd, "mcp proxy") ||
		strings.Contains(normalizedCmd, "mcp supervise") ||
		strings.Contains(normalizedCmd, "mcp ide-adapter") ||
		strings.Contains(normalizedCmd, "mcp cursor-adapter") {
		mcpTimeout, isDisabled := h.getMCPIdleTimeout()
		if isDisabled {
			// Timeout is disabled (idle_timeout: "0") - return a very large duration
			// that will be treated as infinite by wrapCommandWithResettableTimeout
			if h.logger != nil {
				h.logger.LogDebug("MCP idle timeout is disabled (idle_timeout: \"0\")",
					logging.String("command", normalizedCmd))
			}
			config := h.getTimeoutConfig()
			return config.InfiniteTimeout
		}
		if mcpTimeout > 0 {
			// Log that we're using MCP config timeout (for debugging)
			if h.logger != nil {
				h.logger.LogDebug("Using MCP config idle timeout",
					logging.String("command", normalizedCmd),
					logging.String("timeout", mcpTimeout.String()))
			}
			return mcpTimeout
		}
		// If MCP config read failed or not set, continue to fallback
	}

	if metricsStore == nil {
		return maxTimeout
	}

	metrics, err := metricsStore.GetCommandMetrics(normalizedCmd)
	if err != nil || metrics == nil {
		return maxTimeout
	}

	// Calculate timeout based on baseline + margin
	// Use baseline * 3 as timeout (allows for variance, but prevents runaway timeouts)
	// CRITICAL: Only use baseline from successful runs (timed-out runs don't affect baseline)
	// Cap timeout growth to prevent runaway scenarios
	if metrics.BaselineDuration > 0 {
		// Use baseline * 3 for more generous timeout (was * 2)
		// This prevents premature timeouts while still having a reasonable limit
		timeout := metrics.BaselineDuration * 3
		if timeout > maxTimeout {
			return maxTimeout
		}
		// For "system check" commands, calculate timeout dynamically based on estimated object count
		// This matches the calculation in async_check.go for consistency
		if strings.Contains(normalizedCmd, "system check") {
			// Estimate object count from command args
			estimatedObjectCount := h.estimateObjectCountForSystemCheck(args)

			// Scale default timeout proportionally to discovered object volume: max(30s, object_count * 10ms) (GH-1018)
			volumeScaledTimeout := time.Duration(estimatedObjectCount) * 10 * time.Millisecond
			if volumeScaledTimeout < 30*time.Second {
				volumeScaledTimeout = 30 * time.Second
			}

			// Use same calculation as async_check.go with config values
			config := h.getTimeoutConfig()
			workerCount := config.SystemCheckTimeoutConfig.WorkerCount
			if workerCount <= 0 {
				workerCount = 1
			}
			estimatedTime := time.Duration(estimatedObjectCount) * config.SystemCheckTimeoutConfig.BaseTimePerObject / time.Duration(workerCount)
			// Add safety margin + overhead for enqueueing and result collection
			dynamicTimeout := time.Duration(float64(estimatedTime)*config.SystemCheckTimeoutConfig.SafetyMargin) + config.SystemCheckTimeoutConfig.Overhead
			if volumeScaledTimeout > dynamicTimeout {
				dynamicTimeout = volumeScaledTimeout
			}

			// Use the larger of: baseline-based timeout or dynamic calculation
			// This ensures we don't timeout prematurely for bulk operations
			if dynamicTimeout > timeout {
				timeout = dynamicTimeout
			}

			// CRITICAL: If --auto-fix is used, enforce minimum 2-minute timeout
			// Metrics show 100% error rate for --auto-fix with short timeouts (30s, 60s)
			// Auto-fix operations require time to apply fixes, so short timeouts always fail
			if strings.Contains(normalizedCmd, "--auto-fix") {
				minAutoFixTimeout := 2 * time.Minute
				if timeout < minAutoFixTimeout {
					timeout = minAutoFixTimeout
				}
			}

			// Apply reasonable bounds from config
			if timeout < config.SystemCheckTimeoutConfig.MinTimeout {
				timeout = config.SystemCheckTimeoutConfig.MinTimeout
			}
			// Floor so a low baseline (e.g. 93s → 3x = 4m40s) doesn't kill long-running checks
			if minReasonable := time.Duration(config.SystemCheckTimeoutConfig.MinReasonableMinutes) * time.Minute; minReasonable > 0 && timeout < minReasonable {
				timeout = minReasonable
			}
			if timeout > config.SystemCheckTimeoutConfig.MaxTimeout {
				timeout = config.SystemCheckTimeoutConfig.MaxTimeout
			}
			if timeout > maxTimeout {
				timeout = maxTimeout
			}
			return timeout
		}

		// For non-system-check commands, use standard timeout calculation
		// Cap maximum timeout growth to prevent runaway scenarios
		// CRITICAL: For "mcp serve" commands, skip the 5-minute cap if MCP config read failed
		// This ensures server commands can use longer timeouts when needed
		// Only apply cap to non-server commands
		if !strings.Contains(normalizedCmd, "mcp serve") {
			// Even with baseline * 3, don't let it grow beyond reasonable limit unless maxTimeout is higher
			config := h.getTimeoutConfig()
			maxReasonableTimeout := config.DefaultTimeoutBounds.MaxReasonableTimeout
			if maxTimeout < maxReasonableTimeout {
				maxReasonableTimeout = maxTimeout
			}
			if timeout > maxReasonableTimeout {
				return maxReasonableTimeout
			}
		}

		// Minimum timeout for all commands (safety net)
		config := h.getTimeoutConfig()
		minTimeout := config.DefaultTimeoutBounds.MinTimeout
		if timeout < minTimeout {
			return minTimeout
		}
		return timeout
	}

	// No baseline available - for "system check", use dynamic calculation
	if strings.Contains(normalizedCmd, "system check") {
		config := h.getTimeoutConfig()
		estimatedObjectCount := h.estimateObjectCountForSystemCheck(args)

		// Scale default timeout proportionally to discovered object volume: max(30s, object_count * 10ms) (GH-1018)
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
		return timeout
	}

	return maxTimeout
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
	files := []string{
		filepath.Join(projectRoot, paths.ConfigDir, paths.CommandTimeoutsConfigFile),
	}
	cfg, _ := commandTimeouts.Load(projectRoot, stampmemo.OfAll(files...), func() (*commandTimeoutsConfig, error) {
		for _, base := range files {
			data, err := fileutil.ReadFile(base)
			if err != nil {
				continue
			}
			var parsed commandTimeoutsConfig
			if yaml.Unmarshal(data, &parsed) != nil {
				continue
			}
			return &parsed, nil
		}
		return nil, nil
	})
	return cfg
}

// findMatchingRule returns the first rule whose pattern is a substring of normalizedCmd,
// regardless of whether Timeout is set. Returns nil if no rule matches.
func findMatchingRule(normalizedCmd string, cfg *commandTimeoutsConfig) *commandTimeoutRule {
	if cfg == nil {
		return nil
	}
	for i := range cfg.Rules {
		rule := &cfg.Rules[i]
		if rule.Pattern != emptyValue && strings.Contains(normalizedCmd, rule.Pattern) {
			return rule
		}
	}
	return nil
}

// getTimeoutFromCommandTimeoutsConfig returns a timeout if the normalized command matches any rule
// in config/command_timeouts.yaml. First match wins. Returns 0 if no match.
func (h *TimeoutHook) getTimeoutFromCommandTimeoutsConfig(normalizedCmd string, maxTimeout time.Duration) time.Duration {
	if h == nil {
		return 0
	}
	cfg := h.loadCommandTimeoutsConfig()
	if cfg == nil {
		return 0
	}
	for i := range cfg.Rules {
		rule := &cfg.Rules[i]
		if rule.Pattern == emptyValue || rule.Timeout == emptyValue {
			continue
		}
		if !strings.Contains(normalizedCmd, rule.Pattern) {
			continue
		}
		d, err := time.ParseDuration(rule.Timeout)
		if err != nil || d <= 0 {
			continue
		}
		if maxTimeout > 0 && d > maxTimeout {
			d = maxTimeout
		}
		return d
	}
	return 0
}

// isChildMaxTimeoutExempt reports whether the command should bypass the childMaxTimeout cap
// (applied when the parent process is not zqk). The result depends on:
//   - ChildMaxTimeoutExempt: always exempt (e.g. test run --all)
//   - ChildMaxTimeoutExemptIfExplicit: exempt only when the caller passed --timeout explicitly
func (h *TimeoutHook) isChildMaxTimeoutExempt(normalizedCmd string, timeoutExplicitlySet bool) bool {
	if isBuiltinChildMaxTimeoutExempt(normalizedCmd) {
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
	if h == nil {
		if fallbackIdle, ok := builtinDefaultIdleShutdown(normalizedCmd); ok {
			return fallbackIdle
		}
		return defaultDuration
	}
	cfg := h.loadCommandTimeoutsConfig()
	rule := findMatchingRule(normalizedCmd, cfg)
	if rule == nil || rule.IdleShutdownDuration == emptyValue {
		if fallbackIdle, ok := builtinDefaultIdleShutdown(normalizedCmd); ok {
			return fallbackIdle
		}
		return defaultDuration
	}
	d, err := time.ParseDuration(rule.IdleShutdownDuration)
	if err != nil || d <= 0 {
		if fallbackIdle, ok := builtinDefaultIdleShutdown(normalizedCmd); ok {
			return fallbackIdle
		}
		return defaultDuration
	}
	return d
}

// findProjectRoot walks up from cwd until it finds a directory containing .zqk; returns "" if not found.
func (h *TimeoutHook) findProjectRoot() string {
	return paths.ResolveProjectRoot(".")
}

// mcpIdleMemo is the stampmemo value for getMCPIdleTimeout.
type mcpIdleMemo struct {
	timeout  time.Duration
	disabled bool
}

var mcpIdleTimeouts stampmemo.Table[mcpIdleMemo] // keyed by project root; stamp is .zqk/mcp/config.yaml

// getMCPIdleTimeout reads the MCP server config and returns the configured idle timeout
// Returns (0, false) if config not found or timeout not configured
// Returns (0, true) if timeout is explicitly disabled (idle_timeout: "0")
// Returns (duration, false) if timeout is configured with a duration
// This avoids circular dependencies by reading the config file directly
func (h *TimeoutHook) getMCPIdleTimeout() (time.Duration, bool) {
	if h == nil {
		return 0, false
	}
	projectRoot := h.findProjectRoot()
	if projectRoot == emptyValue {
		return 0, false
	}
	configPath := paths.MCPConfigPath(projectRoot)
	memo, _ := mcpIdleTimeouts.Load(projectRoot, stampmemo.Of(configPath), func() (mcpIdleMemo, error) {
		data, err := fileutil.ReadFile(configPath)
		if err != nil {
			return mcpIdleMemo{}, nil
		}
		var config struct {
			MCPServer struct {
				IdleTimeout string `yaml:"idle_timeout"`
			} `yaml:"mcp_server"`
		}
		if yaml.Unmarshal(data, &config) != nil {
			return mcpIdleMemo{}, nil
		}
		if config.MCPServer.IdleTimeout == "0" {
			return mcpIdleMemo{disabled: true}, nil
		}
		if config.MCPServer.IdleTimeout == emptyValue {
			return mcpIdleMemo{}, nil
		}
		d, err := time.ParseDuration(config.MCPServer.IdleTimeout)
		if err != nil || d <= 0 {
			return mcpIdleMemo{}, nil
		}
		return mcpIdleMemo{timeout: d}, nil
	})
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
	_ = concurrency.RunInRLockWithLogger(
		&h.mu, LockNameTimeoutHookBaselineDuration, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			if h.metricsStore == nil {
				return nil
			}
			metrics, err := h.metricsStore.GetCommandMetrics(normalizedCmd)
			if err != nil || metrics == nil {
				return nil
			}
			d = metrics.BaselineDuration
			return nil
		},
	)
	return d
}
