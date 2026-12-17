// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package resourcehygiene

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func restoreReaperTestHooks(t *testing.T) {
	t.Helper()
	origList := listProcessesHook
	origCmd := getCommandLineHook
	origKill := killProcessHook
	origAlive := isProcessAliveHook
	origStart := getProcessStartTimeHook
	origNow := nowReaperHook
	origDaemons := activeDaemonPIDsHook
	t.Cleanup(func() {
		listProcessesHook = origList
		getCommandLineHook = origCmd
		killProcessHook = origKill
		isProcessAliveHook = origAlive
		getProcessStartTimeHook = origStart
		nowReaperHook = origNow
		activeDaemonPIDsHook = origDaemons
	})
}

func TestReapOrphanedProcesses_SiblingAndAncestorIsolation(t *testing.T) {
	restoreReaperTestHooks(t)
	bin := brand.ExecutableName()
	envKey := zqkenv.ProjectRoot().Name()

	baseDir := t.TempDir()
	projRoot := filepath.Join(baseDir, "proj")
	siblingRoot := filepath.Join(baseDir, "proj-2")
	subprojRoot := filepath.Join(projRoot, "subproj")

	t.Run("exact root matched and sibling prefix rejected", func(t *testing.T) {
		runExactRootSiblingIsolationSubtest(t, bin, envKey, projRoot, siblingRoot, subprojRoot)
	})
	t.Run("ancestor root never reaps child subproject daemons", func(t *testing.T) {
		runAncestorRootIsolationSubtest(t, bin, baseDir, projRoot)
	})
	t.Run("project-leased stale wake PIDs enforce project root, start time, daemon lock, and ancestor boundaries", func(t *testing.T) {
		runProjectLeasedWakeIsolationSubtest(t, baseDir)
	})
}

func installCommandReaperMocks(procs []procEntry, cmdLines map[int]string, killed map[int]bool) {
	listProcessesHook = func() ([]procEntry, error) { return procs, nil }
	getCommandLineHook = func(pid int) (string, error) { return cmdLines[pid], nil }
	killProcessHook = func(pid int, sig syscall.Signal) error { killed[pid] = true; return nil }
	isProcessAliveHook = func(pid int) bool { return false }
}

func runExactRootSiblingIsolationSubtest(t *testing.T, bin, envKey, projRoot, siblingRoot, subprojRoot string) {
	t.Helper()
	killed := make(map[int]bool)
	procs := []procEntry{
		{pid: 8101, ppid: 1, exe: bin}, // exact --project-root
		{pid: 8102, ppid: 1, exe: bin}, // exact --project-root=
		{pid: 8103, ppid: 1, exe: bin}, // exact env var
		{pid: 8104, ppid: 1, exe: bin}, // exact <root>/bin/<exe>
		{pid: 8201, ppid: 1, exe: bin}, // sibling --project-root
		{pid: 8202, ppid: 1, exe: bin}, // sibling <root-2>/bin/<exe>
		{pid: 8203, ppid: 1, exe: bin}, // child subproj <root>/subproj/bin/<exe>
		{pid: 8204, ppid: 1, exe: bin}, // child subproj --project-root
	}
	cmdLines := map[int]string{
		8101: "/usr/local/bin/" + bin + " scheduler start --foreground --project-root " + projRoot,
		8102: "/usr/local/bin/" + bin + " ambient daemon --project-root=" + projRoot + "/",
		8103: envKey + "=" + projRoot + " /usr/local/bin/" + bin + " scheduler start --foreground",
		8104: filepath.Join(projRoot, "bin", bin) + " scheduler start --foreground",
		8201: "/usr/local/bin/" + bin + " scheduler start --foreground --project-root " + siblingRoot,
		8202: filepath.Join(siblingRoot, "bin", bin) + " scheduler start --foreground",
		8203: filepath.Join(subprojRoot, "bin", bin) + " scheduler start --foreground",
		8204: filepath.Join(projRoot, "bin", bin) + " scheduler start --foreground --project-root " + subprojRoot,
	}
	installCommandReaperMocks(procs, cmdLines, killed)

	cnt, _, err := ReapOrphanedProcesses(projRoot, false)
	if err != nil {
		t.Fatalf("ReapOrphanedProcesses returned error: %v", err)
	}
	if cnt != 4 {
		t.Fatalf("expected exactly 4 matching processes reaped, got %d (killed=%v)", cnt, killed)
	}
	for _, wantPID := range []int{8101, 8102, 8103, 8104} {
		if !killed[wantPID] {
			t.Errorf("expected exact-root PID %d to be reaped", wantPID)
		}
	}
	for _, forbidPID := range []int{8201, 8202, 8203, 8204} {
		if killed[forbidPID] {
			t.Errorf("sibling/child PID %d (%q) MUST NOT be reaped for root %q", forbidPID, cmdLines[forbidPID], projRoot)
		}
	}
}

func runAncestorRootIsolationSubtest(t *testing.T, bin, baseDir, projRoot string) {
	t.Helper()
	killed := make(map[int]bool)
	procs := []procEntry{
		{pid: 8301, ppid: 1, exe: bin},
		{pid: 8302, ppid: 1, exe: bin},
	}
	cmdLines := map[int]string{
		8301: filepath.Join(projRoot, "bin", bin) + " scheduler start --foreground",
		8302: "/usr/local/bin/" + bin + " ambient daemon --project-root " + projRoot,
	}
	installCommandReaperMocks(procs, cmdLines, killed)

	cnt, _, err := ReapOrphanedProcesses(baseDir, false)
	if err != nil {
		t.Fatalf("ReapOrphanedProcesses returned error: %v", err)
	}
	if cnt != 0 || len(killed) != 0 {
		t.Fatalf("ancestor root %q must reap 0 child daemons, got cnt=%d killed=%v", baseDir, cnt, killed)
	}
}

type wakeIsolationFixture struct {
	leaseRoot        string
	expiredValidPath string
	recycledPath     string
	deadPath         string
	killed           map[int]bool
}

const (
	testPIDExpiredValid   = 91001
	testPIDActiveValid    = 91002
	testPIDSiblingRoot    = 91003
	testPIDRecycledStart  = 91004
	testPIDActiveDaemon   = 91005
	testPIDAncestor       = 91006
	testPIDDeadStaleLease = 91007
)

func setupWakeIsolationFixture(t *testing.T, baseDir string) wakeIsolationFixture {
	t.Helper()
	leaseRoot := filepath.Join(baseDir, "lease-proj")
	otherRoot := filepath.Join(baseDir, "lease-proj-sibling")
	if err := os.MkdirAll(leaseRoot, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherRoot, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	realLock, err := singleton.AcquireDaemonLock(leaseRoot, "scheduler")
	if err != nil {
		t.Fatalf("AcquireDaemonLock failed: %v", err)
	}
	t.Cleanup(func() {
		if relErr := realLock.Release(); relErr != nil {
			t.Errorf("release daemon lock: %v", relErr)
		}
	})

	now := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	expiredAt := now.Add(-2 * time.Minute).Format(time.RFC3339Nano)
	activeAt := now.Add(5 * time.Minute).Format(time.RFC3339Nano)

	writeLease := func(lease process.WakeLease) string {
		p, wErr := process.WriteWakeLease(leaseRoot, lease)
		if wErr != nil {
			t.Fatalf("WriteWakeLease(%d): %v", lease.PID, wErr)
		}
		return p
	}

	fx := wakeIsolationFixture{
		leaseRoot: leaseRoot,
		killed:    make(map[int]bool),
	}
	fx.expiredValidPath = writeLease(process.WakeLease{PID: testPIDExpiredValid, ProjectRoot: leaseRoot, ConversationID: "conv-stale", Command: "agy", StartTime: "START-91001", ExpiresAt: expiredAt})
	writeLease(process.WakeLease{PID: testPIDActiveValid, ProjectRoot: leaseRoot, ConversationID: "conv-live", Command: "agy", StartTime: "START-91002", ExpiresAt: activeAt})
	writeLease(process.WakeLease{PID: testPIDSiblingRoot, ProjectRoot: otherRoot, ConversationID: "conv-sibling", Command: "agy", StartTime: "START-91003", ExpiresAt: expiredAt})
	fx.recycledPath = writeLease(process.WakeLease{PID: testPIDRecycledStart, ProjectRoot: leaseRoot, ConversationID: "conv-recycled", Command: "agy", StartTime: "START-OLD-91004", ExpiresAt: expiredAt})
	writeLease(process.WakeLease{PID: testPIDActiveDaemon, ProjectRoot: leaseRoot, ConversationID: "conv-daemon", Command: "agy", StartTime: "START-91005", ExpiresAt: expiredAt})
	writeLease(process.WakeLease{PID: testPIDAncestor, ProjectRoot: leaseRoot, ConversationID: "conv-ancestor", Command: "agy", StartTime: "START-91006", ExpiresAt: expiredAt})
	fx.deadPath = writeLease(process.WakeLease{PID: testPIDDeadStaleLease, ProjectRoot: leaseRoot, ConversationID: "conv-dead", Command: "agy", StartTime: "START-91007", ExpiresAt: expiredAt})

	selfPID := os.Getpid()
	listProcessesHook = func() ([]procEntry, error) {
		return []procEntry{{pid: selfPID, ppid: testPIDAncestor, exe: "go-test"}, {pid: testPIDAncestor, ppid: 1, exe: "zsh"}}, nil
	}
	getCommandLineHook = func(pid int) (string, error) { return "", nil }
	nowReaperHook = func() time.Time { return now }
	activeDaemonPIDsHook = func(root string) (map[string]int, error) {
		active, aErr := singleton.ActiveDaemonPIDs(root)
		if aErr != nil {
			return nil, aErr
		}
		active["overseer"] = testPIDActiveDaemon
		return active, nil
	}
	killProcessHook = func(pid int, sig syscall.Signal) error { fx.killed[pid] = true; return nil }
	isProcessAliveHook = func(pid int) bool { return pid != testPIDDeadStaleLease && !fx.killed[pid] }
	startTimes := map[int]string{
		testPIDExpiredValid:  "START-91001",
		testPIDActiveValid:   "START-91002",
		testPIDSiblingRoot:   "START-91003",
		testPIDRecycledStart: "START-RECYCLED-DIFFERENT",
		testPIDActiveDaemon:  "START-91005",
		testPIDAncestor:      "START-91006",
	}
	getProcessStartTimeHook = func(pid int) string { return startTimes[pid] }
	return fx
}

func runProjectLeasedWakeIsolationSubtest(t *testing.T, baseDir string) {
	t.Helper()
	fx := setupWakeIsolationFixture(t, baseDir)

	dryCnt, _, err := ReapOrphanedProcesses(fx.leaseRoot, true)
	if err != nil {
		t.Fatalf("dry-run ReapOrphanedProcesses error: %v", err)
	}
	if dryCnt != 1 || len(fx.killed) != 0 {
		t.Fatalf("dry-run expected cnt=1 killed=0, got cnt=%d killed=%v", dryCnt, fx.killed)
	}
	if _, statErr := os.Stat(fx.expiredValidPath); statErr != nil {
		t.Fatalf("dry-run must not remove lease file: %v", statErr)
	}

	liveCnt, _, err := ReapOrphanedProcesses(fx.leaseRoot, false)
	if err != nil {
		t.Fatalf("live ReapOrphanedProcesses error: %v", err)
	}
	if liveCnt != 1 || !fx.killed[testPIDExpiredValid] || len(fx.killed) != 1 {
		t.Fatalf("expected ONLY testPIDExpiredValid (%d) killed, got cnt=%d killed=%v", testPIDExpiredValid, liveCnt, fx.killed)
	}
	for _, protectedPID := range []int{testPIDActiveValid, testPIDSiblingRoot, testPIDRecycledStart, testPIDActiveDaemon, testPIDAncestor, testPIDDeadStaleLease} {
		if fx.killed[protectedPID] {
			t.Errorf("protected PID %d MUST NOT be killed", protectedPID)
		}
	}
	for _, pruned := range []string{fx.expiredValidPath, fx.recycledPath, fx.deadPath} {
		if _, statErr := os.Stat(pruned); !os.IsNotExist(statErr) {
			t.Errorf("expected stale lease %s pruned after live reap, stat err=%v", pruned, statErr)
		}
	}
}
