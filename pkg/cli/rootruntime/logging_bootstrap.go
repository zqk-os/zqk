package rootruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/brand"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/handslapper"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/when"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

// defaultContextManagerProvider supplies a CLI context manager via dependency injection.
var defaultContextManagerProvider = cli.NewContextManager

// StorageWarmupResult holds the result of asynchronous pre-run storage initialization.
type StorageWarmupResult struct {
	Provider storage.ObjectStorageProvider
	Err      error
}

// MetricsStoreSetter attaches a command metrics store to the timeout hook.
type MetricsStoreSetter interface {
	SetMetricsStore(clitool.MetricsStore)
}

// SessionOps injects app-layer session management callbacks without creating cmd/zqk imports.
type SessionOps struct {
	TryReuseSession         func(ctx context.Context, projectRoot, title, accountID string, sp storage.ObjectStorageProvider) (string, bool)
	StartSession            func(ctx context.Context, projectRoot, title, accountID string, sp storage.ObjectStorageProvider) string
	WritePersistedSessionID func(ctx context.Context, projectRoot, sessionID, accountID string, sp storage.ObjectStorageProvider) bool
	WithSessionID           func(ctx context.Context, sessionID string) context.Context
}

// SetupMetricsStore opens the project command metrics store and installs it on hook.
func SetupMetricsStore(projectRoot string, hook MetricsStoreSetter) error {
	if strings.TrimSpace(projectRoot) == "" || hook == nil {
		return nil
	}
	metricsPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.MetricsDir, paths.CommandMetricsFile)
	metricsStore, err := clitool.NewFileMetricsStore(metricsPath)
	if err != nil {
		return err
	}
	hook.SetMetricsStore(metricsStore)
	return nil
}

// BuildDispatchRunner constructs the dispatch.Run callback for validating unknown subcommands
// and executing rootCmd with commandArgs.
func BuildDispatchRunner(rootCmd *cobra.Command, commandArgs []string) func(context.Context) error {
	return func(ctx context.Context) error {
		if rootCmd == nil {
			return errfmt.Errorf("root command is nil")
		}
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
}

func resolveBaseFileLoggingConfig(cmd *cobra.Command, projectRoot string) (string, logging.LogLevel) {
	if contextFlag := cli.GetFlagFromChain(cmd, "context"); contextFlag != nil && contextFlag.Value.String() != "" {
		return contextFlag.Value.String(), logging.InfoLevel
	}
	if cmd != nil && cmd.Parent() != nil && cmd.Parent().Name() == ProfileMCP && cmd.Name() == "serve" {
		return ProfileMCP, logging.InfoLevel
	}
	return loadLoggingConfigFromProjectYAML(projectRoot, ProfileHuman, logging.InfoLevel)
}

// ResolveFileLoggingConfig determines the logging profile, level, and whether file logging should initialize.
func ResolveFileLoggingConfig(cmd *cobra.Command, projectRoot string, args []string) (profile string, level logging.LogLevel, shouldInit bool) {
	if strings.TrimSpace(projectRoot) == "" || IsInitCommandArgs(args) {
		return "", logging.InfoLevel, false
	}
	profile, level = resolveBaseFileLoggingConfig(cmd, projectRoot)

	if zqkenv.MCPAccountID().Get() != "" {
		profile = ProfileMCP
	}
	if verboseFlag := cli.GetFlagFromChain(cmd, "verbose"); verboseFlag != nil && verboseFlag.Value.String() == "true" {
		if profile == ProfileHuman {
			profile = ProfileDebug
		}
	}
	return profile, level, true
}

func loadLoggingConfigFromProjectYAML(projectRoot, defaultProfile string, defaultLevel logging.LogLevel) (string, logging.LogLevel) {
	profile := defaultProfile
	level := defaultLevel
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
		if profileVal := objects.GetString(config, "profile"); profileVal != "" {
			profile = profileVal
		}
		if loggingSection, ok := config["logging"].(map[string]any); ok {
			if profileVal := objects.GetString(loggingSection, "profile"); profileVal != "" {
				profile = profileVal
			}
			if levelStr := objects.GetString(loggingSection, "level"); levelStr != "" {
				if lv, ok := logging.ParseLevel(levelStr); ok {
					level = lv
				}
			}
		}
		break
	}
	return profile, level
}

// NewFormatterForProfile selects the log formatter corresponding to profile.
func NewFormatterForProfile(ctx context.Context, profile string) logging.Formatter {
	var formatter logging.Formatter
	when.When(func() bool {
		return profile == ProfileMCP || profile == ProfileSystem || profile == ProfileAIAgent
	}).Then(func() {
		formatter = logging.NewJSONFormatter(ctx)
	}).OrElseWhen(func() bool {
		return profile == ProfileDebug
	}).Then(func() {
		formatter = logging.NewCompactFormatter(ctx)
	}).OrElse(func() {
		formatter = logging.NewTextFormatter(ctx)
	}).Run()
	return formatter
}

// InitFileLogging configures global file logging from flags/config. File logging is best-effort.
func InitFileLogging(cmd *cobra.Command, projectRoot string, isHelpCommand bool, args []string) {
	if isHelpCommand {
		return
	}
	profile, fileLogLevel, shouldInit := ResolveFileLoggingConfig(cmd, projectRoot, args)
	if !shouldInit {
		return
	}
	var formatterCtx context.Context
	if cmd != nil {
		formatterCtx = cmd.Context()
	}
	formatter := NewFormatterForProfile(formatterCtx, profile)
	if err := logging.InitializeGlobalRouter(projectRoot, formatter, profile, fileLogLevel); err != nil {
		simpleLogger := logging.NewLogger(os.Stderr, logging.DebugLevel, logging.NewJSONFormatter(formatterCtx))
		logging.Fluent(simpleLogger).Warn("Failed to initialize file logging").
			WithError(err).
			Log()
	}
}

// ApplyFallbackFormatAndProfile preserves explicit --format and machine-readable --context
// when full context loading falls back to a minimal context.
func ApplyFallbackFormatAndProfile(cmd *cobra.Command, inner *cli.Context) {
	if cmd == nil || inner == nil || inner.Context == nil {
		return
	}
	if ctxFlag := cli.GetFlagFromChain(cmd, "context"); ctxFlag != nil {
		if profile := ctxFlag.Value.String(); profile != "" {
			inner.Profile = profile
			switch profile {
			case ProfileMCP:
				inner.Context.Format = string(cli.FormatJSON)
				inner.Format = cli.FormatJSON
			case ProfileAIAgent:
				inner.Context.Format = string(cli.FormatJSONL)
				inner.Format = cli.FormatJSONL
			}
		}
	}
	if cli.FormatFlagExplicitlySet(cmd) {
		if explicitFmt := cli.GetFormat(cmd); explicitFmt != "" {
			inner.Context.Format = string(explicitFmt)
			inner.Format = explicitFmt
		}
	}
}

// ResolveProjectRootForInit returns a no-op resolver for init commands and resolver otherwise.
func ResolveProjectRootForInit(isInitCommand bool, resolver func(string) string) func(string) string {
	if isInitCommand || resolver == nil {
		return func(string) string { return "" }
	}
	return resolver
}

// ShouldPrewarmStorage reports whether background storage initialization should start during pre-run.
func ShouldPrewarmStorage(hasKernelStorageDir, isHelpCommand, isInitCommand bool, req cli.CommandRequirements) bool {
	return !isHelpCommand && !isInitCommand && hasKernelStorageDir && (req.RequiresStorage || req.RequiresSession)
}

// StartBackgroundStorageWarmup opens project storage on a labeled background goroutine.
func StartBackgroundStorageWarmup(projectRoot string) <-chan StorageWarmupResult {
	ch := make(chan StorageWarmupResult, 1)
	if strings.TrimSpace(projectRoot) == "" {
		ch <- StorageWarmupResult{Err: errfmt.Errorf("project root is empty")}
		return ch
	}
	root := projectRoot
	goroutinelabels.NewGoroutine("app", "storage initialization").StartSimple(func() {
		ctx := pkgctx.NewSystemContext()
		p, err := storage.GetGlobalStorageProviderCache().GetOrCreate(ctx, root)
		ch <- StorageWarmupResult{Provider: p, Err: err}
	})
	return ch
}

// LoadContextOrFallback loads the full CLI context for cmd, logging and falling back to a
// minimal context when full context loading fails.
func LoadContextOrFallback(cmd *cobra.Command, initCtx *pkgctx.CliInitializationContext) *cli.Context {
	if cmd == nil || initCtx == nil {
		return nil
	}
	ctx, err := cli.GetContextFromCommand(cmd, initCtx)
	if err == nil && ctx != nil {
		return ctx
	}
	if err != nil {
		logging.LogSwallowedError(err)
	}
	AttachMinimalFallbackContext(cmd, initCtx, true)
	return nil
}

// AttachMinimalFallbackContext loads a minimal CLI context when full context loading fails.
func AttachMinimalFallbackContext(cmd *cobra.Command, initCtx *pkgctx.CliInitializationContext, applyFallback bool) {
	if cmd == nil || initCtx == nil {
		return
	}
	manager := defaultContextManagerProvider()
	minimalCtx, err := manager.LoadContext(initCtx)
	if err != nil || minimalCtx == nil {
		return
	}
	wrapped := cli.ContextFromInner(minimalCtx)
	if applyFallback {
		ApplyFallbackFormatAndProfile(cmd, wrapped)
	}
	cli.SetContext(cmd, wrapped)
}

// ApplyBrandFromContext updates global brand configuration and reapplies branding to rootCmd.
func ApplyBrandFromContext(rootCmd *cobra.Command, ctx *cli.Context) {
	if ctx != nil && ctx.Context != nil {
		if ctx.ExecutableName != "" {
			brand.SetExecutableName(ctx.ExecutableName)
			paths.CLICommandName = ctx.ExecutableName
		}
		if ctx.ProductName != "" {
			brand.SetProductName(ctx.ProductName)
		}
		if ctx.NamespacePrefix != "" {
			brand.SetNamespacePrefix(ctx.NamespacePrefix)
			paths.SetNamespacePrefix(ctx.NamespacePrefix)
		}
	}
	if rootCmd != nil {
		cli.ApplyBrandingToCommandTree(rootCmd, brand.ExecutableName(), brand.ProductName())
	}
}

// InitCommandTracker constructs a CommandExecutionTracker and attaches it to cmd's context.
func InitCommandTracker(cmd *cobra.Command, args []string, ctx *cli.Context, secCtx *pkgctx.SecurityContext) *clitool.CommandExecutionTracker {
	if cmd == nil {
		return nil
	}
	tracker := clitool.NewCommandExecutionTracker()
	fullCommand := cmd.CommandPath()
	tracker.SetCommand(fullCommand, args)
	tracker.SetNormalizedCommand(clitool.NormalizeCommand(fullCommand, args))
	tracker.SetFlags(clitool.ExtractFlagsFromCommand(cmd))
	if ctx != nil {
		tracker.SetContext(ctx.PriorityPlan, ctx.Workstream, ctx.Milestone)
	}
	if secCtx == nil {
		secCtx = pkgctx.NewGuestSecurityContext()
	}
	tracker.SetActor(secCtx.AccountID, secCtx.Roles)

	cmdCtx := cmd.Context()
	if cmdCtx == nil {
		cmdCtx = pkgctx.NewSystemContext()
	}
	cmd.SetContext(clitool.WithTracker(cmdCtx, tracker))
	return tracker
}

const sessionBootstrapLockTimeout = 30 * time.Second

// EstablishOrReuseSession ensures cmd executes within a managed ZQK session, failing closed
// when storage or session lifecycle callbacks are missing.
func EstablishOrReuseSession(cmd *cobra.Command, projectRoot string, secCtx *pkgctx.SecurityContext, ops SessionOps) error {
	if cmd == nil {
		return errfmt.Errorf("fatal: valid ZQK session required but command is nil")
	}
	if ops.TryReuseSession == nil || ops.StartSession == nil || ops.WithSessionID == nil {
		return errfmt.Errorf("fatal: valid ZQK session required but session lifecycle callbacks are unavailable")
	}
	p := cli.GetStorageProvider(cmd.Context())
	if p == nil {
		return errfmt.Errorf("fatal: valid ZQK session required but storage was not initialized")
	}
	sp, ok := p.(storage.ObjectStorageProvider)
	if !ok {
		return errfmt.Errorf("fatal: valid ZQK session required but storage provider is unavailable")
	}
	if secCtx == nil {
		secCtx = pkgctx.NewGuestSecurityContext()
	}

	title := cmd.CommandPath()
	accountID := secCtx.AccountID
	var sessionID string
	var reused bool
	establish := func() {
		sessionID, reused = ops.TryReuseSession(cmd.Context(), projectRoot, title, accountID, sp)
		if !reused {
			sessionID = ops.StartSession(cmd.Context(), projectRoot, title, accountID, sp)
			if sessionID != "" && !zqksession.IsAgentProcess(cmd.Context()) && ops.WritePersistedSessionID != nil {
				ops.WritePersistedSessionID(cmd.Context(), projectRoot, sessionID, accountID, sp)
			}
		}
	}
	if projectRoot != "" && !zqksession.IsAgentProcess(cmd.Context()) {
		stateDir := paths.ResolvePathFromCacheOrConstant(projectRoot, "state", filepath.Join(paths.ProjectDataDir, paths.StateDir))
		if fl, lockInitErr := storage.NewFileLock(filepath.Join(stateDir, "session_bootstrap.lock")); lockInitErr == nil {
			defer func() {
				if closeErr := fl.Close(); closeErr != nil {
					logging.LogSwallowedError(closeErr)
				}
			}()
			if lockErr := fl.WithLockTimeout(sessionBootstrapLockTimeout, func() error {
				establish()
				return nil
			}); lockErr != nil {
				logging.LogSwallowedError(lockErr)
				establish()
			}
		} else {
			establish()
		}
	} else {
		establish()
	}
	if sessionID == "" {
		return handslapper.Electrocute(cmd.Context(), "VALID ZQK SESSION REQUIRED", "Execution without a managed session is strictly forbidden")
	}

	nextCtx := ops.WithSessionID(cmd.Context(), sessionID)
	if rec := zqksession.HydrateIdentityFromSession(nextCtx, sessionID, secCtx, sp); rec.SessionID != "" {
		if rec.HostSessionID != "" {
			nextCtx = pkgctx.WithHostSessionID(nextCtx, rec.HostSessionID)
		}
		if rec.ParentSessionID != "" {
			nextCtx = pkgctx.WithParentSessionID(nextCtx, rec.ParentSessionID)
		}
		if rec.PersonaID != "" && secCtx.PersonaID == "" {
			secCtx.PersonaID = rec.PersonaID
		}
	}
	cmd.SetContext(nextCtx)
	return nil
}
