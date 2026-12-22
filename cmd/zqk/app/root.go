package app

import (
	"context"
	"errors"
	"fmt"
	"os" // Added back for os.Executable and os.Exit
	"path/filepath"
	"runtime/debug"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/zqk-os/zqk/cmd/zqk/object"
	_ "github.com/zqk-os/zqk/pkg/mcp"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/brand"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/diagnostics"
	"github.com/zqk-os/zqk/pkg/dispatch"
	"github.com/zqk-os/zqk/pkg/entitlements"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/federation/meshbroker"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/handslapper"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/when"
	internal "github.com/zqk-os/zqk/pkg/zqkcli"
)

const EmptyValue = ""

// Version information - set at build time via ldflags
var (
	version   = "dev"
	buildDate = "unknown"
	gitCommit = "unknown"
)

// cpuProfileFile holds the open CPU profile output so PersistentPostRunE can stop and close it
var (
	cpuProfileFile       *fileutil.File
	goroutineProfilePath string
)

// writeGoroutineProfile writes a goroutine profile to file (for hang/deadlock analysis)
func writeGoroutineProfile(filename string) error {
	if filename == "" {
		return nil
	}
	f, err := fileutil.Create(filename)
	if err != nil {
		return err
	}
	defer f.Close()

	profile := pprof.Lookup("goroutine")
	if profile == nil {
		return fmt.Errorf("goroutine profile not available")
	}
	return profile.WriteTo(f, 0)
}

// parentDeathWatcherOnce ensures the parent-death watcher is started at most once per process.
var parentDeathWatcherOnce sync.Once

func init() {
	debug.SetMemoryLimit(300 * 1024 * 1024)
	// Run PersistentPreRunE / PersistentPostRunE for the full ancestor chain (root → … → leaf)
	// instead of only the first parent that defines a hook. Otherwise nested subcommands
	// (e.g. `object <kind> fields`, `system data-cells`) never see the zqk root pre-run, the
	// object/system/internal group pre-runs, or declarative kind validation in the right order.
	cobra.EnableTraverseRunHooks = true

}

// startParentDeathWatcherIfSet starts a goroutine that exits this process when the parent (MCP server) dies.
// Used when ZQK_PARENT_PID is set (we were spawned by the MCP server). Platform-independent: polls
// os.Getppid(); when it no longer matches the expected parent PID (e.g. parent died and we were adopted by init),
// we exit so we don't become an orphaned tool process.
func startParentDeathWatcherIfSet() {
	envPID := zqkenv.ParentPID().Get()
	if envPID == EmptyValue {
		return
	}
	parentPID, err := strconv.Atoi(envPID)
	if err != nil || parentPID <= 0 {
		return
	}
	goroutinelabels.NewGoroutine("app", "parent death watcher").StartSimple(func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for range ticker.C {
			if os.Getppid() != parentPID {
				os.Exit(0)
			}
		}
	})
}

// mcpInitTrace logs a single line when running as an MCP tool subprocess (ZQK_MCP_ACCOUNT_ID set).
// Used to diagnose slow CLI init: each line has elapsed seconds and a label (e.g. "storage_ready").
// MCP server captures stderr; on timeout the trace shows where init hung.
// POL-CODE-007: route through logging framework (system profile writes to stderr).
func mcpInitTrace(start time.Time, label string) {
	if zqkenv.MCPAccountID().Get() == EmptyValue {
		return
	}
	elapsed := time.Since(start).Seconds()
	logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
		Debug(fmt.Sprintf("[MCP_INIT_TRACE] %.2fs %s", elapsed, label)).
		Log()
}

// rootCmd represents the base command when called without any subcommands
var rootCmd = clitool.NewCommandBuilder(paths.CLICommandName).WithVersion(version).Build()

/*
	c := cobra.Command{
		Use:     paths.CLICommandName,
		Version: version,
	}
	return &c
}()
*/

// registerCommandsOnce ensures command registration (including dynamic kind subcommands)
// runs once per process. Registration is deferred so tests can set ZQK_TEST_ROOT before
// calling NewRootCommand() and get correct kind routing (e.g. object backlog_item fields).
var rootCmdMu sync.Mutex
var registerCommandsOnce sync.Once

func ensureCommandsRegistered() {
	EnsureAppBootstrapped()
	rootCmdMu.Lock()
	defer rootCmdMu.Unlock()
	ensureCommandsRegisteredLocked()
}

func ensureCommandsRegisteredLocked() {
	registerCommandsOnce.Do(func() {
		registerCommands()
		configureCuratedHelpSurface(rootCmd)
		cli.ApplyBrandingToCommandTree(rootCmd, brand.ExecutableName(), brand.ProductName())
		cli.RegisterQuarantinedCommands(rootCmd)
		cli.ApplyFlagErrorSuggestions(rootCmd)
	})
	// Re-run kind registration every time so tests that set ZQK_TEST_ROOT after first
	// NewRootCommand() still get dynamic kind subcommands (e.g. object backlog_item fields).
	objCmd, _, _ := rootCmd.Find([]string{"object"})
	if objCmd != nil && objCmd.Name() == "object" {
		object.RegisterDynamicKindCommands(objCmd)
	}
	internalCmd, _, _ := rootCmd.Find([]string{"internal"})
	if internalCmd != nil && internalCmd.Name() == "internal" {
		internal.RegisterDynamicInternalKindCommands(internalCmd)
	}
}

// NewRootCommand returns the fully configured root command.
// This is intended for in-process callers (tests, tools) that want to
// execute CLI flows without going through main()/Execute().
// NOTE: This returns the global rootCmd instance; tests should be careful
// about cross-test mutation of flags and subcommands.
func NewRootCommand() *cobra.Command {
	EnsureAppBootstrapped()
	// Inject entitlement checker to cli
	clitool.CheckEntitlementFunc = entitlements.CheckEntitlementBundle
	ensureCommandsRegistered()
	return rootCmd
}

// Execute adds all child commands to the root command and sets flags appropriately.
func Execute() {
	EnsureAppBootstrapped()
	// If invoked directly as zgrep (binary name or symlink), prepend 'grep' command
	if len(os.Args) > 0 && filepath.Base(os.Args[0]) == "zgrep" {
		os.Args = append([]string{os.Args[0], "grep"}, os.Args[1:]...)
	}

	applyMaxOSThreads()
	// Set the real MCP Client Transport as the default for the CLI
	federation.SetDefaultTransport(meshbroker.NewMCPClientTransport(""))

	ensureCommandsRegistered()
	// Initialize timeout hook and metrics tracking
	hook := clitool.GetTimeoutHook()

	// Set up metrics store (skip for help/version commands to avoid blocking)
	// Check args to see if this is a help or version request
	args := os.Args[1:]
	isHelpOrVersion := false
	for _, arg := range args {
		if arg == "-h" || arg == "--help" || arg == "help" || arg == "version" || arg == "--version" || arg == "-v" || arg == "completion" {
			isHelpOrVersion = true
			break
		}
	}

	if !isHelpOrVersion {
		projectRoot := cli.ResolveProjectRoot(".")
		if projectRoot != EmptyValue {
			metricsPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.MetricsDir, paths.CommandMetricsFile)
			metricsStore, err := clitool.NewFileMetricsStore(metricsPath)
			if err == nil {
				hook.SetMetricsStore(metricsStore)
			}
		}
	}

	// Wrap command execution with timeout and metrics
	ctx := pkgctx.NewSystemContext()
	// Use a brand-aware executable name for metrics and command tracking.
	// Default is derived from os.Args[0] (and can be overridden later by config in PersistentPreRunE).
	brand.SetExecutableName(filepath.Base(os.Args[0]))
	command := brand.ExecutableName()
	commandArgs := os.Args[1:]

	// Dispatch loop (single job): run with timeout + progress so CLI and MCP share the same path.
	// See docs/architecture/DISPATCH_LOOP_AND_MCP.md.
	err := hook.WrapCommand(ctx, command, commandArgs, func(execCtx context.Context) error {
		item := &dispatch.WorkItem{
			OperationType: "cli",
			ProjectRoot:   cli.ResolveProjectRoot("."),
			Profile:       profileHuman,
		}
		runner := func(ctx context.Context) error {
			if uErr := cli.ValidateUnknownSubcommand(rootCmd, commandArgs); uErr != nil {
				if !rootCmd.SilenceErrors {
					targetPath := rootCmd.CommandPath()
					var useErr *cli.UnknownSubcommandError
					if errors.As(uErr, &useErr) && useErr.Command != nil {
						targetPath = useErr.Command.CommandPath()
					}
					rootCmd.PrintErrln(rootCmd.ErrPrefix(), uErr.Error())
					rootCmd.PrintErrf("Run '%v --help' for usage.\n", targetPath)
				}
				return uErr
			}
			rootCmd.SetArgs(commandArgs)
			rootCmd.SetContext(ctx)
			if ctx != nil {
				return rootCmd.ExecuteContext(ctx)
			}
			return rootCmd.Execute()
		}
		return dispatch.Run(execCtx, item, runner)
	})

	// Ensure profiling resources are stopped and written even if command aborted or timed out
	if cpuProfileFile != nil {
		pprof.StopCPUProfile()
		_ = cpuProfileFile.Close()
		cpuProfileFile = nil
	}
	if goroutineProfilePath != "" {
		_ = writeGoroutineProfile(goroutineProfilePath)
		goroutineProfilePath = ""
	}

	// Prevent uninterruptible-sleep (UE) cascade after command completion.
	//
	// Root cause: when stdout/stderr are connected to a full pipe or socket buffer
	// (e.g. IDE terminal socket, piped output), any goroutine that tries to write
	// to them enters uninterruptible sleep (UE) at the kernel level.  On macOS, a UE
	// process holds the binary's vm_object lock.  Every subsequent exec() of the same
	// binary then blocks at _dyld_start + 0, also entering UE state — cascading until
	// the machine must be rebooted.
	//
	// Two-layer defence applied after the main command output is fully written:
	//
	//   Layer 1 — Hard exit watchdog: if any cleanup operation (FlushAll, PersistentPostRunE
	//   audit events, error logging) blocks indefinitely, this goroutine forces the process
	//   to exit within 8 s.  It uses os.Exit so it kills goroutines in UE state too.
	//
	//   Layer 2 — O_NONBLOCK on stdout/stderr: converts future blocking writes from
	//   cleanup goroutines into Go-runtime async I/O (netpoller park, not kernel UE).
	//   Parked goroutines are killed cleanly when the process exits.
	exitCode := 0
	if err != nil {
		exitCode = 1
		var exitCoder interface{ ExitCode() int }
		if errors.As(err, &exitCoder) {
			exitCode = exitCoder.ExitCode()
		}
	}
	if !isHelpOrVersion {
		// Layer 1: watchdog goroutine.
		goroutinelabels.NewGoroutine("app", "exit watchdog").StartSimple(func() {
			exitTimer := time.NewTimer(8 * time.Second)
			defer exitTimer.Stop()
			<-exitTimer.C
			os.Exit(exitCode)
		})
		// Layer 2: mark stdout/stderr non-blocking.  The main command output has already
		_ = syscall.O_RDONLY
		// _ = syscall.SetNonblock(int(os.Stdout.Fd()), true) //nolint:errcheck,gosec // Best effort; G115: FD from os.Stdout
		// _ = syscall.SetNonblock(int(os.Stderr.Fd()), true) //nolint:errcheck,gosec // Best effort; G115: FD from os.Stderr
	}

	// Ensure CAS index updates are flushed before process exit.
	//
	// CAS index writes are batched asynchronously for throughput. For CLI commands, it's important
	// that once the command returns, other processes can immediately read what was written/updated.
	// This also prevents tests from racing on index persistence.
	//
	// CRITICAL: Flush BEFORE error handling - otherwise os.Exit(1) prevents flush and creates
	// stale index entries (files written but index not persisted). See core-backlog.
	if !isHelpOrVersion {
		// Reverse-ref writes are debounced. A CLI that exits first leaves the on-disk
		// index pointing at deleted objects, so whats-next reports silent object loss
		// while a later system check can still look clean.
		storage.FlushPendingReverseReferenceIndexPersist()
		drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second) // Background: shutdown drain // Background: request-or-shutdown derived
		if drainErr := storage.GetGlobalShutdownCoordinator().DrainAll(drainCtx); drainErr != nil {
			logging.Fluent(logging.NewLogger(os.Stderr, logging.WarnLevel, logging.NewTextFormatter(drainCtx))).
				Warn("storage shutdown drain completed with warnings").
				WithError(drainErr).
				Log()
		}
		if darwinErr := filecas.DrainDarwinSyncQueueContext(drainCtx); darwinErr != nil {
			logging.Fluent(logging.NewLogger(os.Stderr, logging.WarnLevel, logging.NewTextFormatter(drainCtx))).
				Warn("darwin CAS sync queue drain completed with warnings").
				WithError(darwinErr).
				Log()
		}
		drainCancel()
		hook.Wait() // Wait for async metrics recording
	}

	if err != nil {
		// Determine logging profile from context flag or default to human
		// This ensures MCP mode errors go to stderr, not stdout
		profile := profileHuman // Default
		if contextFlag, flagErr := rootCmd.Flags().GetString("context"); flagErr == nil && contextFlag != EmptyValue {
			profile = contextFlag
		}

		// CRITICAL: In MCP mode (detected via environment variable), always use "mcp" profile
		// This ensures errors go to stderr, not stdout, preventing JSON-RPC pollution
		if zqkenv.MCPAccountID().Get() != EmptyValue {
			profile = profileMCP
		}

		// Help/version skips file-logging init; Fluent may have no sink. Always emit via
		// a stderr logger so agents/operators see the failure (silent exit 1 breaks MMORCH).
		// CLI fail-closed visibility on help/version path.
		stderrLogger := logging.NewLogger(os.Stderr, logging.ErrorLevel, logging.NewTextFormatter(context.Background())) // Background: root logger formatter // Background: request-or-shutdown derived
		logger := logging.GetLoggerFromProfile(profile)
		if isExpectedObjectNotFound(err) {
			// Get miss, feed-id infer-kind, or recycle MCP auth gap — fail-closed, not a crash.
			logging.Fluent(stderrLogger).Warn("Expected client miss").WithError(err).Log()
		} else if isNonBlockingWarningError(err) {
			// Non-blocking warnings (exit code 3): clean completion with advisory findings, not a crash or command failure.
			logging.Fluent(logger).Info("Command completed with non-blocking warnings").WithError(err).Log()
		} else if isInformationalCommandError(err) {
			// Informational client/routing/syntax errors: newspaper headline, not an unrecoverable system crash.
			infoStderr := logging.NewLogger(os.Stderr, logging.InfoLevel, logging.NewTextFormatter(context.Background()))
			logging.Fluent(infoStderr).Info("Command execution unfulfilled").WithError(err).Log()
			logging.Fluent(logger).Info("Command execution unfulfilled").WithError(err).Log()
		} else {
			if profile != profileHuman {
				logging.Fluent(stderrLogger).Error("ZQK_EXECUTION_ERR", err).Log()
			} else if isTimeoutHookSyntheticError(err) {
				// TimeoutHook returns directly when the command deadline or interrupt fires,
				// bypassing Cobra's own stderr error printer. Emit to stderr so operators never
				// see a silent exit 1 with empty stdout/stderr (GH-1491).
				_, _ = fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			}
			logging.Fluent(logger).Error("Command execution failed", err).Log()
		}
		os.Exit(exitCode)
	}
}

func isTimeoutHookSyntheticError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "command timed out") ||
		strings.Contains(msg, "command context cancelled") ||
		strings.Contains(msg, "command interrupted")
}

func isNonBlockingWarningError(err error) bool {
	if err == nil {
		return false
	}
	var exitCoder interface{ ExitCode() int }
	return errors.As(err, &exitCoder) && exitCoder.ExitCode() == 3
}

func isExpectedObjectNotFound(err error) bool {
	if storage.IsExpectedObjectGetMiss(err) {
		return true
	}
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	// Recycle/MCP bootstrap: Cursor reconnects as ACC-system or with no token.
	return strings.Contains(msg, "account acc-system not found") ||
		strings.Contains(msg, "missing token in")
}

func isInformationalCommandError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "semantic routing failed") ||
		strings.Contains(msg, "could not semantically resolve") ||
		strings.Contains(msg, "unknown command") ||
		strings.Contains(msg, "unknown flag") ||
		strings.Contains(msg, "flag provided but not defined")
}

// rootPreRunInitFileLogging configures global file logging from profile/config (extracted to reduce gocyclo in rootPersistentPreRunE).
func rootPreRunInitFileLogging(cmd *cobra.Command, projectRoot string, isHelpCommand bool) {
	isInitCommand := false
	if len(os.Args) >= 3 && os.Args[1] == "system" && os.Args[2] == "init" {
		isInitCommand = true
	} else if len(os.Args) >= 2 && os.Args[1] == "init" {
		isInitCommand = true
	}
	if projectRoot == EmptyValue || isHelpCommand || isInitCommand {
		return
	}
	// Determine formatter based on profile/context
	// This determines both the formatter and the log file extension (.json vs .log)
	var formatter logging.Formatter

	// Check context flag first (highest precedence)
	profile := profileHuman // Default
	fileLogLevel := logging.InfoLevel
	if contextFlag := cli.GetFlagFromChain(cmd, "context"); contextFlag != nil && contextFlag.Value.String() != EmptyValue {
		profile = contextFlag.Value.String()
	} else {
		// Check if this is the MCP serve command (before checking config)
		// MCP serve should always use "mcp" profile for JSON logging
		if cmd.Parent() != nil && cmd.Parent().Name() == profileMCP && cmd.Name() == "serve" {
			profile = profileMCP
		} else {
			// Check config file for profile and logging.level
			// Check config/zqk.yaml.
			for _, rel := range paths.ProjectYAMLConfigRelatives() {
				configPath := filepath.Join(projectRoot, rel)
				data, err := fileutil.ReadFile(configPath)
				if err != nil {
					continue
				}
				var config map[string]any
				if err := yaml.Unmarshal(data, &config); err != nil {
					continue
				}
				if profileVal, ok := config["profile"].(string); ok && profileVal != EmptyValue {
					profile = profileVal
				}
				if loggingSection, ok := config["logging"].(map[string]any); ok {
					if profileVal, ok := loggingSection["profile"].(string); ok && profileVal != EmptyValue {
						profile = profileVal
					}
					if levelStr, ok := loggingSection["level"].(string); ok && levelStr != EmptyValue {
						if lv, ok := logging.ParseLevel(levelStr); ok {
							fileLogLevel = lv
						}
					}
				}
				break // use first config file found
			}
		}
	}

	// Check for MCP mode (environment variable) - this is for subprocesses
	if zqkenv.MCPAccountID().Get() != EmptyValue {
		profile = profileMCP
	}

	// Globally enforce --verbose flag by upgrading human profile to debug profile
	if verboseFlag := cli.GetFlagFromChain(cmd, "verbose"); verboseFlag != nil && verboseFlag.Value.String() == "true" {
		if profile == profileHuman {
			profile = profileDebug
		}
	}

	// Determine formatter based on profile
	// JSON formatter: mcp, system, ai-agent -> log-events.json
	// Text formatter: human, debug -> log-events.log
	// Use command context for all formatters
	formatterCtx := cmd.Context()
	when.When(func() bool { return profile == profileMCP || profile == profileSystem || profile == profileAIAgent }).Then(func() {
		formatter = logging.NewJSONFormatter(formatterCtx)
	}).OrElseWhen(func() bool { return profile == profileDebug }).Then(func() {
		formatter = logging.NewCompactFormatter(formatterCtx)
	}).OrElse(func() {
		formatter = logging.NewTextFormatter(formatterCtx)
	}).Run()

	// Initialize router with formatter, profile, and file log level (from config logging.level or default info)
	if err := logging.InitializeGlobalRouter(projectRoot, formatter, profile, fileLogLevel); err != nil {
		// Log error but don't fail command - file logging is best-effort
		// Use a simple logger since router isn't initialized yet
		simpleLogger := logging.NewLogger(os.Stderr, logging.DebugLevel, logging.NewJSONFormatter(formatterCtx))
		logging.Fluent(simpleLogger).Warn("Failed to initialize file logging").
			WithError(err).
			Log()
	}
}

// applyFallbackFormatAndProfile preserves explicit --format and machine-readable --context (e.g. mcp)
// when full context loading falls back to a minimal context.
func applyFallbackFormatAndProfile(cmd *cobra.Command, inner *cli.Context) {
	if cmd == nil || inner == nil || inner.Context == nil {
		return
	}
	if ctxFlag := cli.GetFlagFromChain(cmd, "context"); ctxFlag != nil {
		if profile := ctxFlag.Value.String(); profile != EmptyValue {
			inner.Profile = profile
			switch profile {
			case profileMCP:
				inner.Context.Format = string(cli.FormatJSON)
				inner.Format = cli.FormatJSON
			case profileAIAgent:
				inner.Context.Format = string(cli.FormatJSONL)
				inner.Format = cli.FormatJSONL
			}
		}
	}
	if cli.FormatFlagExplicitlySet(cmd) {
		if explicitFmt := cli.GetFormat(cmd); explicitFmt != EmptyValue {
			inner.Context.Format = string(explicitFmt)
			inner.Format = explicitFmt
		}
	}
}

// rootPersistentPreRunE is extracted from init to keep cyclomatic complexity in bounds (gocyclo).
//
//nolint:gocyclo
func rootPersistentPreRunE(cmd *cobra.Command, args []string) error {
	// Platform-independent orphan prevention: exit when MCP server (parent) dies
	parentDeathWatcherOnce.Do(startParentDeathWatcherIfSet)

	diagnostics.StartPprofServerIfEnabled()

	initStart := time.Now()
	mcpInitTrace(initStart, "pre_run_start")

	// Start CPU profiling if --cpuprofile or --cpu-profile was set (once per run)
	if cpuProfileFile == nil {
		var profName string
		if f := cli.GetFlagFromChain(cmd, "cpuprofile"); f != nil && f.Value.String() != EmptyValue {
			profName = f.Value.String()
		} else if f := cli.GetFlagFromChain(cmd, "cpu-profile"); f != nil && f.Value.String() != EmptyValue {
			profName = f.Value.String()
		}

		if profName != "" {
			if f, err := fileutil.Create(profName); err == nil {
				if err := pprof.StartCPUProfile(f); err == nil {
					cpuProfileFile = f
				} else {
					_ = f.Close()
				}
			}
		}
	}

	// Capture goroutine profile target if --goroutine-profile or --goroutines-profile was set
	if goroutineProfilePath == "" {
		if f := cli.GetFlagFromChain(cmd, "goroutine-profile"); f != nil && f.Value.String() != EmptyValue {
			goroutineProfilePath = f.Value.String()
		} else if f := cli.GetFlagFromChain(cmd, "goroutines-profile"); f != nil && f.Value.String() != EmptyValue {
			goroutineProfilePath = f.Value.String()
		}
	}
	// Optional: channel for background storage init (commands that require storage, e.g. object/internal)
	var objectStorageReady chan struct {
		p   storage.ObjectStorageProvider
		err error
	}
	// Detect help/version commands to avoid expensive initialization
	// Check multiple sources: cmd name, args passed to PreRunE, and os.Args
	isCompletion := false
	for c := cmd; c != nil; c = c.Parent() {
		if c.Name() == "completion" {
			isCompletion = true
			break
		}
	}
	isHelpCommand := cmd.Name() == "help" || cmd.Name() == "version" || cmd.Name() == "completion" || cmd.Name() == "quickstart" || isCompletion ||
		argsContainHelpOrVersion(os.Args[1:]) || argsContainHelpOrVersion(args)

	isInitCommand := false
	if len(os.Args) >= 3 && os.Args[1] == "system" && os.Args[2] == "init" {
		isInitCommand = true
	} else if len(os.Args) >= 2 && os.Args[1] == "init" {
		isInitCommand = true
	}

	resolver := cli.ResolveProjectRoot
	if isInitCommand {
		resolver = func(startPath string) string { return "" }
	}

	// Initialize CLI context - bundles all initialization state
	// ResolveProjectRoot ensures explicit roots (ZQK_PROJECT_ROOT, ZQK_TEST_ROOT) override CWD.
	initCtx := pkgctx.NewCliInitializationContext(resolver, ".")
	projectRoot := initCtx.GetProjectRoot()
	mcpInitTrace(initStart, "project_root_resolved")

	// Allow CPU profile dump on SIGUSR2 (kill -USR2 <pid>); writes to projectRoot/.zqk/logs/cpu-<timestamp>.prof (or temp dir if no project)
	logsDir := fileutil.TempDir()
	if projectRoot != EmptyValue {
		logsDir = filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir)
	}
	diagnostics.StartCPUProfileOnSIGUSR2(logsDir)

	// Resolve orchestration requirements from the command that will run (annotations + defaults).
	// See internal/cli/command_requirements.go and docs/architecture/COMMAND_ORCHESTRATION.md.
	req := cli.GetCommandRequirements(cmd, args)

	// Pre-warm storage in background only when an initialized kernel process directory exists
	// AND the command requires storage or a session.
	// Never create a .zqk skeleton before AuthMiddleware verifies kernel initialization (#2808),
	// and never initialize .zqk/process storage for storage-optional commands (e.g. prime, grep, refactor, impact).
	hasProjectDataDir := projectRoot != EmptyValue && fileutil.Exists(paths.ProjectDataDirPath(projectRoot))
	hasKernelStorageDir := hasProjectDataDir && (fileutil.Exists(paths.ResolvePathFromCacheOrConstant(projectRoot, "process", paths.ProcessDir)) || zqkenv.TestRoot().Get() != EmptyValue)
	if !isHelpCommand && !isInitCommand && hasKernelStorageDir && (req.RequiresStorage || req.RequiresSession) {
		objectStorageReady = make(chan struct {
			p   storage.ObjectStorageProvider
			err error
		}, 1)
		root := projectRoot
		goroutinelabels.NewGoroutine("app", "storage initialization").StartSimple(func() {
			ctx := pkgctx.NewSystemContext()
			p, err := storage.GetGlobalStorageProviderCache().GetOrCreate(ctx, root)
			objectStorageReady <- struct {
				p   storage.ObjectStorageProvider
				err error
			}{p, err}
		})
	}

	// Initialize global log router with file destination only when .zqk exists (#2808).
	if hasProjectDataDir {
		rootPreRunInitFileLogging(cmd, projectRoot, isHelpCommand)
	}

	// For help/version commands, create a minimal no-op context with system defaults only
	// This keeps the pattern consistent without blocking on project/storage initialization
	if isHelpCommand {
		ctx, err := cli.GetContextFromCommand(cmd, initCtx)
		if err != nil {
			// If context creation fails, create minimal context with defaults
			manager := cli.NewContextManager()
			minimalCtx, err := manager.LoadContext(initCtx)
			if err == nil && minimalCtx != nil {
				cli.SetContext(cmd, cli.ContextFromInner(minimalCtx))
			}
		} else {
			cli.SetContext(cmd, ctx)
		}
		return nil
	}

	// Enforce Centralized Auth Middleware
	if !isInitCommand {
		if err := AuthMiddleware(cmd, projectRoot); err != nil {
			return err
		}
	}

	// Load context and apply to command (initCtx always provides valid project root)
	ctx, err := cli.GetContextFromCommand(cmd, initCtx)
	if err != nil {
		// Don't fail on context errors - create minimal context with defaults,
		// preserving explicit --format and machine-readable --context (e.g. mcp).
		manager := cli.NewContextManager()
		minimalCtx, err := manager.LoadContext(initCtx)
		if err == nil && minimalCtx != nil {
			wrapped := cli.ContextFromInner(minimalCtx)
			applyFallbackFormatAndProfile(cmd, wrapped)
			cli.SetContext(cmd, wrapped)
		}
		return nil
	}

	// Store context in command for later use
	cli.SetContext(cmd, ctx)
	mcpInitTrace(initStart, "context_loaded")

	// Apply brand configuration from context so all subsequent rendering uses config, not hardcoded strings.
	// If not provided, fall back to the runtime-executable name.
	if ctx != nil && ctx.Context != nil {
		if ctx.ExecutableName != EmptyValue {
			brand.SetExecutableName(ctx.ExecutableName)
			paths.CLICommandName = ctx.ExecutableName
		}
		if ctx.ProductName != EmptyValue {
			brand.SetProductName(ctx.ProductName)
		}
		if ctx.NamespacePrefix != EmptyValue {
			brand.SetNamespacePrefix(ctx.NamespacePrefix)
			paths.SetNamespacePrefix(ctx.NamespacePrefix)
		}
	}
	cli.ApplyBrandingToCommandTree(rootCmd, brand.ExecutableName(), brand.ProductName())

	// Project root is already available from initCtx above

	// Check scheduler daemon status when the target command requires it (see command_requirements).
	// Commands that manage the scheduler (start/stop/status) set RequiresSchedulerCheck=false.
	if !isHelpCommand && req.RequiresSchedulerCheck {
		if err := checkSchedulerDaemonStatus(projectRoot, cmd, ctx); err != nil {
			return err
		}
	}

	// Check for CLI reminder (interrupt notification) - but skip for help/version
	// This ensures reminders are visible even during long-running operations
	// Run synchronously but quickly (just file I/O) so it appears before command output
	isTestRoot := zqkenv.TestRoot().Get() != EmptyValue
	if !isHelpCommand && projectRoot != EmptyValue {
		checkCLIReminderInRoot(projectRoot)

		// TEST SESSION PRIVILEGE ELEVATION
		// In a Test Session, we bypass monotonous human-in-the-loop gates (like policy interrupts)
		// to allow the automated test execution to proceed without being blocked.
		if !isTestRoot {
			if err := checkPolicyInterruptGateInRoot(projectRoot); err != nil {
				return err
			}
		}
	}

	// Initialize command execution tracker for comprehensive tracking
	tracker := clitool.NewCommandExecutionTracker()

	// Extract command information
	// Use CommandPath() directly - it already includes the full command path (e.g., "zqk system check")
	// Don't prepend "zqk" as CommandPath() already includes it
	fullCommand := cmd.CommandPath()
	tracker.SetCommand(fullCommand, args)
	tracker.SetNormalizedCommand(clitool.NormalizeCommand(fullCommand, args))

	// Extract flags
	flags := clitool.ExtractFlagsFromCommand(cmd)
	tracker.SetFlags(flags)

	// Extract context information
	tracker.SetContext(ctx.PriorityPlan, ctx.Workstream, ctx.Milestone)

	// Set actor information from the authenticated context (injected by AuthMiddleware)
	secCtx := pkgctx.GetSecurityContext(cmd.Context())
	if secCtx == nil {
		secCtx = pkgctx.NewGuestSecurityContext()
	}
	tracker.SetActor(secCtx.AccountID, secCtx.Roles)

	// Store tracker in command context for access during execution
	cmdCtx := cmd.Context()
	if cmdCtx == nil {
		cmdCtx = pkgctx.NewSystemContext()
	}
	cmd.SetContext(clitool.WithTracker(cmdCtx, tracker))

	// Use pre-warmed storage when the target command required it (objectStorageReady set above).
	if objectStorageReady != nil && !isHelpCommand {
		mcpInitTrace(initStart, "storage_wait_start")
		result := <-objectStorageReady
		mcpInitTrace(initStart, "storage_ready")
		if result.err == nil {
			if cli.OnStorageCreated != nil {
				cli.OnStorageCreated(result.p)
			}
			// Register in cli process cache so lifecycle hooks that use GetObjectStorageForProjectRoot
			// (e.g. TryEmitRemainingOpenDrained) see storage; context alone is insufficient.
			cli.RegisterStorageForProjectRoot(projectRoot, result.p)
			cmd.SetContext(cli.WithStorageProvider(cmd.Context(), result.p))
		}
	}

	// STRICT MANDATE: ALL commands (except help) MUST establish or reuse a valid ZQK session,
	// unless explicitly opted out via RequireSession(false).
	// This enforces the architectural integrity of the system and eliminates brittle snowflake logic.
	// (Test bypass: Test suites running against ZQK_TEST_ROOT mock their own lifecycles)
	if !isHelpCommand && !isInitCommand && projectRoot != EmptyValue && !isTestRoot && req.RequiresSession {
		if p := cli.GetStorageProvider(cmd.Context()); p != nil {
			if sp, ok := p.(storage.ObjectStorageProvider); ok {
				title := cmd.CommandPath()
				accountID := secCtx.AccountID
				sessionID, reused := TryReuseSession(cmd.Context(), projectRoot, title, accountID, sp)
				if !reused {
					sessionID = StartZqkSession(cmd.Context(), projectRoot, title, accountID, sp)
					if sessionID != EmptyValue && !zqksession.IsAgentProcess(cmd.Context()) {
						WritePersistedSessionID(cmd.Context(), projectRoot, sessionID, accountID, sp)
					}
				}

				// ENFORCE SESSION VALIDITY
				if sessionID == EmptyValue {
					return handslapper.Electrocute(cmd.Context(), "VALID ZQK SESSION REQUIRED", "Execution without a managed session is strictly forbidden")
				}

				nextCtx := WithZqkSessionID(cmd.Context(), sessionID)
				if rec := zqksession.HydrateIdentityFromSession(nextCtx, sessionID, secCtx, sp); rec.SessionID != EmptyValue {
					if rec.HostSessionID != EmptyValue {
						nextCtx = pkgctx.WithHostSessionID(nextCtx, rec.HostSessionID)
					}
					if rec.ParentSessionID != EmptyValue {
						nextCtx = pkgctx.WithParentSessionID(nextCtx, rec.ParentSessionID)
					}
					if rec.PersonaID != EmptyValue && secCtx != nil && secCtx.PersonaID == EmptyValue {
						secCtx.PersonaID = rec.PersonaID
					}
				}
				cmd.SetContext(nextCtx)
			} else {
				return errfmt.Errorf("fatal: valid ZQK session required but storage provider is unavailable")
			}
		} else {
			return errfmt.Errorf("fatal: valid ZQK session required but storage was not initialized")
		}
	}

	mcpInitTrace(initStart, "pre_run_done")
	return nil
}

func emitReferenceShockwaves(projectRoot, kind, id string, objectData map[string]any) {
	switch kind {
	case objects.KindTestCase:
		for _, critID := range lifecycle.StringRefsFromAny(objectData[objects.FieldKeyCriteriaRefs]) {
			lifecycle.AppendReferenceLinked(projectRoot, objects.KindTestCase, id, objects.KindCriteria, critID, objects.FieldKeyCriteriaRefs)
		}
		for _, reqID := range lifecycle.StringRefsFromAny(objectData[objects.FieldKeyRequirementRefs]) {
			lifecycle.AppendReferenceLinked(projectRoot, objects.KindTestCase, id, objects.KindRequirement, reqID, objects.FieldKeyRequirementRefs)
		}
		for _, bliID := range lifecycle.StringRefsFromAny(objectData[objects.FieldKeyBacklogItemRefs]) {
			lifecycle.AppendReferenceLinked(projectRoot, objects.KindTestCase, id, objects.KindBacklogItem, bliID, objects.FieldKeyBacklogItemRefs)
		}
	case objects.KindCriteria:
		for _, tcID := range lifecycle.StringRefsFromAny(objectData[objects.FieldKeyTestCaseRefs]) {
			lifecycle.AppendReferenceLinked(projectRoot, objects.KindCriteria, id, objects.KindTestCase, tcID, objects.FieldKeyTestCaseRefs)
		}
	case objects.KindBacklogItem:
		for _, critID := range lifecycle.StringRefsFromAny(objectData[objects.FieldKeyCriteriaRefs]) {
			lifecycle.AppendReferenceLinked(projectRoot, objects.KindBacklogItem, id, objects.KindCriteria, critID, objects.FieldKeyCriteriaRefs)
		}
		for _, tcID := range lifecycle.StringRefsFromAny(objectData[objects.FieldKeyTestCaseRefs]) {
			lifecycle.AppendReferenceLinked(projectRoot, objects.KindBacklogItem, id, objects.KindTestCase, tcID, objects.FieldKeyTestCaseRefs)
		}
	}
}
