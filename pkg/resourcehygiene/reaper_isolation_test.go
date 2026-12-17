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

func TestReapOrphanedProcesses_SiblingAndAncestorIsolation(t *testing.T) {
	bin := brand.ExecutableName()
	envKey := zqkenv.ProjectRoot().Name()

	origList := listProcessesHook
	origCmd := getCommandLineHook
	origKill := killProcessHook
	origAlive := isProcessAliveHook
	origStart := getProcessStartTimeHook
	origNow := nowReaperHook
	origDaemons := activeDaemonPIDsHook
	defer func() {
		listProcessesHook = origList
		getCommandLineHook = origCmd
		killProcessHook = origKill
		isProcessAliveHook = origAlive
		getProcessStartTimeHook = origStart
		nowReaperHook = origNow
		activeDaemonPIDsHook = origDaemons
	}()

	baseDir := t.TempDir()
	projRoot := filepath.Join(baseDir, "proj")
	siblingRoot := filepath.Join(baseDir, "proj-2")
	subprojRoot := filepath.Join(projRoot, "subproj")

	t.Run("exact root matched and sibling prefix rejected", func(t *testing.T) {
		killed := make(map[int]bool)
		listProcessesHook = func() ([]procEntry, error) {
			return []procEntry{
				{pid: 8101, ppid: 1, exe: bin}, // exact --project-root
				{pid: 8102, ppid: 1, exe: bin}, // exact --project-root=
				{pid: 8103, ppid: 1, exe: bin}, // exact env var
				{pid: 8104, ppid: 1, exe: bin}, // exact <root>/bin/<exe>
				{pid: 8201, ppid: 1, exe: bin}, // sibling --project-root
				{pid: 8202, ppid: 1, exe: bin}, // sibling <root-2>/bin/<exe>
				{pid: 8203, ppid: 1, exe: bin}, // child subproj <root>/subproj/bin/<exe>
				{pid: 8204, ppid: 1, exe: bin}, // child subproj --project-root
			}, nil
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
		getCommandLineHook = func(pid int) (string, error) {
			return cmdLines[pid], nil
		}
		killProcessHook = func(pid int, sig syscall.Signal) error {
			killed[pid] = true
			return nil
		}
		isProcessAliveHook = func(pid int) bool {
			return false
		}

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
	})

	t.Run("ancestor root never reaps child subproject daemons", func(t *testing.T) {
		killed := make(map[int]bool)
		listProcessesHook = func() ([]procEntry, error) {
			return []procEntry{
				{pid: 8301, ppid: 1, exe: bin},
				{pid: 8302, ppid: 1, exe: bin},
			}, nil
		}
		cmdLines := map[int]string{
			8301: filepath.Join(projRoot, "bin", bin) + " scheduler start --foreground",
			8302: "/usr/local/bin/" + bin + " ambient daemon --project-root " + projRoot,
		}
		getCommandLineHook = func(pid int) (string, error) {
			return cmdLines[pid], nil
		}
		killProcessHook = func(pid int, sig syscall.Signal) error {
			killed[pid] = true
			return nil
		}
		isProcessAliveHook = func(pid int) bool {
			return false
		}

		cnt, _, err := ReapOrphanedProcesses(baseDir, false)
		if err != nil {
			t.Fatalf("ReapOrphanedProcesses returned error: %v", err)
		}
		if cnt != 0 || len(killed) != 0 {
			t.Fatalf("ancestor root %q must reap 0 child daemons, got cnt=%d killed=%v", baseDir, cnt, killed)
		}
	})

	t.Run("project-leased stale wake PIDs enforce project root, start time, daemon lock, and ancestor boundaries", func(t *testing.T) {
		leaseRoot := filepath.Join(baseDir, "lease-proj")
		otherRoot := filepath.Join(baseDir, "lease-proj-sibling")
		if err := os.MkdirAll(leaseRoot, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(otherRoot, paths.DirPerm755); err != nil {
			t.Fatal(err)
		}

		// Acquire a real singleton lock to verify active daemon protection end-to-end as well.
		realLock, err := singleton.AcquireDaemonLock(leaseRoot, "scheduler")
		if err != nil {
			t.Fatalf("AcquireDaemonLock failed: %v", err)
		}
		defer func() { _ = realLock.Release() }()

		now := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
		expiredAt := now.Add(-2 * time.Minute).Format(time.RFC3339Nano)
		activeAt := now.Add(5 * time.Minute).Format(time.RFC3339Nano)

		const (
			pidExpiredValid   = 91001 // expired, exact root, exact start time -> MUST BE REAPED
			pidActiveValid    = 91002 // unexpired, exact root -> MUST NOT BE REAPED
			pidSiblingRoot    = 91003 // expired, sibling root -> MUST NOT BE REAPED
			pidRecycledStart  = 91004 // expired, exact root, mismatched start time -> MUST NOT BE REAPED (lease pruned)
			pidActiveDaemon   = 91005 // expired, exact root, active daemon lock -> MUST NOT BE REAPED
			pidAncestor       = 91006 // expired, exact root, ancestor of self -> MUST NOT BE REAPED
			pidDeadStaleLease = 91007 // dead process -> MUST NOT BE KILLED (lease pruned)
		)

		writeLease := func(lease process.WakeLease) string {
			p, wErr := process.WriteWakeLease(leaseRoot, lease)
			if wErr != nil {
				t.Fatalf("WriteWakeLease(%d): %v", lease.PID, wErr)
			}
			return p
		}

		expiredValidPath := writeLease(process.WakeLease{
			PID: pidExpiredValid, ProjectRoot: leaseRoot, ConversationID: "conv-stale",
			Command: "agy", StartTime: "START-91001", ExpiresAt: expiredAt,
		})
		writeLease(process.WakeLease{
			PID: pidActiveValid, ProjectRoot: leaseRoot, ConversationID: "conv-live",
			Command: "agy", StartTime: "START-91002", ExpiresAt: activeAt,
		})
		writeLease(process.WakeLease{
			PID: pidSiblingRoot, ProjectRoot: otherRoot, ConversationID: "conv-sibling",
			Command: "agy", StartTime: "START-91003", ExpiresAt: expiredAt,
		})
		recycledPath := writeLease(process.WakeLease{
			PID: pidRecycledStart, ProjectRoot: leaseRoot, ConversationID: "conv-recycled",
			Command: "agy", StartTime: "START-OLD-91004", ExpiresAt: expiredAt,
		})
		writeLease(process.WakeLease{
			PID: pidActiveDaemon, ProjectRoot: leaseRoot, ConversationID: "conv-daemon",
			Command: "agy", StartTime: "START-91005", ExpiresAt: expiredAt,
		})
		writeLease(process.WakeLease{
			PID: pidAncestor, ProjectRoot: leaseRoot, ConversationID: "conv-ancestor",
			Command: "agy", StartTime: "START-91006", ExpiresAt: expiredAt,
		})
		deadPath := writeLease(process.WakeLease{
			PID: pidDeadStaleLease, ProjectRoot: leaseRoot, ConversationID: "conv-dead",
			Command: "agy", StartTime: "START-91007", ExpiresAt: expiredAt,
		})

		selfPID := os.Getpid()
		listProcessesHook = func() ([]procEntry, error) {
			return []procEntry{
				{pid: selfPID, ppid: pidAncestor, exe: "go-test"},
				{pid: pidAncestor, ppid: 1, exe: "zsh"},
			}, nil
		}
		getCommandLineHook = func(pid int) (string, error) { return "", nil }
		nowReaperHook = func() time.Time { return now }
		activeDaemonPIDsHook = func(root string) (map[string]int, error) {
			active, aErr := singleton.ActiveDaemonPIDs(root)
			if aErr != nil {
				return nil, aErr
			}
			active["overseer"] = pidActiveDaemon
			return active, nil
		}

		killed := make(map[int]bool)
		killProcessHook = func(pid int, sig syscall.Signal) error {
			killed[pid] = true
			return nil
		}
		isProcessAliveHook = func(pid int) bool {
			if pid == pidDeadStaleLease {
				return false
			}
			return !killed[pid]
		}
		getProcessStartTimeHook = func(pid int) string {
			switch pid {
			case pidExpiredValid:
				return "START-91001"
			case pidActiveValid:
				return "START-91002"
			case pidSiblingRoot:
				return "START-91003"
			case pidRecycledStart:
				return "START-RECYCLED-DIFFERENT"
			case pidActiveDaemon:
				return "START-91005"
			case pidAncestor:
				return "START-91006"
			default:
				return ""
			}
		}

		// Dry-run identifies only pidExpiredValid and does not kill or remove lease files.
		dryCnt, _, err := ReapOrphanedProcesses(leaseRoot, true)
		if err != nil {
			t.Fatalf("dry-run ReapOrphanedProcesses error: %v", err)
		}
		if dryCnt != 1 || len(killed) != 0 {
			t.Fatalf("dry-run expected cnt=1 killed=0, got cnt=%d killed=%v", dryCnt, killed)
		}
		if _, statErr := os.Stat(expiredValidPath); statErr != nil {
			t.Fatalf("dry-run must not remove lease file: %v", statErr)
		}

		// Live run terminates ONLY pidExpiredValid and prunes dead/recycled stale leases.
		liveCnt, _, err := ReapOrphanedProcesses(leaseRoot, false)
		if err != nil {
			t.Fatalf("live ReapOrphanedProcesses error: %v", err)
		}
		if liveCnt != 1 || !killed[pidExpiredValid] || len(killed) != 1 {
			t.Fatalf("expected ONLY pidExpiredValid (%d) killed, got cnt=%d killed=%v", pidExpiredValid, liveCnt, killed)
		}
		for _, protectedPID := range []int{pidActiveValid, pidSiblingRoot, pidRecycledStart, pidActiveDaemon, pidAncestor, pidDeadStaleLease} {
			if killed[protectedPID] {
				t.Errorf("protected PID %d MUST NOT be killed", protectedPID)
			}
		}
		for _, pruned := range []string{expiredValidPath, recycledPath, deadPath} {
			if _, statErr := os.Stat(pruned); !os.IsNotExist(statErr) {
				t.Errorf("expected stale lease %s pruned after live reap, stat err=%v", pruned, statErr)
			}
		}
	})
}
