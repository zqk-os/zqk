// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package process

import (
	"os"
	"runtime"
	"testing"
)

func TestParseLinuxProcStatStartTime(t *testing.T) {
	// Standard stat line where comm contains spaces and parentheses.
	statLine := "4242 (agy (worker) 1) S 1 4242 4242 0 -1 4194304 100 0 0 0 5 1 0 0 20 0 4 0 987654321 123456 500 18446744073709551615"
	if got := parseLinuxProcStatStartTime(statLine); got != "987654321" {
		t.Fatalf("parseLinuxProcStatStartTime() = %q, want %q", got, "987654321")
	}

	if got := parseLinuxProcStatStartTime("malformed without paren"); got != "" {
		t.Fatalf("expected empty string for malformed stat line, got %q", got)
	}
	if got := parseLinuxProcStatStartTime("1 (short) S 0 1"); got != "" {
		t.Fatalf("expected empty string for truncated stat line, got %q", got)
	}
}

func TestSameProcessStartTime_FailClosed(t *testing.T) {
	if !SameProcessStartTime("Wed Dec 16 15:04:05 2026", "  Wed  Dec  16   15:04:05 2026 ") {
		t.Fatal("expected normalized identical start times to match")
	}
	if SameProcessStartTime("Wed Dec 16 15:04:05 2026", "Wed Dec 16 15:04:06 2026") {
		t.Fatal("expected distinct start times not to match")
	}
	if SameProcessStartTime("", "Wed Dec 16 15:04:05 2026") {
		t.Fatal("expected empty recorded start time to fail closed")
	}
	if SameProcessStartTime("Wed Dec 16 15:04:05 2026", "") {
		t.Fatal("expected empty live start time to fail closed")
	}
	if SameProcessStartTime("", "") {
		t.Fatal("expected both-empty start times to fail closed")
	}
}

func TestProcessStartTime_SelfPID(t *testing.T) {
	if runtime.GOOS == "windows" {
		if got := ProcessStartTime(os.Getpid()); got != "" {
			t.Fatalf("expected empty start time on windows, got %q", got)
		}
		return
	}
	got := ProcessStartTime(os.Getpid())
	if got == "" {
		t.Fatalf("expected non-empty start time for current process PID %d on %s", os.Getpid(), runtime.GOOS)
	}
	if !SameProcessStartTime(got, ProcessStartTime(os.Getpid())) {
		t.Fatalf("expected stable start time across repeated reads for PID %d", os.Getpid())
	}
	if invalid := ProcessStartTime(0); invalid != "" {
		t.Fatalf("expected empty start time for PID 0, got %q", invalid)
	}
}
