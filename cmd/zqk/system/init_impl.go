package system

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/cmd/zqk/ambient"
	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/cliapp"
	clicontext "github.com/zqk-os/zqk/pkg/cliapp/context"
	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/configsync"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/docman"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/migration"
	"github.com/zqk-os/zqk/pkg/systemcheck/snapshot"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vds"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// InitMode represents the type of initialization
type InitMode string

const (
	InitModeGreenfield             InitMode = "greenfield" // Brand new project
	InitModeLegacy                 InitMode = "legacy"     // Existing project
	InitModeSnapshot               InitMode = "snapshot"   // From snapshot
	initErrCreateDirectoryFmt               = "failed to create directory %s: %w"
	initErrCreateProjectDataDirFmt          = "failed to create project data directory: %w"
	initErrCreateConfigFileFmt              = "failed to create config file: %w"
	initLogFieldProject                     = "project"
	initLogFieldDirectory                   = "directory"
	initLogFieldMode                        = "mode"
	initLogFieldNote                        = "note"
	initLogFieldKind                        = "kind"
	initLogFieldPath                        = "path"
)

// runInit handles all three init scenarios plus optional discovery wizard, optional maintenance jobs, optional onboarding roadmap job, and optional --seed snapshot seeding.
func runInit(cmd *cobra.Command, projectName, template string, force bool, snapshotPath, answerFilePath string, legacy, merge, wipe, discover, withMaintenanceJobs, withOnboardingRoadmap, simple, advanced bool, importOntology, seedPath, seedConflictPolicy string, noStarter bool) error {
	logger := logging.GetLoggerFromProfile(systemProfileHuman)

	// Determine project root (respect ZQK_TEST_ROOT or ZQK_PROJECT_ROOT)
	projectRoot := determineProjectRoot()
	if projectRoot == emptyValue {
		cwd, err := fileutil.Getwd()
		if err != nil {
			return errfmt.Newf("failed to get current directory").Wrap(err)
		}
		projectRoot = cwd
	}

	// Use directory name as project name if not provided
	if projectName == emptyValue {
		projectName = filepath.Base(projectRoot)
	}

	// Project roots must never be nested
	if err := paths.ValidateProjectRootNesting(projectRoot); err != nil {
		return errfmt.Errorf("cannot initialize project: %w", err)
	}

	// Validate --seed and --on-conflict upfront before mutating workspace files.
	var resolvedSeedPath string
	var parsedSeedPolicy storage.ConflictPolicy
	if strings.TrimSpace(seedPath) != emptyValue {
		if strings.TrimSpace(snapshotPath) != emptyValue {
			return errfmt.Errorf("cannot combine --seed with --from-snapshot")
		}
		var policyErr error
		parsedSeedPolicy, policyErr = storage.ParseConflictPolicy(seedConflictPolicy)
		if policyErr != nil {
			return policyErr
		}
		var seedErr error
		resolvedSeedPath, seedErr = resolveInitSeedPath(projectRoot, seedPath)
		if seedErr != nil {
			return seedErr
		}
	}

	// Auto-detect legacy mode for existing codebases (Painless Drop-In) or explicit --merge workspace expansion
	if !legacy && snapshotPath == emptyValue {
		if merge {
			// Non-destructive workspace expansion (e.g., upgrading a `zqk init --lite`
			// workspace to the full Knowledge Kernel) routes through legacy drop-in mode
			// so existing lite artifacts, hooks, and rules are preserved.
			legacy = true
			logging.Fluent(logger).Info("Merge flag set without snapshot; enabling non-destructive workspace expansion (legacy mode)").Log()
		} else if detectLegacyCodebase(projectRoot) {
			legacy = true
			logging.Fluent(logger).Info("Detected existing codebase; automatically enabling legacy mode for painless drop-in").Log()
		}
	}

	// Determine and execute init mode
	var mode InitMode
	switch {
	case snapshotPath != emptyValue:
		mode = InitModeSnapshot
	case legacy:
		mode = InitModeLegacy
	default:
		mode = InitModeGreenfield
	}

	if force {
		logging.Fluent(logger).Warn("--force specified: stopping active ambient daemon and uninstalling project host service unit before re-initializing").
			String(initLogFieldDirectory, projectRoot).
			Log()
		_ = ambient.StopDaemon(projectRoot)
		_ = hostservice.UninstallRoot(projectRoot)
	}

	var out io.Writer = os.Stdout
	isInteractive := true
	if cmd != nil {
		out = cmd.OutOrStdout()
		format := cli.GetFormat(cmd)
		if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
			isInteractive = false
		}
	}
	var cmdCtx context.Context = context.Background()
	if cmd != nil && cmd.Context() != nil {
		cmdCtx = cmd.Context()
	}
	progress := newInitProgress(cmdCtx, out, isInteractive)
	progress.SetNoStarter(noStarter)
	defer progress.Done()

	progress.Header(projectName, mode)

	var initErr error
	switch mode {
	case InitModeSnapshot:
		logging.Fluent(logger).Info("Initializing ZQK project from snapshot").
			String(initLogFieldMode, string(mode)).
			String(initLogFieldProject, projectName).
			String(initLogFieldDirectory, projectRoot).
			Log()
		initErr = runSnapshotInit(projectRoot, projectName, snapshotPath, merge, wipe, force, logger, progress)
	case InitModeLegacy:
		logging.Fluent(logger).Info("Initializing ZQK project (legacy mode)").
			String(initLogFieldMode, string(mode)).
			String(initLogFieldProject, projectName).
			String(initLogFieldDirectory, projectRoot).
			Log()
		initErr = runLegacyInit(projectRoot, projectName, template, force, noStarter, logger, progress)
	default:
		logging.Fluent(logger).Info("Initializing ZQK project").
			String(initLogFieldMode, string(mode)).
			String(initLogFieldProject, projectName).
			String(initLogFieldDirectory, projectRoot).
			Log()

		// Semantic Bridge Phase 1: Adaptive Interface
		// If discover is requested and a draft exists, we implicitly force initialization
		// to allow the wizard to resume without hitting the "project already initialized" error.
		if discover && hasDiscoveryDraft(projectRoot) {
			force = true
		}

		if simple {
			out := os.Stdout
			fmt.Fprintln(out, "Welcome to zqk!")
			fmt.Fprintln(out)
			fmt.Fprintln(out, "Let's set up your project:")
			// Minimal interactive mockup for Phase 1
			fmt.Fprintf(out, "1. What's your project name? [%s]\n", projectName)
			fmt.Fprintln(out, "2. How many people are on your team? [5]")
			fmt.Fprintln(out, "3. What type of project is this? [software]")
			fmt.Fprintln(out)
			fmt.Fprintln(out, "✓ Setting up zqk with default configurations...")
			fmt.Fprintln(out, "✓ Creating organizational structure...")
		} else if advanced {
			out := os.Stdout
			fmt.Fprintln(out, "Initializing in advanced semantic mode...")
			if importOntology != "" {
				fmt.Fprintf(out, "✓ Scheduled import for ontology: %s\n", importOntology)
			}
		}

		initErr = runGreenfieldInit(projectRoot, projectName, template, force, noStarter, logger, progress)

		if initErr == nil {
			// Phase 1 Semantic Bridge: Create base ontology templates
			baseOntologyErr := createBaseOntologies(projectRoot)
			if baseOntologyErr != nil {
				return errfmt.Newf("failed to create base ontologies").Wrap(baseOntologyErr)
			}

			if simple {
				out := os.Stdout
				fmt.Fprintln(out, "✓ Ready to use!")
			}
		}
	}
	if initErr != nil {
		return initErr
	}

	progress.Step(4, 7, "Installing default policy packs and agent seating...")
	if err := clicontext.EnsureTestRootBrandSettingsFiles(projectRoot); err != nil {
		logging.Fluent(logger).Warn("Failed to write test-root config (config/zqk-test.yaml); scheduler may fail until it exists").
			WithError(err).
			Log()
	}

	// Seed default VDS profile pack (spine, customization, and starter chunks) if missing
	if _, err := vds.EnsureDefaultProfilePack(projectRoot); err != nil {
		logging.Fluent(logger).Warn("Failed to seed default VDS profile pack").WithError(err).Log()
	}

	// Seed curated default policy pack
	if _, err := SeedDefaultPolicyPack(projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to seed default policy pack").
			WithError(err).
			String(initLogFieldNote, "Run again after fixing storage, or create policies manually from scripts/default_policies").
			Log()
	}
	// Community default personas + feed skill so emit-status --persona-ref works out of the gate.
	if _, err := SeedDefaultAgentSeatingPack(projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to seed default agent seating pack").
			WithError(err).
			String(initLogFieldNote, "Run again after fixing storage, or create personas/skills from scripts/default_personas and scripts/default_agent_skills").
			Log()
	}
	// Community default CAP stage prompt templates (PROMPT-CAP-STAGE-*).
	if _, err := SeedDefaultPromptTemplatesPack(projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to seed default prompt templates pack").
			WithError(err).
			String(initLogFieldNote, "Run again after fixing storage, or create prompt templates from scripts/default_prompt_templates").
			Log()
	}

	// Seed kernel declarative answer file if provided (--answer-file)
	if answerFilePath != emptyValue {
		if _, err := SeedKernelFromAnswerFile(projectRoot, answerFilePath, logger); err != nil {
			logging.Fluent(logger).Warn("Failed to seed kernel from answer file").
				WithError(err).
				String("answer_file", answerFilePath).
				Log()
		}
	}

	// Apply portable selective snapshot seed archive (--seed) before agent-onboard host projection.
	if resolvedSeedPath != emptyValue {
		seedPlan, seedErr := applyInitSeedArchive(cmdCtx, projectRoot, resolvedSeedPath, parsedSeedPolicy, logger, out)
		if seedErr != nil {
			return errfmt.Newf("failed to apply seed archive %s", resolvedSeedPath).Wrap(seedErr)
		}
		if seedPlan != nil && len(seedPlan.MissingRefs) > 0 {
			fmt.Fprintf(out, "⚠️  Seed archive has %d unresolved reference(s): %s (run '%s' for details)\n",
				len(seedPlan.MissingRefs), formatBoundedIDList(seedPlan.MissingRefs, 10), paths.CLIUsage("system", "check"))
		}
	}

	// After init, run discovery wizard if requested
	if discover {
		if legacy {
			if err := runLegacyDiscoverWizard(projectRoot, logger); err != nil {
				return err
			}
		} else {
			if err := runInteractiveWizard(projectRoot, logger); err != nil {
				return err
			}
		}
	}

	progress.Step(5, 7, "Configuring MCP server and IDE integrations...")
	// Detect agent hosts BEFORE writing any workspace configs so we only scaffold
	// MCP and directive files for hosts actually present in this environment (#1307).
	detectedHosts := agentonboard.DetectVendors(projectRoot)
	detectedVendorIDs := make([]string, 0, len(detectedHosts))
	for _, h := range detectedHosts {
		detectedVendorIDs = append(detectedVendorIDs, string(h.ID))
	}
	mcpRes, mcpErr := mcp.InstallProjectForVendors(projectRoot, detectedVendorIDs, false, logger)
	configFailures := collectMCPInstallFailures(projectRoot, mcpRes, mcpErr, logger)

	progress.Step(6, 7, "Ensuring maintenance schedulers and agent boot protocol...")
	// After init, ensure maintenance jobs (retention_tolerance, audit_event_aggregation) if requested.
	// Fail loudly when --with-maintenance-jobs is set but jobs cannot be ensured (core-backlog).
	if withMaintenanceJobs {
		result, err := EnsureRetentionJobsInProject(projectRoot, logger, nil)
		if err != nil {
			return errfmt.Newf("%s", paths.RewriteCanonicalCLIInvocations("init --with-maintenance-jobs failed; run 'zqk system ensure-retention-jobs' after fixing the error")).Wrap(err)
		}
		if result != nil && !result.AlreadySatisfied {
			logging.Fluent(logger).Info("Maintenance jobs ensured").
				String("summary", result.Message).
				Log()
		}
		if err := verifyMaintenanceJobsPresent(projectRoot, logger); err != nil {
			return err
		}
	}

	// After init, create onboarding roadmap seed scheduler job if requested (run scheduler to create curriculum)
	if withOnboardingRoadmap {
		if err := EnsureOnboardingRoadmapJobInProject(projectRoot, logger); err != nil {
			logging.Fluent(logger).Warn("Failed to ensure onboarding roadmap job; create manually from scripts/scheduler_jobs/onboarding_roadmap_seed.yaml").
				WithError(err).
				Log()
		}
	}

	// Ensure maintenance retention jobs on init
	if !withMaintenanceJobs {
		if _, err := EnsureRetentionJobsInProject(projectRoot, logger, nil); err != nil {
			logging.Fluent(logger).Warn("Failed to ensure maintenance jobs on init").WithError(err).Log()
		}
	}

	// Automatically run agent onboarding to detect editor/agent environment, prime directives, and sync workspace
	onboardRes, onboardErr := agentonboard.Run(agentonboard.Options{
		ProjectRoot: projectRoot,
		Logger:      logger,
		Seat:        SeedDefaultAgentSeatingPack,
		SessionOK:   true,
	})
	configFailures = append(configFailures, collectAgentOnboardFailures(onboardRes, onboardErr, logger)...)

	// Ensure Git pre-commit hooks are installed
	if err := EnsureGitHooks(projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to ensure git pre-commit hook on init").WithError(err).Log()
	}

	// Ensure daemon role differentiator symlinks (bin/<brand>-sched, bin/<brand>-amb, bin/<brand>-pw, bin/<brand>-overseer, bin/<brand>-mcp-ide-adapter)
	// so developers running standalone binaries get distinguishable process names across process tables and supervisors automatically.
	if err := hostservice.EnsureAllServiceRoleSymlinks(projectRoot); err != nil {
		logging.Fluent(logger).Warn("Failed to ensure service role symlinks on init").WithError(err).Log()
	}

	progress.Step(7, 7, "Configuring overseer-supervised daemon registry...")
	// Seed the overseer daemon registry (and request supervised ambient start only if
	// the project overseer is already active) so init never leaves an unsupervised daemon.
	if err := ensureSupervisedDaemonRegistry(cmd.Context(), projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to configure overseer daemon registry on init").WithError(err).Log()
	}

	// Warm the test dashboard lite projection from storage
	if sp, ferr := openInitStorage(pkgctx.NewSystemContext(), projectRoot); ferr == nil {
		if err := WarmTestDashboard(context.Background(), projectRoot, sp); err != nil {
			logging.Fluent(logger).Warn("Failed to warm test dashboard lite projection on init").WithError(err).Log()
		}
	}

	// Generate the human-facing Getting Started guide
	if err := generateGettingStartedGuide(projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to generate ZQK_GETTING_STARTED.md").WithError(err).Log()
	}

	// Run post-init configuration sync gut check (#2755)
	var gutRootCmd *cobra.Command
	if cmd != nil {
		gutRootCmd = cmd.Root()
	}
	gutCtx := context.Background()
	if cmd != nil && cmd.Context() != nil {
		gutCtx = cmd.Context()
	}
	if gutFindings, gutErr := RunInitGutCheck(gutCtx, projectRoot, gutRootCmd); gutErr != nil {
		logging.Fluent(logger).Warn("Post-init configuration sync gut check failed").WithError(gutErr).Log()
	} else {
		for _, f := range gutFindings {
			if f.Severity == configsync.SeverityError {
				logging.Fluent(logger).Warn("Post-init configuration sync finding").
					String("finding", f.String()).
					Log()
			}
		}
	}

	progress.Done()
	progress.SummaryWithIssues(projectRoot, configFailures)

	if len(configFailures) > 0 {
		joined := strings.Join(configFailures, "\n")
		if agentonboard.LooksLikeSandboxOrEPERM(joined) {
			return errfmt.Errorf("initialization completed with %d host configuration failure(s); kernel is ready — re-run '%s' once the host allows writes to the blocked paths",
				len(configFailures), paths.CLIUsage("system", "agent-onboard"))
		}
		return errfmt.Errorf("initialization completed with %d host configuration failure(s); fix blocked paths and re-run '%s'",
			len(configFailures), paths.CLIUsage("system", "agent-onboard"))
	}

	welcomeMsg := fmt.Sprintf("Welcome to %s; initialization complete", brand.ProductName())
	tutorialNote := fmt.Sprintf("Run '%s system start-here' for the interactive onboarding tutorial", brand.ExecutableName())
	logging.Fluent(logger).Info(welcomeMsg).
		String(initLogFieldProject, projectRoot).
		String(initLogFieldNote, tutorialNote).
		Log()

	return nil
}

// determineProjectRoot determines project root from environment variables or auto-discovery.
// Greenfield init anchors to CWD when neither ZQK_PROJECT_ROOT nor ZQK_TEST_ROOT is set,
// preventing upward directory discovery from walking into parent/HOME .zqk markers.
func determineProjectRoot() string {
	// Check ZQK_PROJECT_ROOT first (explicit override)
	if root := zqkenv.ProjectRoot().Get(); root != emptyValue {
		if _, err := fileutil.Stat(root); err == nil {
			return root
		}
	}

	// Check ZQK_TEST_ROOT (for test scenarios)
	if root := zqkenv.TestRoot().Get(); root != emptyValue {
		if _, err := fileutil.Stat(root); err == nil {
			return root
		}
	}

	// Greenfield init anchors to CWD (handled by caller when empty)
	return ""
}

// greenfield init registers shipped docs via RegisterShippedDocs.
func registerShippedDocsHelper(projectRoot string, logger logging.Logger) error {
	reg, skip, err := docman.RegisterShippedDocs(context.Background(), projectRoot, logger)
	if err != nil {
		return errfmt.Newf("failed to register shipped documentation in kernel graph").Wrap(err)
	}
	if reg > 0 || skip > 0 {
		logging.Fluent(logger).Info("Shipped documentation registered in graph").
			Int("registered", reg).
			Int("skipped", skip).
			Log()
	}
	return nil
}

func seedInitialSystemAndKernelGraph(projectRoot string, noStarter bool, logger logging.Logger) {
	if err := writeSystemAccount(projectRoot); err != nil {
		logging.Fluent(logger).Warn("Failed to create system account").WithError(err).Log()
	}
	if noStarter {
		writeInitialWhatsNextLiteView(projectRoot, false)
		return
	}
	if err := seedStarterKernelGraph(projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to seed starter kernel graph").WithError(err).Log()
	}
}

func collectMCPInstallFailures(projectRoot string, mcpRes *mcp.InstallResult, mcpErr error, logger logging.Logger) []string {
	var failures []string
	if mcpErr != nil {
		logging.Fluent(logger).Warn("Failed to auto-install MCP server configuration").
			WithError(mcpErr).
			Log()
		failures = append(failures, fmt.Sprintf("MCP configuration: %v", mcpErr))
	}
	for _, failed := range mcpRes.FailedTargets() {
		relPath := failed.Path
		if rel, rErr := filepath.Rel(projectRoot, failed.Path); rErr == nil && !strings.HasPrefix(rel, "..") {
			relPath = filepath.ToSlash(rel)
		}
		failures = append(failures, fmt.Sprintf("MCP config %s (%s): %s", relPath, failed.IDE, failed.Detail))
	}
	return failures
}

func collectAgentOnboardFailures(onboardRes *agentonboard.Result, onboardErr error, logger logging.Logger) []string {
	var failures []string
	if onboardErr != nil {
		logging.Fluent(logger).Warn("Automatic agent onboarding pass encountered issues").WithError(onboardErr).Log()
		failures = append(failures, fmt.Sprintf("agent onboarding: %v", onboardErr))
		return failures
	}
	if onboardRes != nil && (onboardRes.Status == agentonboard.ResultBlocked || onboardRes.Status == agentonboard.ResultFailed) {
		for stageName, st := range onboardRes.Stages {
			if st.Status != agentonboard.StageFailed {
				continue
			}
			// Prefer explicit multi-target write_failures detail when present (GH-2989).
			if detailFailures := writeFailureStrings(st.Detail["write_failures"]); len(detailFailures) > 0 {
				for _, f := range detailFailures {
					failures = append(failures, fmt.Sprintf("agent-onboard stage %s: %s", stageName, f))
				}
				continue
			}
			if strings.TrimSpace(st.Error) == "" {
				continue
			}
			// Split joined multi-target errors so the init summary lists every blocked path.
			parts := splitJoinedWriteFailures(st.Error)
			for _, part := range parts {
				failures = append(failures, fmt.Sprintf("agent-onboard stage %s: %s", stageName, part))
			}
		}
		if len(failures) == 0 {
			failures = append(failures, fmt.Sprintf("agent-onboard finished with status %s", onboardRes.Status))
		}
		logging.Fluent(logger).Warn("Automatic agent onboarding pass did not complete cleanly").
			String("status", onboardRes.Status).
			Log()
	}
	return failures
}

func writeFailureStrings(raw any) []string {
	switch v := raw.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func splitJoinedWriteFailures(errText string) []string {
	trimmed := strings.TrimSpace(errText)
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, "; ")
	if len(parts) <= 1 {
		return []string{trimmed}
	}
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{trimmed}
	}
	return out
}

// dirHasEntries reports whether dir exists and contains at least one entry.
// An empty .zqk/process skeleton directory is treated as uninitialized (#2808).
func dirHasEntries(dir string) bool {
	entries, err := fileutil.ReadDir(dir)
	return err == nil && len(entries) > 0
}

// isKernelInitialized reports whether projectRoot already contains an initialized ZQK kernel
// (config/zqk.yaml or non-empty .zqk/process), distinguishing a full kernel from a partial .zqk/
// directory left by pre-init `agent-onboard` or `mcp install` (#2701, #2808).
func isKernelInitialized(projectRoot string) bool {
	if _, err := fileutil.Stat(filepath.Join(projectRoot, paths.ConfigDir, paths.ZqkConfigFileName)); err == nil {
		return true
	}
	if dirHasEntries(datacell.ProcessPrimaryDir(projectRoot)) {
		return true
	}
	return false
}

// checkGreenfieldAlreadyInitialized guards greenfield init against overwriting an existing
// initialized kernel while allowing clean non-destructive resume from a partial .zqk/ directory (#2701, #2808).
func checkGreenfieldAlreadyInitialized(projectRoot string, force bool, logger logging.Logger) error {
	if force {
		return nil
	}
	projectDataDir := filepath.Join(projectRoot, paths.ProjectDataDir)
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	if dirHasEntries(processDir) {
		return errfmt.Errorf("project already initialized (found %s directory). Use --force to overwrite or --legacy for existing project", paths.ProcessDir)
	}
	if _, err := fileutil.Stat(filepath.Join(projectRoot, paths.ConfigDir, paths.ZqkConfigFileName)); err == nil {
		return errfmt.Errorf("project already initialized (found %s directory). Use --force to overwrite or --legacy for existing project", paths.ProjectDataDir)
	}
	if _, err := fileutil.Stat(projectDataDir); err == nil {
		logging.Fluent(logger).Info("Detected partial .zqk directory without an initialized kernel; resuming initialization non-destructively").
			String(initLogFieldDirectory, projectRoot).
			Log()
	}
	return nil
}

// runGreenfieldInit handles greenfield project initialization
func runGreenfieldInit(projectRoot, projectName, template string, force, noStarter bool, logger logging.Logger, progress *initProgress) error {
	projectDataDir := filepath.Join(projectRoot, paths.ProjectDataDir)
	processDir := datacell.ProcessPrimaryDir(projectRoot)

	if err := checkGreenfieldAlreadyInitialized(projectRoot, force, logger); err != nil {
		return err
	}

	progress.Step(1, 7, "Preparing project workspace and directory layout...")
	// Create directory structure
	if err := createProjectDataDir(projectDataDir, force); err != nil {
		return errfmt.Errorf(initErrCreateProjectDataDirFmt, err)
	}

	if err := createProcessDir(processDir, force); err != nil {
		return errfmt.Errorf("failed to create %s directory: %w", paths.ProcessDir, err)
	}

	// Extract bootstrap files (.zqk/specs and .zqk/cli/specs)
	internalDir := filepath.Join(projectRoot, paths.ProcessInternalDir)
	if err := fileutil.MkdirAll(internalDir, paths.DirPerm755); err != nil {
		return errfmt.Errorf("failed to create specs directory: %w", err)
	}

	progress.Step(2, 7, "Extracting bootstrap specs, lifecycles, and documentation...")
	if err := ExtractBootstrapFiles(projectRoot, logger, force); err != nil {
		logging.Fluent(logger).Warn("Failed to extract bootstrap files").
			WithError(err).
			String(initLogFieldNote, "Project may not be fully functional without bootstrap files").
			Log()
		// Don't fail init if bootstrap extraction fails - user can fix manually
	}

	if err := seedBundledSpecsAndDocs(projectRoot, noStarter, logger, progress); err != nil {
		return err
	}

	// Create project YAML SSOT at config/zqk.yaml
	if err := writeProjectConfigFiles(projectDataDir, projectName, template, force); err != nil {
		return errfmt.Errorf(initErrCreateConfigFileFmt, err)
	}

	// Create MCP config in .zqk/mcp/config.yaml with alias_mode: true
	if err := writeMCPConfigFile(projectDataDir, force); err != nil {
		logging.Fluent(logger).Warn("Failed to create MCP config file").WithError(err).Log()
	}

	// Write root isolation and kernel config files
	if err := writeRootIsolationFiles(projectRoot, force, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to write root isolation files").WithError(err).Log()
	}

	// In greenfield mode, initialize git repository if not already present
	gitDir := filepath.Join(projectRoot, ".git")
	if _, err := fileutil.Stat(gitDir); fileutil.IsNotExist(err) {
		cmd := execwrap.Command("git", "init")
		cmd.Dir = projectRoot
		if out, err := cmd.CombinedOutput(); err != nil {
			logging.Fluent(logger).Warn("Failed to initialize git repository on greenfield init").
				WithError(err).
				String("output", string(out)).
				Log()
		} else {
			logging.Fluent(logger).Info("Initialized git repository").Log()
		}
	}

	// Always ensure .gitignore contains canonical ignore patterns
	gitignorePath := filepath.Join(projectRoot, ".gitignore")
	if err := updateGitignore(gitignorePath); err != nil {
		logging.Fluent(logger).Warn("Failed to update .gitignore").
			WithError(err).
			Log()
	}

	logging.Fluent(logger).Info("Greenfield project initialized successfully").
		String(initLogFieldProject, projectName).
		Log()
	return nil
}

// runLegacyInit handles legacy project initialization
func runLegacyInit(projectRoot, projectName, template string, force, noStarter bool, logger logging.Logger, progress *initProgress) error {
	projectDataDir := filepath.Join(projectRoot, paths.ProjectDataDir)
	processDir := datacell.ProcessPrimaryDir(projectRoot)

	progress.Step(1, 7, "Initializing project workspace (legacy drop-in mode)...")

	// Ensure project data directory and all canonical subdirectories exist (non-destructive).
	// Handles both brand-new legacy drop-ins and partial .zqk/ layouts from `init --lite`.
	_, projectDataErr := fileutil.Stat(projectDataDir)
	if err := createProjectDataDir(projectDataDir, false); err != nil {
		return errfmt.Errorf(initErrCreateProjectDataDirFmt, err)
	}
	if fileutil.IsNotExist(projectDataErr) {
		logging.Fluent(logger).Info("Created project data directory structure").Log()
	}

	// Create .zqk/process if it doesn't exist, or add missing directories
	if _, err := fileutil.Stat(processDir); fileutil.IsNotExist(err) {
		if err := createProcessDir(processDir, false); err != nil {
			return errfmt.Errorf("failed to create %s directory: %w", paths.ProcessDir, err)
		}
		logging.Fluent(logger).Info("Created " + paths.ProcessDir + " directory structure").Log()
	} else {
		// Add missing directories without removing existing ones
		if err := addMissingProcessDirectories(processDir); err != nil {
			return errfmt.Newf("failed to add missing directories").Wrap(err)
		}
		logging.Fluent(logger).Info("Added missing directories to existing " + paths.ProcessDir + " structure").Log()
	}

	// Create or update config file in config/zqk.yaml
	canonicalConfig := filepath.Join(projectRoot, paths.ConfigDir, paths.ZqkConfigFileName)
	_, errCanonical := fileutil.Stat(canonicalConfig)
	if fileutil.IsNotExist(errCanonical) {
		if err := writeProjectConfigFiles(projectDataDir, projectName, template, false); err != nil {
			return errfmt.Errorf(initErrCreateConfigFileFmt, err)
		}
	}

	// Create or update MCP config in .zqk/mcp/config.yaml
	mcpConfig := filepath.Join(projectDataDir, paths.MCPDir, paths.MCPConfigFile)
	if _, err := fileutil.Stat(mcpConfig); fileutil.IsNotExist(err) {
		if err := writeMCPConfigFile(projectDataDir, false); err != nil {
			logging.Fluent(logger).Warn("Failed to create MCP config file").WithError(err).Log()
		}
	}

	if fileutil.IsNotExist(errCanonical) {
		logging.Fluent(logger).Info("Created config file").
			Path(filepath.Join(paths.ConfigDir, paths.ZqkConfigFileName)).
			Log()
	} else if force || config.IsLiteProfileForRoot(projectRoot) {
		if err := writeProjectConfigFiles(projectDataDir, projectName, template, true); err != nil {
			return errfmt.Newf("failed to update config file").Wrap(err)
		}
		logging.Fluent(logger).Info("Updated config file").
			Path(filepath.Join(paths.ConfigDir, paths.ZqkConfigFileName)).
			Log()
	} else {
		logging.Fluent(logger).Info("Config file already exists, skipping (use --force to overwrite)").Log()
	}

	// Write missing root isolation and kernel config files non-destructively.
	if err := writeRootIsolationFiles(projectRoot, false, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to write root isolation files").WithError(err).Log()
	}

	progress.Step(2, 7, "Extracting bootstrap specs, lifecycles, and documentation...")

	// Extract bootstrap files when specs are missing, or when specs dir exists but is empty, or when --force.
	internalDir := filepath.Join(projectRoot, paths.ProcessInternalDir)
	objectSpecsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir)
	runBootstrap := force
	if _, err := fileutil.Stat(internalDir); fileutil.IsNotExist(err) {
		runBootstrap = true
	} else if !runBootstrap {
		entries, err := fileutil.ReadDir(objectSpecsDir)
		if err != nil || len(entries) == 0 {
			runBootstrap = true // backfill empty or missing specs
		}
	}
	if runBootstrap {
		if err := fileutil.MkdirAll(internalDir, paths.DirPerm755); err != nil {
			return errfmt.Errorf("failed to create specs directory: %w", err)
		}
		if err := ExtractBootstrapFiles(projectRoot, logger, force); err != nil {
			logging.Fluent(logger).Warn("Failed to extract bootstrap files").
				WithError(err).
				String(initLogFieldNote, "Project may not be fully functional without bootstrap files").
				Log()
		}
	}
	if err := seedBundledSpecsAndDocs(projectRoot, noStarter, logger, progress); err != nil {
		return err
	}

	// Always ensure .gitignore contains canonical ignore patterns
	gitignorePath := filepath.Join(projectRoot, ".gitignore")
	if err := updateGitignore(gitignorePath); err != nil {
		logging.Fluent(logger).Warn("Failed to update .gitignore").
			WithError(err).
			Log()
	}

	logging.Fluent(logger).Info("Legacy project initialized successfully").
		String(initLogFieldProject, projectName).
		Log()
	return nil
}

// runSnapshotInit handles snapshot-based initialization
func runSnapshotInit(projectRoot, projectName, snapshotPath string, merge, wipe, force bool, logger logging.Logger, progress *initProgress) error {
	progress.Step(1, 7, "Preparing project workspace and loading snapshot...")

	// Validate snapshot file exists
	if err := validateSnapshotFile(snapshotPath); err != nil {
		return err
	}

	// Load snapshot objects (compressed or JSON)
	var snapshotObjects []map[string]any
	var err error

	if strings.HasSuffix(snapshotPath, ".csnap") {
		// Load compressed snapshot
		expanded, loadErr := loadCompressedSnapshot(snapshotPath, logger)
		if loadErr != nil {
			return loadErr
		}

		// Find original project root
		originalProjectRoot, findErr := findOriginalProjectRoot(snapshotPath, logger)
		if findErr != nil {
			return findErr
		}

		logging.Fluent(logger).Info("Using original project root for object restoration").
			String("original_project_root", originalProjectRoot).
			Log()

		// Temporarily unset ZQK_TEST_ROOT
		defer unsetTestRoot()()

		logging.Fluent(logger).Info("Reading objects from original project").
			String("original_project_root", originalProjectRoot).
			Int("check_results", len(expanded)).
			Log()

		// Convert check results to objects
		snapshotObjects, err = convertCompressedSnapshotToObjects(expanded, originalProjectRoot, logger)
		if err != nil {
			return err
		}
	} else {
		// Load JSON snapshot
		snapshot, loadErr := LoadCheckSnapshot(snapshotPath)
		if loadErr != nil {
			return errfmt.Newf("failed to load check snapshot").Wrap(loadErr)
		}

		logging.Fluent(logger).Info("Loading objects from original project using file paths in snapshot").
			Int("results", len(snapshot.Results)).
			String("original_project_root", snapshot.Metadata.ProjectRoot).
			Log()

		// Convert check results to objects
		snapshotObjects, err = convertJSONSnapshotToObjects(snapshot, logger)
		if err != nil {
			return err
		}
	}

	// Handle wipe mode
	if err := handleWipeMode(projectRoot, wipe, force, logger); err != nil {
		return err
	}

	// Setup project directories
	if err := setupSnapshotProjectDirectories(projectRoot, force); err != nil {
		return err
	}

	// Always ensure .gitignore contains canonical ignore patterns
	gitignorePath := filepath.Join(projectRoot, ".gitignore")
	if err := updateGitignore(gitignorePath); err != nil {
		logging.Fluent(logger).Warn("Failed to update .gitignore").
			WithError(err).
			Log()
	}

	progress.Step(2, 7, "Extracting bootstrap specs, lifecycles, and documentation...")

	// Extract bootstrap files (snapshot init also needs bootstrap files for validation)
	internalDir := filepath.Join(projectRoot, paths.ProcessInternalDir)
	if _, err := fileutil.Stat(internalDir); fileutil.IsNotExist(err) || force {
		if err := fileutil.MkdirAll(internalDir, paths.DirPerm755); err != nil {
			return errfmt.Errorf("failed to create specs directory: %w", err)
		}

		if err := ExtractBootstrapFiles(projectRoot, logger, force); err != nil {
			logging.Fluent(logger).Warn("Failed to extract bootstrap files").
				WithError(err).
				String(initLogFieldNote, "Project may not be fully functional without bootstrap files").
				Log()
			// Don't fail init if bootstrap extraction fails - user can fix manually
		}
	}

	// Create project config
	projectDataDir := filepath.Join(projectRoot, paths.ProjectDataDir)
	if err := writeProjectConfigFiles(projectDataDir, projectName, "standard", force); err != nil {
		return errfmt.Errorf(initErrCreateConfigFileFmt, err)
	}

	progress.Step(3, 7, "Restoring objects from snapshot into kernel graph...")

	// Restore objects from snapshot
	if err := restoreObjectsFromSnapshot(projectRoot, snapshotObjects, merge, logger); err != nil {
		return errfmt.Newf("failed to restore objects").Wrap(err)
	}

	if _, err := migration.EnsureBundledObjectSpecsMigrated(context.Background(), projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Bundled object_spec migration did not complete after snapshot restore").
			WithError(err).
			Log()
	}

	logging.Fluent(logger).Info("Snapshot initialization completed successfully").
		String(initLogFieldProject, projectName).
		Int("objects_restored", len(snapshotObjects)).
		Log()

	return nil
}

// createAllKindDirectories ensures the process directory and essential base structures exist.
// Object kind directories are created on demand by CAS when objects are written.
func createAllKindDirectories(processDir string) error {
	return createProcessDir(processDir, false)
}

// restoreObjectsFromSnapshot restores objects from snapshot to disk
func restoreObjectsFromSnapshot(projectRoot string, snapshotObjects []map[string]any, merge bool, logger logging.Logger) error {
	// Create storage provider
	ctx := pkgctx.NewSystemContext()
	storageProvider, err := openInitStorage(ctx, projectRoot)
	if err != nil {
		return err
	}

	secCtx := pkgctx.NewSystemSecurityContext()

	restored := 0
	skipped := 0
	errors := 0

	for _, obj := range snapshotObjects {
		// Extract object ID and kind
		objID, ok := obj[objects.FieldKeyID].(string)
		if !ok || objID == emptyValue {
			logging.Fluent(logger).Warn("Skipping object without ID").
				String("object_id", "").
				Log()
			skipped++
			continue
		}

		objKind, ok := obj[objects.FieldKeyKind].(string)
		if !ok || objKind == emptyValue {
			logging.Fluent(logger).Warn("Skipping object without kind").
				ObjectID(objID).
				Log()
			skipped++
			continue
		}

		// Check if object already exists (for merge mode)
		if merge {
			_, err := storageProvider.Read(ctx, secCtx, objID)
			if err == nil {
				logging.Fluent(logger).Debug("Object already exists, skipping (merge mode)").
					ObjectID(objID).
					String(initLogFieldKind, objKind).
					Log()
				skipped++
				continue
			}
		}

		// Create object using storage provider
		// This ensures proper validation, hash registry updates, etc.
		// Note: Create signature is Create(ctx, secCtx, obj) - obj must have id and kind fields
		err := storageProvider.Create(ctx, secCtx, obj)
		if err != nil {
			// Check if it's just "already exists" error (for merge mode)
			if strings.Contains(err.Error(), "already exists") || strings.Contains(err.Error(), "object exists") {
				logging.Fluent(logger).Debug("Object already exists, skipping").
					ObjectID(objID).
					String(initLogFieldKind, objKind).
					Log()
				skipped++
				continue
			}
			logging.Fluent(logger).Warn("Failed to restore object").
				ObjectID(objID).
				String(initLogFieldKind, objKind).
				WithError(err).
				Log()
			errors++
			continue
		}

		restored++
		if restored%100 == 0 {
			logging.Fluent(logger).Info("Restoring objects...").
				Int("restored", restored).
				Log()
		}
	}

	logging.Fluent(logger).Info("Object restoration completed").
		Int("restored", restored).
		Int("skipped", skipped).
		Int("errors", errors).
		Log()

	if errors > 0 {
		return errfmt.Errorf("restoration completed with %d errors", errors)
	}

	return nil
}

// addMissingProcessDirectories adds essential missing directories to existing process directory.
// Object kind directories are created on demand by CAS when objects are written.
func addMissingProcessDirectories(processDir string) error {
	return createProcessDir(processDir, false)
}

type discoveryDraft struct {
	ProjectType         string `json:"project_type"`
	CustomerType        string `json:"customer_type"`
	Domain              string `json:"domain"`
	Vision              string `json:"vision"`
	Mission             string `json:"mission"`
	Stakeholder         string `json:"stakeholder"`
	Expectations        string `json:"expectations"`
	ImportantDate       string `json:"important_date"`
	ImportantDateReason string `json:"important_date_reason"`
}

func readDiscoveryDraft(projectRoot string) *discoveryDraft {
	draft := &discoveryDraft{}
	draftPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, "wizard_draft.json")
	if data, err := fileutil.ReadFile(draftPath); err == nil {
		_ = json.Unmarshal(data, draft)
	}
	return draft
}

func saveDiscoveryDraft(projectRoot string, draft *discoveryDraft) {
	draftPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, "wizard_draft.json")
	_ = fileutil.MkdirAll(filepath.Dir(draftPath), paths.DirPerm755)
	if data, err := json.Marshal(draft); err == nil {
		_ = fileutil.WriteFile(draftPath, data, paths.FilePerm644)
	}
}

func hasDiscoveryDraft(projectRoot string) bool {
	draftPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, "wizard_draft.json")
	if _, err := fileutil.Stat(draftPath); err == nil {
		return true
	}
	return false
}

func clearDiscoveryDraft(projectRoot string) {
	draftPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, "wizard_draft.json")
	_ = fileutil.Remove(draftPath)
}

func promptWizard(reader *bufio.Reader, out *fileutil.File, promptText, defaultVal string) string {
	if defaultVal != "" {
		fmt.Fprintf(out, "%s [%s]: ", promptText, defaultVal)
	} else {
		fmt.Fprintf(out, "%s: ", promptText)
	}
	input, _ := reader.ReadString('\n')
	input = strings.TrimSpace(input)
	if input == "" {
		return defaultVal
	}
	return input
}

// runDiscoverWizard discovers existing object files under .zqk/process and reports counts per kind.
// runInteractiveWizard runs the interactive Project Discovery Wizard.
func runInteractiveWizard(projectRoot string, logger logging.Logger) error {
	reader := bufio.NewReader(os.Stdin)
	out := os.Stdout

	draft := readDiscoveryDraft(projectRoot)

	fmt.Fprintln(out, "\n--- Project Discovery Wizard ---")
	fmt.Fprintln(out, "Let's configure the strategic alignment for this project. (Your progress is auto-saved)")
	fmt.Fprintln(out)

	draft.ProjectType = promptWizard(reader, out, "Project Type (e.g., prototype, new product, enterprise initiative)", draft.ProjectType)
	saveDiscoveryDraft(projectRoot, draft)

	draft.CustomerType = promptWizard(reader, out, "Customer Type (e.g., individual, small team, enterprise)", draft.CustomerType)
	saveDiscoveryDraft(projectRoot, draft)

	draft.Domain = promptWizard(reader, out, "Domain (e.g., Technology, Finance)", draft.Domain)
	saveDiscoveryDraft(projectRoot, draft)

	fmt.Fprintln(out)
	draft.Vision = promptWizard(reader, out, "Vision (What is the desired future state?)", draft.Vision)
	saveDiscoveryDraft(projectRoot, draft)

	draft.Mission = promptWizard(reader, out, "Mission (Why does this project exist?)", draft.Mission)
	saveDiscoveryDraft(projectRoot, draft)

	fmt.Fprintln(out)
	draft.Stakeholder = promptWizard(reader, out, "Primary Stakeholder (e.g., Executive Team, Customers)", draft.Stakeholder)
	saveDiscoveryDraft(projectRoot, draft)

	draft.Expectations = promptWizard(reader, out, "Stakeholder Expectations (comma-separated)", draft.Expectations)
	saveDiscoveryDraft(projectRoot, draft)

	expectationsStr := strings.Split(draft.Expectations, ",")
	for i := range expectationsStr {
		expectationsStr[i] = strings.TrimSpace(expectationsStr[i])
	}

	fmt.Fprintln(out)
	draft.ImportantDate = promptWizard(reader, out, "Important Date (e.g., 2026-12-31)", draft.ImportantDate)
	saveDiscoveryDraft(projectRoot, draft)

	draft.ImportantDateReason = promptWizard(reader, out, "Important Date Reason (e.g., Product Launch)", draft.ImportantDateReason)
	saveDiscoveryDraft(projectRoot, draft)

	// Save the objects (core-backlog: create first-class mission/vision).
	ctx := pkgctx.NewSystemContext()
	sp, err := createSystemStorageProvider(ctx, projectRoot)
	if err != nil {
		return err
	}
	secCtx := pkgctx.NewSystemSecurityContext()
	var createErrs []string
	var missionID, visionID string

	createOrCollect := func(label string, obj map[string]any) string {
		if err := sp.Create(ctx, secCtx, obj); err != nil {
			logging.Fluent(logger).Warn("Failed to create " + label).WithError(err).Log()
			createErrs = append(createErrs, fmt.Sprintf("%s: %v", label, err))
			return emptyValue
		}
		return objects.GetString(obj, objects.FieldKeyID)
	}

	// 1. Mission (required field: mission_statement) — let storage assign ID
	missionTitle := draft.Mission
	if missionTitle == emptyValue {
		missionTitle = "Project mission"
	}
	missionID = createOrCollect("mission", map[string]any{
		objects.FieldKeyKind:             objects.KindMission,
		objects.FieldKeyTitle:            missionTitle,
		objects.FieldKeyMissionStatement: draft.Mission,
		objects.FieldKeyStatus:           objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion:    objects.DefaultSchemaVersion,
	})

	// 2. Vision (required field: narrative)
	visionTitle := draft.Vision
	if visionTitle == emptyValue {
		visionTitle = "Project vision"
	}
	visionObj := map[string]any{
		objects.FieldKeyKind:          objects.KindVision,
		objects.FieldKeyTitle:         visionTitle,
		objects.FieldKeyNarrative:     draft.Vision,
		objects.FieldKeyStatus:        objects.ObjectStatusActive,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	if missionID != emptyValue {
		visionObj[objects.FieldKeyMissionRefs] = []string{missionID}
	}
	visionID = createOrCollect("vision", visionObj)
	_ = visionID

	// 3. Strategic context (aggregates wizard answers)
	createOrCollect("strategic_context", map[string]any{
		objects.FieldKeyKind:        objects.KindStrategicContext,
		objects.FieldKeyTitle:       fmt.Sprintf("Strategic Context for %s", draft.ProjectType),
		objects.FieldKeyContextType: "project_foundation",
		objects.FieldKeyContent:     fmt.Sprintf("Vision: %s\nMission: %s\nDomain: %s\nCustomer Type: %s", draft.Vision, draft.Mission, draft.Domain, draft.CustomerType),
	})

	// 4. Stakeholder profile
	createOrCollect("stakeholder_profile", map[string]any{
		objects.FieldKeyKind:            objects.KindStakeholderProfile,
		objects.FieldKeyTitle:           draft.Stakeholder,
		objects.FieldKeyStakeholderType: "decision_maker",
		objects.FieldKeyExpectations:    expectationsStr,
	})

	// 5. Important date
	createOrCollect("important_date", map[string]any{
		objects.FieldKeyKind:        objects.KindImportantDate,
		objects.FieldKeyTitle:       draft.ImportantDateReason,
		objects.FieldKeyDate:        draft.ImportantDate,
		objects.FieldKeyDateType:    "deadline",
		objects.FieldKeyImportance:  "high",
		objects.FieldKeyImpactScope: "project_wide",
	})

	if len(createErrs) > 0 {
		return errfmt.Errorf("discovery wizard failed to create foundational objects: %s (draft retained at .zqk/cache/wizard_draft.json)", strings.Join(createErrs, "; "))
	}

	clearDiscoveryDraft(projectRoot)

	fmt.Fprintln(out, "\n✓ Discovery complete. Mission, vision, strategic context, stakeholder profile, and important date objects created.")
	return nil
}

// Use with "zqk system init --legacy --discover".
func runLegacyDiscoverWizard(projectRoot string, logger logging.Logger) error {
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	if _, err := fileutil.Stat(processDir); fileutil.IsNotExist(err) {
		logging.Fluent(logger).Info("No "+paths.ProcessDir+" directory found; nothing to discover").
			String(initLogFieldDirectory, projectRoot).
			Log()
		return nil
	}

	kinds := discoverObjectKinds(processDir)
	if len(kinds) == 0 {
		logging.Fluent(logger).Info("Discovery found no object kinds (field registry may not be loaded)").Log()
		return nil
	}

	var total int
	type kindCount struct {
		kind  string
		count int
	}
	var counts []kindCount
	for _, kind := range kinds {
		kindDir := getKindDirectory(projectRoot, kind)
		if kindDir == emptyValue {
			continue
		}
		if _, err := fileutil.Stat(kindDir); fileutil.IsNotExist(err) {
			continue
		}
		var n int
		_ = walkYAMLFiles(kindDir, func(_ string, _ fileutil.FileInfo) error {
			n++
			return nil
		})
		if n > 0 {
			counts = append(counts, kindCount{kind: kind, count: n})
			total += n
		}
	}

	if total == 0 {
		logging.Fluent(logger).Info("Discovery complete: no object files found under "+paths.ProcessDir).
			String(initLogFieldDirectory, processDir).
			Log()
		return nil
	}

	logging.Fluent(logger).Info("Discovery complete: existing objects by kind").
		Total(total).
		KindsWithObjects(len(counts)).
		Log()
	for _, c := range counts {
		logging.Fluent(logger).Info("  "+c.kind+": "+fmt.Sprintf("%d", c.count)+" object(s)").
			String(initLogFieldKind, c.kind).
			Int("count", c.count).
			Log()
	}
	logging.Fluent(logger).Info(paths.RewriteCanonicalCLIInvocations("To register hashes and validate discovered objects, run: zqk system check --auto-fix")).Log()
	return nil
}

func createBaseOntologies(projectRoot string) error {
	baseDir := filepath.Join(projectRoot, paths.ProjectDataDir, "ontologies", "base")
	if err := fileutil.MkdirAll(baseDir, paths.DirPerm755); err != nil {
		return err
	}

	orgContent := []byte(`ontology:
  id: organizational_base
  namespace: domain:organizational:*
  version: "1.0.0"
  description: "Base organizational structure ontology"
  maturity_level: 0

objects:
  - id: organization
    kind: organization
    fields:
      - name: organization_name
        type: string
        semantic_type: identifier
      - name: divisions
        type: list
        item_type: division_ref
  
  - id: division
    kind: division
    fields:
      - name: division_name
        type: string
        semantic_type: identifier
      - name: parent_division_ref
        type: division_ref
      - name: teams
        type: list
        item_type: team_ref
`)

	if err := fileutil.WriteFile(filepath.Join(baseDir, "organizational.yaml"), orgContent, paths.FilePerm644); err != nil {
		return err
	}

	partnerContent := []byte(`ontology:
  id: partnership_base
  namespace: domain:partnership:*
  version: "1.0.0"
  description: "Base partnership structure ontology"

objects:
  - id: partnership
    kind: partnership
    fields:
      - name: partner_organizations
        type: list
        item_type: organization_ref
      - name: partnership_type
        type: enum
        values: [code_owner_feature_builder, joint_development, service_provider]
`)

	if err := fileutil.WriteFile(filepath.Join(baseDir, "partnership.yaml"), partnerContent, paths.FilePerm644); err != nil {
		return err
	}

	return nil
}

func generateGettingStartedGuide(projectRoot string, logger logging.Logger) error {
	path := filepath.Join(projectRoot, "ZQK_GETTING_STARTED.md")
	// Only create if it doesn't already exist (e.g., in a legacy project)
	if _, err := fileutil.Stat(path); err == nil {
		return nil
	}

	exe := brand.ExecutableName()
	prod := brand.ProductName()

	template := fmt.Sprintf(`# Welcome to %s

You have successfully initialized %s Community Edition. This is not another prompt wrapper—it is a local, content-addressed **Knowledge Kernel** that coordinates humans and AI agent mesh with mathematical rigor.

## Core Mental Model: Objects Over Prompt Promiscuity
Most multi-agent setups pass ungrounded context through brittle markdown files ('.cursorrules', 'prompt.txt'), leading to context rot, loop hallucination, and uncontained blast radiuses.

%s anchors all cognition in **typed, cryptographically-hashed kernel objects** stored locally in '.zqk/process':
- **Missions & Goals:** Strategic intent anchored from the top of the hierarchy.
- **Workstreams & Priority Plans:** Isolated lanes of execution with explicit ownership.
- **Requirements & Criteria:** Verifiable acceptance criteria and test cases.
- **Backlog Items (BLIs):** Atomic, shovel-ready work units that agents claim with CAS locks.

## Policies & Invariant Gates
When an agent or tool attempts to mutate state (claiming work, modifying code, or promoting tasks), %s enforces deterministic policies and validation gates. If an agent tries to skip verification or bypass invariants, the kernel fails closed.

## Quickstart: Up and Running in 2 Commands

### 1. Launch the Visual Web Studio
Inspect your workstreams, milestones, and real-time Gantt timeline:
`+"```bash"+`
%s ui -w
`+"```"+`
Open [http://127.0.0.1:8080](http://127.0.0.1:8080) in your browser.

### 2. Paired Onboarding & Autonomous Execution
Start a paired interactive session with your AI assistant:
> *"You are paired with the ZQK Knowledge Kernel. Let's do a paired walkthrough to capture my project intent, objectify it into kernel objects with '%s new <kind>', and test-drive '%s do'."*

Or claim and execute directly from your terminal:
`+"```bash"+`
%s do
`+"```"+`

### 3. In-Process Code Search & Token Conservation (`+"`"+`%s grep`+"`"+`)
Search codebases with trigram indexing, Go AST structural queries, and token budgeting for LLMs:
`+"```bash"+`
%s grep "MaterializedView"
%s grep --ast --kind struct
%s grep "error" -f compact --max-tokens 2000  # compact token-budgeted output (use -f json for structured parsing)
`+"```"+`

---

## AI Agent Seating & MCP Setup (Optional / Advanced)
Your editor was automatically detected and configured during initialization. If you ever switch editors or add a new agent host, run `+"`"+`%s system agent-onboard`+"`"+` to detect and prime rules.

- **Cursor**: Pre-configured! Automatically detects '.agents/AGENTS.md' and '.cursor/mcp.json'. Prompt Cursor Composer: *"You are paired with the ZQK Knowledge Kernel. Let's do a paired walkthrough to capture my project intent, objectify it into kernel objects with '%s new <kind>', and test-drive '%s do'."*
- **Claude Desktop**: Auto-install the MCP server:
  `+"```bash"+`
  %s mcp install
  `+"```"+`
  Restart Claude Desktop; the ZQK tools icon will appear.
- **Claude Code (CLI)**: .mcp.json is already configured. Start 'claude' in the project and approve the '%s' server.
- **Windsurf (Cascade)**: Pre-configured via '.windsurfrules' and 'mcp_config.json'.
- **Cline / Roo Code**: Pre-configured via '.clinerules' and 'cline_mcp_settings.json'.
- **Gemini / Antigravity**: Native workspace directives in '.agents/AGENTS.md'. Direct CLI or MCP via '%s mcp serve'.
- **Hermes / OpenClaw / Headless Swarms**:
  - Direct CLI: Agent runs '%s workflow whats-next' and '%s do <bli-id>' via shell.
  - Loopback TCP Proxy: Expose MCP securely on localhost:
    `+"```bash"+`
    %s mcp proxy --tcp 127.0.0.1:7777
    `+"```"+`

*Need full CLI help? Run `+"`"+`%s --help`+"`"+` or consult docs/INDEX.md.*
`, prod, prod, prod, prod, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe, exe)

	return fileutil.WriteSecureFile(path, []byte(template))
}

// detectLegacyCodebase checks if the projectRoot contains existing project assets
// (source files, manifests, etc.) that indicate an existing codebase rather than
// an empty/greenfield workspace.
func detectLegacyCodebase(projectRoot string) bool {
	if _, err := fileutil.Stat(filepath.Join(projectRoot, paths.ProjectDataDir)); !fileutil.IsNotExist(err) {
		return false
	}
	entries, err := fileutil.ReadDir(projectRoot)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !isIgnoredInitEntry(projectRoot, entry) {
			return true
		}
	}
	return false
}

func isIgnoredInitEntry(projectRoot string, entry fileutil.DirEntry) bool {
	name := entry.Name()
	if name == ".git" || strings.HasPrefix(name, paths.ProjectDataDir) {
		return true
	}
	switch name {
	case ".agent", ".agents", ".ide", ".cursor", ".vscode", ".windsurf", ".cline", ".zed", ".claude", ".codeium", ".roo":
		return true
	case ".clinerules", ".cursorrules", ".windsurfrules", ".iderules", ".mcp.json", ".claude.json":
		return true
	case "ANTIGRAVITY.md", "GEMINI.md", "CLAUDE.md", "OLLAMA.md", "ZQK_GETTING_STARTED.md", ".gitignore", ".gitattributes", ".DS_Store", ".env", ".env.example", ".editorconfig":
		return true
	case "zqk", "zqk-community", "zqk-mcp":
		return true
	// Shipped manuals under docs/ are greenfield seed content, not brownfield source.
	// Greenfield init must register these via RegisterShippedDocs.
	case "docs":
		return true
	}
	// If it's a "bin" directory, check if it only contains zqk binary artifacts (including zgrep and symlinks into zqk*) (#2701).
	if name == "bin" && entry.IsDir() {
		binDir := filepath.Join(projectRoot, "bin")
		binEntries, err := fileutil.ReadDir(binDir)
		if err == nil {
			allZQK := true
			for _, be := range binEntries {
				if !isZQKBinEntry(binDir, be) {
					allZQK = false
					break
				}
			}
			if allZQK {
				return true
			}
		}
	}
	return false
}

func isZQKBinEntry(binDir string, entry fileutil.DirEntry) bool {
	bName := entry.Name()
	if strings.HasPrefix(bName, "zqk") || bName == "zgrep" {
		return true
	}
	if entry.Type()&os.ModeSymlink != 0 {
		if target, err := fileutil.Readlink(filepath.Join(binDir, bName)); err == nil {
			if strings.HasPrefix(filepath.Base(target), "zqk") {
				return true
			}
		}
	}
	return false
}

func seedBundledSpecsAndDocs(projectRoot string, noStarter bool, logger logging.Logger, progress *initProgress) error {
	if _, err := migration.EnsureBundledObjectSpecsMigrated(context.Background(), projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Bundled object_spec migration did not complete").
			WithError(err).
			String("note", paths.RewriteCanonicalCLIInvocations("Run from repo after fixing storage, or use zqk spec list (file fallback)")).
			Log()
	}

	if _, err := vds.EnsureDefaultProfilePack(projectRoot); err != nil {
		logging.Fluent(logger).Warn("Failed to seed default VDS profile pack").WithError(err).Log()
	}

	if err := registerShippedDocsHelper(projectRoot, logger); err != nil {
		return err
	}

	if noStarter {
		progress.Step(3, 7, "Skipping starter onboarding graph (--no-starter)...")
	} else {
		progress.Step(3, 7, "Seeding starter kernel graph (goals, plans, milestones)...")
	}
	seedInitialSystemAndKernelGraph(projectRoot, noStarter, logger)
	return nil
}

// resolveInitSeedPath resolves a --seed snapshot path against CWD or projectRoot and verifies it exists.
func resolveInitSeedPath(projectRoot, rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == emptyValue {
		return "", errfmt.Errorf("seed archive path cannot be empty")
	}
	if filepath.IsAbs(trimmed) {
		if _, err := fileutil.Stat(trimmed); err != nil {
			return "", errfmt.Errorf("seed archive %s does not exist: %w", trimmed, err)
		}
		return trimmed, nil
	}
	if abs, err := filepath.Abs(trimmed); err == nil {
		if _, statErr := fileutil.Stat(abs); statErr == nil {
			return abs, nil
		}
	}
	candidate := filepath.Join(projectRoot, trimmed)
	if _, err := fileutil.Stat(candidate); err != nil {
		return "", errfmt.Errorf("seed archive %s does not exist: %w", trimmed, err)
	}
	return candidate, nil
}

// applyInitSeedArchive expands a portable .csnap archive and merges its objects into projectRoot's CAS.
func applyInitSeedArchive(
	ctx context.Context,
	projectRoot string,
	seedPath string,
	conflictPolicy storage.ConflictPolicy,
	logger logging.Logger,
	out io.Writer,
) (*storage.SelectiveImportPlan, error) {
	_, expanded, err := snapshot.ReadAndExpandSnapshotWithHeader(seedPath)
	if err != nil {
		return nil, errfmt.Newf("read seed snapshot %s", seedPath).Wrap(err)
	}

	provider, err := openInitStorage(pkgctx.NewSystemContext(), projectRoot)
	if err != nil {
		return nil, errfmt.Newf("open storage for seed import").Wrap(err)
	}
	fileStorage := storage.UnwrapToFileObjectStorage(provider)
	if fileStorage == nil {
		return nil, errfmt.Errorf("failed to obtain FileObjectStorage for seed import")
	}

	releaseSkipWait := acquireSkipIndexUpdateWait()
	defer releaseSkipWait()

	plan, stats, _, err := applySelectiveSnapshotToStorage(ctx, projectRoot, fileStorage, expanded, conflictPolicy, nil)
	if err != nil {
		return plan, err
	}

	if logger != nil {
		logging.Fluent(logger).Info("Applied seed archive to initialized kernel").
			String(initLogFieldPath, seedPath).
			Int("written", stats.Written).
			Int("created", len(plan.Created)).
			Int("updated", len(plan.Updated)).
			Int("skipped", len(plan.Skipped)).
			Log()
	}
	if out != nil {
		fmt.Fprintf(out, "✓ Seeded %d object(s) from %s (%d created, %d updated, %d skipped)\n",
			stats.Written, filepath.Base(seedPath), len(plan.Created), len(plan.Updated), len(plan.Skipped))
	}
	return plan, nil
}

// openInitStorage is the single storage-provider seam for init flows (dashboard
// warm-up, snapshot restore, seed import), so they share one construction path.
func openInitStorage(ctx context.Context, projectRoot string) (storage.ObjectStorageProvider, error) {
	factory, err := storage.NewStorageFactory(ctx, projectRoot)
	if err != nil {
		return nil, errfmt.Newf("failed to create storage factory").Wrap(err)
	}
	provider := factory.GetStorage()
	if provider == nil {
		return nil, errfmt.Errorf("storage factory returned no provider for %s", projectRoot)
	}
	return provider, nil
}
