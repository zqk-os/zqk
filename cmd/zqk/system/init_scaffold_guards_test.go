package system

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/diskmaint"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestWriteProjectConfigFiles_SeedsDiskMaintenanceDefaultsAndRefusesOverwrite(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, paths.ProjectDataDir)
	cfgPath := filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)

	require.NoError(t, writeProjectConfigFiles(dataDir, "demo", "default", false))
	data, err := fileutil.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "%!", "config template must not leak fmt verbs")
	assert.Contains(t, string(data), "system disk-maintenance")

	cfg, err := diskmaint.LoadConfig(root)
	require.NoError(t, err, "generated maintenance.disk section must parse")
	want := diskmaint.DefaultConfig()
	assert.Equal(t, want.Levels, cfg.Levels, "generated levels must match the built-in escalation defaults")
	assert.Equal(t, want.Scratch.Patterns, cfg.Scratch.Patterns)
	assert.Equal(t, want.LogPath, cfg.LogPath)
	assert.True(t, cfg.Enabled && cfg.GoBuildCache.Enabled && cfg.GolangciLintCache.Enabled && cfg.Scratch.Enabled && cfg.Worktrees.Enabled)

	custom := []byte("maintenance:\n  disk:\n    enabled: false\n")
	require.NoError(t, fileutil.WriteStandardFile(cfgPath, custom))
	err = writeProjectConfigFiles(dataDir, "demo", "default", false)
	require.ErrorContains(t, err, "already exists")
	kept, err := fileutil.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, string(custom), string(kept), "a refused write must leave the operator's config untouched")

	require.NoError(t, writeProjectConfigFiles(dataDir, "demo", "default", true))
	forced, err := diskmaint.LoadConfig(root)
	require.NoError(t, err)
	assert.True(t, forced.Enabled, "--force restores the generated defaults")
}

func TestInitScaffolding_FailsWhenAFileBlocksARequiredDirectory(t *testing.T) {
	cases := []struct {
		name    string
		blocker func(root string) string
		run     func(root string) error
	}{
		{
			name:    "project data dir",
			blocker: func(root string) string { return filepath.Join(root, paths.ProjectDataDir) },
			run:     func(root string) error { return createProjectDataDir(filepath.Join(root, paths.ProjectDataDir), false) },
		},
		{
			name:    "logs subdir",
			blocker: func(root string) string { return filepath.Join(root, paths.ProjectDataDir, paths.LogsDir) },
			run:     func(root string) error { return createProjectDataDir(filepath.Join(root, paths.ProjectDataDir), false) },
		},
		{
			name:    "process dir",
			blocker: func(root string) string { return filepath.Join(root, paths.ProcessDir) },
			run:     func(root string) error { return createProcessDir(filepath.Join(root, paths.ProcessDir), false) },
		},
		{
			name:    "mcp dir",
			blocker: func(root string) string { return filepath.Join(root, paths.ProjectDataDir, paths.MCPDir) },
			run:     func(root string) error { return writeMCPConfigFile(filepath.Join(root, paths.ProjectDataDir), false) },
		},
		{
			name:    "accounts dir",
			blocker: func(root string) string { return filepath.Join(root, paths.ProcessDir, "accounts") },
			run:     writeSystemAccount,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			blocker := tc.blocker(root)
			require.NoError(t, fileutil.MkdirAll(filepath.Dir(blocker), paths.DirPerm755))
			require.NoError(t, fileutil.WriteStandardFile(blocker, []byte("not a directory\n")))

			require.Error(t, tc.run(root))
			info, err := fileutil.Stat(blocker)
			require.NoError(t, err)
			assert.False(t, info.IsDir(), "init must not replace the blocking file")
		})
	}
}

func TestUpdateGitignore_KeepsLastLineIntactAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	gitignore := filepath.Join(root, ".gitignore")
	require.NoError(t, fileutil.WriteStandardFile(gitignore, []byte("node_modules")))

	require.NoError(t, updateGitignore(gitignore))
	data, err := fileutil.ReadFile(gitignore)
	require.NoError(t, err)
	content := string(data)
	assert.True(t, strings.HasPrefix(content, "node_modules\n\n# ZQK Runtime & Ephemeral Data\n"), "got %q", content)
	lines := strings.Split(content, "\n")
	for _, pat := range defaultRequiredGitignorePatterns {
		assert.Contains(t, lines, pat, "pattern must be on its own line")
	}

	require.NoError(t, updateGitignore(gitignore))
	again, err := fileutil.ReadFile(gitignore)
	require.NoError(t, err)
	assert.Equal(t, content, string(again), "a second run adds nothing")

	dirAsGitignore := filepath.Join(root, "nested", ".gitignore")
	require.NoError(t, fileutil.MkdirAll(dirAsGitignore, paths.DirPerm755))
	require.Error(t, updateGitignore(dirAsGitignore), "an unreadable .gitignore is an error, not an empty file")
}

func TestInitDryRun_AnchorsToWorkingDirectoryAndRefusesNestedRoot(t *testing.T) {
	isolateSystemTestHostEnv(t)
	t.Setenv(zqkenv.TestRoot().Name(), "")

	fresh := t.TempDir()
	t.Chdir(fresh)
	cwd, err := fileutil.Getwd()
	require.NoError(t, err)
	out, err := runInitCoverageCommand(t, "--dry-run")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Would initialize ZQK workspace in "+cwd)
	assert.False(t, fileutil.Exists(filepath.Join(fresh, paths.ProjectDataDir)), "dry run must not create the workspace")

	parent := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(parent, paths.ProjectDataDir), paths.DirPerm755))
	child := filepath.Join(parent, "child")
	require.NoError(t, fileutil.MkdirAll(child, paths.DirPerm755))
	t.Chdir(child)
	_, err = runInitCoverageCommand(t, "--dry-run")
	require.ErrorContains(t, err, "cannot initialize project")
	assert.False(t, fileutil.Exists(filepath.Join(child, paths.ProjectDataDir)))
}

func TestInitDryRun_ValidatesSeedBeforeReportingIt(t *testing.T) {
	root := initCoverageProject(t, "cmd.system.init.dryrun.seed")
	seed := filepath.Join(t.TempDir(), "house.csnap")
	require.NoError(t, fileutil.WriteStandardFile(seed, []byte("snapshot")))

	_, err := runInitCoverageCommand(t, "--dry-run", "--seed", seed, "--on-conflict", "clobber")
	require.Error(t, err, "an unknown conflict policy must be rejected before any seeding")

	missing := filepath.Join(t.TempDir(), "absent.csnap")
	_, err = runInitCoverageCommand(t, "--dry-run", "--seed", missing)
	require.ErrorContains(t, err, "does not exist")

	out, err := runInitCoverageCommand(t, "--dry-run", "--seed", seed, "--on-conflict", "skip")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Seed archive: "+seed+" (policy=skip")
	assert.Contains(t, out, root)
}

func TestInitRulesOnly_SecondRunSkipsExistingRulesUntilForced(t *testing.T) {
	root := initCoverageProject(t, "cmd.system.init.rulesonly.rerun")

	first, err := runInitCoverageCommand(t, "--rules-only")
	require.NoError(t, err, first)
	assert.Contains(t, first, "Generated multi-host IDE rules in "+root)
	assert.Contains(t, first, "✓ Wrote")

	second, err := runInitCoverageCommand(t, "--rules-only")
	require.NoError(t, err, second)
	assert.Contains(t, second, "already exists, use --force to overwrite")
	assert.NotContains(t, second, "✓ Wrote", "existing rules must not be rewritten without --force")

	forced, err := runInitCoverageCommand(t, "--rules-only", "--force")
	require.NoError(t, err, forced)
	assert.Contains(t, forced, "✓ Wrote")
	assert.NotContains(t, forced, "Skipped")
}
