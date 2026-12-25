package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/cmd/zqk/ambient"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
)

var defaultProcessGroupManagerProvider = overseer.NewProcessGroupManager

// NewDaemonCmd creates the root daemon command for process group supervision.
func NewDaemonCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonCommandBuilder()
	cmd.AddCommand(newStatusCmd())
	cmd.AddCommand(newTopCmd())
	cmd.AddCommand(newStartCmd())
	cmd.AddCommand(newStopCmd())
	cmd.AddCommand(newRestartCmd())
	cmd.AddCommand(newRecycleCmd())
	cmd.AddCommand(newEnableCmd())
	cmd.AddCommand(newDisableCmd())
	cmd.AddCommand(newAddCmd())
	cmd.AddCommand(newRemoveCmd())
	cmd.AddCommand(newRunCmd())
	cmd.AddCommand(newServiceCmd())
	return cmd
}

func resolveProjectRoot(cmd *cobra.Command) string {
	if cmd != nil {
		if c := cli.GetContext(cmd); c != nil && c.ProjectRoot != "" {
			return c.ProjectRoot
		}
	}
	return cli.ResolveProjectRoot(".")
}

func getDaemonClient(cmd *cobra.Command) (string, *overseer.IPCClient) {
	projectRoot := resolveProjectRoot(cmd)
	sockPath := overseer.SocketPath(projectRoot)
	return projectRoot, overseer.NewIPCClient(sockPath)
}

func sendOverseerRequest(ctx context.Context, client *overseer.IPCClient, req overseer.IPCRequest) (*overseer.IPCResponse, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	resp, err := client.Send(reqCtx, req)
	if err != nil {
		return nil, errfmt.Newf("send %s command", req.Action).Wrap(err)
	}
	if !resp.Success {
		return nil, errfmt.Errorf("%s", resp.Error)
	}
	return resp, nil
}

func sendOverseerAction(ctx context.Context, client *overseer.IPCClient, action, target string) (*overseer.IPCResponse, error) {
	return sendOverseerRequest(ctx, client, overseer.IPCRequest{
		Action: action,
		Target: target,
	})
}

func loadDaemonRegistry(projectRoot string) (*overseer.Registry, error) {
	regPath := overseer.DefaultRegistryPath(projectRoot)
	reg := overseer.NewRegistry(regPath)
	if err := reg.Load(); err != nil {
		return nil, errfmt.Newf("load daemon registry").Wrap(err)
	}
	return reg, nil
}

func formatDaemonSuccessOutput(cmd *cobra.Command, name string, daemons any) error {
	return cli.FormatOutput(cmd, map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusSuccess,
		"daemon":               name,
		"daemons":              daemons,
	})
}

func handleDaemonStateToggle(cmd *cobra.Command, name string, desired overseer.DesiredState) error {
	projectRoot, client := getDaemonClient(cmd)
	stateStr := string(desired)
	if client.IsRunning() {
		action := "enable"
		if desired == overseer.DesiredStateDisabled {
			action = "disable"
		}
		if _, err := sendOverseerAction(cmd.Context(), client, action, name); err != nil {
			return err
		}
		return cli.FormatOutput(cmd, map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusSuccess,
			"daemon":               name,
			"desired":              stateStr,
		})
	}

	if err := setDesiredStateOffline(projectRoot, name, desired); err != nil {
		return err
	}
	return cli.FormatOutput(cmd, map[string]any{
		"daemon":  name,
		"desired": stateStr,
	})
}

func setDesiredStateOffline(projectRoot, name string, state overseer.DesiredState) error {
	reg, err := loadDaemonRegistry(projectRoot)
	if err != nil {
		return err
	}
	return reg.SetDesiredState(name, state)
}

type statusFilterOptions struct {
	EnabledOnly bool
	StaleOnly   bool
}

func filterDaemonStatuses(statuses []overseer.DaemonStatus, opts statusFilterOptions) []overseer.DaemonStatus {
	filtered := make([]overseer.DaemonStatus, 0, len(statuses))
	for _, st := range statuses {
		if opts.EnabledOnly && st.DesiredState != overseer.DesiredStateEnabled {
			continue
		}
		if opts.StaleOnly && !st.StaleBinary {
			continue
		}
		filtered = append(filtered, st)
	}
	return filtered
}

func buildStatusPayloadFromProbe(projectRoot string, probe overseer.OverseerProbeResult, statuses []overseer.DaemonStatus, currentBin overseer.BinaryFingerprint, opts statusFilterOptions) map[string]any {
	unverifiable := probe.State == overseer.OverseerStateUnverifiable
	for i := range statuses {
		overseer.EnrichDaemonStatusWithOptions(projectRoot, &statuses[i], currentBin, unverifiable)
	}

	filtered := filterDaemonStatuses(statuses, opts)

	unsupervisedCount := 0
	staleCount := 0
	for i := range filtered {
		if !unverifiable && !filtered[i].Supervised && (filtered[i].PID > 0 || overseer.IsRunningActualState(filtered[i].ActualState)) {
			unsupervisedCount++
		}
		if filtered[i].StaleBinary {
			staleCount++
		}
	}

	payload := map[string]any{
		"overseer_status": string(probe.State),
		"daemons":         filtered,
	}
	if unverifiable {
		payload["inspection_denied"] = true
		payload["inspection_note"] = fmt.Sprintf(
			"unknown: cannot inspect overseer from this environment (likely OS sandbox): %s",
			probe.InspectionReason,
		)
		if probe.OverseerPID > 0 {
			payload["overseer_pid"] = probe.OverseerPID
		}
	} else {
		payload["overseer_running"] = probe.State == overseer.OverseerStateRunning
		if probe.Source == "heartbeat_file" {
			payload["overseer_source"] = "heartbeat_file"
			if probe.OverseerPID > 0 {
				payload["overseer_pid"] = probe.OverseerPID
			}
			if probe.InspectionDenied {
				payload["inspection_note"] = "Verified overseer and supervised daemons via project-local heartbeat file (direct IPC/process inspection restricted in this environment)."
			}
		}
	}
	if unsupervisedCount > 0 {
		payload["unsupervised_daemons_detected"] = true
		payload["adopt_hint"] = fmt.Sprintf(
			"One or more daemons are running outside the overseer. Run '%s' or '%s' (or '%s') to adopt them under unified supervision.",
			paths.CLIUsage("daemon", "recycle"),
			paths.CLIUsage("daemon", "run"),
			paths.CLIUsage("daemon", "start"),
		)
	}
	if staleCount > 0 {
		payload["stale_daemons_detected"] = true
		payload["upgrade_hint"] = fmt.Sprintf(
			"One or more daemons are running on a stale binary. Run '%s' to restart them on the current binary.",
			paths.CLIUsage("daemon", "recycle"),
		)
	}
	return payload
}

func resolveDaemonStatuses(cmd *cobra.Command, args []string) (string, overseer.OverseerProbeResult, []overseer.DaemonStatus, error) {
	projectRoot := resolveProjectRoot(cmd)

	var target string
	if len(args) > 0 {
		target = args[0]
	}

	probe := overseer.ProbeOverseerStatus(cmd.Context(), projectRoot, target)
	if probe.State == overseer.OverseerStateRunning {
		if probe.IPCError != "" {
			return projectRoot, probe, nil, errfmt.Errorf("%s", probe.IPCError)
		}
		if target != "" && len(probe.Daemons) == 0 {
			return projectRoot, probe, nil, errfmt.Errorf("daemon %q not found in overseer status", target)
		}
		return projectRoot, probe, probe.Daemons, nil
	}

	// Overseer stopped or unverifiable; fallback to reading persistent registry and probing singleton locks
	reg, err := loadDaemonRegistry(projectRoot)
	if err != nil {
		return projectRoot, probe, nil, err
	}

	specs := reg.List()
	sort.Slice(specs, func(i, j int) bool {
		return specs[i].Name < specs[j].Name
	})

	defaultActual := overseer.ActualStateStopped
	if probe.State == overseer.OverseerStateUnverifiable {
		defaultActual = overseer.ActualStateUnknown
	}

	var statuses []overseer.DaemonStatus
	for _, sp := range specs {
		if target != "" && sp.Name != target {
			continue
		}
		statuses = append(statuses, overseer.DaemonStatus{
			Name:         sp.Name,
			DesiredState: sp.DesiredState,
			ActualState:  defaultActual,
		})
	}

	if target != "" && len(statuses) == 0 {
		return projectRoot, probe, nil, errfmt.Errorf("daemon %q not found in registry", target)
	}

	return projectRoot, probe, statuses, nil
}

func evaluateStrictDaemonHealthFromProbe(probe overseer.OverseerProbeResult, statuses []overseer.DaemonStatus) error {
	var reasons []string
	switch probe.State {
	case overseer.OverseerStateUnverifiable:
		reasons = append(reasons, fmt.Sprintf("overseer status is unknown (cannot inspect from this environment: %s)", probe.InspectionReason))
	case overseer.OverseerStateStopped:
		reasons = append(reasons, "overseer is not running")
	}
	for _, st := range statuses {
		if st.DesiredState == overseer.DesiredStateEnabled && !overseer.IsRunningActualState(st.ActualState) {
			reasons = append(reasons, fmt.Sprintf("enabled daemon %q is %s", st.Name, st.ActualState))
		}
		if st.StaleBinary {
			reasons = append(reasons, fmt.Sprintf("daemon %q is running on a stale binary", st.Name))
		}
	}
	if len(reasons) > 0 {
		return errfmt.Errorf("daemon strict health check failed: %s", strings.Join(reasons, "; "))
	}
	return nil
}

func newStatusCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonStatusCommandBuilder()
	cmd.Flags().Bool("enabled-only", false, "Only show daemons whose desired state is enabled (hide disabled daemons)")
	cmd.Flags().Bool("stale-only", false, "Only show daemons running on a stale binary (stalebinary=true)")
	cmd.Flags().Bool("strict", false, "Fail with a non-zero exit code if the overseer is stopped, any enabled daemon is not running, or any daemon is running on a stale binary")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		projectRoot, probe, statuses, err := resolveDaemonStatuses(cmd, args)
		if err != nil {
			return err
		}
		var flags clipkg.FlagBag
		enabledOnly := flags.Bool(cmd, "enabled-only")
		staleOnly := flags.Bool(cmd, "stale-only")
		strictMode := flags.Bool(cmd, "strict")
		if err := flags.Err(); err != nil {
			return err
		}
		opts := statusFilterOptions{
			EnabledOnly: enabledOnly,
			StaleOnly:   staleOnly,
		}
		payload := buildStatusPayloadFromProbe(projectRoot, probe, statuses, overseer.CurrentBinaryFingerprint(), opts)
		if fmtErr := cli.FormatOutput(cmd, payload); fmtErr != nil {
			return fmtErr
		}
		if strictMode {
			return evaluateStrictDaemonHealthFromProbe(probe, statuses)
		}
		return nil
	}
	cli.AddCommonFlags(cmd)
	return cmd
}

func newStartCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonStartCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		name := args[0]
		projectRoot, client := getDaemonClient(cmd)

		if !client.IsRunning() {
			if err := setDesiredStateOffline(projectRoot, name, overseer.DesiredStateEnabled); err != nil {
				return err
			}
			return cli.FormatOutput(cmd, map[string]any{
				"daemon":  name,
				"desired": "enabled",
				"note":    "Overseer is not running; daemon will start when overseer runs.",
			})
		}

		resp, err := sendOverseerAction(cmd.Context(), client, "start", name)
		if err != nil {
			return err
		}
		return formatDaemonSuccessOutput(cmd, name, resp.Daemons)
	}
	return cmd
}

func newStopCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonStopCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		name := args[0]
		projectRoot, client := getDaemonClient(cmd)

		if !client.IsRunning() {
			if err := setDesiredStateOffline(projectRoot, name, overseer.DesiredStateDisabled); err != nil {
				return err
			}
			return cli.FormatOutput(cmd, map[string]any{
				"daemon":  name,
				"desired": "disabled",
			})
		}

		resp, err := sendOverseerAction(cmd.Context(), client, "stop", name)
		if err != nil {
			return err
		}
		return formatDaemonSuccessOutput(cmd, name, resp.Daemons)
	}
	return cmd
}

func newRestartCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonRestartCommandBuilder()
	cmd.Use = "restart [daemon]"
	cmd.Args = cobra.MaximumNArgs(1)
	cmd.Flags().Bool("recycle", false, "Stop standalone and overseer daemons for this project and restart under the overseer on the current binary")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		projectRoot, client := getDaemonClient(cmd)
		var flags clipkg.FlagBag
		recycleFlag := flags.Bool(cmd, "recycle")
		if err := flags.Err(); err != nil {
			return err
		}

		if len(args) == 0 || recycleFlag {
			res, err := overseer.RecycleProjectDaemons(cmd.Context(), overseer.RecycleOptions{
				ProjectRoot: projectRoot,
			})
			if err != nil {
				return err
			}
			return cli.FormatOutput(cmd, map[string]any{
				objects.FieldKeyStatus: objects.ObjectStatusSuccess,
				"project_root":         res.ProjectRoot,
				"stopped_daemons":      res.StoppedDaemons,
				"overseer_started":     res.OverseerStarted,
				"overseer_pid":         res.OverseerPID,
				"binary":               res.Binary,
				"daemons":              res.Daemons,
				"mcp_reconnect_note":   res.MCPReconnectNote,
			})
		}

		name := args[0]
		if !client.IsRunning() {
			return errfmt.Errorf("cannot restart %q: overseer is not running (run '%s' or '%s' with no arguments to recycle and start the overseer)", name, paths.CLIUsage("daemon", "recycle"), paths.CLIUsage("daemon", "restart"))
		}

		resp, err := sendOverseerAction(cmd.Context(), client, "restart", name)
		if err != nil {
			return err
		}
		return formatDaemonSuccessOutput(cmd, name, resp.Daemons)
	}
	return cmd
}

func newRecycleCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonRecycleCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		projectRoot := resolveProjectRoot(cmd)
		var flags clipkg.FlagBag
		stopOnly := flags.Bool(cmd, "stop-only")
		if err := flags.Err(); err != nil {
			return err
		}

		res, err := overseer.RecycleProjectDaemons(cmd.Context(), overseer.RecycleOptions{
			ProjectRoot: projectRoot,
			StopOnly:    stopOnly,
		})
		if err != nil {
			return err
		}
		return cli.FormatOutput(cmd, map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusSuccess,
			"project_root":         res.ProjectRoot,
			"stopped_daemons":      res.StoppedDaemons,
			"overseer_started":     res.OverseerStarted,
			"overseer_pid":         res.OverseerPID,
			"binary":               res.Binary,
			"daemons":              res.Daemons,
			"mcp_reconnect_note":   res.MCPReconnectNote,
		})
	}
	return cmd
}

func newEnableCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonEnableCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return handleDaemonStateToggle(cmd, args[0], overseer.DesiredStateEnabled)
	}
	cli.AddCommonFlags(cmd)
	return cmd
}

func newDisableCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonDisableCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return handleDaemonStateToggle(cmd, args[0], overseer.DesiredStateDisabled)
	}
	cli.AddCommonFlags(cmd)
	return cmd
}

func newAddCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonAddCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		name := args[0]
		commandArgs := args[1:]

		var flags clipkg.FlagBag
		description := flags.String(cmd, "description")
		restartPolicyStr := flags.String(cmd, "restart-policy")
		maxRestarts := flags.Int(cmd, "max-restarts")
		workingDir := flags.String(cmd, "working-dir")
		enabled := flags.Bool(cmd, "enabled")
		if err := flags.Err(); err != nil {
			return err
		}

		desiredState := overseer.DesiredStateDisabled
		if enabled {
			desiredState = overseer.DesiredStateEnabled
		}

		restartPolicy := overseer.RestartPolicy(restartPolicyStr)
		if restartPolicy != overseer.RestartPolicyAlways &&
			restartPolicy != overseer.RestartPolicyOnFailure &&
			restartPolicy != overseer.RestartPolicyNever {
			return errfmt.Errorf("invalid restart-policy %q: must be always, on-failure, or never", restartPolicyStr)
		}

		spec := &overseer.DaemonSpec{
			Name:          name,
			Description:   description,
			Command:       commandArgs,
			DesiredState:  desiredState,
			RestartPolicy: restartPolicy,
			MaxRestarts:   maxRestarts,
			BackoffMin:    1 * time.Second,
			BackoffMax:    30 * time.Second,
			WorkingDir:    workingDir,
		}

		projectRoot, client := getDaemonClient(cmd)

		if !client.IsRunning() {
			regPath := overseer.DefaultRegistryPath(projectRoot)
			reg := overseer.NewRegistry(regPath)
			if err := reg.Load(); err != nil {
				return errfmt.Newf("load registry").Wrap(err)
			}
			if err := reg.Set(spec); err != nil {
				return err
			}
			return cli.FormatOutput(cmd, map[string]any{
				"daemon":               name,
				objects.FieldKeyStatus: objects.ObjectStatusAdded,
				"desired":              string(desiredState),
				"note":                 "Overseer is not running; daemon configuration saved to registry.",
			})
		}

		resp, err := sendOverseerRequest(cmd.Context(), client, overseer.IPCRequest{
			Action: "add",
			Spec:   spec,
		})
		if err != nil {
			return err
		}
		return formatDaemonSuccessOutput(cmd, name, resp.Daemons)
	}
	return cmd
}

func newRemoveCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonRemoveCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		name := args[0]
		projectRoot, client := getDaemonClient(cmd)

		if !client.IsRunning() {
			reg, err := loadDaemonRegistry(projectRoot)
			if err != nil {
				return err
			}
			if err := reg.Delete(name); err != nil {
				return err
			}
			return cli.FormatOutput(cmd, map[string]any{
				"daemon":               name,
				objects.FieldKeyStatus: objects.ObjectStatusRemoved,
			})
		}

		if _, err := sendOverseerAction(cmd.Context(), client, "remove", name); err != nil {
			return err
		}
		return cli.FormatOutput(cmd, map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusSuccess,
			"daemon":               name,
		})
	}
	return cmd
}

func newRunCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonRunCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		projectRoot := resolveProjectRoot(cmd)
		logger := logging.GetLoggerFromProfile("human")

		releaseLock, err := singleton.Guard(projectRoot, "overseer")
		if err != nil {
			var alreadyRunning *singleton.ErrDaemonAlreadyRunning
			if errors.As(err, &alreadyRunning) {
				if writeErr := cli.WriteOutput(cmd, []byte(fmt.Sprintf("Overseer daemon is already running for %s (PID: %d). Existing instance retained.\n", projectRoot, alreadyRunning.PID))); writeErr != nil {
					logging.LogSwallowedError(writeErr)
				}
				return nil
			}
			return err
		}
		defer releaseLock()

		pgMgr, err := defaultProcessGroupManagerProvider(true)
		if err != nil {
			return errfmt.Newf("initialize process group manager").Wrap(err)
		}

		if err := pgMgr.EnableSubreaper(); err != nil {
			logger.Warn(fmt.Sprintf("child subreaper not supported on this host: %v", err))
		}

		reg, err := loadDaemonRegistry(projectRoot)
		if err != nil {
			return err
		}

		sup := overseer.NewSupervisor(projectRoot, reg, pgMgr)

		sockPath := overseer.SocketPath(projectRoot)
		ipcServer := overseer.NewIPCServer(sockPath, sup)
		if err := ipcServer.Start(); err != nil {
			return errfmt.Newf("start IPC server").Wrap(err)
		}
		defer func() {
			if stopErr := ipcServer.Stop(); stopErr != nil {
				logging.LogSwallowedError(stopErr)
			}
		}()

		ctx, cancel := context.WithCancel(cmd.Context())
		defer cancel()

		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

		ipcServer.SetShutdownHandler(func() {
			select {
			case sigCh <- syscall.SIGTERM:
			default:
			}
		})

		if err := sup.Start(ctx, 100*time.Millisecond); err != nil {
			return errfmt.Newf("start supervisor").Wrap(err)
		}

		logger.Info(fmt.Sprintf("Overseer running (PGID: %d, Socket: %s)", pgMgr.PGID(), sockPath))

		sig := <-sigCh
		logger.Info(fmt.Sprintf("Received signal %v, shutting down overseer and process group...", sig))

		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()

		return sup.Stop(shutdownCtx)
	}
	return cmd
}

func newServiceCmd() *cobra.Command {
	parent := bldr_cli_cmd_v1.NewDaemonServiceCommandBuilder()
	parent.AddCommand(newServiceInstallCmd())
	parent.AddCommand(newServiceUninstallCmd())
	parent.AddCommand(newServiceStatusCmd())
	parent.AddCommand(newServiceCleanupLegacyCmd())
	return parent
}

func newServiceInstallCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonServiceInstallCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var flags clipkg.FlagBag
		root := flags.String(cmd, "root")
		bin := flags.String(cmd, "binary")
		if err := flags.Err(); err != nil {
			return err
		}
		if root == "" {
			root = resolveProjectRoot(cmd)
		}

		// Adopt any existing manual overseer before bootstrapping the LaunchAgent so the
		// launchd-managed instance does not immediately exit with "already running" (#2701).
		adoptedPID, _ := adoptRunningOverseerForRoot(cmd.Context(), root)

		st, err := overseer.InstallOverseerLaunchAgent(root, bin)
		if err != nil {
			return err
		}
		out := map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusInstalled,
			"label":                st.Label,
			"plist_path":           st.PlistPath,
			"cleaned_legacy_units": st.CleanedUnits,
			"running":              st.Running,
			"pid":                  st.PID,
			"note":                 "Solitary overseer LaunchAgent active. All daemons run under its process group.",
		}
		if adoptedPID > 0 {
			out["adopted_previous_pid"] = adoptedPID
		}
		return cli.FormatOutput(cmd, out)
	}
	return cmd
}

func adoptRunningOverseerForRoot(ctx context.Context, projectRoot string) (int, bool) {
	if strings.TrimSpace(projectRoot) == "" {
		return 0, false
	}
	return adoptRunningOverseer(
		ctx,
		projectRoot,
		func(root string) (bool, int, error) {
			return singleton.IsDaemonRunning(root, "overseer")
		},
		func(callCtx context.Context, root string) error {
			client := overseer.NewIPCClient(overseer.SocketPath(root))
			_, err := sendOverseerAction(callCtx, client, "shutdown", "")
			return err
		},
		func(pid int) error {
			return terminatePID(pid)
		},
		3*time.Second,
		100*time.Millisecond,
	)
}

// adoptRunningOverseer gracefully stops an existing manual overseer instance for projectRoot
// and waits until its singleton lock is released before handing ownership to the LaunchAgent (#2701).
func adoptRunningOverseer(
	ctx context.Context,
	projectRoot string,
	isRunningFn func(string) (bool, int, error),
	shutdownFn func(context.Context, string) error,
	sigtermFn func(int) error,
	graceTimeout time.Duration,
	pollInterval time.Duration,
) (int, bool) {
	running, prevPID, err := isRunningFn(projectRoot)
	if err != nil || !running || prevPID <= 0 {
		return 0, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if pollInterval <= 0 {
		pollInterval = 50 * time.Millisecond
	}
	if graceTimeout <= 0 {
		graceTimeout = 3 * time.Second
	}

	if shutdownFn != nil {
		shutCtx, cancel := context.WithTimeout(ctx, graceTimeout)
		if shutErr := shutdownFn(shutCtx, projectRoot); shutErr != nil {
			logging.LogSwallowedError(shutErr)
		}
		cancel()
	}

	waitStopped := func(budget time.Duration) bool {
		deadline := time.Now().Add(budget)
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for {
			stillRunning, _, probeErr := isRunningFn(projectRoot)
			if probeErr != nil {
				logging.LogSwallowedError(probeErr)
			}
			if !stillRunning {
				return true
			}
			if time.Now().After(deadline) {
				return false
			}
			select {
			case <-ctx.Done():
				return false
			case <-ticker.C:
			}
		}
	}

	if waitStopped(graceTimeout) {
		return prevPID, true
	}
	if sigtermFn != nil {
		if termErr := sigtermFn(prevPID); termErr != nil {
			logging.LogSwallowedError(termErr)
		}
		if waitStopped(2 * time.Second) {
			return prevPID, true
		}
	}
	return prevPID, false
}

func newServiceUninstallCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonServiceUninstallCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		projectRoot := resolveProjectRoot(cmd)

		// 1. Stop all project daemons (ambient, scheduler host unit) so nothing is left behind
		if projectRoot != "" {
			if stopErr := ambient.StopDaemon(projectRoot); stopErr != nil {
				logging.LogSwallowedError(stopErr)
			}
			if uninstallErr := hostservice.UninstallRoot(projectRoot); uninstallErr != nil {
				logging.LogSwallowedError(uninstallErr)
			}
		}

		// 2. Stop overseer process group if active
		if _, client := getDaemonClient(cmd); client != nil {
			ctx, cancel := context.WithTimeout(cmd.Context(), 3*time.Second)
			if _, shutErr := sendOverseerAction(ctx, client, "shutdown", ""); shutErr != nil {
				logging.LogSwallowedError(shutErr)
			}
			cancel()
		}

		// 3. Uninstall project-scoped overseer LaunchAgent
		if err := overseer.UninstallOverseerLaunchAgentForRoot(projectRoot); err != nil {
			return err
		}

		// 4. Clean up any legacy LaunchAgents / units scoped to this project root
		cleaned, cleanErr := overseer.CleanLegacyLaunchAgentsForRoot(projectRoot)
		if cleanErr != nil {
			logging.LogSwallowedError(cleanErr)
		}

		return cli.FormatOutput(cmd, map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusUninstalled,
			"label":                overseer.ResolveOverseerLabelForRoot(projectRoot),
			"project_root":         projectRoot,
			"cleaned_legacy_units": cleaned,
		})
	}
	return cmd
}

func newServiceStatusCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonServiceStatusCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		projectRoot := resolveProjectRoot(cmd)
		st, err := overseer.StatusOverseerLaunchAgentForRoot(projectRoot)
		if err != nil {
			return err
		}
		return cli.FormatOutput(cmd, map[string]any{
			"label":        st.Label,
			"project_root": projectRoot,
			"installed":    st.Installed,
			"loaded":       st.Loaded,
			"running":      st.Running,
			"pid":          st.PID,
			"plist_path":   st.PlistPath,
		})
	}
	return cmd
}

func newServiceCleanupLegacyCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonServiceCleanupLegacyCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		cleaned, err := overseer.CleanLegacyLaunchAgents()
		if err != nil {
			return err
		}
		return cli.FormatOutput(cmd, map[string]any{
			objects.FieldKeyStatus: objects.ObjectStatusCleaned,
			"cleaned_legacy_units": cleaned,
			"count":                len(cleaned),
		})
	}
	return cmd
}
