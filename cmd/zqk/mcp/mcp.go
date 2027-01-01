package mcp

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/metrics"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/dispatch"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

// mcpStorageFactoryProvider is the DI provider used to construct StorageFactory during MCP serve bootstrap.
var mcpStorageFactoryProvider = storage.NewStorageFactory

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

// specLoaderAdapter adapts objects.SpecLoader to mcp.SpecLoader interface
type specLoaderAdapter struct {
	loader *objects.SpecLoader
}

// LoadSpecWithInheritance implements mcp.SpecLoader interface
func (a *specLoaderAdapter) LoadSpecWithInheritance(filename string) (mcp.Spec, error) {
	spec, err := a.loader.LoadSpecWithInheritance(filename)
	if err != nil {
		return nil, err
	}
	return &specAdapter{spec: spec}, nil
}

// specAdapter adapts objects.Spec to mcp.Spec interface
type specAdapter struct {
	spec *objects.Spec
}

// GetResolvedFields implements mcp.Spec interface
func (a *specAdapter) GetResolvedFields() map[string]any {
	return a.spec.ResolvedFields
}

// loggerAdapter adapts pkg/logging.Logger to mcp.Logger interface
type loggerAdapter struct {
	logger logging.Logger
}

// Debug implements mcp.Logger interface
func (la *loggerAdapter) Debug(msg string, fields ...mcp.LogField) {
	logFields := make([]logging.Field, len(fields))
	for i, f := range fields {
		logFields[i] = logging.Field{Key: f.Key, Value: f.Value}
	}
	entry := logging.Fluent(la.logger).Debug(msg)
	if len(logFields) > 0 {
		entry = entry.WithFields(logFields...)
	}
	entry.Log()
}

// NewMCPCmd creates the MCP command
func NewMCPCmd() *cobra.Command {
	mcpCmd := bldr_cli_cmd_v1.NewMcpCommandBuilder()

	mcpCmd.AddCommand(NewServeCmd())
	mcpCmd.AddCommand(NewIDEAdapterCmd())
	mcpCmd.AddCommand(NewCursorAdapterCmd())
	mcpCmd.AddCommand(NewProxyCmd())
	mcpCmd.AddCommand(NewListToolsCmd())
	mcpCmd.AddCommand(NewInstallCmd())
	mcpCmd.AddCommand(NewDaemonCmd())
	mcpCmd.AddCommand(NewEnsureCmd())
	mcpCmd.AddCommand(NewSuperviseCmd())
	mcpCmd.AddCommand(NewDoctorCmd())
	mcpCmd.AddCommand(NewPruneCmd())

	return mcpCmd
}

var (
	tcpAddr      string
	tlsCert      string
	tlsKey       string
	tlsCA        string
	serveProfile string
)

// NewServeCmd creates the serve command
func NewServeCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewMcpSvcServeCommandBuilder()
	cmd.PreRunE = func(cmd *cobra.Command, args []string) error {
		var flags clipkg.FlagBag
		tcpAddr = strings.TrimSpace(flags.String(cmd, "tcp"))
		applyServeTLSOptions(
			strings.TrimSpace(flags.String(cmd, "tls-cert")),
			strings.TrimSpace(flags.String(cmd, "tls-key")),
			strings.TrimSpace(flags.String(cmd, "tls-ca")),
		)
		serveProfile = strings.TrimSpace(flags.String(cmd, "profile"))
		if err := flags.Err(); err != nil {
			return err
		}
		if err := validateServeTLSOptions(); err != nil {
			return err
		}
		if _, err := mcp.ResolveToolProfile(serveProfile, nil); err != nil {
			return err
		}
		return nil
	}
	cmd.RunE = runServe
	return cmd
}

func applyServeTLSOptions(certFlag, keyFlag, caFlag string) {
	tlsOpts := mcp.ResolveClientTLSOptions(certFlag, keyFlag, caFlag)
	tlsCert = tlsOpts.CertFile
	tlsKey = tlsOpts.KeyFile
	tlsCA = tlsOpts.CAFile
}

func validateServeTLSOptions() error {
	if tlsCA != "" && (tlsCert == "" || tlsKey == "") {
		return errfmt.Errorf("--tls-ca requires both --tls-cert and --tls-key for mTLS")
	}
	if (tlsCert != "" && tlsKey == "") || (tlsCert == "" && tlsKey != "") {
		return errfmt.Errorf("both --tls-cert and --tls-key are required for TLS")
	}
	if tlsCert != "" && tlsKey != "" {
		if _, err := tls.LoadX509KeyPair(tlsCert, tlsKey); err != nil {
			return errfmt.Newf("invalid TLS certificate/key pair").Wrap(err)
		}
	}
	if tlsCA != "" {
		caBytes, err := fileutil.ReadFile(tlsCA)
		if err != nil {
			return errfmt.Newf("failed to read TLS CA certificate").Wrap(err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caBytes) {
			return errfmt.Errorf("failed to parse TLS CA certificate PEM from %s", tlsCA)
		}
	}
	return nil
}

func prepareMCPServeServer(cmd *cobra.Command, initCtx *pkgctx.CliInitializationContext) (*mcp.Server, logging.Logger, error) {
	server := mcp.NewServer()

	// NOTE: Tools are registered during initialize handler, not at startup.
	// This avoids blocking startup with slow resource discovery (240+ markdown files).
	// tools/list gracefully handles empty tools if called before initialize.
	rootCmd := cmd.Root()
	server.SetRootCommand(rootCmd)

	// In-process CLI execution: use dispatch pool so multiple tool calls can run concurrently (pool cap);
	// rootCmd is shared so we serialize actual CLI execution with a mutex.
	cliExecMu := &sync.Mutex{}
	server.SetInProcessCLIRunner(newInProcessCLIRunner(rootCmd, initCtx.GetProjectRoot(), cliExecMu))

	secCtx := pkgctx.GetSecurityContext(cmd.Context())
	if secCtx == nil {
		secCtx = pkgctx.NewSystemSecurityContext()
	}
	server.SetSecurityContext(secCtx)
	server.SetCliInitializationContext(initCtx)

	// CRITICAL: Load config BEFORE bootstrapping CLI tools so security filters apply from the start.
	config, cfgErr := mcp.LoadMCPConfig(initCtx.GetProjectRoot())
	if cfgErr != nil {
		return nil, nil, cfgErr
	}
	if err := mcp.ValidateIdleTimeout(config); err != nil {
		return nil, nil, err
	}
	server.SetConfig(config)
	if _, err := mcp.ResolveToolProfile(serveProfile, config); err != nil {
		return nil, nil, err
	}
	if serveProfile != "" {
		if err := server.SetToolProfile(serveProfile); err != nil {
			return nil, nil, err
		}
	}

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileMCP))
	specLoaderAdapter := &specLoaderAdapter{loader: objects.NewSpecLoader("")}
	loggerAdapter := &loggerAdapter{logger: logger}
	permissionCache, specAccessControl, err := mcp.InitializePermissionCache(server, initCtx, specLoaderAdapter, loggerAdapter)
	if err != nil {
		logging.Fluent(logger).Warn("Failed to initialize permission cache").
			WithError(err).
			Log()
	} else {
		_ = permissionCache
		_ = specAccessControl
	}
	return server, logger, nil
}

func subscribeSynthesisRequiredEvents(server *mcp.Server, storageProvider storage.ObjectStorageProvider, projectRoot string, logger logging.Logger) {
	metricPipeline := metrics.MetricPipelineForProject(storageProvider, projectRoot)
	metricPipeline.AddSubscriber(func(event map[string]any) {
		eventKind := objects.GetString(event, "event_kind")
		if eventKind != "synthesis_required" {
			return
		}
		sessionId := objects.GetString(event, objects.FieldKeySessionID)
		rollupStatus := objects.GetString(event, "rollup_status")

		if eventEmitter := server.GetEventEmitter(); eventEmitter != nil {
			delivered := eventEmitter.Emit(&mcp.Event{
				Type:     mcp.EventTypeActionRequired,
				Message:  fmt.Sprintf("Synthesis required for session %s (status: %s)", sessionId, rollupStatus),
				Severity: "info",
				Fields: map[string]any{
					"synthesis_required":      true,
					objects.FieldKeySessionID: sessionId,
					"rollup_status":           rollupStatus,
				},
			})
			logging.Fluent(logger).Debug("emitted synthesis_required MCP notification").
				Int("delivered", delivered).
				String(objects.FieldKeySessionID, sessionId).
				Log()
		}
	})
}

func bootstrapMCPServeStorage(server *mcp.Server, projectRoot string, logger logging.Logger) storage.ObjectStorageProvider {
	var storageProvider storage.ObjectStorageProvider
	if projectRoot != emptyValue {
		// Bound only the bootstrap Run — do NOT retain a deadline context for the daemon lifetime.
		bootstrapBase := pkgctx.NewSystemContext()
		item := &dispatch.WorkItem{
			OperationID:   "bootstrap_storage_" + fmt.Sprintf("%d", time.Now().UnixNano()),
			OperationType: "bootstrap_storage",
			ProjectRoot:   projectRoot,
			Profile:       string(pkgctx.ProfileMCP),
		}
		runner := func(ctx context.Context) error {
			factory, err := mcpStorageFactoryProvider(ctx, projectRoot)
			if err != nil {
				return err
			}
			storageProvider = factory.GetStorage()
			if cli.OnStorageCreated != nil {
				cli.OnStorageCreated(storageProvider)
			}
			cli.RegisterStorageForProjectRoot(projectRoot, storageProvider)
			return nil
		}
		bootstrapCtx, bootstrapCancel := context.WithTimeout(bootstrapBase, 30*time.Second)
		err := dispatch.Run(bootstrapCtx, item, runner)
		bootstrapCancel()
		if err != nil {
			logging.Fluent(logger).Warn("Bootstrap storage failed, continuing without storage").
				WithError(err).
				Log()
		}
	}
	if storageProvider != nil {
		server.SetStorageProvider(NewStorageProviderAdapter(storageProvider))
		SetupMCPCoordinatorIntegration(server, projectRoot, storageProvider)
		mcp.RegisterAgentConnectionAccountCreation(server)
		subscribeSynthesisRequiredEvents(server, storageProvider, projectRoot, logger)
	}
	return storageProvider
}

func setupMCPServeInstanceContext(storageProvider storage.ObjectStorageProvider, projectRoot string) {
	ic := &dispatch.InstanceContext{
		Storage:     storageProvider,
		ProjectRoot: projectRoot,
		Profile:     "mcp",
	}
	if ic.Storage != nil {
		ic.SetRegistry(dispatch.KeySpecLoader, objects.GetGlobalSpecLoader())
		ic.SetRegistry(dispatch.KeyLifecycleLoader, objects.GetGlobalLifecycleLoader())
		ic.SetRegistry(dispatch.KeySynonymResolver, objects.GetGlobalSynonymResolver())
		ic.SetRegistry(dispatch.KeyKindMapper, objects.GetGlobalKindMapper())
		ic.SetRegistry(dispatch.KeyValidatorRegistry, validation.GetGlobalRegistry())
		ic.SetRegistry(dispatch.KeyFieldRegistry, objects.GetGlobalFieldRegistry())
	}
	dispatch.SetInstanceContext(ic)
}

func isGracefulServeExitError(err error, initCtx *pkgctx.CliInitializationContext, logger logging.Logger) bool {
	if errors.Is(err, io.EOF) || strings.Contains(err.Error(), "EOF") {
		return true
	}
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled) ||
		strings.Contains(err.Error(), "context canceled") ||
		strings.Contains(err.Error(), "context deadline exceeded") ||
		strings.Contains(err.Error(), "context cancelled") ||
		strings.Contains(err.Error(), "deadline exceeded") {
		logging.Fluent(logger).Info("MCP server graceful shutdown: idle timeout detected in runServe").
			String("error", err.Error()).
			String("project_root", initCtx.GetProjectRoot()).
			Log()
		return true
	}
	return false
}

func executeMCPServeLifecycle(server *mcp.Server, initCtx *pkgctx.CliInitializationContext, logger logging.Logger) error {
	// Start global dispatch pool for concurrent tool execution; stop when serve exits.
	dispatch.StartGlobalPool(context.Background()) // Background: request-or-shutdown derived
	defer func() {
		dispatch.StopGlobalPool()
		dispatch.ClearInstanceContext()
	}()

	projectRoot := initCtx.GetProjectRoot()
	storageProvider := bootstrapMCPServeStorage(server, projectRoot, logger)
	mcp.AttachZeroIdleWakerStream(server, projectRoot)
	setupMCPServeInstanceContext(storageProvider, projectRoot)

	logging.Fluent(logger).Debug("MCP server process started").
		Int("pid", os.Getpid()).
		Int("ppid", os.Getppid()).
		Log()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	goroutinelabels.NewGoroutine("mcp_signal_handler", "handling os signals for graceful shutdown").StartSimple(func() {
		sig := <-sigChan
		logging.Fluent(logger).Info("Received OS signal, initiating graceful shutdown").
			String("signal", sig.String()).
			Log()
		server.RequestProcessShutdown(fmt.Sprintf("received OS signal: %v", sig))
	})

	// Wrap Serve() with panic recovery to prevent crashes from polluting stdout.
	defer func() {
		if r := recover(); r != nil {
			logging.Fluent(logger).Error("MCP server panic", errfmt.Errorf("panic: %v", r)).
				String("project_root", initCtx.GetProjectRoot()).
				Log()
		}
	}()

	if err := runServerMethod(server, initCtx, logger); err != nil {
		if isGracefulServeExitError(err, initCtx, logger) {
			return nil
		}
		return err
	}
	return nil
}

func runServe(cmd *cobra.Command, _ []string) error {
	if _, err := cli.RequireInitializedProjectRoot(cmd); err != nil {
		return err
	}
	initCtx := pkgctx.NewCliInitializationContext(cli.ResolveProjectRoot, ".")
	server, logger, err := prepareMCPServeServer(cmd, initCtx)
	if err != nil {
		return err
	}
	if err := executeMCPServeLifecycle(server, initCtx, logger); err != nil {
		logging.Fluent(logger).Error("MCP server error", err).
			String("project_root", initCtx.GetProjectRoot()).
			Log()
		errOut := cmd.ErrOrStderr()
		if errOut == nil {
			errOut = os.Stderr
		}
		fmt.Fprintf(errOut, "Error: %v\n", err)
		os.Exit(1)
	}
	return nil
}

func runServerMethod(server *mcp.Server, initCtx *pkgctx.CliInitializationContext, logger logging.Logger) error {
	if tcpAddr != "" {
		if tlsCA != "" && tlsCert != "" && tlsKey != "" {
			logging.Fluent(logger).Info("Starting MCP server on TCP with mTLS").Addr(tcpAddr).Log()
			return server.ServeMTLS(tcpAddr, tlsCert, tlsKey, tlsCA)
		}
		if tlsCA != "" && (tlsCert == "" || tlsKey == "") {
			return errfmt.Errorf("--tls-ca requires both --tls-cert and --tls-key for mTLS")
		}
		if (tlsCert != "" && tlsKey == "") || (tlsCert == "" && tlsKey != "") {
			return errfmt.Errorf("both --tls-cert and --tls-key are required for TLS")
		}
		if tlsCert != "" && tlsKey != "" {
			logging.Fluent(logger).Info("Starting MCP server on TCP with TLS").Addr(tcpAddr).Log()
			return server.ServeTLS(tcpAddr, tlsCert, tlsKey)
		}
		logging.Fluent(logger).Info("Starting MCP server on TCP").Addr(tcpAddr).Log()
		return server.ServeTCP(tcpAddr)
	}
	return server.Serve()
}

// newInProcessCLIRunner returns an MCP in-process CLI runner that uses the dispatch pool.
// Progress flows to the Coordinator so MCP clients get real-time progress. cliExecMu serializes
// access to the shared rootCmd so only one in-process CLI run executes at a time (pool still allows
// many concurrent tool submissions; the mutex is held only for the actual ExecuteContext).
func clearCobraCommandContexts(cmd *cobra.Command) {
	if cmd == nil {
		return
	}
	cmd.SetContext(nilContext)
	for _, child := range cmd.Commands() {
		clearCobraCommandContexts(child)
	}
}

// resetFlagSet restores every modified flag in fs back to its DefValue and clears Changed.
// Required because newInProcessCLIRunner reuses the shared rootCmd tree across MCP tool calls;
// without resetting, flags such as --format=table, --filter, --limit, or --offset leak into
// subsequent calls (e.g. causing zqk_object_count to emit plain-text table output instead of JSON).
func resetFlagSet(fs *pflag.FlagSet) {
	if fs == nil {
		return
	}
	fs.VisitAll(func(f *pflag.Flag) {
		if !f.Changed {
			return
		}
		var resetErr error
		if sv, ok := f.Value.(pflag.SliceValue); ok {
			trimmed := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(f.DefValue, "["), "]"))
			if trimmed == "" {
				resetErr = sv.Replace(nil)
			} else {
				resetErr = sv.Replace(strings.Split(trimmed, ","))
			}
		} else {
			resetErr = f.Value.Set(f.DefValue)
		}
		if resetErr != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileMCP))).
				Debug("failed to reset cobra flag default").
				WithError(resetErr).
				String("flag", f.Name).
				Log()
		}
		f.Changed = false
	})
}

// resetCobraCommandFlags recursively resets local and persistent flags across the Cobra tree.
func resetCobraCommandFlags(cmd *cobra.Command) {
	if cmd == nil {
		return
	}
	resetFlagSet(cmd.Flags())
	resetFlagSet(cmd.PersistentFlags())
	for _, child := range cmd.Commands() {
		resetCobraCommandFlags(child)
	}
}

func setOrUnsetEnvVar(envVar zqkenv.EnvVar, val string, shouldSet bool) {
	var err error
	if shouldSet {
		err = envVar.Set(val)
	} else {
		err = envVar.Unset()
	}
	if err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileMCP))).
			Debug("failed to update MCP process env var").
			WithError(err).
			String("env", envVar.Name()).
			Log()
	}
}

// newInProcessCLIRunner returns an MCP in-process CLI runner that uses the dispatch pool.
// Progress flows to the Coordinator so MCP clients get real-time progress. cliExecMu serializes
// access to the shared rootCmd so only one in-process CLI run executes at a time (pool still allows
// many concurrent tool submissions; the mutex is held only for the actual ExecuteContext).
func newInProcessCLIRunner(rootCmd *cobra.Command, projectRoot string, cliExecMu *sync.Mutex) mcp.InProcessCLIRunner {
	return func(ctx context.Context, commandPath string, cmdArgs []string) (any, error) {
		cliExecMu.Lock()
		defer cliExecMu.Unlock()
		resetCobraCommandFlags(rootCmd)
		var stdoutBuf, stderrBuf bytes.Buffer
		rootCmd.SetOut(&stdoutBuf)
		rootCmd.SetErr(&stderrBuf)
		rootCmd.SetArgs(cmdArgs)

		// Detach from MCP request ctx: canceled parents left on rootCmd / timeout hooks
		// poisoned the 2nd+ in-process tools/call with "context canceled".
		// Preserve verified SecurityContext so AuthMiddleware enforces session RBAC.
		// Honor caller's remaining deadline only when still valid; else 120s cap.
		runBase := pkgctx.NewSystemContext()
		if pkgctx.HasDelegatedSecurityContext(ctx) {
			if secCtx := pkgctx.GetSecurityContext(ctx); secCtx != nil && strings.TrimSpace(secCtx.AccountID) != emptyValue {
				runBase = pkgctx.WithDelegatedSecurityContext(runBase, secCtx)
			}
		}
		runCtx, runCancel := context.WithTimeout(runBase, 120*time.Second)
		if ctx != nil && ctx.Err() == nil {
			if deadline, ok := ctx.Deadline(); ok {
				if remain := time.Until(deadline); remain > 0 && remain < 120*time.Second {
					runCancel()
					runCtx, runCancel = context.WithDeadline(runBase, deadline)
				}
			}
		}
		// In-process runs inside the daemon: disable child idle-watchdog / parent-death
		// heuristics that assume a short-lived MCP tool subprocess.
		prevParentZqk, hadParentZqk := os.LookupEnv(zqkenv.IsParentZqk().Name())
		prevParentPID, hadParentPID := os.LookupEnv(zqkenv.ParentPID().Name())
		setOrUnsetEnvVar(zqkenv.IsParentZqk(), "1", true)
		setOrUnsetEnvVar(zqkenv.ParentPID(), emptyValue, false)
		defer func() {
			runCancel()
			// Leaf commands keep a sticky ctx from PreRun (WithTracker/storage); after
			// runCancel that sticky ctx is Done and shadows the next ExecuteContext root.
			clearCobraCommandContexts(rootCmd)
			resetCobraCommandFlags(rootCmd)
			setOrUnsetEnvVar(zqkenv.IsParentZqk(), prevParentZqk, hadParentZqk)
			setOrUnsetEnvVar(zqkenv.ParentPID(), prevParentPID, hadParentPID)
		}()

		opType := strings.ReplaceAll(strings.TrimSpace(commandPath), " ", "_")
		if opType == emptyValue {
			opType = "cli"
		}
		item := &dispatch.WorkItem{
			OperationID:   fmt.Sprintf("%s_%d", opType, time.Now().UnixNano()),
			OperationType: opType,
			ProjectRoot:   projectRoot,
			Profile:       string(pkgctx.ProfileMCP),
		}
		runner := func(execCtx context.Context) error {
			execCtx = pkgctx.WithCommandOutputWriter(execCtx, &stdoutBuf)
			// Drop sticky leaf contexts from the previous in-process run before binding.
			clearCobraCommandContexts(rootCmd)
			rootCmd.SetContext(execCtx)
			err := rootCmd.ExecuteContext(execCtx)
			return err
		}
		execErr := dispatch.RunViaPool(runCtx, item, runner)

		result := mcp.BuildCLICommandResultFromOutput(commandPath, cmdArgs, stdoutBuf.String(), stderrBuf.String(), execErr)
		return result, execErr
	}
}
