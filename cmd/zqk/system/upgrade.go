package system

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/bootstrap"
	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/paths"
	systempkg "github.com/zqk-os/zqk/pkg/system"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	upgradeFlagDryRun    = "dry-run"
	upgradeFlagNoRecycle = "no-recycle"
	upgradeFlagNoOnboard = "no-onboard"
	upgradeFlagSelfTest  = "self-test"

	upgradeOverseerIPCTimeout = 2 * time.Second
	upgradeMCPProbeTimeout    = 5 * time.Second
)

// UpgradeGitHooksResult summarizes git hook synchronization state during upgrade.
type UpgradeGitHooksResult struct {
	Present   bool     `json:"present" yaml:"present"`
	Updated   []string `json:"updated,omitempty" yaml:"updated,omitempty"`
	OutOfSync []string `json:"out_of_sync,omitempty" yaml:"out_of_sync,omitempty"`
	UpToDate  []string `json:"up_to_date,omitempty" yaml:"up_to_date,omitempty"`
	Skipped   []string `json:"skipped,omitempty" yaml:"skipped,omitempty"`
}

// UpgradeOnboardResult summarizes non-destructive agent-onboard refresh during upgrade.
type UpgradeOnboardResult struct {
	Skipped  bool     `json:"skipped,omitempty" yaml:"skipped,omitempty"`
	Status   string   `json:"status,omitempty" yaml:"status,omitempty"`
	Files    []string `json:"files,omitempty" yaml:"files,omitempty"`
	Warnings []string `json:"warnings,omitempty" yaml:"warnings,omitempty"`
}

// UpgradeDaemonResult summarizes supervised daemon staleness and recycling during upgrade.
type UpgradeDaemonResult struct {
	Skipped          bool     `json:"skipped,omitempty" yaml:"skipped,omitempty"`
	OverseerRunning  bool     `json:"overseer_running" yaml:"overseer_running"`
	StaleDaemons     []string `json:"stale_daemons,omitempty" yaml:"stale_daemons,omitempty"`
	Recycled         bool     `json:"recycled,omitempty" yaml:"recycled,omitempty"`
	StoppedDaemons   []string `json:"stopped_daemons,omitempty" yaml:"stopped_daemons,omitempty"`
	OverseerPID      int      `json:"overseer_pid,omitempty" yaml:"overseer_pid,omitempty"`
	MCPReconnectNote string   `json:"mcp_reconnect_note,omitempty" yaml:"mcp_reconnect_note,omitempty"`
	Error            string   `json:"error,omitempty" yaml:"error,omitempty"`
}

// UpgradeMCPResult summarizes project-local MCP health verification during upgrade.
type UpgradeMCPResult struct {
	Configured       bool     `json:"configured" yaml:"configured"`
	OK               bool     `json:"ok" yaml:"ok"`
	Host             string   `json:"host,omitempty" yaml:"host,omitempty"`
	ConfigPath       string   `json:"config_path,omitempty" yaml:"config_path,omitempty"`
	Warnings         []string `json:"warnings,omitempty" yaml:"warnings,omitempty"`
	MCPReconnectNote string   `json:"mcp_reconnect_note,omitempty" yaml:"mcp_reconnect_note,omitempty"`
}

// UpgradeBinaryStoreResult summarizes OS/arch-scoped binary store synchronization during upgrade.
type UpgradeBinaryStoreResult struct {
	Skipped        bool   `json:"skipped,omitempty" yaml:"skipped,omitempty"`
	StoreDir       string `json:"store_dir,omitempty" yaml:"store_dir,omitempty"`
	SymlinkPath    string `json:"symlink_path,omitempty" yaml:"symlink_path,omitempty"`
	BinaryPath     string `json:"binary_path,omitempty" yaml:"binary_path,omitempty"`
	Updated        bool   `json:"updated,omitempty" yaml:"updated,omitempty"`
	SymlinkUpdated bool   `json:"symlink_updated,omitempty" yaml:"symlink_updated,omitempty"`
	Warning        string `json:"warning,omitempty" yaml:"warning,omitempty"`
}

// SystemUpgradeResult is the structured output of `system upgrade`.
type SystemUpgradeResult struct {
	ProjectRoot    string                     `json:"project_root" yaml:"project_root"`
	DryRun         bool                       `json:"dry_run" yaml:"dry_run"`
	UpToDate       bool                       `json:"up_to_date" yaml:"up_to_date"`
	PendingCount   int                        `json:"pending_count" yaml:"pending_count"`
	Specs          *bootstrap.SyncSpecsResult `json:"specs,omitempty" yaml:"specs,omitempty"`
	SchedulerJobs  *SyncSeededJobsResult      `json:"scheduler_jobs,omitempty" yaml:"scheduler_jobs,omitempty"`
	SeededObjects  *SyncSeededObjectsResult   `json:"seeded_objects,omitempty" yaml:"seeded_objects,omitempty"`
	GitHooks       *UpgradeGitHooksResult     `json:"git_hooks,omitempty" yaml:"git_hooks,omitempty"`
	AgentOnboard   *UpgradeOnboardResult      `json:"agent_onboard,omitempty" yaml:"agent_onboard,omitempty"`
	BinaryStore    *UpgradeBinaryStoreResult  `json:"binary_store,omitempty" yaml:"binary_store,omitempty"`
	Daemons        *UpgradeDaemonResult       `json:"daemons,omitempty" yaml:"daemons,omitempty"`
	MCP            *UpgradeMCPResult          `json:"mcp,omitempty" yaml:"mcp,omitempty"`
	SelfTest       *systempkg.SelfTestReport  `json:"self_test,omitempty" yaml:"self_test,omitempty"`
	Warnings       []string                   `json:"warnings,omitempty" yaml:"warnings,omitempty"`
	PendingActions []string                   `json:"pending_actions,omitempty" yaml:"pending_actions,omitempty"`
}

// NewUpgradeCmd creates the unified one-shot post-upgrade orchestration command.
func NewUpgradeCmd() *cobra.Command {
	return configureStandaloneSystemCmd(bldr_cli_cmd_v1.NewSystemUpgradeCommandBuilder(), runSystemUpgrade)
}

func configureStandaloneSystemCmd(cmd *cobra.Command, runE func(*cobra.Command, []string) error) *cobra.Command {
	if cmd == nil {
		return nil
	}
	cmd.RunE = runE
	cli.AddCommonFlags(cmd)
	cli.ConfigureRequirements(cmd, false, false)
	return cmd
}

func requireInitializedSystemProjectRoot(cmd *cobra.Command) (string, error) {
	projectRoot := resolveUpgradeProjectRoot(cmd)
	if projectRoot == emptyValue {
		return emptyValue, errfmt.Errorf("project root not found")
	}
	if !isInitializedUpgradeProject(projectRoot) {
		return emptyValue, errfmt.Errorf(
			"directory %s is not an initialized project (missing %s); run '%s' first",
			projectRoot,
			paths.ProjectDataDir,
			paths.CLIUsage("system", "init"),
		)
	}
	return projectRoot, nil
}

func probeSystemOverseer(projectRoot string) (overseer.BinaryFingerprint, *overseer.IPCClient, bool) {
	currentBin := overseer.CurrentBinaryFingerprint()
	client := overseer.NewIPCClient(overseer.SocketPath(projectRoot))
	return currentBin, client, client.IsRunning()
}

type systemUpgradeFlags struct {
	dryRun    bool
	noRecycle bool
	noOnboard bool
	selfTest  bool
}

func readSystemUpgradeFlags(cmd *cobra.Command) systemUpgradeFlags {
	getBool := cmd.Flags().GetBool
	return systemUpgradeFlags{
		dryRun:    wave6ReadFlag(getBool, upgradeFlagDryRun),
		noRecycle: wave6ReadFlag(getBool, upgradeFlagNoRecycle),
		noOnboard: wave6ReadFlag(getBool, upgradeFlagNoOnboard),
		selfTest:  wave6ReadFlag(getBool, upgradeFlagSelfTest),
	}
}

func runSystemUpgradeCoreSteps(projectRoot string, dryRun bool, result *SystemUpgradeResult) error {
	// 1. Synchronize built-in specs (.zqk/specs/** and .zqk/cli/specs/**).
	specsRes, err := bootstrap.SyncBuiltinSpecs(projectRoot, bootstrap.SyncSpecsOptions{
		DryRun: dryRun,
	})
	if err != nil {
		return errfmt.Newf("sync built-in specs").Wrap(err)
	}
	result.Specs = specsRes
	if dryRun && len(specsRes.Outdated) > 0 {
		result.PendingCount += len(specsRes.Outdated)
		result.PendingActions = append(result.PendingActions,
			fmt.Sprintf("refresh %d outdated built-in spec file(s)", len(specsRes.Outdated)))
	}

	// 2. Refresh stale built-in seeded scheduler_job objects.
	jobsRes, err := SyncSeededSchedulerJobs(projectRoot, dryRun)
	if err != nil {
		return errfmt.Newf("sync seeded scheduler jobs").Wrap(err)
	}
	result.SchedulerJobs = jobsRes
	if dryRun && len(jobsRes.Outdated) > 0 {
		result.PendingCount += len(jobsRes.Outdated)
		result.PendingActions = append(result.PendingActions,
			fmt.Sprintf("refresh %d stale built-in scheduler job(s): %s", len(jobsRes.Outdated), strings.Join(jobsRes.Outdated, ", ")))
	}

	// 3. Backfill missing built-in policies and prompt templates.
	objectsRes, err := SyncSeededPoliciesAndPrompts(projectRoot, dryRun)
	if err != nil {
		return errfmt.Newf("sync seeded policies and prompt templates").Wrap(err)
	}
	result.SeededObjects = objectsRes
	if dryRun {
		if len(objectsRes.PoliciesMissing) > 0 {
			result.PendingCount += len(objectsRes.PoliciesMissing)
			result.PendingActions = append(result.PendingActions,
				fmt.Sprintf("backfill %d missing built-in policy object(s)", len(objectsRes.PoliciesMissing)))
		}
		if len(objectsRes.PromptsMissing) > 0 {
			result.PendingCount += len(objectsRes.PromptsMissing)
			result.PendingActions = append(result.PendingActions,
				fmt.Sprintf("backfill %d missing built-in prompt_template object(s)", len(objectsRes.PromptsMissing)))
		}
	}

	// 4. Synchronize git hooks (if .git exists).
	hooksRes, err := syncUpgradeGitHooks(projectRoot, dryRun)
	if err != nil {
		return errfmt.Newf("sync git hooks").Wrap(err)
	}
	result.GitHooks = hooksRes
	if dryRun && len(hooksRes.OutOfSync) > 0 {
		result.PendingCount += len(hooksRes.OutOfSync)
		result.PendingActions = append(result.PendingActions,
			fmt.Sprintf("sync %d out-of-sync git hook(s): %s", len(hooksRes.OutOfSync), strings.Join(hooksRes.OutOfSync, ", ")))
	}

	return nil
}

func runSystemUpgradeRuntimeSteps(
	ctx context.Context,
	projectRoot string,
	logger logging.Logger,
	opts systemUpgradeFlags,
	sessionOK bool,
	result *SystemUpgradeResult,
) error {
	// 5. Refresh agent-onboard (non-destructive, preserving user customizations).
	onboardRes, err := runUpgradeAgentOnboard(projectRoot, logger, opts.dryRun, opts.noOnboard, sessionOK)
	if err != nil {
		return errfmt.Newf("refresh agent-onboard").Wrap(err)
	}
	result.AgentOnboard = onboardRes
	result.Warnings = append(result.Warnings, onboardRes.Warnings...)
	if opts.dryRun && onboardRes != nil && !onboardRes.Skipped && len(onboardRes.Files) > 0 {
		result.PendingCount += len(onboardRes.Files)
		result.PendingActions = append(result.PendingActions,
			fmt.Sprintf("sync %d agent-onboard file(s): %s", len(onboardRes.Files), strings.Join(onboardRes.Files, ", ")))
	}

	// 5b. Sync OS/arch-scoped binary store (~/.zqk/<os>-<arch>/bin) and ~/.zqk/bin symlink.
	binStoreRes := syncUpgradeBinaryStore(emptyValue, emptyValue, opts.dryRun)
	result.BinaryStore = binStoreRes
	if binStoreRes != nil && binStoreRes.Warning != emptyValue {
		result.Warnings = append(result.Warnings, binStoreRes.Warning)
	}
	if opts.dryRun && binStoreRes != nil && !binStoreRes.Skipped && (binStoreRes.Updated || binStoreRes.SymlinkUpdated) {
		result.PendingCount++
		result.PendingActions = append(result.PendingActions,
			fmt.Sprintf("sync OS/arch binary store (%s) and active symlink (%s)", binStoreRes.StoreDir, binStoreRes.SymlinkPath))
	}

	// 6. Check binary staleness / recycle supervised daemons onto the new binary.
	daemonRes, err := runUpgradeDaemonRecycle(ctx, projectRoot, opts.dryRun, opts.noRecycle)
	if err != nil {
		return errfmt.Newf("recycle supervised daemons").Wrap(err)
	}
	result.Daemons = daemonRes
	if opts.dryRun && len(daemonRes.StaleDaemons) > 0 {
		result.PendingCount += len(daemonRes.StaleDaemons)
		result.PendingActions = append(result.PendingActions,
			fmt.Sprintf("recycle %d daemon(s) running on stale binary: %s", len(daemonRes.StaleDaemons), strings.Join(daemonRes.StaleDaemons, ", ")))
	}

	// 7. Verify project-local MCP health (non-fatal warning if not configured or degraded).
	binaryUpgraded := daemonRes.Recycled || (result.Specs != nil && len(result.Specs.Updated) > 0)
	mcpRes := runUpgradeMCPDoctor(ctx, projectRoot, opts.dryRun, binaryUpgraded)
	result.MCP = mcpRes
	result.Warnings = append(result.Warnings, mcpRes.Warnings...)

	// 8. Opt-in offline post-upgrade self-test verification.
	if opts.selfTest {
		if opts.dryRun {
			result.PendingCount++
			result.PendingActions = append(result.PendingActions, "run offline post-upgrade self-test")
		} else {
			result.SelfTest = systempkg.RunSelfTest(ctx, systempkg.SelfTestOptions{
				ProjectRoot: projectRoot,
			})
		}
	}

	return nil
}

func runSystemUpgrade(cmd *cobra.Command, _ []string) error {
	projectRoot, err := requireInitializedSystemProjectRoot(cmd)
	if err != nil {
		return err
	}

	opts := readSystemUpgradeFlags(cmd)
	ctx := concurrency.ContextOrBackground(cmd.Context())

	var logger logging.Logger
	sessionOK := false
	if cliCtx := cli.GetContext(cmd); cliCtx != nil {
		logger = logging.GetLoggerFromProfile(cliCtx.Profile)
	}

	result := &SystemUpgradeResult{
		ProjectRoot: projectRoot,
		DryRun:      opts.dryRun,
	}

	if err := runSystemUpgradeCoreSteps(projectRoot, opts.dryRun, result); err != nil {
		return err
	}
	if err := runSystemUpgradeRuntimeSteps(ctx, projectRoot, logger, opts, sessionOK, result); err != nil {
		return err
	}

	result.UpToDate = result.PendingCount == 0

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		if err := cli.FormatOutput(cmd, result); err != nil {
			return err
		}
	} else if err := cli.WriteOutput(cmd, []byte(formatSystemUpgradeSummary(result))); err != nil {
		return err
	}

	if opts.dryRun && !result.UpToDate {
		return errfmt.Errorf(
			"%d pending upgrade action(s); run '%s'",
			result.PendingCount,
			paths.CLIUsage("system", "upgrade"),
		)
	}
	if result.SelfTest != nil && !result.SelfTest.Passed {
		return errfmt.Errorf(
			"post-upgrade self-test failed (%d/%d passed, %d failed, %d skipped)",
			result.SelfTest.PassedCount,
			result.SelfTest.Total,
			result.SelfTest.FailedCount,
			result.SelfTest.SkippedCount,
		)
	}
	return nil
}

func resolveUpgradeProjectRoot(cmd *cobra.Command) string {
	var projectRoot string
	if cliCtx := cli.GetContext(cmd); cliCtx != nil && strings.TrimSpace(cliCtx.ProjectRoot) != emptyValue {
		projectRoot = cliCtx.ProjectRoot
	}
	if projectRoot == emptyValue {
		projectRoot = cli.ResolveProjectRoot(".")
	}
	if projectRoot == emptyValue {
		return emptyValue
	}
	if abs, err := filepath.Abs(projectRoot); err == nil {
		projectRoot = filepath.Clean(abs)
	}
	return projectRoot
}

func isInitializedUpgradeProject(projectRoot string) bool {
	if strings.TrimSpace(projectRoot) == emptyValue {
		return false
	}
	st, err := fileutil.Stat(filepath.Join(projectRoot, paths.ProjectDataDir))
	return err == nil && st.IsDir()
}

func syncUpgradeGitHooks(projectRoot string, dryRun bool) (*UpgradeGitHooksResult, error) {
	res := &UpgradeGitHooksResult{}
	gitDir := filepath.Join(projectRoot, ".git")
	if _, err := fileutil.Stat(gitDir); err != nil {
		return res, nil //nolint:nilerr // not a git repo, skip cleanly
	}
	res.Present = true

	toolsDir := filepath.Join(projectRoot, "tools", "git-hooks")
	hooksDir := filepath.Join(gitDir, "hooks")

	standardHooks := []struct {
		name     string
		template string
	}{
		{name: preCommitHookName, template: defaultPreCommitHookScript},
		{name: "pre-push", template: defaultPrePushHookScript},
	}

	for _, h := range standardHooks {
		templatePath := filepath.Join(toolsDir, h.name)
		installedPath := filepath.Join(hooksDir, h.name)

		if _, err := fileutil.Stat(installedPath + disabledHookSuffix); err == nil {
			res.Skipped = append(res.Skipped, h.name)
			continue
		}

		// Determine desired bytes for this hook: refresh ZQK-managed legacy pre-commit template,
		// preserve custom hand-edited templates, or use the built-in template if none exists yet.
		desiredBytes := []byte(h.template)
		templateNeedsWrite := false

		existingTemplate, readErr := fileutil.ReadFile(templatePath)
		switch {
		case readErr == nil:
			if h.name == preCommitHookName &&
				isZQKManagedPreCommitTemplate(existingTemplate) &&
				!matchesBuiltinTemplate(existingTemplate, h.template) {
				templateNeedsWrite = true
				desiredBytes = []byte(h.template)
			} else {
				desiredBytes = existingTemplate
			}
		case fileutil.IsNotExist(readErr):
			templateNeedsWrite = true
		default:
			return res, fmt.Errorf("read hook template %s: %w", templatePath, readErr)
		}

		installedNeedsUpdate := false
		info, statErr := fileutil.Stat(installedPath)
		switch {
		case fileutil.IsNotExist(statErr):
			installedNeedsUpdate = true
		case statErr != nil:
			return res, fmt.Errorf("stat installed hook %s: %w", installedPath, statErr)
		default:
			installedBytes, rErr := fileutil.ReadFile(installedPath)
			if rErr != nil {
				return res, fmt.Errorf("read installed hook %s: %w", installedPath, rErr)
			}
			if !matchesBuiltinTemplate(installedBytes, string(desiredBytes)) || info.Mode().Perm()&ownerExecuteBit == 0 {
				installedNeedsUpdate = true
			}
		}

		if !templateNeedsWrite && !installedNeedsUpdate {
			res.UpToDate = append(res.UpToDate, h.name)
			continue
		}

		if dryRun {
			res.OutOfSync = append(res.OutOfSync, h.name)
			continue
		}

		if templateNeedsWrite {
			if err := fileutil.MkdirAll(toolsDir, paths.DirPerm755); err != nil {
				return res, fmt.Errorf("create %s: %w", toolsDir, err)
			}
			if err := fileutil.WriteFile(templatePath, desiredBytes, paths.DirPerm755); err != nil {
				return res, fmt.Errorf("write hook template %s: %w", templatePath, err)
			}
		}
		if installedNeedsUpdate {
			if err := fileutil.MkdirAll(hooksDir, paths.DirPerm755); err != nil {
				return res, fmt.Errorf("create %s: %w", hooksDir, err)
			}
			if err := installHook(templatePath, installedPath); err != nil {
				return res, fmt.Errorf("install hook %s: %w", h.name, err)
			}
		}
		res.Updated = append(res.Updated, h.name)
	}

	for _, list := range [][]string{res.Updated, res.OutOfSync, res.UpToDate, res.Skipped} {
		sort.Strings(list)
	}
	return res, nil
}

func runUpgradeAgentOnboard(
	projectRoot string,
	logger logging.Logger,
	dryRun, noOnboard, sessionOK bool,
) (*UpgradeOnboardResult, error) {
	if noOnboard {
		return &UpgradeOnboardResult{Skipped: true}, nil
	}

	onboardRes, err := agentonboard.Run(agentonboard.Options{
		ProjectRoot: projectRoot,
		Logger:      logger,
		Seat:        SeedDefaultAgentSeatingPack,
		DryRun:      dryRun,
		SkipSeat:    dryRun,
		SessionOK:   sessionOK,
	})
	if err != nil {
		return nil, err
	}

	out := &UpgradeOnboardResult{
		Status:   string(onboardRes.Status),
		Warnings: append([]string(nil), onboardRes.Warnings...),
	}
	if primeStage, ok := onboardRes.Stages[agentonboard.StagePrimeWorkspace]; ok {
		if files, ok := primeStage.Detail["files"].([]string); ok && len(files) > 0 {
			out.Files = append([]string(nil), files...)
			sort.Strings(out.Files)
		}
	}
	if onboardRes.Status == agentonboard.ResultBlocked || onboardRes.Status == agentonboard.ResultFailed {
		return out, errfmt.Errorf("agent-onboard returned status %s", onboardRes.Status)
	}
	return out, nil
}

func runUpgradeDaemonRecycle(
	ctx context.Context,
	projectRoot string,
	dryRun, noRecycle bool,
) (*UpgradeDaemonResult, error) {
	if noRecycle {
		return &UpgradeDaemonResult{Skipped: true}, nil
	}

	currentBin, client, overseerRunning := probeSystemOverseer(projectRoot)

	out := &UpgradeDaemonResult{
		OverseerRunning: overseerRunning,
	}

	staleNames := detectStaleDaemons(ctx, projectRoot, client, overseerRunning, currentBin)
	out.StaleDaemons = staleNames

	if dryRun {
		return out, nil
	}

	if !overseerRunning && len(staleNames) == 0 {
		return out, nil
	}

	recycleRes, err := overseer.RecycleProjectDaemons(ctx, overseer.RecycleOptions{
		ProjectRoot: projectRoot,
	})
	if err != nil {
		out.Error = err.Error()
		return out, err
	}

	out.Recycled = true
	out.StoppedDaemons = append([]string(nil), recycleRes.StoppedDaemons...)
	out.OverseerPID = recycleRes.OverseerPID
	if recycleRes.MCPReconnectNote != emptyValue {
		out.MCPReconnectNote = paths.RewriteCanonicalCLIInvocations(recycleRes.MCPReconnectNote)
	}
	return out, nil
}

func detectStaleDaemons(
	ctx context.Context,
	projectRoot string,
	client *overseer.IPCClient,
	overseerRunning bool,
	currentBin overseer.BinaryFingerprint,
) []string {
	seen := make(map[string]struct{})
	var stale []string
	recordStale := func(name string) {
		if _, exists := seen[name]; !exists {
			seen[name] = struct{}{}
			stale = append(stale, name)
		}
	}

	if overseerRunning {
		reqCtx, cancel := context.WithTimeout(ctx, upgradeOverseerIPCTimeout)
		resp, err := client.Send(reqCtx, overseer.IPCRequest{Action: "status"})
		cancel()
		if err == nil && resp != nil && resp.Success {
			for i := range resp.Daemons {
				overseer.EnrichDaemonStatus(projectRoot, &resp.Daemons[i], currentBin)
				if resp.Daemons[i].StaleBinary {
					recordStale(resp.Daemons[i].Name)
				}
			}
		}
	}

	if activePIDs, err := singleton.ActiveDaemonPIDs(projectRoot); err == nil {
		for name := range activePIDs {
			st := overseer.DaemonStatus{
				Name:        name,
				ActualState: overseer.ActualStateStopped,
			}
			overseer.EnrichDaemonStatus(projectRoot, &st, currentBin)
			if st.StaleBinary {
				recordStale(name)
			}
		}
	}

	sort.Strings(stale)
	return stale
}

func runUpgradeMCPDoctor(
	ctx context.Context,
	projectRoot string,
	dryRun, binaryUpgraded bool,
) *UpgradeMCPResult {
	out := &UpgradeMCPResult{OK: true}
	if binaryUpgraded {
		out.MCPReconnectNote = paths.RewriteCanonicalCLIInvocations(overseer.MCPReconnectGuidance)
	}

	mcpJSON := filepath.Join(projectRoot, ".mcp.json")
	cursorMCP := filepath.Join(projectRoot, ".cursor", "mcp.json")
	if !fileutil.IsRegularFile(mcpJSON) && !fileutil.IsRegularFile(cursorMCP) {
		out.Warnings = append(out.Warnings, fmt.Sprintf(
			"project-local MCP config (.mcp.json) not found; run '%s' if you use an MCP host",
			paths.CLIUsage("mcp", "install"),
		))
		return out
	}

	out.Configured = true
	probes := 0
	if !dryRun {
		probes = 1
	}
	report, err := mcp.RunDoctor(ctx, mcp.DoctorOptions{
		ProjectRoot:  projectRoot,
		Probes:       probes,
		ProbesSet:    true,
		ProbeTimeout: upgradeMCPProbeTimeout,
	})
	if err != nil {
		out.OK = false
		out.Warnings = append(out.Warnings, fmt.Sprintf("MCP doctor check failed: %v", err))
		return out
	}

	out.OK = report.OK
	out.Host = report.Host
	out.ConfigPath = report.ConfigPath
	if !report.OK {
		for _, chk := range report.Checks {
			if chk.Status == "fail" {
				out.Warnings = append(out.Warnings, fmt.Sprintf("MCP check %s: %s", chk.Name, chk.Detail))
			}
		}
		for _, pr := range report.Probes {
			if !pr.OK && pr.Error != emptyValue {
				out.Warnings = append(out.Warnings, fmt.Sprintf("MCP probe %d: %s", pr.ProbeIndex, pr.Error))
			}
		}
		if len(out.Warnings) == 0 {
			out.Warnings = append(out.Warnings, fmt.Sprintf("MCP doctor reported issues; run '%s' for details", paths.CLIUsage("mcp", "doctor")))
		}
	}
	return out
}

func appendUpgradeCoreSummary(b *strings.Builder, res *SystemUpgradeResult) {
	if res.Specs != nil {
		if res.DryRun {
			fmt.Fprintf(b, "Specs:          %d outdated, %d up to date\n", len(res.Specs.Outdated), len(res.Specs.UpToDate))
		} else {
			fmt.Fprintf(b, "Specs:          %d updated, %d up to date\n", len(res.Specs.Updated), len(res.Specs.UpToDate))
		}
	}

	if res.SchedulerJobs != nil {
		if res.DryRun {
			fmt.Fprintf(b, "Scheduler jobs: %d outdated, %d up to date, %d skipped\n",
				len(res.SchedulerJobs.Outdated), len(res.SchedulerJobs.UpToDate), len(res.SchedulerJobs.Skipped))
		} else {
			fmt.Fprintf(b, "Scheduler jobs: %d updated, %d up to date, %d skipped\n",
				len(res.SchedulerJobs.Updated), len(res.SchedulerJobs.UpToDate), len(res.SchedulerJobs.Skipped))
		}
	}

	if res.SeededObjects != nil {
		if res.DryRun {
			fmt.Fprintf(b, "Seeded objects: %d missing policy(ies), %d missing prompt(s)\n",
				len(res.SeededObjects.PoliciesMissing), len(res.SeededObjects.PromptsMissing))
		} else {
			fmt.Fprintf(b, "Seeded objects: %d policy(ies) backfilled, %d prompt(s) backfilled\n",
				len(res.SeededObjects.PoliciesBackfilled), len(res.SeededObjects.PromptsBackfilled))
		}
	}

	if res.GitHooks != nil {
		switch {
		case !res.GitHooks.Present:
			b.WriteString("Git hooks:      skipped (no .git directory)\n")
		case res.DryRun:
			fmt.Fprintf(b, "Git hooks:      %d out of sync, %d up to date\n", len(res.GitHooks.OutOfSync), len(res.GitHooks.UpToDate))
		default:
			fmt.Fprintf(b, "Git hooks:      %d updated, %d up to date\n", len(res.GitHooks.Updated), len(res.GitHooks.UpToDate))
		}
	}
}

func appendUpgradeRuntimeSummary(b *strings.Builder, res *SystemUpgradeResult) {
	if res.AgentOnboard != nil {
		switch {
		case res.AgentOnboard.Skipped:
			b.WriteString("Agent onboard:  skipped (--no-onboard)\n")
		case res.DryRun:
			if len(res.AgentOnboard.Files) > 0 {
				fmt.Fprintf(b, "Agent onboard:  %s (would sync %d file(s): %s)\n",
					res.AgentOnboard.Status, len(res.AgentOnboard.Files), strings.Join(res.AgentOnboard.Files, ", "))
			} else {
				fmt.Fprintf(b, "Agent onboard:  %s (up to date)\n", res.AgentOnboard.Status)
			}
		default:
			fmt.Fprintf(b, "Agent onboard:  %s (%d file(s) synced)\n", res.AgentOnboard.Status, len(res.AgentOnboard.Files))
		}
	}

	if res.BinaryStore != nil && !res.BinaryStore.Skipped {
		switch {
		case res.DryRun && (res.BinaryStore.Updated || res.BinaryStore.SymlinkUpdated):
			fmt.Fprintf(b, "Binary store:   would update (%s -> %s)\n", res.BinaryStore.SymlinkPath, res.BinaryStore.StoreDir)
		case res.BinaryStore.Updated || res.BinaryStore.SymlinkUpdated:
			fmt.Fprintf(b, "Binary store:   updated (%s -> %s)\n", res.BinaryStore.SymlinkPath, res.BinaryStore.StoreDir)
		default:
			fmt.Fprintf(b, "Binary store:   up to date (%s)\n", res.BinaryStore.StoreDir)
		}
	}

	if res.Daemons != nil {
		switch {
		case res.Daemons.Skipped:
			b.WriteString("Daemons:        skipped (--no-recycle)\n")
		case res.DryRun:
			fmt.Fprintf(b, "Daemons:        overseer_running=%t, %d stale\n", res.Daemons.OverseerRunning, len(res.Daemons.StaleDaemons))
		case res.Daemons.Recycled:
			fmt.Fprintf(b, "Daemons:        recycled (stopped=%d, overseer_pid=%d)\n", len(res.Daemons.StoppedDaemons), res.Daemons.OverseerPID)
		default:
			b.WriteString("Daemons:        no running daemons needed recycling\n")
		}
	}

	if res.MCP != nil {
		switch {
		case !res.MCP.Configured:
			b.WriteString("MCP health:     not configured (warning)\n")
		case res.MCP.OK:
			fmt.Fprintf(b, "MCP health:     ok (%s)\n", res.MCP.ConfigPath)
		default:
			fmt.Fprintf(b, "MCP health:     degraded (%s)\n", res.MCP.ConfigPath)
		}
		if res.MCP.MCPReconnectNote != emptyValue {
			fmt.Fprintf(b, "\nNote: %s\n", res.MCP.MCPReconnectNote)
		}
	}

	if res.SelfTest != nil {
		status := "PASS"
		if !res.SelfTest.Passed {
			status = "FAIL"
		}
		fmt.Fprintf(b, "Self-Test:      %s (%d/%d passed, %d failed, %d skipped)\n",
			status,
			res.SelfTest.PassedCount,
			res.SelfTest.Total,
			res.SelfTest.FailedCount,
			res.SelfTest.SkippedCount,
		)
	}
}

func formatSystemUpgradeSummary(res *SystemUpgradeResult) string {
	var b strings.Builder
	if res.DryRun {
		b.WriteString("System Upgrade Preview (--dry-run)\n")
	} else {
		b.WriteString("System Upgrade Summary\n")
	}
	b.WriteString("======================\n")

	appendUpgradeCoreSummary(&b, res)
	appendUpgradeRuntimeSummary(&b, res)

	if len(res.PendingActions) > 0 {
		b.WriteString("\nPending upgrade actions:\n")
		for _, action := range res.PendingActions {
			fmt.Fprintf(&b, "  - %s\n", action)
		}
		fmt.Fprintf(&b, "Run '%s' to apply all pending updates.\n", paths.CLIUsage("system", "upgrade"))
	} else if res.UpToDate {
		b.WriteString("\nWorkspace is up to date.\n")
	}

	if len(res.Warnings) > 0 {
		b.WriteString("\nWarnings:\n")
		for _, w := range res.Warnings {
			fmt.Fprintf(&b, "  - %s\n", w)
		}
	}

	return b.String()
}
