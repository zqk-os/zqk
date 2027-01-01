package system

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/cmd/zqk/ambient"
	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/brand"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	clicontext "github.com/zqk-os/zqk/pkg/cliapp/context"
	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/configsync"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/metricsrecording"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/storage/migration"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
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
	initBulkIndexFlushTimeout               = 30 * time.Second
)

func resolveInitProjectRootAndName(projectName string) (string, string, error) {
	// Determine project root (respect ZQK_TEST_ROOT or ZQK_PROJECT_ROOT)
	projectRoot := determineProjectRoot()
	if projectRoot == emptyValue {
		cwd, err := fileutil.Getwd()
		if err != nil {
			return "", "", errfmt.Newf("failed to get current directory").Wrap(err)
		}
		projectRoot = cwd
	}

	// Use directory name as project name if not provided
	if projectName == emptyValue {
		projectName = filepath.Base(projectRoot)
	}

	// Project roots must never be nested
	if err := paths.ValidateProjectRootNesting(projectRoot); err != nil {
		return "", "", errfmt.Errorf("cannot initialize project: %w", err)
	}
	return projectRoot, projectName, nil
}

func validateInitSeedOptions(projectRoot, snapshotPath, seedPath, seedConflictPolicy string) (string, storage.ConflictPolicy, error) {
	if strings.TrimSpace(seedPath) == emptyValue {
		return "", "", nil
	}
	if strings.TrimSpace(snapshotPath) != emptyValue {
		return "", "", errfmt.Errorf("cannot combine --seed with --from-snapshot")
	}
	parsedSeedPolicy, policyErr := storage.ParseConflictPolicy(seedConflictPolicy)
	if policyErr != nil {
		return "", "", policyErr
	}
	resolvedSeedPath, seedErr := resolveInitSeedPath(projectRoot, seedPath)
	if seedErr != nil {
		return "", "", seedErr
	}
	return resolvedSeedPath, parsedSeedPolicy, nil
}

func resolveInitMode(projectRoot, snapshotPath string, legacy, merge bool, logger logging.Logger) (InitMode, bool) {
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

	switch {
	case snapshotPath != emptyValue:
		return InitModeSnapshot, legacy
	case legacy:
		return InitModeLegacy, legacy
	default:
		return InitModeGreenfield, legacy
	}
}

func stopInitForceServices(projectRoot string, logger logging.Logger) {
	logging.Fluent(logger).Warn("--force specified: stopping active ambient daemon and uninstalling project host service unit before re-initializing").
		String(initLogFieldDirectory, projectRoot).
		Log()
	if err := ambient.StopDaemon(projectRoot); err != nil {
		logging.Fluent(logger).Debug("Ambient daemon stop returned error during forced re-init").WithError(err).Log()
	}
	if err := hostservice.UninstallRoot(projectRoot); err != nil {
		logging.Fluent(logger).Debug("Host service uninstall returned error during forced re-init").WithError(err).Log()
	}
}

func newInitRunProgress(cmd *cobra.Command, noStarter bool) (context.Context, io.Writer, *initProgress) {
	var out io.Writer = os.Stdout
	isInteractive := true
	if cmd != nil {
		out = cmd.OutOrStdout()
		format := cli.GetFormat(cmd)
		if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
			isInteractive = false
		}
	}
	cmdCtx := context.Background()
	if cmd != nil && cmd.Context() != nil {
		cmdCtx = cmd.Context()
	}
	progress := newInitProgress(cmdCtx, out, isInteractive)
	progress.SetNoStarter(noStarter)
	return cmdCtx, out, progress
}

func executeInitByMode(
	mode InitMode,
	projectRoot, projectName, template, snapshotPath, importOntology string,
	force, merge, wipe, discover, simple, advanced, noStarter bool,
	logger logging.Logger,
	progress *initProgress,
) error {
	switch mode {
	case InitModeSnapshot:
		logging.Fluent(logger).Info("Initializing ZQK project from snapshot").
			String(initLogFieldMode, string(mode)).
			String(initLogFieldProject, projectName).
			String(initLogFieldDirectory, projectRoot).
			Log()
		return runSnapshotInit(projectRoot, projectName, snapshotPath, merge, wipe, force, logger, progress)
	case InitModeLegacy:
		logging.Fluent(logger).Info("Initializing ZQK project (legacy mode)").
			String(initLogFieldMode, string(mode)).
			String(initLogFieldProject, projectName).
			String(initLogFieldDirectory, projectRoot).
			Log()
		return runLegacyInit(projectRoot, projectName, template, force, noStarter, logger, progress)
	default:
		return executeGreenfieldInitFlow(projectRoot, projectName, template, importOntology, mode, force, discover, simple, advanced, noStarter, logger, progress)
	}
}

func executeGreenfieldInitFlow(
	projectRoot, projectName, template, importOntology string,
	mode InitMode,
	force, discover, simple, advanced, noStarter bool,
	logger logging.Logger,
	progress *initProgress,
) error {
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
		fmt.Fprintln(out, strutil.GlyphSuccess+" Setting up zqk with default configurations...")
		fmt.Fprintln(out, strutil.GlyphSuccess+" Creating organizational structure...")
	} else if advanced {
		out := os.Stdout
		fmt.Fprintln(out, "Initializing in advanced semantic mode...")
		if importOntology != "" {
			fmt.Fprintf(out, strutil.GlyphSuccess+" Scheduled import for ontology: %s\n", importOntology)
		}
	}

	if err := runGreenfieldInit(projectRoot, projectName, template, force, noStarter, logger, progress); err != nil {
		return err
	}

	// Phase 1 Semantic Bridge: Create base ontology templates
	if baseOntologyErr := createBaseOntologies(projectRoot); baseOntologyErr != nil {
		return errfmt.Newf("failed to create base ontologies").Wrap(baseOntologyErr)
	}
	if simple {
		fmt.Fprintln(os.Stdout, strutil.GlyphSuccess+" Ready to use!")
	}
	return nil
}

func seedInitDefaultPacks(ctx context.Context, projectRoot string, logger logging.Logger) (bool, error) {
	sp, secCtx, err := initSeedingStorage(ctx, projectRoot, "init default packs")
	if err != nil {
		logging.Fluent(logger).Warn("Failed to initialize storage for default packs").WithError(err).Log()
		return false, nil
	}
	defer shutdownSeedingStorage(sp, true)

	totalCreated := 0
	if n, pErr := seedDefaultPolicyPackWithStorage(ctx, projectRoot, sp, secCtx, logger); pErr != nil {
		logging.Fluent(logger).Warn("Failed to seed default policy pack").
			WithError(pErr).
			String(initLogFieldNote, "Run again after fixing storage, or create policies manually from scripts/default_policies").
			Log()
	} else {
		totalCreated += n
	}

	seatingSeeded := false
	if n, sErr := seedDefaultAgentSeatingPackWithStorage(ctx, projectRoot, sp, secCtx, logger); sErr != nil {
		logging.Fluent(logger).Warn("Failed to seed default agent seating pack").
			WithError(sErr).
			String(initLogFieldNote, "Run again after fixing storage, or create personas/skills from scripts/default_personas and scripts/default_agent_skills").
			Log()
	} else {
		seatingSeeded = true
		totalCreated += n
	}

	if n, tErr := seedDefaultPromptTemplatesPackWithStorage(ctx, projectRoot, sp, secCtx, logger); tErr != nil {
		logging.Fluent(logger).Warn("Failed to seed default prompt templates pack").
			WithError(tErr).
			String(initLogFieldNote, "Run again after fixing storage, or create prompt templates from scripts/default_prompt_templates").
			Log()
	} else {
		totalCreated += n
	}

	if totalCreated > 0 {
		if flushErr := caspkg.FlushAllListingIndexesForProjectRootWithTimeout(projectRoot, initBulkIndexFlushTimeout); flushErr != nil {
			return seatingSeeded, errfmt.Newf("flush listing indexes after seeding default packs").Wrap(flushErr)
		}
		if pendingErr := storage.FlushObjectIDCachePending(projectRoot); pendingErr != nil {
			logging.LogSwallowedError(pendingErr)
		}
		storage.FlushPendingAuditEvents(ctx, projectRoot, sp, secCtx)
	}
	return seatingSeeded, nil
}

func runPostInitSeedingAndDiscovery(
	cmdCtx context.Context,
	projectRoot, answerFilePath, resolvedSeedPath string,
	parsedSeedPolicy storage.ConflictPolicy,
	discover, legacy bool,
	logger logging.Logger,
	out io.Writer,
	progress *initProgress,
) (bool, error) {
	progress.Step(4, 7, "Installing default policy packs and agent seating...")
	if err := clicontext.EnsureTestRootBrandSettingsFiles(projectRoot); err != nil {
		logging.Fluent(logger).Warn("Failed to write test-root config (config/zqk-test.yaml); scheduler may fail until it exists").
			WithError(err).
			Log()
	}

	seatingSeeded, err := seedInitDefaultPacks(cmdCtx, projectRoot, logger)
	if err != nil {
		return seatingSeeded, err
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
			return seatingSeeded, errfmt.Newf("failed to apply seed archive %s", resolvedSeedPath).Wrap(seedErr)
		}
		if seedPlan != nil && len(seedPlan.MissingRefs) > 0 {
			fmt.Fprintf(out, strutil.GlyphWarning+"  Seed archive has %d unresolved reference(s): %s (run '%s' for details)\n",
				len(seedPlan.MissingRefs), formatBoundedIDList(seedPlan.MissingRefs, 10), paths.CLIUsage("system", "check"))
		}
	}

	// After init, run discovery wizard if requested
	if discover {
		if legacy {
			return seatingSeeded, runLegacyDiscoverWizard(projectRoot, logger)
		}
		return seatingSeeded, runInteractiveWizard(projectRoot, logger)
	}
	return seatingSeeded, nil
}

func ensurePostInitSchedulerJobs(projectRoot string, withMaintenanceJobs, withOnboardingRoadmap bool, logger logging.Logger) error {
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
	return nil
}

func runPostInitGutCheck(cmd *cobra.Command, projectRoot string, logger logging.Logger) {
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
}

func runPostInitIntegrations(
	cmd *cobra.Command,
	projectRoot string,
	withMaintenanceJobs, withOnboardingRoadmap, seatingSeeded bool,
	logger logging.Logger,
	progress *initProgress,
) ([]string, error) {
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
	if err := ensurePostInitSchedulerJobs(projectRoot, withMaintenanceJobs, withOnboardingRoadmap, logger); err != nil {
		return nil, err
	}
	if flushErr := caspkg.FlushAllListingIndexesForProjectRootWithTimeout(projectRoot, initBulkIndexFlushTimeout); flushErr != nil {
		return nil, errfmt.Newf("flush listing indexes after post-init scheduler seeding").Wrap(flushErr)
	}
	if pendingErr := storage.FlushObjectIDCachePending(projectRoot); pendingErr != nil {
		logging.LogSwallowedError(pendingErr)
	}

	// Automatically run agent onboarding to detect editor/agent environment, prime directives, and sync workspace.
	// Skip re-running SeedDefaultAgentSeatingPack when step 4 already seeded it cleanly.
	onboardRes, onboardErr := agentonboard.Run(agentonboard.Options{
		ProjectRoot: projectRoot,
		Logger:      logger,
		Seat:        SeedDefaultAgentSeatingPack,
		SkipSeat:    seatingSeeded,
		SessionOK:   true,
	})
	configFailures = append(configFailures, collectAgentOnboardFailures(onboardRes, onboardErr, logger)...)

	// Ensure Git pre-commit hooks are installed
	if err := EnsureGitHooks(projectRoot, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to ensure git pre-commit hook on init").WithError(err).Log()
	}

	// Provision ./bin/<brand> and ./bin/<brand>-* symlinks pointing to ~/.zqk/bin (or host OS/arch dir)
	// and repair any stale or mismatched OS/arch symlinks before ensuring service role differentiators.
	if _, err := paths.ProvisionProjectBinSymlinks(projectRoot); err != nil {
		logging.Fluent(logger).Warn("Failed to provision project bin symlinks on init").WithError(err).Log()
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
	runPostInitGutCheck(cmd, projectRoot, logger)
	return configFailures, nil
}

// runInit handles all three init scenarios plus optional discovery wizard, optional maintenance jobs, optional onboarding roadmap job, and optional --seed snapshot seeding.
func runInit(cmd *cobra.Command, projectName, template string, force bool, snapshotPath, answerFilePath string, legacy, merge, wipe, discover, withMaintenanceJobs, withOnboardingRoadmap, simple, advanced bool, importOntology, seedPath, seedConflictPolicy string, noStarter bool) error {
	logger := logging.GetLoggerFromProfile(systemProfileHuman)

	projectRoot, projectName, err := resolveInitProjectRootAndName(projectName)
	if err != nil {
		return err
	}

	// Validate --seed and --on-conflict upfront before mutating workspace files.
	resolvedSeedPath, parsedSeedPolicy, err := validateInitSeedOptions(projectRoot, snapshotPath, seedPath, seedConflictPolicy)
	if err != nil {
		return err
	}

	mode, legacy := resolveInitMode(projectRoot, snapshotPath, legacy, merge, logger)
	if force {
		stopInitForceServices(projectRoot, logger)
	}

	cmdCtx, out, progress := newInitRunProgress(cmd, noStarter)
	defer progress.Done()
	progress.Header(projectName, mode)

	metricsrecording.EnterHotPathNoPersist()
	defer metricsrecording.LeaveHotPathNoPersist()

	releaseSkipWait := storage.AcquireSkipIndexUpdateWait()
	defer releaseSkipWait()

	durabilityBarrier := storage.AcquireInitDurabilityBarrier()
	defer func() {
		logging.LogSwallowedError(durabilityBarrier(context.Background()))
	}()

	if err := executeInitByMode(mode, projectRoot, projectName, template, snapshotPath, importOntology, force, merge, wipe, discover, simple, advanced, noStarter, logger, progress); err != nil {
		return err
	}
	if flushErr := caspkg.FlushAllListingIndexesForProjectRootWithTimeout(projectRoot, initBulkIndexFlushTimeout); flushErr != nil {
		return errfmt.Newf("flush listing indexes after init bootstrap").Wrap(flushErr)
	}

	seatingSeeded, err := runPostInitSeedingAndDiscovery(cmdCtx, projectRoot, answerFilePath, resolvedSeedPath, parsedSeedPolicy, discover, legacy, logger, out, progress)
	if err != nil {
		return err
	}
	if flushErr := caspkg.FlushAllListingIndexesForProjectRootWithTimeout(projectRoot, initBulkIndexFlushTimeout); flushErr != nil {
		return errfmt.Newf("flush listing indexes after post-init seeding").Wrap(flushErr)
	}

	configFailures, err := runPostInitIntegrations(cmd, projectRoot, withMaintenanceJobs, withOnboardingRoadmap, seatingSeeded, logger, progress)
	if err != nil {
		return err
	}
	FlushPendingObjectIDCachePersist()
	if pendingErr := storage.FlushObjectIDCachePending(projectRoot); pendingErr != nil {
		logging.LogSwallowedError(pendingErr)
	}
	if err := commitInitDurability(cmdCtx, projectRoot, durabilityBarrier); err != nil {
		return err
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

func ensureInitGitignore(projectRoot string, logger logging.Logger) {
	gitignorePath := filepath.Join(projectRoot, ".gitignore")
	if err := updateGitignore(gitignorePath); err != nil {
		logging.Fluent(logger).Warn("Failed to update .gitignore").
			WithError(err).
			Log()
	}
}

func extractInitBootstrapDir(projectRoot string, force bool, logger logging.Logger) error {
	internalDir := filepath.Join(projectRoot, paths.ProcessInternalDir)
	if err := fileutil.MkdirAll(internalDir, paths.DirPerm755); err != nil {
		return errfmt.Errorf("failed to create specs directory: %w", err)
	}
	if err := ExtractBootstrapFiles(projectRoot, logger, force); err != nil {
		logging.Fluent(logger).Warn("Failed to extract bootstrap files").
			WithError(err).
			String(initLogFieldNote, "Project may not be fully functional without bootstrap files").
			Log()
	}
	return nil
}

// determineProjectRoot determines project root from environment variables or auto-discovery.
func runGreenfieldInit(projectRoot, projectName, template string, force, noStarter bool, logger logging.Logger, progress *initProgress) error {
	projectDataDir := filepath.Join(projectRoot, paths.ProjectDataDir)
	processDir := datacell.ProcessPrimaryDir(projectRoot)

	force = resumeInterruptedGreenfieldInit(projectRoot, force, logger)
	if err := checkGreenfieldAlreadyInitialized(projectRoot, force, logger); err != nil {
		return err
	}
	if err := markInitIncomplete(projectRoot); err != nil {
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

	// Create project YAML SSOT at config/zqk.yaml early (matching legacy init) so config.Get()
	// resolves directly against projectRoot during bootstrap spec/doc seeding without upward scans.
	if err := writeProjectConfigFiles(projectDataDir, projectName, template, force); err != nil {
		return errfmt.Errorf(initErrCreateConfigFileFmt, err)
	}

	progress.Step(2, 7, "Extracting bootstrap specs, lifecycles, and documentation...")
	if err := extractInitBootstrapDir(projectRoot, force, logger); err != nil {
		return err
	}
	storage.BuildPathAliasCacheForProject(projectRoot)

	if err := seedBundledSpecsAndDocs(projectRoot, noStarter, logger, progress); err != nil {
		return err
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
	ensureInitGitignore(projectRoot, logger)

	logging.Fluent(logger).Info("Greenfield project initialized successfully").
		String(initLogFieldProject, projectName).
		Log()
	return nil
}

func ensureLegacyInitDirectories(projectDataDir, processDir string, logger logging.Logger) error {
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
		return nil
	}
	// Add missing directories without removing existing ones
	if err := addMissingProcessDirectories(processDir); err != nil {
		return errfmt.Newf("failed to add missing directories").Wrap(err)
	}
	logging.Fluent(logger).Info("Added missing directories to existing " + paths.ProcessDir + " structure").Log()
	return nil
}

func syncLegacyInitConfigFiles(projectRoot, projectDataDir, projectName, template string, force bool, logger logging.Logger) error {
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

	switch {
	case fileutil.IsNotExist(errCanonical):
		logging.Fluent(logger).Info("Created config file").
			Path(filepath.Join(paths.ConfigDir, paths.ZqkConfigFileName)).
			Log()
	case force || config.IsLiteProfileForRoot(projectRoot):
		if err := writeProjectConfigFiles(projectDataDir, projectName, template, true); err != nil {
			return errfmt.Newf("failed to update config file").Wrap(err)
		}
		logging.Fluent(logger).Info("Updated config file").
			Path(filepath.Join(paths.ConfigDir, paths.ZqkConfigFileName)).
			Log()
	default:
		logging.Fluent(logger).Info("Config file already exists, skipping (use --force to overwrite)").Log()
	}

	// Write missing root isolation and kernel config files non-destructively.
	if err := writeRootIsolationFiles(projectRoot, false, logger); err != nil {
		logging.Fluent(logger).Warn("Failed to write root isolation files").WithError(err).Log()
	}
	return nil
}

func needsLegacyBootstrapExtraction(projectRoot string, force bool) bool {
	if force {
		return true
	}
	internalDir := filepath.Join(projectRoot, paths.ProcessInternalDir)
	if _, err := fileutil.Stat(internalDir); fileutil.IsNotExist(err) {
		return true
	}
	objectSpecsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir)
	entries, err := fileutil.ReadDir(objectSpecsDir)
	return err != nil || len(entries) == 0
}

// runLegacyInit handles legacy project initialization
func runLegacyInit(projectRoot, projectName, template string, force, noStarter bool, logger logging.Logger, progress *initProgress) error {
	projectDataDir := filepath.Join(projectRoot, paths.ProjectDataDir)
	processDir := datacell.ProcessPrimaryDir(projectRoot)

	progress.Step(1, 7, "Initializing project workspace (legacy drop-in mode)...")

	if err := ensureLegacyInitDirectories(projectDataDir, processDir, logger); err != nil {
		return err
	}
	if err := syncLegacyInitConfigFiles(projectRoot, projectDataDir, projectName, template, force, logger); err != nil {
		return err
	}

	progress.Step(2, 7, "Extracting bootstrap specs, lifecycles, and documentation...")

	// Extract bootstrap files when specs are missing, or when specs dir exists but is empty, or when --force.
	if needsLegacyBootstrapExtraction(projectRoot, force) {
		if err := extractInitBootstrapDir(projectRoot, force, logger); err != nil {
			return err
		}
	}
	storage.BuildPathAliasCacheForProject(projectRoot)
	if err := seedBundledSpecsAndDocs(projectRoot, noStarter, logger, progress); err != nil {
		return err
	}

	// Always ensure .gitignore contains canonical ignore patterns
	ensureInitGitignore(projectRoot, logger)

	logging.Fluent(logger).Info("Legacy project initialized successfully").
		String(initLogFieldProject, projectName).
		Log()
	return nil
}

func loadSnapshotInitObjects(snapshotPath string, logger logging.Logger) ([]map[string]any, error) {
	if strings.HasSuffix(snapshotPath, ".csnap") {
		expanded, loadErr := loadCompressedSnapshot(snapshotPath, logger)
		if loadErr != nil {
			return nil, loadErr
		}
		originalProjectRoot, findErr := findOriginalProjectRoot(snapshotPath, logger)
		if findErr != nil {
			return nil, findErr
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

		return convertCompressedSnapshotToObjects(expanded, originalProjectRoot, logger)
	}

	snapshot, loadErr := LoadCheckSnapshot(snapshotPath)
	if loadErr != nil {
		return nil, errfmt.Newf("failed to load check snapshot").Wrap(loadErr)
	}

	logging.Fluent(logger).Info("Loading objects from original project using file paths in snapshot").
		Int("results", len(snapshot.Results)).
		String("original_project_root", snapshot.Metadata.ProjectRoot).
		Log()

	return convertJSONSnapshotToObjects(snapshot, logger)
}

// runSnapshotInit handles snapshot-based initialization
func runSnapshotInit(projectRoot, projectName, snapshotPath string, merge, wipe, force bool, logger logging.Logger, progress *initProgress) error {
	progress.Step(1, 7, "Preparing project workspace and loading snapshot...")

	// Validate snapshot file exists
	if err := validateSnapshotFile(snapshotPath); err != nil {
		return err
	}

	snapshotObjects, err := loadSnapshotInitObjects(snapshotPath, logger)
	if err != nil {
		return err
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
	ensureInitGitignore(projectRoot, logger)

	progress.Step(2, 7, "Extracting bootstrap specs, lifecycles, and documentation...")

	// Extract bootstrap files (snapshot init also needs bootstrap files for validation)
	internalDir := filepath.Join(projectRoot, paths.ProcessInternalDir)
	if _, err := fileutil.Stat(internalDir); fileutil.IsNotExist(err) || force {
		if err := extractInitBootstrapDir(projectRoot, force, logger); err != nil {
			return err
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
