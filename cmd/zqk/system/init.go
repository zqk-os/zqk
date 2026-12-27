package system

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/agentrules"
	"github.com/zqk-os/zqk/pkg/authcred"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/config"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/strutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/vds"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// NewInitCmd creates a new init command
func NewInitCmd() *cobra.Command {
	initCmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemInitCommandBuilder(), &cobra.Command{
		Use: "init",
	})
	configureInitFlags(initCmd)
	cli.RequireSession(initCmd, false)
	cli.RequireStorage(initCmd, false)
	cli.RequireSchedulerCheck(initCmd, false)

	initCmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return dispatchInitCmd(cmd)
	}

	applyInitHelp(initCmd)
	return initCmd
}

func configureInitFlags(initCmd *cobra.Command) {
	initCmd.Flags().Bool("rules-only", false, "Generate only multi-host IDE rules without creating full kernel directory structure")
	initCmd.Flags().Bool("lite", false, "Zero-bloat zgrep-first setup (trigram index, compliance telemetry, IDE rules) without seeding .zqk/process CAS")
	initCmd.Flags().Bool("with-mcp", false, "With --lite, also wire ZQK MCP server configuration for detected IDEs (Cursor, Claude Code, Windsurf, Cline)")
	initCmd.Flags().Bool("with-hooks", false, "With --lite, install non-destructive PreToolUse zgrep compliance hook (.agents/hooks.json) for Day-1 Pilot ROI telemetry")
	if initCmd.Flags().Lookup(cli.FlagDryRun) == nil {
		initCmd.Flags().Bool(cli.FlagDryRun, false, "Preview initialization actions without creating or modifying files")
	}
	if initCmd.Flags().Lookup("seed") == nil {
		initCmd.Flags().String("seed", "", "Seed the initialized kernel from a portable compressed snapshot (.csnap) and run agent-onboard host projection")
	}
	if initCmd.Flags().Lookup("on-conflict") == nil {
		initCmd.Flags().String("on-conflict", string(storage.ConflictPolicyOverwrite), "Conflict policy when applying --seed objects: skip, overwrite, or error")
	}
}

func applyInitHelp(initCmd *cobra.Command) {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Initialize a new ZQK project",
		"Initialize a new ZQK project in the current directory.",
		"",
		"Supports three initialization scenarios:",
		"  1. Greenfield: Brand new project (default)",
		"  2. Legacy: Existing project being brought under ZQK management",
		"  3. Snapshot: Initialize from snapshot data (test scenarios)",
		"",
		"This command creates the necessary directory structure and configuration files",
		"for a new ZQK project. It sets up:",
		"  - .zqk/ directory for configuration and state",
		"  - "+paths.ProcessDir+"/ directory structure for object storage",
		"  - "+paths.DocsQualityDir+"/ default VDS profiles for `"+paths.CLIUsage("workflow", "vds", "evaluate")+"`",
		"  - Initial configuration files",
		"",
		"Init defers per-write fsync barriers while seeding and issues one durability",
		"barrier at the end. If init is interrupted before that barrier, rerun it:",
		paths.ProjectDataDir+"/"+paths.StateDir+"/"+initIncompleteMarkerName+" makes the next greenfield init resume",
		"instead of failing with \"project already initialized\".",
		"",
		"--lite seeds no Knowledge Kernel; kernel commands such as new, object list, and",
		"system check fail with a pointer to '"+paths.CLIUsage("init", "--merge")+"', which expands",
		"the workspace in place.",
	).
		AddExample("Greenfield: Initialize in current directory (Note: 'system init' is an alias)", "%s init").
		AddExample("Clean kernel without starter spine", "%s init --no-starter").
		AddExample("Seed from portable snapshot archive", "%s init --seed house-standards.csnap").
		AddExample("Declarative Seed: Initialize with answer file", "%s init --answer-file seed.yaml").
		AddExample("Legacy: Initialize existing project", "%s init --legacy").
		AddExample("Snapshot: Initialize from snapshot (test scenario)", zqkenv.TestRoot().Name()+"=test-scenarios/my-scenario %s init --from-snapshot snapshot.csnap --wipe").
		AddExample("Snapshot: Merge with existing data", "%s init --from-snapshot snapshot.csnap --merge").
		AddExample("Legacy + discover: Initialize and report existing objects", "%s init --legacy --discover").
		AddExample("Greenfield with maintenance jobs", "%s init --with-maintenance-jobs").
		AddExample("Greenfield with onboarding curriculum", "%s init --with-onboarding-roadmap").
		ExcludeCommonFlags()
	helpBuilder.ApplyToCommand(initCmd)
}

func dispatchInitCmd(cmd *cobra.Command) error {
	if cli.IsDryRun(cmd) {
		return renderInitDryRun(cmd)
	}
	var earlyFlags clipkg.FlagBag
	liteMode := earlyFlags.Bool(cmd, "lite")
	rulesOnly := earlyFlags.Bool(cmd, "rules-only")
	if err := earlyFlags.Err(); err != nil {
		return err
	}
	if liteMode {
		return executeLiteInit(cmd, &earlyFlags)
	}
	if rulesOnly {
		return executeRulesOnlyInit(cmd, &earlyFlags)
	}
	return executeStandardInit(cmd)
}

func resolveInitRootOrCwd() (string, error) {
	root := determineProjectRoot()
	if root != emptyValue {
		return root, nil
	}
	cwd, err := fileutil.Getwd()
	if err != nil {
		return "", errfmt.Newf("failed to get current directory").Wrap(err)
	}
	return cwd, nil
}

func executeLiteInit(cmd *cobra.Command, earlyFlags *clipkg.FlagBag) error {
	forceFlag := earlyFlags.Bool(cmd, "force")
	withMCP := earlyFlags.Bool(cmd, "with-mcp")
	withHooks := earlyFlags.Bool(cmd, "with-hooks")
	if err := earlyFlags.Err(); err != nil {
		return err
	}
	root, err := resolveInitRootOrCwd()
	if err != nil {
		return err
	}
	return runLiteInit(cmd, root, forceFlag, withMCP, withHooks)
}

func executeRulesOnlyInit(cmd *cobra.Command, earlyFlags *clipkg.FlagBag) error {
	force := earlyFlags.Bool(cmd, "force")
	if err := earlyFlags.Err(); err != nil {
		return err
	}
	root, err := cli.ResolveCommandProjectRoot(cmd)
	if err != nil {
		logging.LogSwallowedError(err)
	}
	if root == "" {
		root = paths.FindNearestProjectRoot(".")
	}
	res, err := agentrules.GenerateRules(root, agentrules.RulesGenerateOptions{
		Hosts: []string{"all"},
		Force: force,
	})
	if err != nil {
		return err
	}
	cmd.Printf("Generated multi-host IDE rules in %s\n", root)
	for _, file := range res.Written {
		cmd.Printf("  "+strutil.GlyphSuccess+" Wrote %s\n", file)
	}
	for _, file := range res.Skipped {
		cmd.Printf("  "+strutil.GlyphWarning+" Skipped %s (already exists, use --force to overwrite)\n", file)
	}
	return nil
}

func executeStandardInit(cmd *cobra.Command) error {
	var flags clipkg.FlagBag
	projectName := flags.String(cmd, "project-name")
	template := flags.String(cmd, "template")
	force := flags.Bool(cmd, "force")
	snapshotPath := flags.String(cmd, "from-snapshot")
	answerFilePath := flags.String(cmd, "answer-file")
	legacy := flags.Bool(cmd, "legacy")
	merge := flags.Bool(cmd, "merge")
	wipe := flags.Bool(cmd, "wipe")
	discover := flags.Bool(cmd, "discover")
	withMaintenanceJobs := flags.Bool(cmd, "with-maintenance-jobs")
	withOnboardingRoadmap := flags.Bool(cmd, "with-onboarding-roadmap")
	simple := flags.Bool(cmd, "simple")
	advanced := flags.Bool(cmd, "advanced")
	importOntology := flags.String(cmd, "import-ontology")
	seedPath := flags.String(cmd, "seed")
	seedConflictPolicy := flags.String(cmd, "on-conflict")
	if err := flags.Err(); err != nil {
		return err
	}
	noStarter := resolveInitNoStarter(cmd)
	return runInit(cmd, projectName, template, force, snapshotPath, answerFilePath, legacy, merge, wipe, discover, withMaintenanceJobs, withOnboardingRoadmap, simple, advanced, importOntology, seedPath, seedConflictPolicy, noStarter)
}

func resolveInitNoStarter(cmd *cobra.Command) bool {
	if cmd != nil {
		if noStarter, err := cmd.Flags().GetBool("no-starter"); err == nil && noStarter {
			return true
		}
		if experienced, err := cmd.Flags().GetBool("experienced"); err == nil && experienced {
			return true
		}
	}
	return config.UserInitNoStarterEnabled()
}

// Helper functions are defined here and shared with init_impl.go

func optionalInitStringFlag(cmd *cobra.Command, name string) (string, error) {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return "", nil
	}
	return cmd.Flags().GetString(name)
}

func renderInitDryRun(cmd *cobra.Command) error {
	root, err := resolveInitRootOrCwd()
	if err != nil {
		return err
	}
	if err := paths.ValidateProjectRootNesting(root); err != nil {
		return errfmt.Errorf("cannot initialize project: %w", err)
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "[dry-run] Would initialize ZQK workspace in %s (no files created)\n", root)
	fmt.Fprintf(out, "  • %s/ (configuration, state, and process CAS)\n", paths.ProjectDataDir)
	fmt.Fprintf(out, "  • %s (default VDS spine profile)\n", vds.DefaultSpineProfileRel)
	fmt.Fprintf(out, "  • %s (default VDS customization profile)\n", vds.DefaultCustomizationProfileRel)
	fmt.Fprintf(out, "  • %s (starter VDS chunks for %s)\n", vds.DefaultChunksRel, paths.CLIUsage("workflow", "vds", "evaluate"))
	if resolveInitNoStarter(cmd) {
		fmt.Fprintln(out, "  • Starter spine: skipped (--no-starter / user preference; clean kernel)")
	} else {
		fmt.Fprintln(out, "  • Starter spine: would seed *-STARTER-COMMUNITY-001 onboarding objects")
	}
	seedPath, err := optionalInitStringFlag(cmd, "seed")
	if err != nil {
		return err
	}
	if strings.TrimSpace(seedPath) != emptyValue {
		rawPolicy, err := optionalInitStringFlag(cmd, "on-conflict")
		if err != nil {
			return err
		}
		policy, err := storage.ParseConflictPolicy(rawPolicy)
		if err != nil {
			return err
		}
		resolvedSeed, err := resolveInitSeedPath(root, seedPath)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "  • Seed archive: %s (policy=%s, followed by %s host projection)\n",
			resolvedSeed, policy, paths.CLIUsage("system", "agent-onboard"))
	}
	return nil
}

func createProjectDataDir(projectDataDir string, force bool) error {
	// Create project data directory (typically .zqk)
	if err := fileutil.MkdirAll(projectDataDir, paths.DirPerm755); err != nil {
		return err
	}

	if force {
		// Clean stale runtime socket and PID files on forced init
		runDir := filepath.Join(projectDataDir, paths.RunSubdir)
		if err := fileutil.RemoveAll(runDir); err != nil {
			return errfmt.Newf("clean stale runtime dir %s", runDir).Wrap(err)
		}
	}

	// Create subdirectories: canonical .zqk layout (logs, metrics, cache, scheduler, wal) with clear separation.
	subdirs := []string{
		filepath.Join(projectDataDir, paths.CacheDir),
		filepath.Join(projectDataDir, paths.StateDir),
		filepath.Join(projectDataDir, paths.LogsDir),
		filepath.Join(projectDataDir, paths.LogsDir, paths.LogsReportsSubdir),
		filepath.Join(projectDataDir, paths.MetricsDir),
		filepath.Join(projectDataDir, paths.SchedulerDir),
		filepath.Join(projectDataDir, paths.WalDir),
	}

	return createDirectoryWithSubdirs(projectDataDir, subdirs)
}

func createDirectoryWithSubdirs(baseDir string, subdirs []string) error {
	if err := fileutil.MkdirAll(baseDir, paths.DirPerm755); err != nil {
		return err
	}
	for _, dir := range subdirs {
		if err := fileutil.MkdirAll(dir, paths.DirPerm755); err != nil {
			return err
		}
	}
	return nil
}

func createProcessDir(processDir string, _ bool) error {
	// Seed essential directories for baseline workspace initialization
	subdirs := []string{
		filepath.Join(processDir, "backlog_items"),
		filepath.Join(processDir, "policies"),
	}

	return createDirectoryWithSubdirs(processDir, subdirs)
}

// writeProjectConfigFiles writes project YAML to config/zqk.yaml (SSOT).
func writeProjectConfigFiles(projectDataDir, projectName, template string, force bool) error {
	projectRoot := filepath.Dir(projectDataDir)
	canonicalPath := filepath.Join(projectRoot, paths.ConfigDir, paths.ZqkConfigFileName)
	if _, err := fileutil.Stat(canonicalPath); err == nil && !force {
		return errfmt.Errorf("config file already exists: %s (use --force to overwrite)", canonicalPath)
	}
	content := buildProjectConfigContent(projectName, template)
	if err := fileutil.MkdirAll(filepath.Dir(canonicalPath), paths.DirPerm755); err != nil {
		return err
	}
	return fileutil.WriteStandardFile(canonicalPath, []byte(content))
}

// writeMCPConfigFile writes a default MCP configuration to .zqk/mcp/config.yaml
// This enables alias mode by default to prevent MCP clients from choking on 1000+ tools
func writeMCPConfigFile(projectDataDir string, force bool) error {
	mcpDir := filepath.Join(projectDataDir, paths.MCPDir)
	if err := fileutil.MkdirAll(mcpDir, paths.DirPerm755); err != nil {
		return err
	}

	configPath := filepath.Join(mcpDir, paths.MCPConfigFile)
	if _, err := fileutil.Stat(configPath); err == nil && !force {
		return nil // Don't overwrite existing
	}

	// G6a: alias_mode + register_cli_tools=false exposes built-in product tools
	// (object_*, system_*, workflow helpers) without flooding IDE with CLI leaves.
	// idle_timeout defaults to "0" (disabled) so stdio MCP sessions stay alive until
	// stdin EOF or explicit shutdown rather than tripping premature idle exits.
	content := `# Generated by system init
mcp_server:
  # Idle timeout before graceful server shutdown (Go duration, e.g. "30m", "1h").
  # Default "0" disables idle eviction so stdio MCP clients stay connected until
  # stdin EOF or explicit shutdown (recommended for deferred tool schemas).
  idle_timeout: "0"
  # Built-in product tools only (INCLUDE surface). CLI leaf discovery stays off.
  register_cli_tools: false
  tools:
    # Hide full CLI command tree; expose built-in/alias tools (object/system/workflow).
    # Prevents IDEs like IDE from failing due to oversized tool catalogs.
    alias_mode: true
`
	return fileutil.WriteFile(configPath, []byte(content), paths.FilePerm644)
}

func writeSystemAccount(projectRoot string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	accID := pkgctx.SystemAccountID
	content := fmt.Sprintf(`id: %s
kind: account
schema_version: 2.0.0
namespace_id: zqk:kernel
title: System Account
username: system
status: active
created_by: %s
updated_by: %s
created_at: %s
updated_at: %s
`, accID, accID, accID, now, now)
	accountsDir := filepath.Join(projectRoot, paths.ProcessDir, "accounts")
	if err := fileutil.MkdirAll(accountsDir, paths.DirPerm755); err != nil {
		return err
	}
	cas := storage.OpenContentAddressableStorage(accountsDir, objects.KindAccount)

	// Clean up and migrate legacy unindexed files (system.yaml or {id}.yaml) if present.
	legacyNames := []string{"system.yaml", accID + ".yaml"}
	for _, legName := range legacyNames {
		legPath := filepath.Join(accountsDir, legName)
		if data, err := fileutil.ReadFile(legPath); err == nil {
			// Keep the legacy file when migration into CAS fails so no account data is lost.
			if createErr := cas.Create(accID, data); createErr != nil {
				continue
			}
			if rmErr := fileutil.Remove(legPath); rmErr != nil {
				return errfmt.Newf("remove migrated legacy account file %s", legPath).Wrap(rmErr)
			}
		}
	}

	if hash, err := cas.GetIndex().GetHash(accID); err == nil && hash != "" {
		return ensureProjectSignedCredential(projectRoot, accID)
	}
	if err := cas.Create(accID, []byte(content)); err != nil {
		return err
	}
	return ensureProjectSignedCredential(projectRoot, accID)
}

// ensureProjectSignedCredential writes a signed project-local credential envelope when the
// credentials file is absent, unsigned (e.g. legacy v0.11.11 bare ACC-* token), or fails
// verification for projectRoot (#2699). Existing valid signed envelopes are preserved.
func ensureProjectSignedCredential(projectRoot, accID string) error {
	credPath := paths.CredentialsPath(projectRoot)
	if !authcred.NeedsSignedCredentialUpgrade(credPath, projectRoot) {
		return nil
	}
	if err := authcred.WriteSignedCredential(credPath, projectRoot, accID, 0); err != nil {
		return errfmt.Newf("write signed project credential %s", credPath).Wrap(err)
	}
	return nil
}

func buildProjectConfigContent(projectName, template string) string {
	cliCmd := paths.CLICommandName
	if cliCmd == emptyValue {
		cliCmd = paths.CLICommandNameDefault
	}
	return fmt.Sprintf(`# Generated by %s system init. Committed defaults.
# Override in config/zqk-local.yaml (do not copy from another kernel).
# This file is the project YAML SSOT. Machine lite-files live in .zqk/agent-runtime/.
brand:
  executable_name: %s
  product_name: ZQK
system:
  storage_mode: "file"
  stream_storage_enabled: true
kernel_state:
  project_root: ""

project:
  name: %s
  template: %s

storage:
  backend: file
  data_dir: %s

logging:
  profile: human
  level: info
  error_log_output: combined

cache:
  enabled: true
  ttl_seconds: 3600

# Fail-fast validation budgets. Healthy objects finish in ms; multi-second
# kind_overrides hide lock contention. Prefer fixing stalls over raising budgets.
validation:
  per_object_timeout:
    default_seconds: 5
    kind_overrides: {}
  stuck_timeout_seconds: 30

# Disk maintenance (%[1]s system disk-maintenance). Acts only below the first
# free_below; lower free space selects a stricter level.
maintenance:
  disk:
    enabled: true
    log_path: .zqk/logs/disk-maintenance.jsonl
    levels:
      - free_below: 20GiB
        cache_max_age: 5d
        scratch_max_age: 24h
      - free_below: 10GiB
        cache_max_age: 48h
        scratch_max_age: 6h
      - free_below: 5GiB
        cache_max_age: 12h
        scratch_max_age: 2h
    go_build_cache: {enabled: true, dir: ""}
    golangci_lint_cache: {enabled: true, dir: ""}
    scratch:
      enabled: true
      roots: []
      patterns: ["go-build*", "Test*[0-9]", "zqk-test-*"]
    worktrees: {enabled: true, base_ref: ""}
`, cliCmd, cliCmd, projectName, template, paths.ProcessDir)
}

var defaultRequiredGitignorePatterns = []string{
	paths.ProjectDataDir + "/cache/",
	paths.ProjectDataDir + "/state/",
	paths.ProjectDataDir + "/logs/",
	paths.ProjectDataDir + "/scheduler/",
	paths.ProjectDataDir + "/wal/",
	paths.ProjectDataDir + "/metrics/",
	paths.ProjectDataDir + "/credentials",
	paths.ProjectDataDir + "/keystore/",
	paths.ProjectDataDir + "/mcp/logs/",
	paths.ProjectDataDir + "/mcp/daemon.token",
	paths.ProjectDataDir + "/mcp/daemon-*.pid",
	paths.ProjectDataDir + "/mcp/*.pid",
	paths.ProjectDataDir + "/daemon_crash.log",
	paths.ProjectDataDir + "/streams/",
	paths.ProjectDataDir + "/tmp/",
	paths.ProjectDataDir + "/lock/",
	paths.ProjectDataDir + "/sessions/",
	paths.ProjectDataDir + "/agent-runtime/*",
	"!" + paths.ProjectDataDir + "/agent-runtime/*.example",
	"__pycache__/",
	"*.pyc",
	"*.pyo",
	"*.lock",
	paths.ProjectDataDir + "/worktrees/",
	paths.ProjectDataDir + "/**/*.lock",
	paths.ProjectDataDir + "/system-state/cas-indices/",
	paths.ProjectDataDir + "/system-state/snapshots/",
	"!" + paths.ProjectDataDir + "/system-state/README.md",
	paths.ConfigDir + "/zqk-local.yaml",
	// Generated CLI binary and role symlinks installed under bin/ (#3121).
	// Keep these specific so unrelated project scripts in bin/ stay trackable.
	"/bin/zqk",
	"/bin/zgrep",
	"/bin/zqk-*",
}

func updateGitignore(gitignorePath string) error {
	// Read existing .gitignore
	content, err := fileutil.ReadFile(gitignorePath)
	if err != nil && !fileutil.IsNotExist(err) {
		return err
	}

	gitignoreContent := string(content)
	lines := strings.Split(gitignoreContent, "\n")
	existing := make(map[string]bool, len(lines))
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if trimmed != "" {
			existing[trimmed] = true
			existing[strings.TrimPrefix(trimmed, "/")] = true
		}
	}

	var missing []string
	for _, pat := range defaultRequiredGitignorePatterns {
		cleanPat := strings.TrimPrefix(pat, "/")
		if !existing[pat] && !existing[cleanPat] && !existing["/"+cleanPat] {
			missing = append(missing, pat)
		}
	}

	if len(missing) == 0 {
		return nil
	}

	if gitignoreContent != emptyValue && !endsWithNewline(gitignoreContent) {
		gitignoreContent += "\n"
	}
	gitignoreContent += "\n# ZQK Runtime & Ephemeral Data\n"
	for _, m := range missing {
		gitignoreContent += m + "\n"
	}

	return fileutil.WriteStandardFile(gitignorePath, []byte(gitignoreContent))
}

func endsWithNewline(s string) bool {
	return s != emptyValue && s[len(s)-1] == '\n'
}
