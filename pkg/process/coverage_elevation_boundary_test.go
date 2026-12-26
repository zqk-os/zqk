// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package process

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mitchellh/go-ps"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestProcessCommandLineForOS_LinuxAndWindowsBoundaries(t *testing.T) {
	t.Parallel()

	procRoot := t.TempDir()
	pidDir := filepath.Join(procRoot, "4242")
	if err := fileutil.MkdirAll(pidDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	cmdlineFile := filepath.Join(pidDir, "cmdline")
	if err := fileutil.WriteStandardFile(cmdlineFile, []byte("zqk\x00daemon\x00--flag\x00")); err != nil {
		t.Fatal(err)
	}

	got := processCommandLineForOS("linux", 4242, procRoot, nil)
	if got != "zqk daemon --flag" {
		t.Fatalf("linux cmdline = %q, want %q", got, "zqk daemon --flag")
	}

	// Missing proc dir fails fast without retrying.
	sleepCalls := 0
	noOpSleep := func(time.Duration) { sleepCalls++ }
	if got := processCommandLineForOS("linux", 9999, procRoot, noOpSleep); got != "" {
		t.Fatalf("missing linux proc dir = %q, want empty", got)
	}
	if sleepCalls != 0 {
		t.Fatalf("expected 0 retries for missing proc dir, got %d", sleepCalls)
	}

	// Existing proc dir with empty cmdline retries 5 times then returns empty.
	emptyDir := filepath.Join(procRoot, "4243")
	if err := fileutil.MkdirAll(emptyDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(emptyDir, "cmdline"), nil); err != nil {
		t.Fatal(err)
	}
	if got := processCommandLineForOS("linux", 4243, procRoot, noOpSleep); got != "" {
		t.Fatalf("empty linux cmdline = %q, want empty", got)
	}
	if sleepCalls != 5 {
		t.Fatalf("expected 5 retries for empty cmdline, got %d", sleepCalls)
	}

	// Windows returns empty without invoking ps.
	if got := processCommandLineForOS("windows", os.Getpid(), procRoot, noOpSleep); got != "" {
		t.Fatalf("windows cmdline = %q, want empty", got)
	}
}

func TestProcessStartTimeForOS_LinuxAndWindowsBoundaries(t *testing.T) {
	t.Parallel()

	procRoot := t.TempDir()
	pidDir := filepath.Join(procRoot, "5150")
	if err := fileutil.MkdirAll(pidDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	statLine := "5150 (zqk worker) S 1 5150 5150 0 -1 4194304 100 0 0 0 1 2 0 0 20 0 1 0 987654321 1000 50\n"
	if err := fileutil.WriteStandardFile(filepath.Join(pidDir, "stat"), []byte(statLine)); err != nil {
		t.Fatal(err)
	}

	if got := processStartTimeForOS("linux", 5150, procRoot); got != "987654321" {
		t.Fatalf("linux stat starttime = %q, want %q", got, "987654321")
	}
	if got := processStartTimeForOS("linux", 5151, procRoot); got != "" {
		t.Fatalf("missing linux stat = %q, want empty", got)
	}
	emptyDir := filepath.Join(procRoot, "5152")
	if err := fileutil.MkdirAll(emptyDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(emptyDir, "stat"), nil); err != nil {
		t.Fatal(err)
	}
	if got := processStartTimeForOS("linux", 5152, procRoot); got != "" {
		t.Fatalf("empty linux stat = %q, want empty", got)
	}
	if got := processStartTimeForOS("windows", os.Getpid(), procRoot); got != "" {
		t.Fatalf("windows starttime = %q, want empty", got)
	}
}

func TestParentProcessNameForOS_LinuxWindowsPsFallbackAndBrandPrefix(t *testing.T) {
	t.Parallel()

	procRoot := t.TempDir()
	pidDir := filepath.Join(procRoot, "6160")
	if err := fileutil.MkdirAll(pidDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(pidDir, "comm"), []byte("zqk-daemon\n")); err != nil {
		t.Fatal(err)
	}

	nilFinder := func(int) (ps.Process, error) { return nil, nil }
	if got := parentProcessNameForOS("linux", 6160, procRoot, nilFinder); got != "zqk-daemon" {
		t.Fatalf("linux comm = %q, want %q", got, "zqk-daemon")
	}
	if got := parentProcessNameForOS("windows", os.Getpid(), procRoot, nilFinder); got != "" {
		t.Fatalf("windows parent name = %q, want empty", got)
	}
	// When go-ps returns nil on Unix, falls back to ps -p <pid> -o comm=.
	if got := parentProcessNameForOS("darwin", os.Getpid(), procRoot, nilFinder); got == "" {
		t.Fatal("expected ps fallback to return non-empty comm for current PID")
	}
	// Non-product parent with empty ourName exercises brandPrefix fallback branch.
	if isParentNameZqk("unrelated-shell", "") {
		t.Fatal("expected unrelated-shell with empty ourName to return false")
	}
}
