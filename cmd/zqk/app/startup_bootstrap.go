package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/cmd/zqk/object"
	"github.com/zqk-os/zqk/cmd/zqk/system"
	"github.com/zqk-os/zqk/cmd/zqk/utility"
	"github.com/zqk-os/zqk/pkg/brand"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	clicontext "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/maintenance"
	"github.com/zqk-os/zqk/pkg/migration/detector"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/primaryorch"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
	_ "github.com/zqk-os/zqk/pkg/specbuilder/bldr_v2"
	"github.com/zqk-os/zqk/pkg/specbuilder/builders"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	defaultExecutableName = "zqk"
	eagerPrewarmEnvKey    = "ZQK_EAGER_PREWARM"
	maxPrewarmPathTokens  = 3
)

// projectConfigBootstrapYAML matches a subset of config/zqk.yaml read during startup bootstrap for branding.
// Struct tags carry YAML keys so we avoid map index literals that collide with object kind names in drift scans.
type projectConfigBootstrapYAML struct {
	Brand           *brandConfigBootstrapYAML `yaml:"brand,omitempty"`
	ExecutableName  string                    `yaml:"executable_name,omitempty"`
	ProductName     string                    `yaml:"product_name,omitempty"`
	NamespacePrefix string                    `yaml:"namespace_prefix,omitempty"`
}

type brandConfigBootstrapYAML struct {
	ExecutableName  string `yaml:"executable_name,omitempty"`
	ProductName     string `yaml:"product_name,omitempty"`
	NamespacePrefix string `yaml:"namespace_prefix,omitempty"`
}

var (
	appBootstrapOnce                      sync.Once
	bootstrapStorageSynonymLoaderProvider = storage.NewStorageSynonymLoader
)

// EnsureAppBootstrapped initializes CLI branding, version metadata, root help,
// persistent flags, format handlers, spec loader, storage callbacks, and
// lifecycle hooks exactly once per process.
func EnsureAppBootstrapped() {
	appBootstrapOnce.Do(runAppBootstrap)
}

func runAppBootstrap() {
	bootstrapBrandAndVersion()
	applyRootCommandHelp(rootCmd)
	registerRootPersistentFlags(rootCmd)
	initializeRuntimeHandlers()
	registerStorageAndLifecycleHooks()
}

func bootstrapBrandAndVersion() {
	defaultExec := defaultExecutableName
	if len(os.Args) > 0 && os.Args[0] != EmptyValue {
		defaultExec = filepath.Base(os.Args[0])
	}
	projectRoot := cli.ResolveProjectRoot(".")
	execName, productName, namespacePrefix := loadBrandConfigFromProjectRoot(projectRoot, defaultExec)

	if productName != EmptyValue {
		brand.SetProductName(productName)
	}
	brand.SetExecutableName(execName)
	namespacePrefix = brand.ProductNamespacePrefix(namespacePrefix)
	brand.SetNamespacePrefix(namespacePrefix)
	paths.CLICommandName = execName
	paths.SetNamespacePrefix(namespacePrefix)
	rootCmd.Use = execName

	// Resolve version string consistently between `zqk version` and `daemon recycle` (overseer.BuildVersion).
	resolvedVersion := strings.TrimSpace(version)
	if resolvedVersion == EmptyValue || resolvedVersion == "dev" {
		if bv := overseer.BuildVersion(); bv != EmptyValue {
			resolvedVersion = bv
		}
	} else {
		overseer.SetBuildVersion(resolvedVersion)
	}
	if resolvedVersion != EmptyValue {
		version = resolvedVersion
		rootCmd.Version = resolvedVersion
	}

	detector.GetCLIVersion = func() string {
		return version
	}
	rootCmd.SetVersionTemplate(fmt.Sprintf(
		"Executable: %s\nVersion: %s\nBuild datetime: %s\nCommit hash: %s\n",
		brand.ExecutableName(), version, buildDate, gitCommit,
	))
	utility.SetVersionInfo(version, buildDate, gitCommit)
}

func loadBrandConfigFromProjectRoot(projectRoot, defaultExec string) (execName, productName, namespacePrefix string) {
	execName = strings.TrimSpace(defaultExec)
	if execName == EmptyValue {
		execName = defaultExecutableName
	}
	namespacePrefix = strings.ToLower(execName)
	if projectRoot == EmptyValue {
		return execName, productName, namespacePrefix
	}

	for _, configPath := range paths.ProjectYAMLConfigPaths(projectRoot) {
		data, err := fileutil.ReadFile(configPath)
		if err != nil {
			continue
		}
		var cfg projectConfigBootstrapYAML
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			continue
		}
		if b := cfg.Brand; b != nil {
			if b.ExecutableName != EmptyValue {
				execName = b.ExecutableName
			}
			if b.ProductName != EmptyValue {
				productName = b.ProductName
			}
			if b.NamespacePrefix != EmptyValue {
				namespacePrefix = b.NamespacePrefix
			}
		}
		// Also support top-level keys for backward compatibility.
		if cfg.ExecutableName != EmptyValue {
			execName = cfg.ExecutableName
		}
		if cfg.ProductName != EmptyValue {
			productName = cfg.ProductName
		}
		if cfg.NamespacePrefix != EmptyValue {
			namespacePrefix = cfg.NamespacePrefix
		}
	}
	return execName, productName, namespacePrefix
}

func applyRootCommandHelp(cmd *cobra.Command) {
	helpBuilder := clitool.NewHelpBuilder().
		WithShort("ZQK - Zen Quantum Kernel for AI + human hybrid teams").
		WithDescriptionLines(
			"ZQK (Zen Quantum Kernel) is an operating system for AI + human hybrid teams, built on a",
			"distributed knowledge kernel architecture. It standardizes project goals,",
			"documentation, automation, and workflow orchestration so multiple agents can",
			"collaborate safely without losing context.",
		).
		AddSection("Command surfaces",
			// Stranger/community default omits pack ontology shortcuts (pplan / agent orchestrate);
			// studio pack opt-in via ZQK_ENABLE_STUDIO_PACK_TOOLS. TRACK: stranger-cli-surface (open-core)
			"Everyday (orientation): workflow whats-next, object, system, auth.\n"+
				paths.RewriteCanonicalCLIInvocations("Draft objects: zqk object template <kind> (canonical). Use 'zqk new' to mint drafts — see 'zqk new --help'.\n")+
				paths.RewriteCanonicalCLIInvocations("Health: zqk system check (warm cache; repeat runs should be fast). Scheduler + integrations below.\n")+
				"Privileged / developer: keystore (and zqk-admin for admin-only commands); use only when documented for your role.\n"+
				"The zqk-admin binary (cmd/zqk-admin) shares this same command tree and bootstrap as zqk.\n"+
				"See docs/onboarding/COMMUNITY_FIRST_RUN.md and docs/onboarding/AI_AGENT_ONBOARDING.md (CLI command surfaces).",
		).
		AddSection(
			"Documentation (Divio Index)",
			"Tutorials: docs/onboarding/COMMUNITY_FIRST_RUN.md, docs/tutorials/INTERACTIVE_OBJECT_INSPECTION_TUTORIAL.md\n"+
				"How-To: docs/howto/INSPECT_AND_VALIDATE_OBJECTS.md, docs/howto/SCHEDULER_AND_MAINTENANCE.md\n"+
				"Reference: docs/INDEX.md, docs/architecture/INDEX.md\n"+
				"Explanation: docs/explanation/README.md, docs/architecture/README.md",
		).
		WithAutoDiscoverSubcommands(true)
	helpBuilder.ApplyToCommand(cmd)
}

func registerRootPersistentFlags(cmd *cobra.Command) {
	// Add context flag for context profiles (e.g., --context ai-agent).
	cmd.PersistentFlags().String("context", "", "Context profile (ai-agent, human, debug). Profiles set default output format and behavior.")
	// Add format flag as persistent so it's available on all commands.
	cmd.PersistentFlags().StringP("format", "f", "", "Output format (json, yaml, table, json-rpc, stream). If not set, inferred from --context profile.")
	// Add timeout flag as persistent so it's available on all commands.
	cmd.PersistentFlags().Duration("timeout", 0, "Timeout for command execution (0 = auto-calculate based on command type and metrics)")

	// Hidden flag for integration tests to allow targeted teardowns.
	registerHiddenStringFlag(cmd, "test-id", "Test ID to embed in the process name (for integration tests only)")

	// CPU and goroutine profiles for performance/hang analysis (inherited globally by hot-path commands).
	// POL-CODE-015: keep developer instrumentation off Global Flags help.
	registerHiddenStringFlag(cmd, "cpuprofile", "Write CPU profile to file")
	registerHiddenStringFlag(cmd, "cpu-profile", "Write CPU profile to file (alias for --cpuprofile)")
	registerHiddenStringFlag(cmd, "goroutine-profile", "Write goroutine profile to file (for hang/deadlock analysis)")
	registerHiddenStringFlag(cmd, "goroutines-profile", "Write goroutine profile to file (alias for --goroutine-profile)")

	cmd.PersistentPreRunE = rootPersistentPreRunE
	cmd.PersistentPostRunE = rootPersistentPostRunE
}

func registerHiddenStringFlag(cmd *cobra.Command, name, usage string) {
	cmd.PersistentFlags().String(name, "", usage)
	if err := cmd.PersistentFlags().MarkHidden(name); err != nil {
		logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
			Warn("failed to mark persistent flag hidden").
			String("flag", name).
			WithError(err).
			Log()
	}
}

func initializeRuntimeHandlers() {
	// Register table, json, yaml, json-rpc, and stream format handlers.
	cli.InitializeDefaultHandlers()
	// Initialize builder registry on global spec loader for version-aware loading.
	builders.InitializeGlobalSpecLoader()
}

func registerStorageAndLifecycleHooks() {
	cli.OnStorageCreated = handleStorageCreated
	storage.SetCacheOperationHandler(handleCacheOperation)
	storage.SetChangeNotificationHandler(handleChangeNotification)
	lifecycle.RegisterDependencyPropagationWithCoordinator(cli.GetObjectStorageForProjectRoot)
	storage.SetLifecycleHookHandler(handleLifecycleHook)
	clicontext.OnCurrentRootSet = handleCurrentRootSet
}

// ShouldPrewarmGlobals reports whether eager background warming of all object
// specs and field registries should run for the current CLI invocation.
// Short-lived CLI commands keep startup fast by skipping background prewarm;
// long-lived daemon, MCP server, scheduler, observer, CAP-wait, and TUI modes
// (or explicit ZQK_EAGER_PREWARM=1|true) opt in.
func ShouldPrewarmGlobals(args []string, envLookup func(string) string) bool {
	if envLookup != nil {
		switch strings.TrimSpace(strings.ToLower(envLookup(eagerPrewarmEnvKey))) {
		case "1", "true":
			return true
		case "0", "false":
			return false
		}
	}
	if len(args) == 0 {
		return false
	}
	tokens, isHelp := extractCommandPathTokens(args)
	if isHelp || len(tokens) == 0 {
		return false
	}
	switch tokens[0] {
	case "ui", "tui":
		return true
	case "daemon":
		return len(tokens) >= 2 && isLongLivedDaemonSubcommand(tokens[1])
	case "mcp":
		return len(tokens) >= 2 && tokens[1] == "serve"
	case "scheduler":
		return len(tokens) >= 2 && isLongLivedSchedulerSubcommand(tokens[1])
	case "observer":
		return len(tokens) >= 2 && isLongLivedObserverSubcommand(tokens[1])
	case "agent":
		return len(tokens) >= 3 && tokens[1] == "cap" && tokens[2] == "wait"
	default:
		return false
	}
}

func extractCommandPathTokens(args []string) ([]string, bool) {
	tokens := make([]string, 0, maxPrewarmPathTokens)
	skipNext := false
	for _, rawArg := range args {
		arg := strings.TrimSpace(rawArg)
		if arg == EmptyValue {
			continue
		}
		if arg == "-h" || arg == "--help" {
			return nil, true
		}
		if arg == "--" {
			break
		}
		if skipNext {
			skipNext = false
			continue
		}
		if strings.HasPrefix(arg, "-") {
			if !strings.Contains(arg, "=") && isPersistentValueFlag(arg) {
				skipNext = true
			}
			continue
		}
		tokens = append(tokens, strings.ToLower(arg))
		if len(tokens) >= maxPrewarmPathTokens {
			break
		}
	}
	return tokens, false
}

func isPersistentValueFlag(flag string) bool {
	switch flag {
	case "--context", "--format", "-f", "--timeout", "--test-id",
		"--cpuprofile", "--cpu-profile", "--goroutine-profile", "--goroutines-profile":
		return true
	default:
		return false
	}
}

func isLongLivedDaemonSubcommand(sub string) bool {
	switch sub {
	case "start", "run", "overseer", "supervise":
		return true
	default:
		return false
	}
}

func isLongLivedSchedulerSubcommand(sub string) bool {
	switch sub {
	case "start", "daemon", "serve":
		return true
	default:
		return false
	}
}

func isLongLivedObserverSubcommand(sub string) bool {
	switch sub {
	case "start", "watch", "daemon":
		return true
	default:
		return false
	}
}

func handleStorageCreated(provider storage.ObjectStorageProvider) {
	if provider == nil {
		return
	}
	resolver := objects.GetGlobalSynonymResolver()
	if resolver != nil {
		resolver.SetSynonymLoader(bootstrapStorageSynonymLoaderProvider(provider))
		if err := resolver.Initialize(); err != nil {
			logging.Fluent(logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))).
				Debug("synonym resolver warmup skipped").
				WithError(err).
				Log()
		}
	}
	fileStorage, ok := provider.(*storage.FileObjectStorage)
	if !ok || fileStorage == nil {
		return
	}
	if projectRoot := fileStorage.GetProjectRoot(); projectRoot != EmptyValue {
		objects.InitializeKindMapperForProjectRoot(projectRoot)
		if ShouldPrewarmGlobals(os.Args[1:], os.Getenv) {
			objects.PrewarmGlobalsForProjectRoot(projectRoot)
		}
	}
	// Eager-init bucket strategy registry so first Create does not pay (OBJECT_OPERATIONS_PERFORMANCE.md)
	fileStorage.EnsureBucketStrategyRegistryReady(context.Background()) // Background: global eager-init on startup // Background: request-or-shutdown derived
}

func handleCacheOperation(cacheCtx *pkgctx.CacheContext) error {
	projectRoot := cli.ResolveProjectRoot(".")
	var err error
	switch cacheCtx.Operation {
	case pkgctx.CacheOperationUpdate:
		err = system.UpdateObjectIDCache(cacheCtx.NewID, cacheCtx.Kind, cacheCtx.FilePath)
		if err == nil {
			storage.InvalidateListCacheForKind(cacheCtx.Kind)
			storage.ClearObjectIDCachePending(projectRoot, cacheCtx.NewID)
		}
		system.InvalidateValidationCacheForCacheContext(projectRoot, cacheCtx)
		return err
	case pkgctx.CacheOperationInvalidate:
		system.InvalidateObjectIDCache(cacheCtx.OldID)
		storage.InvalidateListCache()
		storage.ClearObjectIDCachePending(projectRoot, cacheCtx.OldID)
		system.InvalidateValidationCacheForCacheContext(projectRoot, cacheCtx)
		return nil
	case pkgctx.CacheOperationInvalidateAndUpdate:
		system.InvalidateObjectIDCache(cacheCtx.OldID)
		storage.ClearObjectIDCachePending(projectRoot, cacheCtx.OldID)
		err = system.UpdateObjectIDCache(cacheCtx.NewID, cacheCtx.Kind, cacheCtx.FilePath)
		if err == nil {
			storage.InvalidateListCacheForKind(cacheCtx.Kind)
			storage.ClearObjectIDCachePending(projectRoot, cacheCtx.NewID)
		}
		system.InvalidateValidationCacheForCacheContext(projectRoot, cacheCtx)
		return err
	default:
		return nil
	}
}

func handleChangeNotification(ctx context.Context, operation, kind, id string, objectData map[string]any) error {
	if operation != storage.OpCreate && operation != storage.OpUpdate && operation != storage.OpDelete {
		return nil
	}
	if filecas.GetSkipIndexUpdateWait() {
		return nil
	}
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == EmptyValue {
		return nil
	}
	AddValidationTrigger(projectRoot, kind, id, operation)

	// Dynamic Callback / Wake Signal for Deadlines
	if deadlineStr := objects.GetString(objectData, objects.FieldKeyDeadline); deadlineStr != EmptyValue && operation != storage.OpDelete {
		goroutinelabels.NewGoroutine("schedule_deadline_wake_signal", "schedule deadline wake signal dynamically via hourglass").
			StartSimple(func() {
				system.ScheduleDeadlineWakeSignal(context.Background(), projectRoot, kind, id, deadlineStr) // Background: async event wake signal outlives request // Background: request-or-shutdown derived
			})
	}

	// Run a narrow TRIGGER/FANOUT cascade so delete operations keep caches
	// (object-id-cache, list cache, validation cache) in sync with storage,
	// including background deletes/compactions that do not pass CacheContext.
	system.CascadeOnObjectChange(ctx, projectRoot, operation, kind, id, zqkenv.SessionID().Get())

	// Shockwave linkage emission on update/create so accumulators update in-memory graphs immediately:
	if (operation == storage.OpUpdate || operation == storage.OpCreate) && projectRoot != EmptyValue && objectData != nil {
		emitReferenceShockwaves(projectRoot, kind, id, objectData)
	}
	return nil
}

func handleLifecycleHook(ctx context.Context, kind, fromState, toState string, objectData map[string]any) error {
	projectRoot := pkgctx.GetLifecycleProjectRoot(ctx)
	if projectRoot == EmptyValue {
		// GH #3510: writers outside a CLI invocation (scheduler verification callbacks) carry no
		// lifecycle project root; without a fallback their transition is never journaled and
		// system check reports a Layer 0 WAL mismatch that blocks every commit.
		projectRoot = cli.ResolveProjectRoot(".")
	}

	// Attentiveness: wake host/project primary orchestrator when a plan-scoped
	// backlog_item enters error (best-effort; never blocks the transition).
	if fromState != toState && projectRoot != EmptyValue {
		primaryorch.MaybeWakeOnPlanBacklogError(ctx, projectRoot, kind, fromState, toState, objectData)
	}

	if id, _ := objectData[objects.FieldKeyID].(string); id != EmptyValue {
		lifecycle.AppendStatusTransition(projectRoot, kind, id, fromState, toState)
		if projectRoot != EmptyValue {
			if p, ok := cli.GetObjectStorageForProjectRoot(projectRoot); ok && p != nil {
				lifecycle.ApplyDependencyRefEvents(ctx, logging.NewEventLogger(ctx), p, projectRoot, kind, id, fromState, toState, objectData)
			}
		}
	}

	propagateLifecycleCompletionEvents(ctx, projectRoot, kind, toState, objectData)
	scheduleTerminalWorktreeCleanup(ctx, projectRoot, kind, toState, objectData)
	dispatchSchedulerLifecycleTrigger(ctx, projectRoot, kind, fromState, toState, objectData)
	return nil
}

func propagateLifecycleCompletionEvents(ctx context.Context, projectRoot, kind, toState string, objectData map[string]any) {
	if projectRoot == EmptyValue {
		return
	}
	switch kind {
	case objects.KindBacklogItem:
		if toState == "complete" {
			emitBacklogCompletionDrains(ctx, projectRoot, objectData)
		}
	case objects.KindCriteria:
		if lifecycle.CriterionStatusMeetsMilestoneGateForMilestone(toState) {
			if critID, _ := objectData[objects.FieldKeyID].(string); critID != EmptyValue {
				lifecycle.TryEmitForMilestonesContainingCriterion(ctx, projectRoot, critID, cli.GetObjectStorageForProjectRoot)
				lifecycle.TryEmitForBacklogItemsContainingCriterion(ctx, projectRoot, critID, cli.GetObjectStorageForProjectRoot)
				lifecycle.TryEmitForRequirementsContainingCriterion(ctx, projectRoot, critID, cli.GetObjectStorageForProjectRoot)
				if toState == "complete" {
					lifecycle.TryEmitForTestCasesContainingCriterion(ctx, projectRoot, critID, cli.GetObjectStorageForProjectRoot)
				}
			}
		}
	case objects.KindTestCase:
		if toState == "complete" {
			for _, reqID := range lifecycle.StringRefsFromAny(objectData[objects.FieldKeyRequirementRefs]) {
				lifecycle.TryEmitAllCriteriaCompleteForRequirement(ctx, projectRoot, reqID, cli.GetObjectStorageForProjectRoot)
			}
		}
	case objects.KindPriorityPlan:
		if toState == "complete" {
			object.RunPriorityPlanCompleteUpdater(ctx, projectRoot)
		}
		if toState == objects.ObjectStatusActive {
			if planID, _ := objectData[objects.FieldKeyID].(string); planID != EmptyValue {
				if p, ok := cli.GetObjectStorageForProjectRoot(projectRoot); ok && p != nil {
					lifecycle.MaybeExecutionLockPlan(ctx, logging.NewEventLogger(ctx), p, projectRoot, planID)
				}
			}
		}
	}
}

func emitBacklogCompletionDrains(ctx context.Context, projectRoot string, objectData map[string]any) {
	if planRef, _ := objectData[objects.FieldKeyPriorityPlanRef].(string); planRef != EmptyValue {
		lifecycle.TryEmitRemainingOpenDrained(ctx, projectRoot, planRef, cli.GetObjectStorageForProjectRoot)
	}
	var milRefs []string
	milRef, _ := objectData[objects.FieldKeyMilestoneRef].(string)
	if milRef != EmptyValue {
		milRefs = append(milRefs, milRef)
	}
	if milRefsRaw, ok := objectData[objects.FieldKeyMilestoneRefs]; ok {
		for _, milID := range lifecycle.StringRefsFromAny(milRefsRaw) {
			if milID != EmptyValue && milID != milRef {
				milRefs = append(milRefs, milID)
			}
		}
	}
	for _, milID := range milRefs {
		lifecycle.TryEmitAllBacklogItemsCompleteForMilestone(ctx, projectRoot, milID, cli.GetObjectStorageForProjectRoot)
		lifecycle.TryEmitRemainingOpenDrained(ctx, projectRoot, milID, cli.GetObjectStorageForProjectRoot)
	}
}

func scheduleTerminalWorktreeCleanup(ctx context.Context, projectRoot, kind, toState string, objectData map[string]any) {
	if (kind != objects.KindAgentTask && kind != objects.KindBacklogItem) || projectRoot == EmptyValue {
		return
	}
	if !objects.GetGlobalStatusChecker().IsTerminal(kind, toState) {
		return
	}
	id, _ := objectData[objects.FieldKeyID].(string)
	if id == EmptyValue {
		return
	}
	goroutinelabels.NewGoroutine("immediate_worktree_cleanup", "clean up worktree and branch for completed/terminal item").
		StartSimple(func() {
			svc := maintenance.NewGitMaintenanceService(projectRoot)
			if cleanupErr := svc.CleanupWorktreeAndBranchForID(ctx, id); cleanupErr != nil {
				logging.LogSwallowedError(cleanupErr)
			}
		})
}

func dispatchSchedulerLifecycleTrigger(ctx context.Context, projectRoot, kind, fromState, toState string, objectData map[string]any) {
	if sched := schedulerpkg.GetGlobalScheduler(); sched != nil {
		if trigErr := sched.TriggerJobByLifecycle(ctx, kind, fromState, toState, objectData); trigErr != nil {
			logging.LogSwallowedError(trigErr)
		}
		return
	}
	if q := schedulerpkg.NewJobTriggerQueue(projectRoot); q != nil {
		if enqueueErr := q.EnqueueLifecycleTrigger(kind, fromState, toState, objectData); enqueueErr != nil {
			logging.LogSwallowedError(enqueueErr)
		}
	}
}

func handleCurrentRootSet(workspaceRoot, newProjectRoot, previousProjectRoot string) {
	// Intentional hop: stamp feed + state so CAP/mutate can see the switch (node sovereignty).
	if hopErr := nodesovereignty.RecordHop(previousProjectRoot, newProjectRoot, "zqk_use", "cli"); hopErr != nil {
		logging.LogSwallowedError(hopErr)
	}
	coord := coordination.GetCoordinator()
	if coord == nil {
		return
	}
	eventCtx := coordination.NewEventContext("current_root_set", coordination.OperationTypeProjectRootChanged, "complete").
		WithChannels(false, false, false, true). // Operational only; no audit/logging from use command
		WithEventData(&coordination.EventData{
			LoggingFields: []coordination.LoggingField{
				{Key: "workspace_root", Value: workspaceRoot},
				{Key: "new_project_root", Value: newProjectRoot},
				{Key: "previous_project_root", Value: previousProjectRoot},
			},
			AuditMetadata: map[string]any{
				"workspace_root":        workspaceRoot,
				"new_project_root":      newProjectRoot,
				"previous_project_root": previousProjectRoot,
			},
		})
	goroutinelabels.NewGoroutine("project_root_changed_emit", "emitting project_root_changed to coordinator").
		StartSimple(func() {
			if emitErr := coord.Emit(pkgctx.NewSystemContext(), eventCtx); emitErr != nil {
				logging.LogSwallowedError(emitErr)
			}
		})
}
