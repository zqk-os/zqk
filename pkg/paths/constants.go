package paths

import (
	"io/fs"

	"github.com/zqk-os/zqk/pkg/brand"
)

// Project data directory constants.
// These are the default layout; the canonical source for "where are docs/zqk/cache" is project configuration
// (config/zqk.yaml paths.aliases) and the path alias cache built from it. Use paths.ResolvePathFromCacheOrConstant
// or paths.ResolvePath(projectRoot, "prefix:<alias>") when building paths so moving folders only requires editing the configuration.
//
// Usage when cache may be built (prefer so settings can override):
//   paths.ResolvePathFromCacheOrConstant(projectRoot, "cache", filepath.Join(paths.ProjectDataDir, paths.CacheDir))
// Fallback when no project root or cache (e.g. init): filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, ...)

var (
	// ProjectDataDir is the base directory name for project data
	// This is where all project-specific data, configuration, and state is stored
	ProjectDataDir = "." + brand.NamespacePrefix()

	// Metrics directory constants (under project data, not source tree)
	MetricsProfilesDir = ProjectDataDir + "/metrics/profiles"

	// Seed questions directory (under project data); see initialization-seed-questions-v1.0.md
	SeedQuestionsDir = ProjectDataDir + "/seed/questions"

	// CLICommandSpecsDir is the canonical file-authored command DNA directory.
	CLICommandSpecsDir = ProjectDataDir + "/cli/specs"

	// ProjectStateDir is the root directory name for compressed snapshot state (.zqk-state).
	ProjectStateDir = "." + brand.NamespacePrefix() + "-state"

	// AgentPacksDir holds regenerable per-vendor boot packs.
	AgentPacksDir = ProjectDataDir + "/agent_packs"

	// AmbientTelemetryLatestRelFile is the project-relative path to the latest ambient telemetry snapshot.
	AmbientTelemetryLatestRelFile = ProjectDataDir + "/state/ambient/telemetry-latest.json"

	// AmbientTelemetryRelFile is the project-relative path to the ambient telemetry snapshot.
	AmbientTelemetryRelFile = ProjectDataDir + "/state/ambient/telemetry.json"
)

const (
	ConfigYAMLFileName = "config.yaml"
	configYAMLFileName = ConfigYAMLFileName

	// DefaultProjectStateDir is the literal directory name for project state snapshots (".zqk-state").
	DefaultProjectStateDir = ".zqk-state"

	// GitWorktreeMetadataEntry is the file or directory name Git places at the root of a work tree.
	// Tests and teardown use it to avoid stripping or scrubbing a real checkout.
	GitWorktreeMetadataEntry = ".git"

	// StudioNestedWorktreesDir is a repo-root folder some seats use for linked
	// worktrees. That violates POL-AGENT-WORKTREE-ISOLATION-001 (default is
	// $TMPDIR/zqk-worktrees/…). Test discovery must skip it so test discover
	// --package does not double-count the same tests from the nested tree.
	StudioNestedWorktreesDir = ".worktrees"

	// Common subdirectories under ProjectDataDir
	CacheDir = "cache"
	LogsDir  = "logs"
	// ConfigDir is committed product configuration at <project_root>/config/.
	// Do not join with ProjectDataDir for new files — machine/seat lite-files live in AgentRuntimeDir.
	ConfigDir = "config"
	// AgentRuntimeDir is machine/seat lite-files under ProjectDataDir (.zqk/agent-runtime/).
	// Chat channel, idle store, git identity, workspace sync, feature flags, CLI hooks.
	// Not product YAML (that is ConfigDir at project root).
	AgentRuntimeDir = "agent-runtime"

	// Canonical configuration files under ConfigDir ("config") at project root.
	ZqkConfigFileName      = "zqk.yaml"
	ZqkLocalConfigFileName = "zqk-local.yaml"
	ZqkTestConfigFileName  = "zqk-test.yaml"
	ZqkEnvConfigFilePrefix = "zqk-"

	MCPDir = "mcp"
	// WorkshopBinDir holds the workshop stable CLI binary under ProjectDataDir (e.g. .zqk/bin/<exe>-stable).
	WorkshopBinDir = "bin"
	// RepoBinDir is the repository-root bin/ directory (compiled CLI for local ops).
	RepoBinDir = "bin"
	// MeshStateSubdir holds local mesh runtime state under ProjectDataDir/state/ (peer seats, peer-ack awaits).
	MeshStateSubdir = "mesh"
	// SwarmInitSubdir holds swarm-init run artifacts under MeshStateSubdir (date-bucketed).
	SwarmInitSubdir = "swarm_init"
	MetricsDir      = "metrics"
	StateDir        = "state"
	// SessionStateFile is the persisted CLI session id under StateDir.
	SessionStateFile = "session"
	// LivenessSocketFile is the connectionless datagram pulse bus socket under StateDir.
	LivenessSocketFile = "liveness.sock"
	// CredentialsFile is the home-dir session token filename under ProjectDataDir.
	CredentialsFile = "credentials"
	// ProjectIDFile stores the stable init-generated kernel project identifier under ProjectDataDir.
	ProjectIDFile = "project_id"
	// AuthRebindAuditFile stores append-only credential rebind audit records under LogsDir.
	AuthRebindAuditFile   = "auth_rebind_audit.jsonl"
	StreamCurrentSubdir   = "stream_current" // Runtime deltas for stream-backed kinds (no CAS hash); see HIGH_VOLUME_STORAGE_DEPRECATION.md
	CallbackDir           = "callback-logs"
	MigrationSnapshotsDir = "migration-snapshots"
	WalDir                = "wal"
	ProcessSubdir         = "process"
	SpecsSubdir           = "specs"
	SkillsSubdir          = "skills"
	IdesSubdir            = "ides"
	InboxSubdir           = "inbox"
	SchedulerSubdir       = "scheduler"
	StreamsSubdir         = "streams"
	WorktreesSubdir       = "worktrees"
	RunSubdir             = "run"
	DraftsSubdir          = "drafts"
	CleanupSubdir         = "cleanup"
	AgentPacksSubdir      = "agent_packs"

	// Logs subdirs: reports (object-count-report, etc.) live under logs/reports/
	LogsReportsSubdir = "reports"
	// LogsDriftSubdir holds convergence rollup/drift tooling output (default CVS_ORCH_ROLLUP_OUT directory segment).
	// Full path: ProjectDataDir/LogsDir/LogsDriftSubdir — teams may override output via CVS_ORCH_ROLLUP_OUT on orchestrate jobs.
	LogsDriftSubdir = "drift"
	// LLMLogsSubdir holds swarm prompt/response traces under ProjectDataDir/LogsDir.
	LLMLogsSubdir = "llm"
	// Reports index and dashboard snapshot (object-count-report): durable index and latest snapshot for aggregation and dashboards.
	ReportsIndexFile              = "reports_index.json"
	LatestObjectCountSnapshotFile = "latest_object_count_snapshot.json"
	// Metrics subdirs: object_volume time series (from object-count-report) live under metrics/object_volume/
	MetricsObjectVolumeSubdir = "object_volume"
	// Metrics subdirs: stream_volume time series (from high-volume stream kinds like audit_event) live under metrics/stream_volume/
	MetricsStreamVolumeSubdir = "stream_volume"
	// MetricsFilesystemSnapshotSubdir: full-tree file/byte counts by bucket (from object-count-report --include-filesystem-snapshot).
	MetricsFilesystemSnapshotSubdir = "filesystem_snapshot"
	// MetricsCommandMetricsSubdir: day-rolled and timeseries chunks for command execution metrics.
	MetricsCommandMetricsSubdir = "command_metrics"

	// Common file names
	ProjectConfigFile = configYAMLFileName
	FeatureFlagsFile  = "feature_flags.json"
	// CLIHookProfileFile stores built-in CLI hook bindings (enable/disable, optional tray entry). See pkg/clihooks.
	CLIHookProfileFile = "cli_hook_profile.json"
	// AgentIdleStoreFile is the accumulator state file for agent idleness tracking.
	AgentIdleStoreFile = "agent_idle_store.json"
	// IdentityStatusFile is the last-resolved CLI/MCP seat snapshot (ACC, lane, roles).
	// Written by AuthMiddleware / system whoami. Not CAS.
	IdentityStatusFile = "identity_status.json"
	// ObserverTipsFile is the AST observer coach cache under StateDir.
	ObserverTipsFile = "observer_tips.json"
	// LLMUsageLedgerFile is the append-only JSONL ledger of LLM execution token and cost records under StateDir.
	LLMUsageLedgerFile = "llm_usage.jsonl"
	// ModelPricingConfigFile is the optional workspace model pricing configuration under .zqk/config/.
	ModelPricingConfigFile = "model_pricing.yaml"
	// AgentChatChannelConfigFile is lite-file policy for the agent chat channel pilot (steward rules, enable/disable).
	// See pkg/datacell, DATA_CELL_RUNTIME_ORGANISM.md.
	AgentChatChannelConfigFile = "agent_chat_channel.json"
	// AgentChatChannelEventsFile is append-only JSONL for chat-channel events (same directory contract as IDE hook logs).
	AgentChatChannelEventsFile = "agent_chat_channel.jsonl"
	// AgentIdlenessFile is lite-file storage for the agent idle accumulator.
	AgentIdlenessFile = "agent_idleness.json"
	// IdeBridgeControlJSONLFile is append-only control bus for extensions/zqk-ide-bridge (zqk_ide_bridge_v1).
	IdeBridgeControlJSONLFile = "ide_bridge_control.jsonl"
	// IDEHooksLogsSubdir holds IDE hook and chat-channel JSONL logs under .zqk/logs/.
	IDEHooksLogsSubdir = "ide-hooks"
	// DataCellLogsSubdir holds data-cell stewardship JSONL under ProjectDataDir/LogsDir (steward enqueue queue; see pkg/datacell).
	DataCellLogsSubdir = "datacell"
	// StewardEnqueueJSONLFile is the append-only steward enqueue queue drained by data_cell_envelope_tick.
	StewardEnqueueJSONLFile = "steward_enqueue.jsonl"
	// DataCellRuntimeManifestFile is optional JSON declaring protocol_version for the datacell runtime layout. See pkg/datacell, DATA_CELL_RUNTIME_ORGANISM.md.
	DataCellRuntimeManifestFile = "datacell_runtime.json"
	// TrayYAMLFile is the optional tray manifest under ProjectDataDir (merged with embedded defaults). See pkg/tray, pkg/datacell.
	TrayYAMLFile        = "tray.yaml"
	ValidationCacheFile = "validation_cache.json"
	ObjectIDCacheFile   = "object-id-cache.json"
	CommandMetricsFile  = "command_metrics.json"
	// ContextEventsJSONLFile is append-only JSONL for cross-cutting context / criteria / matrix signals (pkg/contextevents).
	ContextEventsJSONLFile = "context_events.jsonl"
	SamplerConfigFile      = "sampler_config.yaml"
	MCPConfigFile          = configYAMLFileName // Under MCPDir
	// PeerSeatsFile is the local mesh seat→transport map under MeshStateSubdir.
	PeerSeatsFile = "peer_seats.json"
	// PeerAckAwaitsFile is the peer-ack await registry under MeshStateSubdir.
	PeerAckAwaitsFile = "peer_ack_awaits.json"
	// WaitsFile is the first-class wait state registry under MeshStateSubdir.
	WaitsFile               = "waits.json"
	BlockingCheckConfigFile = "blocking_check_config.yaml"
	// HighVolumeKindsConfigFile is the canonical list of stream-backed kinds.
	// Located under ProcessInternalConfigsDir. Drives streamStorageEnabledKinds in pkg/storage.
	HighVolumeKindsConfigFile = "high_volume_kinds.yaml"
	KindMappingsConfigFile    = "kind_mappings_config.yaml"
	IdPrefixesConfigFile      = "id_prefixes_config.yaml"
	PathsConfigFile           = "paths_config.yaml"
	NamespacesConfigFile      = "namespaces_config.yaml"
	ScannerConfigFile         = "scanner_config.yaml"
	CommandTimeoutsConfigFile = "command_timeouts.yaml" // Under repo-root ConfigDir
	MCPLogsDir                = "logs"                  // Under MCPDir
	MCPTraceLogPrefix         = "mcp-trace-"
	LogEventsPrefix           = "log-events-"
	ComponentsLogDir          = "components" // Under LogsDir

	// AuditStreamsDir: legacy name; audit_event streams now live under StreamsDir ( .zqk/streams/audit_event/ ). Kept for migration or external reference.
	AuditStreamsDir = "audit_streams"
	// StreamsDir: generic stream storage root for high-volume kinds (e.g. change_journal_entry) under .zqk/streams/
	StreamsDir = "streams"
	// StreamChainTipsSubdir holds per-segment hash-chain tip sidecars under StateDir (.zqk/state/stream_chain_tips/).
	StreamChainTipsSubdir = "stream_chain_tips"
	// StreamChainTipSuffix is the filename suffix for stream hash-chain tip sidecar files.
	StreamChainTipSuffix = ".tip"
	// StreamChainCheckpointsSubdir holds operator-audited hash-chain checkpoint sidecars under StateDir (.zqk/state/stream_chain_checkpoints/).
	StreamChainCheckpointsSubdir = "stream_chain_checkpoints"
	// StreamChainCheckpointSuffix is the filename suffix for stream hash-chain checkpoint sidecar files.
	StreamChainCheckpointSuffix = ".checkpoint.json"
	// ObserverStreamsSubdir holds opt-in redacted hook stream observer logs under .zqk/streams/observer/.
	ObserverStreamsSubdir = "observer"
	// ObserverStreamEventsFile is the append-only redacted JSONL stream file under ObserverStreamsSubdir.
	ObserverStreamEventsFile = "events.jsonl"
	// TestBundlesDir is the subdirectory under ProjectDataDir where test bundles are saved/loaded (definitions)
	TestBundlesDir = "test-bundles"

	// Scheduler-related constants
	SchedulerDir = "scheduler"
	// SchedulerConfigFile is the scheduler configuration file name
	SchedulerConfigFile = configYAMLFileName
	// SchedulerPIDFile is the scheduler PID file name
	SchedulerPIDFile = "scheduler.pid"
	// SchedulerKeepAliveFile is the scheduler keep-alive file name
	SchedulerKeepAliveFile = "scheduler.keepalive"
	// SchedulerDaemonUnhealthyFile is written by external health-check when daemon is down or keep-alive stale.
	// Monitoring can watch for this file; health-check removes it when daemon is healthy.
	SchedulerDaemonUnhealthyFile = "daemon-unhealthy.json"
	// SchedulerNoAutoRestartFile is created by "zqk scheduler stop" so ensure-scheduler-running.sh (cron) does not restart the daemon until the user runs "zqk scheduler start" again.
	SchedulerNoAutoRestartFile = "no-auto-restart"
	// SchedulerTriggersDir is the subdirectory for trigger queue files
	SchedulerTriggersDir = "triggers"
	// SchedulerTriggersQueueFile is the trigger queue file name
	SchedulerTriggersQueueFile = "queue.json"
	// SchedulerLocksDir is the subdirectory for lock files
	SchedulerLocksDir = "locks"
	// SchedulerLogsDir is the subdirectory for job execution logs (legacy name; see SchedulerJobLogsSubdir).
	SchedulerLogsDir = "logs"
	// SchedulerJobLogsSubdir is the subdirectory under ProjectDataDir/LogsDir for per-job logs.
	// Full path: .zqk/logs/scheduler/<job-id>/<job-id>.log (colocated with other runtime logs under .zqk).
	SchedulerJobLogsSubdir = "scheduler"
	// SchedulerCVSSubdir is the convergence-session / CVS log namespace under scheduler logs.
	// Full path: .zqk/logs/scheduler/cvs/ — CVS-wide JSONL (e.g. cvs_measurement_events.jsonl) and a nested test-bundles dir.
	SchedulerCVSSubdir = "cvs"
	// SchedulerTestBundlesSubdir is the legacy subdir under SchedulerCVSSubdir for test-bundle job logs (shared folder).
	// Full path: .zqk/logs/scheduler/cvs/test-bundles/; files: events.jsonl, <job-id>.stdout, bundle-*.log.
	SchedulerTestBundlesSubdir = "test-bundles"
	// SchedulerTestHealthSubdir is the subdir under SchedulerCVSSubdir for the rolling test health timeline.
	// Full path: .zqk/logs/scheduler/cvs/test-health/; file: health.jsonl.
	SchedulerTestHealthSubdir = "test-health"
	// SchedulerChurnRunsSubdir is the subdir for legacy/high-churn one-off job logs (SCH-<unix>-<kind>-<id> pattern).
	// One shared folder avoids hundreds of duplicate per-timestamp directories under .zqk/logs/scheduler/.
	SchedulerChurnRunsSubdir = "churn-runs"

	// Persistent project root (workspace-scoped): .zqk/current_root in the workspace (repo) root.
	// Contains one line: absolute path or path relative to workspace. See PROJECT_ROOT_USE_AND_SCHEDULER_ALIGNMENT.md.
	CurrentRootFile = "current_root"

	// Pre-commit: all state under .zqk/pre-commit/ (category files + single results.json for the hook)
	PreCommitDir         = "pre-commit"
	PreCommitResultsFile = "results.json" // aggregated file read by hook: .zqk/pre-commit/results.json

	// Local CI directory and file constants (under .zqk/ci)
	LocalCIDir            = "ci"
	LocalCIWorkdirName    = "workdir"
	LocalCITreesDir       = "trees"
	LocalCIArchivesDir    = "archives"
	LocalCIArchiveGitDir  = "git"
	LocalCISourceSHAFile  = "SOURCE_SHA"
	LocalCIPromotedAtFile = "PROMOTED_AT"
	LocalCICurrentEnvFile = "CURRENT.env"

	// DraftsDir is under ProjectDataDir: default output for `zqk new` (editable YAML before object create).
	DraftsDir = "drafts"
	// LastDraftPointerFile records the most recently written draft path for implicit `object create` / tooling.
	LastDraftPointerFile = "last-draft.yaml"
	// ObjectDraftsDir holds id-keyed preliminary object YAML (storage draft plane), distinct from DraftsDir templates.
	// Layout: ProjectDataDir/object_drafts/<kind>/<shard>/<id>.yaml — see pkg/storage/object_draft_plane.go.
	ObjectDraftsDir = "object_drafts"

	// Process directory constants (under ProjectDataDir e.g. .zqk/process and .zqk/specs)
	ProcessArchitectureDir = "docs/architecture"
	AccountIndexFile       = ".account.index"
	PersonaIndexFile       = ".persona.index"
	RoleIndexFile          = ".role.index"
)

var (
	ProcessDir                             = ProjectDataDir + "/process"
	ProcessInternalDir                     = ProjectDataDir + "/specs"
	ProcessInternalConfigsDir              = ProjectDataDir + "/specs/configs"
	ProcessInternalAPISpecsDir             = ProjectDataDir + "/specs/api_specs"
	ProcessInternalLifecyclesDir           = ProjectDataDir + "/specs/lifecycles"
	ProcessInternalObjectSpecsDir          = ProjectDataDir + "/specs/objects"
	ProcessInternalPipelineOutcomeKeysFile = ProjectDataDir + "/specs/configs/pipeline_outcome_keys.yaml"
	ProcessInternalTraitsDir               = ProjectDataDir + "/specs/traits"
	ProcessInternalProfileSpecsDir         = ProjectDataDir + "/specs/profile_specs"
	ProcessPoliciesDir                     = ProjectDataDir + "/process/policies"
	ProcessPlanningDir                     = ProjectDataDir + "/process/planning"
	// Audit events are stream-backed (.zqk/state/stream_current/audit_event and .zqk/streams/audit_event).
	// There is no CAS folder under process/audit.
	ProcessAccountsDir       = ProjectDataDir + "/process/accounts"
	ProcessPersonasDir       = ProjectDataDir + "/process/personas"
	ProcessAuthStrategiesDir = ProjectDataDir + "/process/auth_strategies"
	ProcessBacklogDir        = ProjectDataDir + "/process/backlog_items"
	ProcessTestCasesDir      = ProjectDataDir + "/process/test_cases"
	ProcessKeystoreDir       = ProjectDataDir + "/process/keystore"
	ProcessRolesDir          = ProjectDataDir + "/process/roles"
	ProcessMissionsDir       = ProjectDataDir + "/process/missions"
	ProcessVisionsDir        = ProjectDataDir + "/process/visions"
	ProcessGoalsDir          = ProjectDataDir + "/process/goals"
	ProcessWorkstreamsDir    = ProjectDataDir + "/process/workstreams"
	ProcessPriorityPlansDir  = ProjectDataDir + "/process/priority_plans"
	ProcessAgentSkillsDir    = ProjectDataDir + "/process/agent_skills"
)

const (

	// Documentation directory constants
	OnboardingDir = "docs/onboarding"

	// CLI directory constants
	CLIProfilesDir = "pkg/cli/profiles"

	// CLI specs (under project data); used by bootstrap and command builders
	CLISpecsDir         = "cli/specs"
	PathKeyCommandSpecs = "command_specs"
	// System-health and quarantine (under project data)
	SystemHealthDir = "system-health"
	QuarantineDir   = "quarantine" // under SystemHealthDir
	AutofixDir      = "autofix"
	LockDir         = "lock"

	// Standard source directory constants
	DocsDir        = "docs"
	DocsQualityDir = DocsDir + "/quality"
	PkgDir         = "pkg"
	// ConfigPackageDir is the root config package under PkgDir (import …/pkg/config).
	ConfigPackageDir = "config"
	// SpecbuilderDir is the specbuilder tree under PkgDir (import …/pkg/specbuilder/…).
	SpecbuilderDir = "specbuilder"
	// ObjectsPackageDir is the Go package directory under PkgDir (generated field_keys.go, kinds, etc.).
	ObjectsPackageDir = "objects"
	// FieldKeysGoFile is the generated ontology field-key constants source (under PkgDir/ObjectsPackageDir).
	FieldKeysGoFile = "field_keys.go"
	CmdDir          = "cmd"
	InternalDir     = "internal"
	ToolsDir        = "tools"
	ScriptsDir      = "scripts"

	// File extension constants
	YAMLExtension        = ".yaml"
	JSONExtension        = ".json"
	MarkdownExtension    = ".md"
	MarkdownAltExtension = ".markdown"

	// Lock and temporary file suffixes (append to base path for atomic/locked writes)
	LockFileSuffix = ".lock"
	TmpFileSuffix  = ".tmp"

	// Profile constants
	ProfileExtendsNull = "null" // Value used to indicate no parent profile extension

	// Namespace ID constants
	// These define standard namespace identifiers used throughout the project
	//
	// NOTE: namespace IDs are configured dynamically for white-label support.

	// Path reference scheme prefixes: path refs use these to distinguish resolution.
	// Resolve via path alias cache at runtime before resolving any path on the local system.
	//   prefix:<alias>  → project-relative path from cache (e.g. "prefix:docs" → "<project-root>/docs")
	//   abs:<uri>       → absolute or file URI (e.g. "abs:file:///tmp/foo" or "abs:/local/abs/path")
	//   web:<url>       → web URL (e.g. "web:https://example.com/resource")
	PathSchemePrefix = "prefix:"
	PathSchemeAbs    = "abs:"
	PathSchemeWeb    = "web:"
)

// Default POSIX permissions for directories and files created under the project tree.
// Use these instead of raw octal literals so linters and code search stay consistent.
const (
	DirPerm700    fs.FileMode = 0o700 // e.g. .zqk/process/keystore (credential material)
	DirPerm750    fs.FileMode = 0o750 // e.g. scheduler health artifacts (owner + group r-x)
	DirPerm755    fs.FileMode = 0o755
	FilePerm600   fs.FileMode = 0o600
	FilePerm644   fs.FileMode = 0o644
	FilePerm755   fs.FileMode = 0o755 // e.g. executable scripts, binaries, test runners
	FilePerm700   fs.FileMode = 0o700 // e.g. private executable scripts, key material
	SocketPerm666 fs.FileMode = 0o666 // e.g. unix domain socket readable and writable by peer processes
)
