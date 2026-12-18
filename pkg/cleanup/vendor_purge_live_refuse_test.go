// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package cleanup

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	msgLiveMustRefuseGate2    = "live purge must refuse when open agent FDs are reported"
	msgLiveMustRefuseGate2Err = "live purge must refuse when agent FD probe errors"
	msgLiveMustRefuseGate3    = "live purge must refuse when path quiescer reports not quiescent"
	msgLiveMustRefuseGate3Err = "live purge must refuse when path quiescer errors"
	msgLiveMustRefuseGate4    = "live purge must refuse when sqlite scrub is busy"
	payloadLiveRefuseSession  = "live-refuse-session"
	payloadLiveRefuseAuth     = `{"token":"live-refuse"}`
	payloadLiveRefuseMCP      = `{"mcpServers":{}}`
	liveRefuseGate2Marker     = "gate 2"
	liveRefuseGate3Marker     = "gate 3"
	liveRefuseGate4Marker     = "gate 4"
	liveRefuseOpenFDsMarker   = "open agent"
	liveRefuseQuiescentMarker = "not quiescent"
	errSimulatedFDProbe       = "simulated fd probe failure"
	errSimulatedQuiesceProbe  = "simulated quiescence probe failure"
)

func TestLivePurge_RefusesGate2OpenAgentFDs(t *testing.T) {
	// Serial: mutates openAgentFDsFn / pathQuiescerFn.
	home, disposable, mcpPath, authPath := seedLiveRefuseCursorFixture(t)
	ageLiveRefuseTree(t, home)

	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return true, nil
	})
	withPathQuiescer(t, func(context.Context, string, time.Duration) (bool, error) {
		return true, nil
	})

	_, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        "linux",
		Vendors:     []string{"cursor"},
		QuietWindow: time.Second,
	})
	require.Error(t, err, msgLiveMustRefuseGate2)
	require.True(t, strings.Contains(err.Error(), liveRefuseGate2Marker) ||
		strings.Contains(err.Error(), liveRefuseOpenFDsMarker), "got %v", err)
	assertLiveRefuseFixturesIntact(t, disposable, mcpPath, authPath)
}

func TestLivePurge_RefusesGate2AgentFDProbeError(t *testing.T) {
	// Serial: mutates openAgentFDsFn / pathQuiescerFn.
	home, disposable, mcpPath, authPath := seedLiveRefuseCursorFixture(t)
	ageLiveRefuseTree(t, home)

	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return false, errors.New(errSimulatedFDProbe)
	})
	withPathQuiescer(t, func(context.Context, string, time.Duration) (bool, error) {
		return true, nil
	})

	_, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        "linux",
		Vendors:     []string{"cursor"},
		QuietWindow: time.Second,
	})
	require.Error(t, err, msgLiveMustRefuseGate2Err)
	require.True(t, strings.Contains(err.Error(), liveRefuseGate2Marker) ||
		strings.Contains(err.Error(), errSimulatedFDProbe), "got %v", err)
	assertLiveRefuseFixturesIntact(t, disposable, mcpPath, authPath)
}

func TestLivePurge_RefusesGate3PathNotQuiescent(t *testing.T) {
	// Serial: mutates openAgentFDsFn / pathQuiescerFn.
	home, disposable, mcpPath, authPath := seedLiveRefuseCursorFixture(t)

	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return false, nil
	})
	withPathQuiescer(t, func(context.Context, string, time.Duration) (bool, error) {
		return false, nil
	})

	_, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        "linux",
		Vendors:     []string{"cursor"},
		QuietWindow: time.Second,
	})
	require.Error(t, err, msgLiveMustRefuseGate3)
	require.True(t, strings.Contains(err.Error(), liveRefuseGate3Marker) ||
		strings.Contains(err.Error(), liveRefuseQuiescentMarker), "got %v", err)
	assertLiveRefuseFixturesIntact(t, disposable, mcpPath, authPath)
}

func TestLivePurge_RefusesGate3PathQuiescerError(t *testing.T) {
	// Serial: mutates openAgentFDsFn / pathQuiescerFn.
	home, disposable, mcpPath, authPath := seedLiveRefuseCursorFixture(t)

	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return false, nil
	})
	withPathQuiescer(t, func(context.Context, string, time.Duration) (bool, error) {
		return false, errors.New(errSimulatedQuiesceProbe)
	})

	_, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        "linux",
		Vendors:     []string{"cursor"},
		QuietWindow: time.Second,
	})
	require.Error(t, err, msgLiveMustRefuseGate3Err)
	require.True(t, strings.Contains(err.Error(), liveRefuseGate3Marker) ||
		strings.Contains(err.Error(), errSimulatedQuiesceProbe), "got %v", err)
	assertLiveRefuseFixturesIntact(t, disposable, mcpPath, authPath)
}

func TestLivePurge_RefusesGate4InjectedScrubBusy(t *testing.T) {
	// Serial: mutates openAgentFDsFn / pathQuiescerFn / scrubPathFn.
	home, disposable, mcpPath, authPath := seedLiveRefuseCursorFixture(t)
	scrubFile := filepath.Join(home, ".config", "Cursor", "User", "workspaceStorage", "ws1", pathStateVSCDB)
	mustMkdir(t, filepath.Dir(scrubFile))
	mustWrite(t, scrubFile, []byte("scrub-busy"))
	ageLiveRefuseTree(t, home)

	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return false, nil
	})
	withPathQuiescer(t, func(context.Context, string, time.Duration) (bool, error) {
		return true, nil
	})
	prevScrub := scrubPathFn
	scrubPathFn = func(context.Context, string) error {
		return ErrSQLiteBusy
	}
	t.Cleanup(func() { scrubPathFn = prevScrub })

	_, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        "linux",
		Vendors:     []string{"cursor"},
		QuietWindow: time.Second,
	})
	require.Error(t, err, msgLiveMustRefuseGate4)
	require.True(t, IsSQLiteBusy(err) ||
		strings.Contains(err.Error(), liveRefuseGate4Marker), "got %v", err)
	assertLiveRefuseFixturesIntact(t, disposable, mcpPath, authPath)
	assertExists(t, scrubFile)
}

func seedLiveRefuseCursorFixture(t *testing.T) (home, disposable, mcpPath, authPath string) {
	t.Helper()
	home = t.TempDir()
	chats := filepath.Join(home, relCursor, subdirChats, purgeTestSubdirWS1)
	mustMkdir(t, chats)
	disposable = filepath.Join(chats, fileStoreDB)
	mustWrite(t, disposable, []byte(payloadLiveRefuseSession))
	mcpPath = filepath.Join(home, relCursor, pathMCPJSON)
	authPath = filepath.Join(home, relCursor, pathAuthJSON)
	mustWrite(t, mcpPath, []byte(payloadLiveRefuseMCP))
	mustWrite(t, authPath, []byte(payloadLiveRefuseAuth))
	return home, disposable, mcpPath, authPath
}

func ageLiveRefuseTree(t *testing.T, root string) {
	t.Helper()
	age := 10 * time.Second
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		agePath(t, path, age)
		return nil
	})
	require.NoError(t, err)
}

func assertLiveRefuseFixturesIntact(t *testing.T, disposable, mcpPath, authPath string) {
	t.Helper()
	assertExists(t, disposable)
	assertExists(t, mcpPath)
	assertExists(t, authPath)
	assertNoTrashLeft(t, filepath.Dir(disposable))
	assertNoTrashLeft(t, filepath.Dir(mcpPath))
}

func withPathQuiescer(t *testing.T, fn func(context.Context, string, time.Duration) (bool, error)) {
	t.Helper()
	prev := pathQuiescerFn
	pathQuiescerFn = fn
	t.Cleanup(func() { pathQuiescerFn = prev })
}
