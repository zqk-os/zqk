// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package cleanup

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit/managedcmd"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Acceptance: CRIT-1797580101734819000-ab29f371 / TST-1797580101734819001-86995673
// Live mutate only after Gates 1-4; dry-run remains default; never-unlink untouched.

func TestLivePurge_DefaultDryRunPlanDoesNotMutate(t *testing.T) {
	t.Parallel()

	home := seedCursorLiveHome(t)
	chatsDB := filepath.Join(home, ".cursor", "chats", "ws", "sess", "store.db")
	mcpPath := filepath.Join(home, ".cursor", "mcp.json")

	report, err := DryRunPlan(DryRunOptions{
		Home:    home,
		GOOS:    "darwin",
		Vendors: []string{"cursor"},
	})
	require.NoError(t, err)
	require.True(t, report.DryRun)

	assert.FileExists(t, chatsDB)
	assert.FileExists(t, mcpPath)
}

func TestLivePurge_MutatesDisposableAfterGates_PreservesNeverUnlink(t *testing.T) {
	// Serial: overrides pathQuiescer / openAgentFDs / scrub hooks.
	home := seedCursorLiveHome(t)
	chatsDB := filepath.Join(home, ".cursor", "chats", "ws", "sess", "store.db")
	mcpPath := filepath.Join(home, ".cursor", "mcp.json")
	authPath := filepath.Join(home, ".cursor", "auth.json")
	scrubRoot := filepath.Join(home, "Library", "Application Support", "Cursor", "User", "workspaceStorage")
	scrubDB := filepath.Join(scrubRoot, "hash1", "state.vscdb")
	require.NoError(t, writeTreeFile(t, scrubDB, "sqlite-bytes"))

	withLiveGateHooks(t, true)
	var scrubbed atomic.Int32
	prevScrub := scrubPathFn
	scrubPathFn = func(_ context.Context, path string) error {
		scrubbed.Add(1)
		require.True(t,
			path == scrubDB || filepath.Base(path) == pathStateVSCDB || strings.HasPrefix(path, scrubRoot),
			"unexpected scrub path %q", path)
		return nil
	}
	t.Cleanup(func() { scrubPathFn = prevScrub })

	report, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        "darwin",
		Vendors:     []string{"cursor"},
		QuietWindow: time.Millisecond,
	})
	require.NoError(t, err)
	require.NotNil(t, report)
	assert.False(t, report.DryRun)
	assert.Contains(t, report.Purged, filepath.Join(home, ".cursor", "chats"))
	assert.NotEmpty(t, report.Preserved)
	assert.FileExists(t, mcpPath)
	assert.FileExists(t, authPath)
	assert.NoFileExists(t, chatsDB)
	assert.GreaterOrEqual(t, scrubbed.Load(), int32(1), "scrub path must run for scrub candidates")
	assert.NotEmpty(t, report.Scrubbed)
}

func TestLivePurge_RefusesWhenGate2AgentFDsBusy(t *testing.T) {
	home := seedCursorLiveHome(t)
	chatsDB := filepath.Join(home, ".cursor", "chats", "ws", "sess", "store.db")

	prevQ := pathQuiescerFn
	pathQuiescerFn = func(context.Context, string, time.Duration) (bool, error) {
		return true, nil
	}
	t.Cleanup(func() { pathQuiescerFn = prevQ })

	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return true, nil
	})

	_, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        "darwin",
		Vendors:     []string{"cursor"},
		QuietWindow: time.Millisecond,
	})
	require.Error(t, err)
	assert.Contains(t, strings.ToLower(err.Error()), "gate 2")
	assert.FileExists(t, chatsDB)
	assert.FileExists(t, filepath.Join(home, ".cursor", "mcp.json"))
}

func TestLivePurge_RefusesWhenGate3NotQuiescent(t *testing.T) {
	home := seedCursorLiveHome(t)
	chatsDB := filepath.Join(home, ".cursor", "chats", "ws", "sess", "store.db")

	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return false, nil
	})
	prevQ := pathQuiescerFn
	pathQuiescerFn = func(context.Context, string, time.Duration) (bool, error) {
		return false, nil
	}
	t.Cleanup(func() { pathQuiescerFn = prevQ })

	_, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        "darwin",
		Vendors:     []string{"cursor"},
		QuietWindow: time.Millisecond,
	})
	require.Error(t, err)
	assert.Contains(t, strings.ToLower(err.Error()), "gate 3")
	assert.FileExists(t, chatsDB)
}

func TestLivePurge_RefusesWhenGate1ProcessGroupLive(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip(skipUnixProcessGroupsMsg)
	}

	home := seedCursorLiveHome(t)
	chatsDB := filepath.Join(home, ".cursor", "chats", "ws", "sess", "store.db")

	withLiveGateHooks(t, true)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := managedcmd.ManagedCommand(t, ctx, "sleep", "30")
	require.NoError(t, cmd.Start())
	require.NotNil(t, cmd.Process)
	pgid := cmd.Process.Pid
	t.Cleanup(func() {
		_ = managedcmd.KillManagedProcessGroup(cmd)
		_ = cmd.Wait()
	})

	_, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:          home,
		GOOS:          "darwin",
		Vendors:       []string{"cursor"},
		QuietWindow:   time.Millisecond,
		ProcessGroups: []int{pgid},
	})
	require.Error(t, err)
	assert.Contains(t, strings.ToLower(err.Error()), "gate 1")
	assert.FileExists(t, chatsDB)
}

func TestLivePurge_RefusesWhenGate4ScrubBusy(t *testing.T) {
	home := seedCursorLiveHome(t)
	chatsDB := filepath.Join(home, ".cursor", "chats", "ws", "sess", "store.db")
	scrubDB := filepath.Join(home, "Library", "Application Support", "Cursor", "User", "workspaceStorage", "h", "state.vscdb")
	require.NoError(t, writeTreeFile(t, scrubDB, "x"))

	withLiveGateHooks(t, true)
	prevScrub := scrubPathFn
	scrubPathFn = func(context.Context, string) error {
		return ErrSQLiteBusy
	}
	t.Cleanup(func() { scrubPathFn = prevScrub })

	_, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        "darwin",
		Vendors:     []string{"cursor"},
		QuietWindow: time.Millisecond,
	})
	require.Error(t, err)
	msg := strings.ToLower(err.Error())
	assert.True(t, IsSQLiteBusy(err) || strings.Contains(msg, "gate 4") || strings.Contains(msg, "sqlite busy"),
		"expected gate 4 / busy, got %v", err)
	assert.FileExists(t, chatsDB, "must not mutate disposable targets when gate 4 fails")
	assert.FileExists(t, filepath.Join(home, ".cursor", "mcp.json"))
}

func TestExecutePlan_AliasRunsLivePurge(t *testing.T) {
	home := seedCursorLiveHome(t)
	withLiveGateHooks(t, true)
	prevScrub := scrubPathFn
	scrubPathFn = func(context.Context, string) error { return nil }
	t.Cleanup(func() { scrubPathFn = prevScrub })

	report, err := ExecutePlan(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        "darwin",
		Vendors:     []string{"cursor"},
		QuietWindow: time.Millisecond,
	})
	require.NoError(t, err)
	require.False(t, report.DryRun)
	assert.NoFileExists(t, filepath.Join(home, ".cursor", "chats", "ws", "sess", "store.db"))
	assert.FileExists(t, filepath.Join(home, ".cursor", "mcp.json"))
}

func TestLivePurge_MissingDisposableRootsAreSkipped(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, writeTreeFile(t, filepath.Join(home, ".cursor", "mcp.json"), `{}`))
	withLiveGateHooks(t, true)
	prevScrub := scrubPathFn
	scrubPathFn = func(context.Context, string) error { return nil }
	t.Cleanup(func() { scrubPathFn = prevScrub })

	report, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        "linux",
		Vendors:     []string{"cursor"},
		QuietWindow: time.Millisecond,
	})
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(home, ".cursor", "mcp.json"))
	assert.NotNil(t, report)
}

func seedCursorLiveHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	require.NoError(t, writeTreeFile(t, filepath.Join(home, ".cursor", "chats", "ws", "sess", "store.db"), "chat"))
	require.NoError(t, writeTreeFile(t, filepath.Join(home, ".cursor", "mcp.json"), `{"mcpServers":{}}`))
	require.NoError(t, writeTreeFile(t, filepath.Join(home, ".cursor", "auth.json"), `{"token":"x"}`))
	require.NoError(t, writeTreeFile(t, filepath.Join(home, ".cursor", "cli-config.json"), `{}`))
	return home
}

func withLiveGateHooks(t *testing.T, quietOK bool) {
	t.Helper()
	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return false, nil
	})
	prevQ := pathQuiescerFn
	pathQuiescerFn = func(context.Context, string, time.Duration) (bool, error) {
		return quietOK, nil
	}
	t.Cleanup(func() { pathQuiescerFn = prevQ })
}

func TestLivePurge_DisposableFilesAndSingleFileScrubAndNilContext(t *testing.T) {
	// Serial: overrides package hooks via SetScrubPath / SetPathQuiescer / SetOpenAgentFDsProbe.
	home := t.TempDir()
	// Antigravity disposable regular file + single-file state.vscdb scrub candidate.
	cliLog := filepath.Join(home, ".gemini", "antigravity-cli", "cli.log")
	stateDB := filepath.Join(home, "Library", "Application Support", "Antigravity", "User", "globalStorage", "state.vscdb")
	mcpCfg := filepath.Join(home, ".gemini", "antigravity", "mcp_config.json")
	require.NoError(t, writeTreeFile(t, cliLog, "log-bytes"))
	require.NoError(t, writeTreeFile(t, stateDB, "sqlite-bytes"))
	require.NoError(t, writeTreeFile(t, mcpCfg, `{}`))

	withLiveGateHooks(t, true)
	prevScrub := scrubPathFn
	t.Cleanup(func() { SetScrubPath(prevScrub) })

	var scrubbedPaths []string
	SetScrubPath(func(_ context.Context, path string) error {
		scrubbedPaths = append(scrubbedPaths, path)
		return nil
	})

	// Nil context + zero QuietWindow exercises both default fallbacks.
	//nolint:staticcheck // SA1012: explicitly verifying nil-context fallback in LivePurge.
	report, err := LivePurge(nil, LivePurgeOptions{
		Home:    home,
		GOOS:    "darwin",
		Vendors: []string{"antigravity"},
	})
	require.NoError(t, err)
	require.NotNil(t, report)
	assert.True(t, report.Mutated)
	assert.NoFileExists(t, cliLog)
	assert.FileExists(t, mcpCfg)
	assert.Contains(t, scrubbedPaths, stateDB)

	// Invalid vendor fails closed via DryRunPlan error propagation.
	_, err = LivePurge(context.Background(), LivePurgeOptions{
		Home:    home,
		GOOS:    "darwin",
		Vendors: []string{"unknown-vendor"},
	})
	require.Error(t, err)
}

func TestLivePurge_GateErrorsAndHelperFailClosedPaths(t *testing.T) {
	// Serial: mutates package hooks.
	home := seedCursorLiveHome(t)
	ctx := context.Background()

	// Gate 2 probe error propagates with gate 2 context.
	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return false, errors.New("probe boom")
	})
	err := assertLiveGates(ctx, nil, []string{"", filepath.Join(home, ".cursor", "chats")}, time.Millisecond)
	require.Error(t, err)
	assert.Contains(t, strings.ToLower(err.Error()), "gate 2")

	// Non-NotExist stat error in assertLiveGates and withExistingPath (path under regular file).
	regFile := filepath.Join(home, ".cursor", "mcp.json")
	badChild := filepath.Join(regFile, "nested")
	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return false, nil
	})
	err = assertLiveGates(ctx, nil, []string{badChild}, time.Millisecond)
	require.Error(t, err)

	// Gate 3 nil pathQuiescerFn fallback on missing/empty roots succeeds.
	prevQ := pathQuiescerFn
	t.Cleanup(func() { SetPathQuiescer(prevQ) })
	SetPathQuiescer(nil)
	err = assertLiveGates(ctx, nil, []string{"", filepath.Join(home, "does-not-exist")}, time.Millisecond)
	require.NoError(t, err)

	// purgeDisposableTarget refuses protected catalog paths and never-unlink basenames.
	cat := NewVendorPathCatalog(home, "darwin")
	_, err = purgeDisposableTarget(ctx, regFile, cat, time.Millisecond)
	require.Error(t, err)
	_, err = purgeDisposableTarget(ctx, regFile, nil, time.Millisecond)
	require.Error(t, err)

	// purgeDisposableTarget returns error when AtomicPurgeChildrenFailClosed fails on nil catalog.
	chatsDir := filepath.Join(home, ".cursor", "chats")
	_, err = purgeDisposableTarget(ctx, chatsDir, nil, 0)
	require.Error(t, err)

	// removeDisposableFile fails closed when target is missing or parent is read-only.
	err = removeDisposableFile(filepath.Join(home, "missing.log"))
	require.Error(t, err)
	roDir := filepath.Join(t.TempDir(), "ro")
	roFile := filepath.Join(roDir, "ephemeral.log")
	require.NoError(t, writeTreeFile(t, roFile, "x"))
	require.NoError(t, fileutil.Chmod(roDir, 0o500))
	t.Cleanup(func() {
		if chErr := fileutil.Chmod(roDir, paths.DirPerm755); chErr != nil {
			t.Errorf("restore roDir perms: %v", chErr)
		}
	})
	err = removeDisposableFile(roFile)
	require.Error(t, err)
}

func TestApplyScrubTarget_NilScrubberNonVSCDBAndErrors(t *testing.T) {
	// Serial: mutates scrubPathFn.
	ctx := context.Background()
	dir := t.TempDir()
	txtFile := filepath.Join(dir, "notes.txt")
	vscdbFile := filepath.Join(dir, "sub", "state.vscdb")
	require.NoError(t, writeTreeFile(t, txtFile, "ignore"))
	require.NoError(t, writeTreeFile(t, vscdbFile, "db"))

	prevScrub := scrubPathFn
	t.Cleanup(func() { SetScrubPath(prevScrub) })

	// Nil scrubber skips gracefully.
	SetScrubPath(nil)
	applied, err := applyScrubTarget(ctx, vscdbFile)
	require.NoError(t, err)
	assert.False(t, applied)

	// Single-file scrub error propagates.
	SetScrubPath(func(context.Context, string) error { return ErrSQLiteBusy })
	applied, err = applyScrubTarget(ctx, vscdbFile)
	require.ErrorIs(t, err, ErrSQLiteBusy)
	assert.False(t, applied)

	// Directory walk skips non-vscdb files and scrubs .vscdb files.
	var seen []string
	SetScrubPath(func(_ context.Context, p string) error {
		seen = append(seen, p)
		return nil
	})
	applied, err = applyScrubTarget(ctx, dir)
	require.NoError(t, err)
	assert.True(t, applied)
	assert.Equal(t, []string{vscdbFile}, seen)

	// Unreadable subdir propagates WalkDir error.
	unreadable := filepath.Join(dir, "locked")
	require.NoError(t, fileutil.MkdirAll(unreadable, paths.DirPerm755))
	require.NoError(t, fileutil.Chmod(unreadable, 0o000))
	t.Cleanup(func() {
		if chErr := fileutil.Chmod(unreadable, paths.DirPerm755); chErr != nil {
			t.Errorf("restore unreadable perms: %v", chErr)
		}
	})
	applied, err = applyScrubTarget(ctx, dir)
	require.Error(t, err)
	assert.False(t, applied)
}
