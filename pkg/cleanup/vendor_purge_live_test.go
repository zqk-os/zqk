// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package cleanup

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/testkit/managedcmd"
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
