// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package resourcehygiene

import (
	"path/filepath"
	"syscall"
	"testing"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestReapOrphanedProcesses_SiblingAndAncestorIsolation(t *testing.T) {
	bin := brand.ExecutableName()
	envKey := zqkenv.ProjectRoot().Name()

	origList := listProcessesHook
	origCmd := getCommandLineHook
	origKill := killProcessHook
	origAlive := isProcessAliveHook
	defer func() {
		listProcessesHook = origList
		getCommandLineHook = origCmd
		killProcessHook = origKill
		isProcessAliveHook = origAlive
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
}
