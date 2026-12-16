package system

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestDetectLegacyCodebase_IgnoresZgrepAndZQKSymlinks_2701(t *testing.T) {
	// 1. bin/zqk + bin/zgrep symlink (what install.sh creates) must stay greenfield (#2701 item 2).
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	require.NoError(t, fileutil.MkdirAll(binDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(binDir, "zqk"), []byte("#!/bin/sh\n"), paths.FilePerm755))
	require.NoError(t, fileutil.Symlink("zqk", filepath.Join(binDir, "zgrep")))
	require.NoError(t, fileutil.Symlink("zqk", filepath.Join(binDir, "custom-zqk-alias")))

	assert.False(t, detectLegacyCodebase(dir), "bin/ containing only zqk, zgrep, and symlinks into zqk must be greenfield (#2701)")

	// 2. Adding an unrelated script in bin/ flips back to legacy.
	require.NoError(t, fileutil.WriteFile(filepath.Join(binDir, "deploy.sh"), []byte("#!/bin/sh\n"), paths.FilePerm755))
	assert.True(t, detectLegacyCodebase(dir), "bin/ with unrelated script must be legacy")
}

func TestInitProgress_SummaryGitHooksAndConfigFailures_2701(t *testing.T) {
	t.Run("no_git_skips_git_hooks_claim", func(t *testing.T) {
		projectRoot := t.TempDir()
		var buf bytes.Buffer
		p := newInitProgress(context.Background(), &buf, true)
		p.Header("legacy-proj", InitModeLegacy)
		p.SummaryWithIssues(projectRoot, nil)

		out := buf.String()
		assert.Contains(t, out, "Git hooks skipped (no .git repository detected)")
		assert.NotContains(t, out, "Fail-closed Git hooks installed & active")
		assert.Contains(t, out, "daemon service install")
		assert.Contains(t, out, "agent prepare-context --persona-ref PER-COMMUNITY-TPM")
		assert.Contains(t, out, "our existing project")
	})

	t.Run("with_git_reports_active_hooks", func(t *testing.T) {
		projectRoot := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, ".git"), paths.DirPerm755))
		var buf bytes.Buffer
		p := newInitProgress(context.Background(), &buf, true)
		p.Header("green-proj", InitModeGreenfield)
		p.SummaryWithIssues(projectRoot, nil)

		out := buf.String()
		assert.Contains(t, out, "Fail-closed Git hooks installed & active")
		assert.Contains(t, out, "our greenfield project")
	})

	t.Run("config_failures_suppress_green_success_banner", func(t *testing.T) {
		projectRoot := t.TempDir()
		var buf bytes.Buffer
		p := newInitProgress(context.Background(), &buf, true)
		p.Header("claude-proj", InitModeGreenfield)
		p.SummaryWithIssues(projectRoot, []string{"agent-onboard stage prime_workspace: permission denied (.claude/settings.json)"})

		out := buf.String()
		assert.NotContains(t, out, "initialized successfully")
		assert.Contains(t, out, "NOT configured")
		assert.Contains(t, out, "Kernel state: ready. Host integration: incomplete.")
		assert.Contains(t, out, "permission denied (.claude/settings.json)")
		assert.Contains(t, out, "Fix the blocked paths above")
		assert.NotContains(t, out, "Fix permissions/targets above")
		assert.Contains(t, out, "system agent-onboard")
		assert.Contains(t, out, "mcp doctor")
	})

	t.Run("eperm_failures_use_sandbox_hint_2989", func(t *testing.T) {
		projectRoot := t.TempDir()
		var buf bytes.Buffer
		p := newInitProgress(context.Background(), &buf, true)
		p.Header("sandbox-proj", InitModeGreenfield)
		p.SummaryWithIssues(projectRoot, []string{
			"MCP config .mcp.json (Claude Code (Workspace)): failed to write config: open .mcp.json: operation not permitted",
			"agent-onboard stage prime_workspace: write agent file .claude/agents/zqk-qa.md: open .claude/agents/zqk-qa.md: operation not permitted",
			"agent-onboard stage prime_workspace: write agent file .claude/agents/zqk-engineer.md: open .claude/agents/zqk-engineer.md: operation not permitted",
		})

		out := buf.String()
		assert.Contains(t, out, "Kernel state: ready. Host integration: incomplete.")
		assert.Contains(t, out, "Host environment blocked writes (sandbox/EPERM)")
		assert.NotContains(t, out, "Fix permissions/targets above")
		assert.Contains(t, out, "zqk-qa.md")
		assert.Contains(t, out, "zqk-engineer.md")
	})
}

func TestInit_ResumesPartialZQKFromPreInitOnboard_2701(t *testing.T) {
	projectRoot := t.TempDir()
	logger := logging.GetLoggerFromProfile("")

	// 1. Partial .zqk/ left by pre-init `agent-onboard` (no config/zqk.yaml or .zqk/process) must allow greenfield init to resume (#2701 item 3).
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, paths.ProjectDataDir, "agent_packs"), paths.DirPerm755))
	assert.False(t, isKernelInitialized(projectRoot), "partial .zqk without config/zqk.yaml or .zqk/process must not count as initialized")
	require.NoError(t, checkGreenfieldAlreadyInitialized(projectRoot, false, logger), "greenfield init guard must allow resuming partial .zqk (#2701)")

	// 2. Once config/zqk.yaml exists, isKernelInitialized is true and guard blocks without --force.
	require.NoError(t, fileutil.MkdirAll(filepath.Join(projectRoot, paths.ConfigDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(projectRoot, paths.ConfigDir, paths.ZqkConfigFileName), []byte("project: test\n")))
	assert.True(t, isKernelInitialized(projectRoot))
	err := checkGreenfieldAlreadyInitialized(projectRoot, false, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project already initialized")

	// 3. --force bypasses the guard.
	require.NoError(t, checkGreenfieldAlreadyInitialized(projectRoot, true, logger))
}

func TestInit_ReadOnlyClaudeDirSurfacesFailure_2701(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 555 permission enforcement requires non-root POSIX environment")
	}

	projectRoot := t.TempDir()
	claudeDir := filepath.Join(projectRoot, ".claude")
	require.NoError(t, fileutil.MkdirAll(claudeDir, 0o755))
	require.NoError(t, fileutil.Chmod(claudeDir, 0o555))
	defer func() { _ = fileutil.Chmod(claudeDir, 0o755) }()

	logger := logging.GetLoggerFromProfile("")
	onboardRes, onboardErr := agentonboard.Run(agentonboard.Options{
		ProjectRoot: projectRoot,
		Logger:      logger,
		SkipSeat:    true,
		SessionOK:   true,
	})
	failures := collectAgentOnboardFailures(onboardRes, onboardErr, logger)
	require.NotEmpty(t, failures, "read-only .claude dir must surface host configuration failure (#2701 item 1)")

	var outBuf bytes.Buffer
	progress := newInitProgress(context.Background(), &outBuf, true)
	progress.Header("ro-claude", InitModeGreenfield)
	progress.SummaryWithIssues(projectRoot, failures)

	out := outBuf.String()
	assert.NotContains(t, out, "initialized successfully")
	assert.Contains(t, out, "NOT configured")
}
