package doctor

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/nodesovereignty"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	pkgskill "github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/storage"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCoverageElevation_EvaluateReportUnknownAndWarnStatuses(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	unkDeps := allPassDeps()
	unkDeps.CheckDaemons = func(context.Context, string) Check {
		return Check{Name: CheckDaemons, Status: StatusUnknown, Detail: "sandboxed"}
	}
	unkReport := EvaluateReport(context.Background(), root, unkDeps, nil)
	assert.Equal(t, StatusUnknown, unkReport.OverallStatus)
	assert.Equal(t, 1, unkReport.Unknown)
	assert.Equal(t, 8, unkReport.Passed)

	warnDeps := allPassDeps()
	warnDeps.CheckHygiene = func(context.Context, string) Check {
		return Check{Name: CheckHygiene, Status: StatusWarn, Detail: "stale lock"}
	}
	warnReport := EvaluateReport(context.Background(), root, warnDeps, nil)
	assert.Equal(t, StatusWarn, warnReport.OverallStatus)
	assert.Equal(t, 1, warnReport.Warned)
	assert.Equal(t, 8, warnReport.Passed)
}

func TestCoverageElevation_SelectMCPHostAndCheckMCPPass(t *testing.T) {
	for _, k := range []string{
		"CLAUDECODE",
		"CLAUDE_CODE_ENTRYPOINT",
		"CURSOR_TRACE_ID",
		"CURSOR_AGENT",
		"CURSOR_SESSION_ID",
		"ANTIGRAVITY_AGENT",
		"ANTIGRAVITY_SESSION_ID",
		"GEMINI_CLI",
	} {
		t.Setenv(k, "")
	}

	root := t.TempDir()
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv(zqkenv.ProjectRoot().Name(), root)

	mcpJSON := filepath.Join(root, ".mcp.json")
	cursorMCP := filepath.Join(root, ".cursor", "mcp.json")

	// Cursor host env with neither config file falls back to HostCursor.
	t.Setenv("CURSOR_AGENT", "1")
	assert.Equal(t, nodesovereignty.HostCursor, SelectMCPHost(root, mcpJSON, cursorMCP))
	t.Setenv("CURSOR_AGENT", "")

	// Unknown host with only .cursor/mcp.json selects HostCursor.
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cursorMCP)))
	require.NoError(t, fileutil.WriteStandardFile(cursorMCP, []byte("{}")))
	assert.Equal(t, nodesovereignty.HostCursor, SelectMCPHost(root, mcpJSON, cursorMCP))

	// Unknown host with both .mcp.json and .cursor/mcp.json selects HostClaudeCode.
	fakeBinDir := filepath.Join(root, "bin")
	require.NoError(t, fileutil.EnsureDir(fakeBinDir))
	fakeBin := filepath.Join(fakeBinDir, brand.ExecutableName())
	require.NoError(t, fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755))

	cfgDoc := map[string]any{
		"mcpServers": map[string]any{
			brand.ExecutableName(): map[string]any{
				"type":    "stdio",
				"command": fakeBin,
				"args":    []string{"mcp", "serve"},
				"env": map[string]any{
					zqkenv.ProjectRoot().Name(): root,
				},
			},
		},
	}
	rawCfg, err := json.MarshalIndent(cfgDoc, "", "  ")
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteStandardFile(mcpJSON, rawCfg))
	assert.Equal(t, nodesovereignty.HostClaudeCode, SelectMCPHost(root, mcpJSON, cursorMCP))

	// Valid static .mcp.json causes CheckMCPFunc to return StatusPass.
	chk := CheckMCPFunc(context.Background(), root)
	assert.Equal(t, StatusPass, chk.Status, "expected MCP pass, got detail: %s", chk.Detail)
	assert.Contains(t, chk.Detail, "MCP static config valid")
}

func TestCoverageElevation_SkillsAlignmentHygieneDiskFeedBoundaries(t *testing.T) {
	t.Parallel()

	// 1. CheckSkillsFunc pass with a sealed skill pack.
	goodSkillsRoot := t.TempDir()
	skillDir := filepath.Join(goodSkillsRoot, paths.ProjectDataDir, paths.SkillsSubdir, "sealed-demo")
	require.NoError(t, fileutil.EnsureDir(skillDir))
	rawSkill := "---\nname: sealed-demo\ndescription: Boundary test skill\n---\n# sealed-demo\n\nBody.\n"
	sealedSkill, sealDigest := pkgskill.SealContent(rawSkill, "1.0.0", "test:doctor", time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC))
	assert.NotEmpty(t, sealDigest)
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(skillDir, "SKILL.md"), []byte(sealedSkill)))
	goodSkillsChk := CheckSkillsFunc(context.Background(), goodSkillsRoot)
	assert.Equal(t, StatusPass, goodSkillsChk.Status)
	assert.Contains(t, goodSkillsChk.Detail, "all 1 workspace skill(s) verified")

	// 2. CheckAlignmentFunc returns Warn when alignment cache path is a directory (ReadFile fails).
	alignErrRoot := t.TempDir()
	alignPath := filepath.Join(alignErrRoot, paths.ProjectDataDir, pkgsystem.AlignLatestRelPath)
	require.NoError(t, fileutil.EnsureDir(alignPath))
	alignChk := CheckAlignmentFunc(context.Background(), alignErrRoot)
	assert.Equal(t, StatusWarn, alignChk.Status)
	assert.Contains(t, alignChk.Detail, "failed to read alignment cache")

	// 3. CheckHygieneFunc detects stale lock and orphaned temp file.
	hygieneRoot := t.TempDir()
	zqkDir := filepath.Join(hygieneRoot, paths.ProjectDataDir)
	require.NoError(t, fileutil.EnsureDir(zqkDir))
	oldTime := time.Now().Add(-3 * time.Hour)
	staleLock := filepath.Join(zqkDir, "stale-doctor.lock")
	orphanTmp := filepath.Join(zqkDir, ".tmp-doctor-orphan")
	require.NoError(t, fileutil.WriteStandardFile(staleLock, []byte("")))
	require.NoError(t, fileutil.WriteStandardFile(orphanTmp, []byte("tmp")))
	require.NoError(t, fileutil.Chtimes(staleLock, oldTime, oldTime))
	require.NoError(t, fileutil.Chtimes(orphanTmp, oldTime, oldTime))
	hygieneChk := CheckHygieneFunc(context.Background(), hygieneRoot)
	assert.Equal(t, StatusWarn, hygieneChk.Status)
	assert.Contains(t, hygieneChk.Detail, "stale lock(s)")
	assert.Contains(t, hygieneChk.Detail, "orphaned temp file(s)")

	// 4. CheckDiskFunc warns when disk probe fails on nonexistent root.
	diskChk := CheckDiskFunc(context.Background(), filepath.Join(t.TempDir(), "missing-root-for-disk"))
	assert.Equal(t, StatusWarn, diskChk.Status)
	assert.Contains(t, diskChk.Detail, "unable to probe workspace disk space")

	// 5. CheckFeedFunc fails when agent feed log path is a directory (TailEvents error).
	feedErrRoot := t.TempDir()
	feedCfg, err := datacell.ReadAgentChatChannelConfig(feedErrRoot)
	require.NoError(t, err)
	feedPath := datacell.EffectiveAgentChatChannelEventsJSONLPath(feedErrRoot, feedCfg)
	require.NoError(t, fileutil.EnsureDir(feedPath))
	feedChk := CheckFeedFunc(context.Background(), feedErrRoot)
	assert.Equal(t, StatusFail, feedChk.Status)
	assert.Contains(t, feedChk.Detail, "agent feed unreadable")
}

func TestCoverageElevation_CheckDaemonsProbeBranches(t *testing.T) {
	// 1. Unverifiable overseer state (lockfile held, IPC EPERM, process probe EPERM).
	t.Run("unverifiable_overseer", func(t *testing.T) {
		root := t.TempDir()
		release, err := singleton.Guard(root, "overseer")
		require.NoError(t, err)
		defer release()

		restoreIPC := overseer.SetIPCSendHookForTest(func(context.Context, *overseer.IPCClient, overseer.IPCRequest) (*overseer.IPCResponse, error) {
			return nil, fmt.Errorf("dial socket: %w", syscall.EPERM)
		})
		defer restoreIPC()
		restoreProc := overseer.SetProbeProcessHookForTest(func(int) (overseer.ProcessProbeState, error) {
			return overseer.ProcessStateUnverifiable, syscall.EPERM
		})
		defer restoreProc()

		chk := CheckDaemonsFunc(context.Background(), root)
		assert.Equal(t, StatusUnknown, chk.Status)
		assert.Contains(t, chk.Detail, "cannot inspect overseer")
	})

	// 2. Running overseer with IPC error returns StatusWarn.
	t.Run("overseer_ipc_error", func(t *testing.T) {
		root := t.TempDir()
		restoreIPC := overseer.SetIPCSendHookForTest(func(context.Context, *overseer.IPCClient, overseer.IPCRequest) (*overseer.IPCResponse, error) {
			return &overseer.IPCResponse{Success: false, Error: "status query failed"}, nil
		})
		defer restoreIPC()

		chk := CheckDaemonsFunc(context.Background(), root)
		assert.Equal(t, StatusWarn, chk.Status)
		assert.Contains(t, chk.Detail, "overseer IPC status query failed")
	})

	// 3. Running overseer with supervised stale daemon deduplicates stale names and fails.
	t.Run("overseer_running_with_stale_daemons", func(t *testing.T) {
		root := t.TempDir()
		restoreIPC := overseer.SetIPCSendHookForTest(func(context.Context, *overseer.IPCClient, overseer.IPCRequest) (*overseer.IPCResponse, error) {
			return &overseer.IPCResponse{
				Success: true,
				Daemons: []overseer.DaemonStatus{
					{
						Name:         "scheduler",
						DesiredState: overseer.DesiredStateEnabled,
						ActualState:  overseer.ActualStateRunning,
						StaleBinary:  true,
					},
					{
						Name:         "scheduler",
						DesiredState: overseer.DesiredStateEnabled,
						ActualState:  overseer.ActualStateRunning,
						StaleBinary:  true,
					},
				},
			}, nil
		})
		defer restoreIPC()

		chk := CheckDaemonsFunc(context.Background(), root)
		assert.Equal(t, StatusFail, chk.Status)
		assert.Contains(t, chk.Detail, "1 daemon(s) running on stale binary: scheduler")
	})

	// 4. collectUnsupervisedStaleDaemons detects an unsupervised singleton lock older than upgraded binary mtime.
	t.Run("unsupervised_stale_daemon", func(t *testing.T) {
		root := t.TempDir()
		releaseLock, err := singleton.Guard(root, "ambient")
		require.NoError(t, err)
		defer releaseLock()

		upgradedBin := overseer.BinaryFingerprint{
			Path:    "/bin/zqk",
			Version: "v0.99.0",
			Mtime:   time.Now().Add(5 * time.Minute).Unix(),
			SHA256:  "upgraded-binary-sha",
		}
		var recorded []string
		collectUnsupervisedStaleDaemons(
			root,
			map[string]int{"ambient": os.Getpid()},
			map[string]struct{}{},
			upgradedBin,
			func(name string) { recorded = append(recorded, name) },
		)
		assert.Equal(t, []string{"ambient"}, recorded)
	})
}

func TestCoverageElevation_DocsAndRemediationErrorBoundaries(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)

	// 1. RemediateDocsFunc fails closed when a shipped doc_entry points to a missing target file.
	missingTargetRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(filepath.Join(missingTargetRoot, paths.ProcessDir)))
	store, err := storage.GetFileObjectStorageForTest(missingTargetRoot)
	require.NoError(t, err)
	t.Cleanup(func() {
		if cleanupFn := store.GetTestCleanup(); cleanupFn != nil {
			cleanupFn()
		}
	})
	secCtx := pkgctx.NewSystemSecurityContext()
	require.NoError(t, store.Create(context.Background(), secCtx, map[string]any{
		"id":           "DOC-MISSING-TARGET-001",
		"kind":         objects.KindDocEntry,
		"title":        "Missing Shipped Onboarding Doc",
		"status":       "published",
		"path":         "docs/onboarding/nonexistent-boundary-doc.md",
		"doc_category": "onboarding",
	}))
	_, err = RemediateDocsFunc(context.Background(), missingTargetRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing target file(s) unresolved")

	// 2. RemediateMigrateAuditorKeyFunc fails when destination config dir is blocked by a regular file.
	blockedHome := t.TempDir()
	blockedDotConfig := filepath.Join(blockedHome, ".config")
	require.NoError(t, fileutil.WriteStandardFile(blockedDotConfig, []byte("file")))
	t.Setenv("HOME", blockedHome)
	t.Setenv("XDG_CONFIG_HOME", blockedDotConfig)

	keyRoot := t.TempDir()
	privPath := filepath.Join(keyRoot, paths.ProjectDataDir, "keystore", "auditor.priv")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(privPath)))
	require.NoError(t, fileutil.WriteStandardFile(privPath, []byte("fake-priv-key")))
	_, err = RemediateMigrateAuditorKeyFunc(context.Background(), keyRoot)
	require.Error(t, err)

	// 3. RemediateAlignmentFunc fails when storage cannot be opened (.zqk is a file).
	alignBadRoot := t.TempDir()
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(alignBadRoot, paths.ProjectDataDir), []byte("file")))
	_, err = RemediateAlignmentFunc(context.Background(), alignBadRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "open storage for alignment refresh")

	// 4. RemediateDaemonsFunc fails immediately without spawning a daemon when projectRoot is a regular file (ENOTDIR on chdir).
	fileDaemonRoot := filepath.Join(t.TempDir(), "not-a-dir-overseer-root")
	require.NoError(t, fileutil.WriteStandardFile(fileDaemonRoot, []byte("file")))
	_, err = RemediateDaemonsFunc(context.Background(), fileDaemonRoot)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "start overseer")
}
