// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package process

import (
	"os"
	"strings"
	"testing"
	"time"
)

// cov85AbsentPID exceeds the maximum PID on Linux (4194304) and Darwin (99999),
// so ps always reports it as missing and exits non-zero.
const cov85AbsentPID = 999999999

func TestProcessCommandLineForOS_PsFallbackOnNonLinuxUnix(t *testing.T) {
	t.Parallel()

	sleepCalls := 0
	countSleep := func(time.Duration) { sleepCalls++ }
	procRoot := t.TempDir()

	got := processCommandLineForOS("darwin", os.Getpid(), procRoot, countSleep)
	if got == "" {
		t.Fatalf("ps fallback returned empty command line for current PID %d", os.Getpid())
	}
	if !strings.Contains(got, "process.test") && !strings.Contains(got, os.Args[0]) {
		t.Fatalf("ps fallback command line %q does not name the test binary %q", got, os.Args[0])
	}
	if sleepCalls != 0 {
		t.Fatalf("ps fallback must not use the /proc retry sleep, got %d calls", sleepCalls)
	}
	if missing := processCommandLineForOS("freebsd", cov85AbsentPID, procRoot, countSleep); missing != "" {
		t.Fatalf("ps fallback for absent PID = %q, want empty", missing)
	}
}

func TestProcessStartTimeForOS_PsFallbackOnNonLinuxUnix(t *testing.T) {
	t.Parallel()

	procRoot := t.TempDir()
	first := processStartTimeForOS("darwin", os.Getpid(), procRoot)
	if first == "" {
		t.Fatalf("ps lstart fallback returned empty start time for current PID %d", os.Getpid())
	}
	if first != NormalizeStartTimeToken(first) {
		t.Fatalf("ps lstart fallback returned unnormalized token %q", first)
	}
	if !SameProcessStartTime(first, processStartTimeForOS("darwin", os.Getpid(), procRoot)) {
		t.Fatalf("ps lstart fallback is not stable across reads: %q", first)
	}
	if missing := processStartTimeForOS("freebsd", cov85AbsentPID, procRoot); missing != "" {
		t.Fatalf("ps lstart fallback for absent PID = %q, want empty", missing)
	}
}
