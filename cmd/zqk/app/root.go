package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/cmd/zqk/object"
	"github.com/zqk-os/zqk/pkg/brand"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/rootruntime"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/diagnostics"
	"github.com/zqk-os/zqk/pkg/dispatch"
	"github.com/zqk-os/zqk/pkg/entitlements"
	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/federation/meshbroker"
	"github.com/zqk-os/zqk/pkg/logging"
	_ "github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	internal "github.com/zqk-os/zqk/pkg/zqkcli"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const EmptyValue = ""

// Version information - set at build time via ldflags.
var (
	version   = "dev"
	buildDate = "unknown"
	gitCommit = "unknown"
)

var (
	cpuProfileFile         *fileutil.File
	goroutineProfilePath   string
	parentDeathWatcherOnce sync.Once
)

func init() {
	debug.SetMemoryLimit(300 * 1024 * 1024)
	cobra.EnableTraverseRunHooks = true
}

// rootCmd represents the base command when called without any subcommands.
var rootCmd = clitool.NewCommandBuilder(paths.CLICommandName).WithVersion(version).Build()

var (
	rootCmdMu            sync.Mutex
	registerCommandsOnce sync.Once
)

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
	// Re-run kind registration every time so tests setting ZQK_TEST_ROOT after first
	// NewRootCommand() still get dynamic kind subcommands.
	if objCmd, _, err := rootCmd.Find([]string{"object"}); err == nil && objCmd != nil && objCmd.Name() == "object" {
		object.RegisterDynamicKindCommands(objCmd)
	}
	if internalCmd, _, err := rootCmd.Find([]string{"internal"}); err == nil && internalCmd != nil && internalCmd.Name() == "internal" {
		internal.RegisterDynamicInternalKindCommands(internalCmd)
	}
}

// NewRootCommand returns the fully configured root command for in-process callers and tests.
func NewRootCommand() *cobra.Command {
	EnsureAppBootstrapped()
	clitool.CheckEntitlementFunc = entitlements.CheckEntitlementBundle
	ensureCommandsRegistered()
	return rootCmd
}

// Execute adds all child commands to the root command and executes the CLI.
func Execute() {
	EnsureAppBootstrapped()
	os.Args = rootruntime.NormalizeZgrepArgs(os.Args)

	applyMaxOSThreads()
	federation.SetDefaultTransport(meshbroker.NewMCPClientTransport(""))
	ensureCommandsRegistered()

	hook := clitool.GetTimeoutHook()
	args := os.Args[1:]
	isHelpOrVersion := rootruntime.IsHelpOrVersionArgs(args)
	if !isHelpOrVersion && !rootruntime.IsInitCommandArgs(os.Args) {
		if metricsRoot := cli.ResolveProjectRoot("."); paths.IsValidProjectRoot(metricsRoot) {
			if err := rootruntime.SetupMetricsStore(metricsRoot, hook); err != nil {
				logging.LogSwallowedError(err)
			}
		}
	}

	ctx := pkgctx.NewSystemContext()
	brand.SetExecutableName(filepath.Base(os.Args[0]))
	command := brand.ExecutableName()

	err := hook.WrapCommand(ctx, command, args, func(execCtx context.Context) error {
		item := &dispatch.WorkItem{
			OperationType: "cli",
			ProjectRoot:   cli.ResolveProjectRoot("."),
			Profile:       profileHuman,
		}
		return dispatch.Run(execCtx, item, rootruntime.BuildDispatchRunner(rootCmd, args))
	})

	flushProfilesOnExit()

	exitCode := rootruntime.ExitCodeFromError(err)
	if !isHelpOrVersion {
		// Wait for drains up to DefaultExitWatchdogDelay to avoid UE cascades on blocked pipes.
		rootruntime.StartExitWatchdog(exitCode, rootruntime.DefaultExitWatchdogDelay, os.Exit)
		rootruntime.DrainBeforeExit(rootruntime.DefaultShutdownDrainTimeout, hook.Wait, os.Stderr)
	}

	if err != nil {
		contextFlag := ""
		if flagVal, flagErr := rootCmd.Flags().GetString("context"); flagErr == nil {
			contextFlag = flagVal
		}
		profile := rootruntime.ResolveErrorLoggingProfile(contextFlag, zqkenv.MCPAccountID().Get(), profileHuman)
		rootruntime.ReportExecutionError(err, profile, os.Stderr)
		os.Exit(exitCode)
	}
}

func flushProfilesOnExit() {
	if cpuProfileFile != nil {
		if err := rootruntime.StopAndCloseCPUProfile(cpuProfileFile); err != nil {
			logging.LogSwallowedError(err)
		}
		cpuProfileFile = nil
	}
	if goroutineProfilePath != "" {
		if err := rootruntime.WriteGoroutineProfile(goroutineProfilePath); err != nil {
			logging.LogSwallowedError(err)
		}
		goroutineProfilePath = ""
	}
}

func rootPersistentPreRunE(cmd *cobra.Command, args []string) error {
	parentDeathWatcherOnce.Do(rootruntime.StartParentDeathWatcherIfSet)
	diagnostics.StartPprofServerIfEnabled()

	initStart := time.Now()
	rootruntime.MCPInitTrace(initStart, "pre_run_start")
	capturePreRunProfilingFlags(cmd)

	isHelpCommand := isHelpOrVersionPreRun(cmd, args)
	isInitCommand := rootruntime.IsInitCommandArgs(os.Args)
	resolver := rootruntime.ResolveProjectRootForInit(isInitCommand, cli.ResolveProjectRoot)
	initCtx := pkgctx.NewCliInitializationContext(resolver, ".")
	projectRoot := initCtx.GetProjectRoot()
	rootruntime.MCPInitTrace(initStart, "project_root_resolved")

	logsDir := fileutil.TempDir()
	if projectRoot != EmptyValue {
		logsDir = filepath.Join(projectRoot, paths.ProjectDataDir, paths.LogsDir)
	}
	diagnostics.StartCPUProfileOnSIGUSR2(logsDir)

	if isHelpCommand {
		if ctx, err := cli.GetContextFromCommand(cmd, initCtx); err == nil {
			cli.SetContext(cmd, ctx)
		} else {
			rootruntime.AttachMinimalFallbackContext(cmd, initCtx, false)
		}
		return nil
	}
	if !isInitCommand {
		if err := paths.ValidateProjectRootResolution(".", projectRoot); err != nil {
			return err
		}
		if projectRoot != EmptyValue {
			if err := paths.RepairProjectBinSymlinksOnStartup(projectRoot); err != nil {
				logging.LogSwallowedError(err)
			}
		}
		if err := AuthMiddleware(cmd, projectRoot); err != nil {
			return err
		}
	}

	req := cli.GetCommandRequirements(cmd, args)
	hasProjectDataDir := projectRoot != EmptyValue && fileutil.Exists(paths.ProjectDataDirPath(projectRoot))
	hasKernelStorageDir := hasProjectDataDir && (fileutil.Exists(paths.ResolvePathFromCacheOrConstant(projectRoot, "process", paths.ProcessDir)) || zqkenv.TestRoot().Get() != EmptyValue)

	var objectStorageReady <-chan rootruntime.StorageWarmupResult
	if rootruntime.ShouldPrewarmStorage(hasKernelStorageDir, isHelpCommand, isInitCommand, req) {
		objectStorageReady = rootruntime.StartBackgroundStorageWarmup(projectRoot)
		defer func() {
			if objectStorageReady != nil {
				<-objectStorageReady
			}
		}()
	}
	if hasProjectDataDir {
		rootruntime.InitFileLogging(cmd, projectRoot, isHelpCommand, os.Args)
	}

	ctx := rootruntime.LoadContextOrFallback(cmd, initCtx)
	if ctx == nil {
		return nil
	}
	cli.SetContext(cmd, ctx)
	rootruntime.MCPInitTrace(initStart, "context_loaded")
	rootruntime.ApplyBrandFromContext(rootCmd, ctx)

	if err := runPreRunGuards(cmd, projectRoot, ctx, req.RequiresSchedulerCheck); err != nil {
		return err
	}
	secCtx := pkgctx.GetSecurityContext(cmd.Context())
	if secCtx == nil {
		secCtx = pkgctx.NewGuestSecurityContext()
	}
	rootruntime.InitCommandTracker(cmd, args, ctx, secCtx)

	if objectStorageReady != nil {
		rootruntime.MCPInitTrace(initStart, "storage_wait_start")
		result := <-objectStorageReady
		objectStorageReady = nil
		attachWarmupStorageProvider(cmd, projectRoot, initStart, result)
	}

	isTestRoot := zqkenv.TestRoot().Get() != EmptyValue
	if !isInitCommand && projectRoot != EmptyValue && !isTestRoot && req.RequiresSession {
		if err := rootruntime.EstablishOrReuseSession(cmd, projectRoot, secCtx, appSessionOps()); err != nil {
			return err
		}
	}
	rootruntime.MCPInitTrace(initStart, "pre_run_done")
	return nil
}

func capturePreRunProfilingFlags(cmd *cobra.Command) {
	if cpuProfileFile == nil {
		f, err := rootruntime.CaptureCPUProfileFromFlags(cmd)
		if err != nil {
			logging.LogSwallowedError(err)
		} else {
			cpuProfileFile = f
		}
	}
	if goroutineProfilePath == "" {
		goroutineProfilePath = rootruntime.ResolveGoroutineProfileFromFlags(cmd)
	}
}

func attachWarmupStorageProvider(cmd *cobra.Command, projectRoot string, initStart time.Time, result rootruntime.StorageWarmupResult) {
	rootruntime.MCPInitTrace(initStart, "storage_ready")
	if result.Err == nil {
		if cli.OnStorageCreated != nil {
			cli.OnStorageCreated(result.Provider)
		}
		cli.RegisterStorageForProjectRoot(projectRoot, result.Provider)
		cmd.SetContext(cli.WithStorageProvider(cmd.Context(), result.Provider))
	}
}

func isHelpOrVersionPreRun(cmd *cobra.Command, args []string) bool {
	return cmd.Name() == "help" || cmd.Name() == "version" || cmd.Name() == "completion" || cmd.Name() == "quickstart" ||
		rootruntime.IsCompletionCommand(cmd) ||
		argsContainHelpOrVersion(os.Args[1:]) ||
		argsContainHelpOrVersion(args)
}

func runPreRunGuards(cmd *cobra.Command, projectRoot string, ctx *cli.Context, checkScheduler bool) error {
	if checkScheduler {
		if err := checkSchedulerDaemonStatus(projectRoot, cmd, ctx); err != nil {
			return err
		}
	}
	if projectRoot == EmptyValue {
		return nil
	}
	checkCLIReminderInRoot(projectRoot)
	if zqkenv.TestRoot().Get() == EmptyValue {
		return checkPolicyInterruptGateInRoot(projectRoot)
	}
	return nil
}

func appSessionOps() rootruntime.SessionOps {
	return rootruntime.SessionOps{
		TryReuseSession:         TryReuseSession,
		StartSession:            StartZqkSession,
		WritePersistedSessionID: WritePersistedSessionID,
		WithSessionID:           WithZqkSessionID,
	}
}

func writeGoroutineProfile(filename string) error {
	return rootruntime.WriteGoroutineProfile(filename)
}

func startParentDeathWatcherIfSet() {
	rootruntime.StartParentDeathWatcherIfSet()
}

func mcpInitTrace(start time.Time, label string) {
	rootruntime.MCPInitTrace(start, label)
}

func isTimeoutHookSyntheticError(err error) bool {
	return rootruntime.IsTimeoutHookSyntheticError(err)
}

func isNonBlockingWarningError(err error) bool {
	return rootruntime.IsNonBlockingWarningError(err)
}

func isExpectedObjectNotFound(err error) bool {
	return rootruntime.IsExpectedObjectNotFound(err)
}

func isInformationalCommandError(err error) bool {
	return rootruntime.IsInformationalCommandError(err)
}

func rootPreRunInitFileLogging(cmd *cobra.Command, projectRoot string, isHelpCommand bool) {
	rootruntime.InitFileLogging(cmd, projectRoot, isHelpCommand, os.Args)
}

func emitReferenceShockwaves(projectRoot, kind, id string, objectData map[string]any) {
	rootruntime.EmitReferenceShockwaves(projectRoot, kind, id, objectData)
}
