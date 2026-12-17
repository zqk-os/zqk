// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package process

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	procStartTimeTimeout   = 2 * time.Second
	linuxStatStartTimeIdx  = 19 // 0-based index after the closing ')' of comm (field 22 overall)
	linuxProcStatFormat    = "/proc/%d/stat"
	psLStartFlag           = "lstart="
	startTimeEmptySentinel = ""
)

// ProcessStartTime returns a normalized, OS-native creation-time fingerprint for pid
// used to detect PID recycling before signaling or deduplicating processes.
//
//   - Linux: returns the kernel starttime tick counter from /proc/<pid>/stat (field 22).
//   - Darwin / BSD / Unix: returns the normalized `ps -o lstart= -p <pid>` timestamp.
//   - Windows or exited/uninspectable PIDs: returns an empty string (callers must fail closed).
func ProcessStartTime(pid int) string {
	if pid <= 0 {
		return startTimeEmptySentinel
	}
	switch runtime.GOOS {
	case "linux":
		data, err := fileutil.ReadFile(fmt.Sprintf(linuxProcStatFormat, pid))
		if err != nil || len(data) == 0 {
			return startTimeEmptySentinel
		}
		return parseLinuxProcStatStartTime(string(data))
	case "windows":
		return startTimeEmptySentinel
	default:
		ctx, cancel := context.WithTimeout(context.Background(), procStartTimeTimeout)
		defer cancel()
		out, err := execwrap.CommandContext(ctx, "ps", "-o", psLStartFlag, "-p", strconv.Itoa(pid)).Output()
		if err != nil {
			return startTimeEmptySentinel
		}
		return NormalizeStartTimeToken(string(out))
	}
}

// parseLinuxProcStatStartTime extracts field 22 (starttime) from a /proc/<pid>/stat line,
// safely handling comm fields containing spaces or parentheses by splitting on the last ')'.
func parseLinuxProcStatStartTime(statLine string) string {
	closeParen := strings.LastIndexByte(statLine, ')')
	if closeParen < 0 || closeParen+1 >= len(statLine) {
		return startTimeEmptySentinel
	}
	fields := strings.Fields(statLine[closeParen+1:])
	if len(fields) <= linuxStatStartTimeIdx {
		return startTimeEmptySentinel
	}
	return NormalizeStartTimeToken(fields[linuxStatStartTimeIdx])
}

// NormalizeStartTimeToken collapses whitespace on an OS start-time string for deterministic matching.
func NormalizeStartTimeToken(raw string) string {
	parts := strings.Fields(strings.TrimSpace(raw))
	if len(parts) == 0 {
		return startTimeEmptySentinel
	}
	return strings.Join(parts, " ")
}

// SameProcessStartTime reports whether two start-time fingerprints identify the exact same
// process incarnation. Returns false (fail-closed) when either fingerprint is empty.
func SameProcessStartTime(recorded, live string) bool {
	a := NormalizeStartTimeToken(recorded)
	b := NormalizeStartTimeToken(live)
	if a == startTimeEmptySentinel || b == startTimeEmptySentinel {
		return false
	}
	return a == b
}
