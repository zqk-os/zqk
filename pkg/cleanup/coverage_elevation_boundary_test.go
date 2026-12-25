package cleanup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCleanupCoverageElevation_LinuxProcFDScanningSyntheticProcFS(t *testing.T) {
	// Serial: overrides package-private linuxProcRoot.
	prevProc := linuxProcRoot
	t.Cleanup(func() { linuxProcRoot = prevProc })

	targetRoot := filepath.Join(t.TempDir(), "vendor-target")
	require.NoError(t, fileutil.MkdirAll(targetRoot, paths.DirPerm755))
	prefix := targetRoot + string(os.PathSeparator)

	// Missing procfs root fails closed with an error.
	linuxProcRoot = filepath.Join(t.TempDir(), "missing-proc")
	busy, err := hasOpenAgentFDsLinux(targetRoot, prefix)
	require.Error(t, err)
	assert.False(t, busy)

	// Build a synthetic procfs root covering non-dir entries, non-digit dirs, self PID,
	// non-agent PIDs, agent PID with unreadable/missing fd dir, agent PID matched via comm
	// fallback with non-symlink + outside-root symlink, and agent PID matched via cmdline
	// holding an FD under targetRoot.
	procDir := t.TempDir()
	linuxProcRoot = procDir

	// Non-directory entry and non-digit directory are skipped.
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, "uptime"), []byte("123.45"), paths.FilePerm644))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(procDir, "self"), paths.DirPerm755))

	// Self PID directory is skipped.
	selfPID := fmt.Sprintf("%d", os.Getpid())
	require.NoError(t, fileutil.MkdirAll(filepath.Join(procDir, selfPID), paths.DirPerm755))

	// Non-agent PID (cmdline + comm do not match agent pattern).
	pidNonAgent := "10001"
	require.NoError(t, fileutil.MkdirAll(filepath.Join(procDir, pidNonAgent), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, pidNonAgent, "cmdline"), []byte("/bin/sh\x00-c\x00echo\x00"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, pidNonAgent, "comm"), []byte("sh\n"), paths.FilePerm644))
	assert.False(t, linuxPIDMatchesAgent(pidNonAgent))

	// Agent PID matched via cmdline, but fd/ directory does not exist (ReadDir error skipped).
	pidNoFD := "10002"
	require.NoError(t, fileutil.MkdirAll(filepath.Join(procDir, pidNoFD), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, pidNoFD, "cmdline"), []byte("/usr/bin/cursor-agent\x00--serve\x00"), paths.FilePerm644))
	assert.True(t, linuxPIDMatchesAgent(pidNoFD))

	// Agent PID matched via comm fallback (empty cmdline), with regular file in fd/ (Readlink error)
	// and symlink pointing outside targetRoot.
	pidCommOnly := "10003"
	commFDDir := filepath.Join(procDir, pidCommOnly, "fd")
	require.NoError(t, fileutil.MkdirAll(commFDDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, pidCommOnly, "cmdline"), []byte{}, paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(procDir, pidCommOnly, "comm"), []byte("claude\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(commFDDir, "0"), []byte("not-a-symlink"), paths.FilePerm644))
	require.NoError(t, fileutil.Symlink("/tmp/unrelated-path", filepath.Join(commFDDir, "1")))
	assert.True(t, linuxPIDMatchesAgent(pidCommOnly))

	// First scan with no matching targetRoot symlink returns (false, nil).
	busy, err = hasOpenAgentFDsLinux(targetRoot, prefix)
	require.NoError(t, err)
	assert.False(t, busy)

	// Add an open FD symlink pointing inside targetRoot -> returns (true, nil).
	require.NoError(t, fileutil.Symlink(filepath.Join(targetRoot, "session.jsonl"), filepath.Join(commFDDir, "3")))
	busy, err = hasOpenAgentFDsLinux(targetRoot, prefix)
	require.NoError(t, err)
	assert.True(t, busy)
}

func TestCleanupCoverageElevation_DarwinLsofEmptyFailureAndPlannerDefault(t *testing.T) {
	// Serial: overrides PATH with fake pgrep/lsof binaries.
	binDir := t.TempDir()
	pgrepPath := filepath.Join(binDir, "pgrep")
	lsofPath := filepath.Join(binDir, "lsof")
	require.NoError(t, fileutil.WriteFile(pgrepPath, []byte("#!/bin/sh\nprintf '999999\\n'\nexit 0\n"), paths.FilePerm755))
	require.NoError(t, fileutil.WriteFile(lsofPath, []byte("#!/bin/sh\nexit 1\n"), paths.FilePerm755))
	t.Setenv("PATH", binDir)

	busy, err := hasOpenAgentFDsDarwin(context.Background(), "/tmp/target-root", "/tmp/target-root/")
	require.NoError(t, err)
	assert.False(t, busy)

	// PurgePlanner.PlanWipe fails closed on an unrecognized PathClass in catalog.
	syntheticPath := filepath.Join(t.TempDir(), "mystery")
	catalog := &VendorPathCatalog{
		home: t.TempDir(),
		goos: goosDarwin,
		entries: []PathEntry{{
			Vendor: VendorCursor,
			Class:  PathClass("unknown_class"),
			Path:   syntheticPath,
		}},
	}
	planner := NewPurgePlanner(catalog)
	plan, err := planner.PlanWipe([]string{syntheticPath})
	require.Error(t, err)
	assert.Nil(t, plan)
	assert.Contains(t, err.Error(), "not in vendor catalog")
}

func TestCleanupCoverageElevation_WaitQuiescentErrorBoundaries(t *testing.T) {
	// Serial: overrides package-level quiescence hooks.
	root := t.TempDir()
	require.FileExists(t, writeAgedWAL(t, root, walQuietPayload, 10*time.Second))

	// WaitPathQuiescent propagates HasOpenAgentFDs probe errors.
	probeErr := errors.New("synthetic agent fd probe error")
	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) {
		return false, probeErr
	})
	ok, err := WaitPathQuiescent(context.Background(), root, DefaultQuietWindow)
	require.ErrorIs(t, err, probeErr)
	assert.False(t, ok)

	// WaitPathQuiescent propagates second snapshotTree error injected between s1 and s2.
	snapRoot := t.TempDir()
	require.FileExists(t, writeAgedWAL(t, snapRoot, walQuietPayload, 10*time.Second))
	lockedSubdir := filepath.Join(snapRoot, "locked-between-snaps")
	prevHook := afterQuiescenceSnapshot1Fn
	afterQuiescenceSnapshot1Fn = func() {
		if mkErr := fileutil.MkdirAll(lockedSubdir, paths.DirPerm755); mkErr != nil {
			t.Errorf("mkdir lockedSubdir: %v", mkErr)
			return
		}
		if chErr := fileutil.Chmod(lockedSubdir, 0o000); chErr != nil {
			t.Errorf("chmod lockedSubdir: %v", chErr)
		}
	}
	t.Cleanup(func() {
		afterQuiescenceSnapshot1Fn = prevHook
		if _, statErr := fileutil.Stat(lockedSubdir); statErr == nil {
			if chErr := fileutil.Chmod(lockedSubdir, paths.DirPerm755); chErr != nil {
				t.Errorf("restore lockedSubdir: %v", chErr)
			}
		}
	})
	ok, err = WaitPathQuiescent(context.Background(), snapRoot, DefaultQuietWindow)
	require.Error(t, err)
	assert.False(t, ok)
}

func TestCleanupCoverageElevation_DryRunAndGateStatErrorBoundaries(t *testing.T) {
	// Serial: modifies HOME and live gate hooks.

	// DryRunPlan fails closed when HOME is unset or whitespace-only.
	t.Setenv("HOME", "")
	_, err := DryRunPlan(DryRunOptions{GOOS: goosDarwin, Vendors: []string{"cursor"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), errHomeRequired)

	t.Setenv("HOME", "   ")
	_, err = DryRunPlan(DryRunOptions{GOOS: goosDarwin, Vendors: []string{"cursor"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), errHomeRequired)

	// withExistingPath propagates non-IsNotExist stat errors (ENOTDIR under a regular file).
	regFile := filepath.Join(t.TempDir(), "regular.txt")
	require.NoError(t, fileutil.WriteFile(regFile, []byte("x"), paths.FilePerm644))
	applied, err := withExistingPath(filepath.Join(regFile, "child"), func(_ os.FileInfo, _ string) (bool, error) {
		return true, nil
	})
	require.Error(t, err)
	assert.False(t, applied)

	// assertLiveGates Gate 3 surfaces non-IsNotExist stat errors when a target turns into a symlink loop after Gate 2.
	gateDir := t.TempDir()
	gateTarget := filepath.Join(gateDir, "target")
	require.NoError(t, fileutil.MkdirAll(gateTarget, paths.DirPerm755))
	loopOther := filepath.Join(gateDir, "loop-other")
	withOpenAgentFDsProbe(t, func(_ context.Context, _ string) (bool, error) {
		if rmErr := fileutil.RemoveAll(gateTarget); rmErr != nil {
			return false, rmErr
		}
		if symErr := fileutil.Symlink(loopOther, gateTarget); symErr != nil {
			return false, symErr
		}
		if symErr := fileutil.Symlink(gateTarget, loopOther); symErr != nil {
			return false, symErr
		}
		return false, nil
	})
	prevQ := pathQuiescerFn
	SetPathQuiescer(func(context.Context, string, time.Duration) (bool, error) { return true, nil })
	t.Cleanup(func() { SetPathQuiescer(prevQ) })
	err = assertLiveGates(context.Background(), nil, []string{gateTarget}, time.Millisecond)
	require.Error(t, err)
}

func TestCleanupCoverageElevation_LivePurgeAndScrubWalkErrorBoundaries(t *testing.T) {
	// Serial: modifies live purge hooks.

	// LivePurge propagates purgeDisposableTarget errors when quiescence is lost during purge phase.
	home := t.TempDir()
	chatsDir := filepath.Join(home, ".cursor", "chats")
	require.NoError(t, fileutil.MkdirAll(chatsDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(chatsDir, "entry.db"), []byte("data"), paths.FilePerm644))

	withOpenAgentFDsProbe(t, func(context.Context, string) (bool, error) { return false, nil })
	prevQ := pathQuiescerFn
	t.Cleanup(func() { SetPathQuiescer(prevQ) })
	var quiescerCalls atomic.Int32
	SetPathQuiescer(func(context.Context, string, time.Duration) (bool, error) {
		if quiescerCalls.Add(1) == 1 {
			return true, nil
		}
		return false, errors.New("quiescence lost during purge")
	})
	_, err := LivePurge(context.Background(), LivePurgeOptions{
		Home:        home,
		GOOS:        goosDarwin,
		Vendors:     []string{"cursor"},
		QuietWindow: time.Millisecond,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "quiescence lost during purge")

	// purgeDisposableTarget propagates removeDisposableFile error when staging path is blocked by a regular file.
	fileHome := t.TempDir()
	claudeDir := filepath.Join(fileHome, ".claude")
	require.NoError(t, fileutil.MkdirAll(claudeDir, paths.DirPerm755))
	historyFile := filepath.Join(claudeDir, "history.jsonl")
	require.NoError(t, fileutil.WriteFile(historyFile, []byte("{}\n"), paths.FilePerm644))
	stagingBlocker := filepath.Join(claudeDir, trashDirPrefix+"file")
	require.NoError(t, fileutil.WriteFile(stagingBlocker, []byte("blocker"), paths.FilePerm644))
	catalog := NewVendorPathCatalog(fileHome, goosDarwin)
	didPurge, err := purgeDisposableTarget(context.Background(), historyFile, catalog, time.Millisecond)
	require.Error(t, err)
	assert.False(t, didPurge)

	// applyScrubTarget tolerates ENOENT when a later sibling directory disappears mid-walk.
	scrubDir := t.TempDir()
	firstSub := filepath.Join(scrubDir, "a_first")
	secondSub := filepath.Join(scrubDir, "b_second")
	require.NoError(t, fileutil.MkdirAll(firstSub, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(secondSub, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(firstSub, pathStateVSCDB), []byte("db1"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(secondSub, pathStateVSCDB), []byte("db2"), paths.FilePerm644))

	prevScrub := scrubPathFn
	SetScrubPath(func(_ context.Context, path string) error {
		if filepath.Dir(path) == firstSub {
			return fileutil.RemoveAll(secondSub)
		}
		return nil
	})
	t.Cleanup(func() { SetScrubPath(prevScrub) })

	didScrub, err := applyScrubTarget(context.Background(), scrubDir)
	require.NoError(t, err)
	assert.True(t, didScrub)
}
