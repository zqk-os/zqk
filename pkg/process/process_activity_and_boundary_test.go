// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package process

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type stubFormatFlags struct {
	val string
	err error
}

func (s stubFormatFlags) GetString(name string) (string, error) {
	if name == "format" {
		return s.val, s.err
	}
	return "", nil
}

func TestCheckContextActivityAndFormat_ActiveAndCanceled(t *testing.T) {
	before := time.Now().Add(-time.Second)
	if err := CheckContextActivity(t.Context()); err != nil {
		t.Fatalf("CheckContextActivity(active) error = %v", err)
	}
	if last := GetLastMeaningfulActivity(); last.Before(before) {
		t.Fatalf("expected meaningful activity %v after %v", last, before)
	}

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := CheckContextActivity(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("CheckContextActivity(canceled) = %v, want context.Canceled", err)
	}

	gotFmt, err := CheckContextActivityAndFormat(t.Context(), stubFormatFlags{val: "json"})
	if err != nil {
		t.Fatalf("CheckContextActivityAndFormat(active) error = %v", err)
	}
	if gotFmt != "json" {
		t.Fatalf("format = %q, want %q", gotFmt, "json")
	}

	gotFmt, err = CheckContextActivityAndFormat(canceledCtx, stubFormatFlags{val: "json"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("CheckContextActivityAndFormat(canceled) err = %v, want context.Canceled", err)
	}
	if gotFmt != "" {
		t.Fatalf("format on canceled context = %q, want empty", gotFmt)
	}

	flagErr := errors.New("missing format flag")
	gotFmt, err = CheckContextActivityAndFormat(t.Context(), stubFormatFlags{err: flagErr})
	if !errors.Is(err, flagErr) {
		t.Fatalf("CheckContextActivityAndFormat(flag error) err = %v, want %v", err, flagErr)
	}
	if gotFmt != "" {
		t.Fatalf("format on flag error = %q, want empty", gotFmt)
	}
}

func TestIsParentNameZqk_MatchingAndExeSuffix(t *testing.T) {
	t.Parallel()

	if isParentNameZqk("", "zqk") {
		t.Fatal("expected empty parent name to return false")
	}
	if !isParentNameZqk("ZQK.EXE", "zqk") {
		t.Fatal("expected uppercase .exe parent name to match")
	}
	if !isParentNameZqk("custom-bin", "custom-bin") {
		t.Fatal("expected exact match with our executable name")
	}
	if !isParentNameZqk("zqk-scheduler", "") {
		t.Fatal("expected role symlink prefix to match fallback brand executable name")
	}
	if isParentNameZqk("bash", "zqk") {
		t.Fatal("expected unrelated shell parent name to return false")
	}
	if got := stripExeSuffix("tool.EXE"); got != "tool" {
		t.Fatalf("stripExeSuffix(tool.EXE) = %q, want %q", got, "tool")
	}
	if got := stripExeSuffix(".exe"); got != ".exe" {
		t.Fatalf("stripExeSuffix(.exe) = %q, want %q", got, ".exe")
	}
}

func TestDisconnectTimeoutMonitor_NestedRefCounting(t *testing.T) {
	if IsTimeoutMonitorDisconnected() {
		t.Fatal("expected monitor connected before test")
	}

	var calls int
	outer := DisconnectTimeoutMonitor(func() { calls++ })
	inner := DisconnectTimeoutMonitor(func() { calls++ }, nil)

	if !IsTimeoutMonitorDisconnected() {
		t.Fatal("expected monitor disconnected while nested")
	}

	// Releasing inner must keep monitor disconnected and defer callbacks.
	inner()
	inner() // idempotent
	if !IsTimeoutMonitorDisconnected() {
		t.Fatal("expected monitor to remain disconnected after inner reconnect")
	}
	if calls != 0 {
		t.Fatalf("expected 0 callbacks before outer reconnect, got %d", calls)
	}

	outer()
	if IsTimeoutMonitorDisconnected() {
		t.Fatal("expected monitor reconnected after outer reconnect")
	}
	if calls != 2 {
		t.Fatalf("expected 2 callbacks invoked on final reconnect, got %d", calls)
	}

	// Defensive underflow clamp: if depth reaches negative on reconnect, it clamps back to 0.
	underflow := DisconnectTimeoutMonitor()
	timeoutMonitorDisconnectDepth.Store(0)
	underflow()
	if IsTimeoutMonitorDisconnected() || timeoutMonitorDisconnectDepth.Load() != 0 {
		t.Fatalf("expected depth clamped to 0, got %d", timeoutMonitorDisconnectDepth.Load())
	}
}

func TestIsAncestorPID_CacheCyclesAndFallback(t *testing.T) {
	procTableMu.Lock()
	savedCache := procTableCache
	savedTime := procTableTime
	procTableCache = map[int]int{
		900103: 900102,
		900102: 900101,
		900101: 1,
		900201: 900202,
		900202: 900201,
		900301: 900301,
		900401: 0,
	}
	procTableTime = time.Now()
	procTableMu.Unlock()

	t.Cleanup(func() {
		procTableMu.Lock()
		procTableCache = savedCache
		procTableTime = savedTime
		procTableMu.Unlock()
	})

	if !IsAncestorPID(900101, 900103) {
		t.Fatal("expected 900101 to be an ancestor of 900103")
	}
	if !IsAncestorPID(1, 900103) {
		t.Fatal("expected init pid 1 to be an ancestor of 900103")
	}
	if IsAncestorPID(900999, 900201) {
		t.Fatal("expected pid cycle to terminate and return false")
	}
	if IsAncestorPID(900999, 900301) {
		t.Fatal("expected self-loop pid to terminate and return false")
	}
	if IsAncestorPID(900999, 900401) {
		t.Fatal("expected zero-parent pid to terminate and return false")
	}
	if IsAncestorPID(900101, 999999998) {
		t.Fatal("expected uncached nonexistent pid to return false")
	}
	if IsAncestorPID(-1, 900103) || IsAncestorPID(900101, -1) {
		t.Fatal("expected negative pids to return false")
	}

	// Expire the cache and confirm getCachedPPIDMap refreshes cleanly.
	procTableMu.Lock()
	procTableTime = time.Now().Add(-10 * time.Second)
	procTableMu.Unlock()

	refreshed := getCachedPPIDMap()
	if refreshed == nil {
		t.Fatal("expected non-nil refreshed ppid map")
	}
	if _, ok := refreshed[os.Getpid()]; !ok {
		t.Fatalf("expected refreshed ppid map to contain self pid %d", os.Getpid())
	}
}

func TestProcessStartTime_NegativeAndNonexistentPID(t *testing.T) {
	t.Parallel()

	if got := ProcessStartTime(-1); got != "" {
		t.Fatalf("ProcessStartTime(-1) = %q, want empty", got)
	}
	if got := ProcessStartTime(0); got != "" {
		t.Fatalf("ProcessStartTime(0) = %q, want empty", got)
	}
	if got := ProcessStartTime(999999999); got != "" {
		t.Fatalf("ProcessStartTime(999999999) = %q, want empty", got)
	}
	if got := NormalizeStartTimeToken("  \t\n  "); got != "" {
		t.Fatalf("NormalizeStartTimeToken(whitespace) = %q, want empty", got)
	}
}

func TestCmdLineBelongsToProjectRoot_EnvPrefixSkipAndEmptyTokens(t *testing.T) {
	t.Parallel()

	if !CmdLineBelongsToProjectRoot("FOO=bar BAZ=qux /tmp/proj/bin/zqk daemon run", "daemon", "/tmp/proj") {
		t.Fatal("expected leading non-root env vars to be skipped before executable check")
	}
	if CmdLineBelongsToProjectRoot("FOO=bar BAZ=qux", "", "/tmp/proj") {
		t.Fatal("expected env-only command line without executable to return false")
	}
	if CmdLineBelongsToProjectRoot("   \t  ", "", "/tmp/proj") {
		t.Fatal("expected whitespace-only command line to return false")
	}
	if !CmdLineBelongsToProjectRoot("/tmp/proj/bin/zqk=v1 daemon", "daemon", "/tmp/proj") {
		t.Fatal("expected absolute path containing '=' to be treated as executable, not env var")
	}
}

func TestWakeLease_ValidationDefaultsAndCorruptFiles(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	if got := CanonicalProjectRoot(""); got != "" {
		t.Fatalf("CanonicalProjectRoot(empty) = %q, want empty", got)
	}
	if got := CanonicalProjectRoot("   "); got != "" {
		t.Fatalf("CanonicalProjectRoot(spaces) = %q, want empty", got)
	}
	nonExistent := filepath.Join(root, "does-not-exist", "nested")
	if got := CanonicalProjectRoot(nonExistent); got != filepath.Clean(nonExistent) {
		t.Fatalf("CanonicalProjectRoot(nonExistent) = %q, want %q", got, filepath.Clean(nonExistent))
	}
	if SameCanonicalProjectRoot("", root) || SameCanonicalProjectRoot(root, "") || SameCanonicalProjectRoot(" ", " ") {
		t.Fatal("expected SameCanonicalProjectRoot to return false when either path is empty")
	}

	if _, err := WriteWakeLease("", WakeLease{PID: 100}); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}
	if _, err := WriteWakeLease(root, WakeLease{PID: 0}); err == nil {
		t.Fatal("expected error for pid 0")
	}
	if _, err := WriteWakeLease(root, WakeLease{PID: -7}); err == nil {
		t.Fatal("expected error for negative pid")
	}

	leasePath, err := WriteWakeLease(root, WakeLease{PID: 12345})
	if err != nil {
		t.Fatalf("WriteWakeLease defaults error = %v", err)
	}
	got, err := ReadWakeLease(leasePath)
	if err != nil {
		t.Fatalf("ReadWakeLease defaults error = %v", err)
	}
	if got.SchemaVersion != WakeLeaseSchemaVersion {
		t.Fatalf("SchemaVersion = %q, want %q", got.SchemaVersion, WakeLeaseSchemaVersion)
	}
	if !SameCanonicalProjectRoot(got.ProjectRoot, root) {
		t.Fatalf("ProjectRoot = %q, want canonical %q", got.ProjectRoot, root)
	}
	if got.StartedAt == "" || got.ExpiresAt == "" {
		t.Fatalf("expected default StartedAt/ExpiresAt populated, got %+v", got)
	}

	if _, err := ReadWakeLease(filepath.Join(root, "missing.json")); err == nil {
		t.Fatal("expected error reading missing wake lease")
	}
	corruptPath := filepath.Join(root, "corrupt.json")
	if err := fileutil.WriteSecureFile(corruptPath, []byte("{not-valid-json")); err != nil {
		t.Fatalf("write corrupt lease: %v", err)
	}
	if _, err := ReadWakeLease(corruptPath); err == nil {
		t.Fatal("expected error parsing corrupt wake lease")
	}
}

func TestWakeLease_FailClosedFilesystemBoundaries(t *testing.T) {
	t.Parallel()

	// File blocking .zqk causes EnsureDir to fail cross-platform.
	blockedRoot := t.TempDir()
	if err := fileutil.WriteSecureFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("file-blocker")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := WriteWakeLease(blockedRoot, WakeLease{PID: 20001}); err == nil {
		t.Fatal("expected WriteWakeLease to fail when state dir is blocked by regular file")
	}

	// Non-empty directory at target lease file path causes WriteSecureFile and RemoveWakeLease to fail.
	dirCollisionRoot := t.TempDir()
	targetLeaseDir := paths.WakeLeasePath(dirCollisionRoot, 20002)
	if err := fileutil.EnsureDir(targetLeaseDir); err != nil {
		t.Fatalf("ensure colliding dir: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(targetLeaseDir, "keep.txt"), []byte("x")); err != nil {
		t.Fatalf("write child in colliding dir: %v", err)
	}
	if _, err := WriteWakeLease(dirCollisionRoot, WakeLease{PID: 20002}); err == nil {
		t.Fatal("expected WriteWakeLease to fail when target path is a non-empty directory")
	}
	if err := RemoveWakeLease(dirCollisionRoot, 20002); err == nil {
		t.Fatal("expected RemoveWakeLease to return error for non-empty directory")
	}

	// No-op and missing removals succeed.
	if err := RemoveWakeLease("", 100); err != nil {
		t.Fatalf("RemoveWakeLease(empty) error = %v", err)
	}
	if err := RemoveWakeLease(dirCollisionRoot, 0); err != nil {
		t.Fatalf("RemoveWakeLease(pid=0) error = %v", err)
	}
	if err := RemoveWakeLease(dirCollisionRoot, 29999); err != nil {
		t.Fatalf("RemoveWakeLease(missing) error = %v", err)
	}

	// ListWakeLeases empty/missing/blocked/corrupt entries.
	if leases, err := ListWakeLeases(""); err != nil || leases != nil {
		t.Fatalf("ListWakeLeases(empty) = (%v, %v), want (nil, nil)", leases, err)
	}
	emptyRoot := t.TempDir()
	if leases, err := ListWakeLeases(emptyRoot); err != nil || leases != nil {
		t.Fatalf("ListWakeLeases(missing dir) = (%v, %v), want (nil, nil)", leases, err)
	}

	leasesDirBlockerRoot := t.TempDir()
	leasesDir := paths.WakeLeasesDir(leasesDirBlockerRoot)
	if err := fileutil.EnsureDir(filepath.Dir(leasesDir)); err != nil {
		t.Fatalf("ensure parent: %v", err)
	}
	if err := fileutil.WriteSecureFile(leasesDir, []byte("not-a-dir")); err != nil {
		t.Fatalf("write leases dir blocker: %v", err)
	}
	if _, err := ListWakeLeases(leasesDirBlockerRoot); err == nil {
		t.Fatal("expected ListWakeLeases error when wake_leases path is a regular file")
	}

	mixedRoot := t.TempDir()
	if _, err := WriteWakeLease(mixedRoot, WakeLease{PID: 30001, ConversationID: "conv-ok"}); err != nil {
		t.Fatalf("write valid lease: %v", err)
	}
	mixedDir := paths.WakeLeasesDir(mixedRoot)
	if err := fileutil.EnsureDir(filepath.Join(mixedDir, "nested.json")); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(mixedDir, "notes.txt"), []byte("ignore")); err != nil {
		t.Fatalf("write non-json: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(mixedDir, "bad.json"), []byte("{bad")); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(mixedDir, "zero.json"), []byte(`{"pid":0}`)); err != nil {
		t.Fatalf("write zero pid json: %v", err)
	}
	leases, err := ListWakeLeases(mixedRoot)
	if err != nil {
		t.Fatalf("ListWakeLeases(mixed) error = %v", err)
	}
	if len(leases) != 1 || leases[0].PID != 30001 {
		t.Fatalf("ListWakeLeases(mixed) = %+v, want single PID 30001", leases)
	}
}

func TestWakeLease_ExpiryAndActiveConversationBoundaries(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC().Truncate(time.Second)

	if !IsLeaseExpired(WakeLease{ExpiresAt: ""}, now) {
		t.Fatal("expected empty ExpiresAt to be treated as expired")
	}
	if !IsLeaseExpired(WakeLease{ExpiresAt: "not-a-timestamp"}, now) {
		t.Fatal("expected malformed ExpiresAt to be treated as expired")
	}
	if !IsLeaseExpired(WakeLease{ExpiresAt: now.Format(time.RFC3339)}, now) {
		t.Fatal("expected lease at exact ExpiresAt boundary to be expired")
	}
	if IsLeaseExpired(WakeLease{ExpiresAt: now.Add(time.Minute).Format(time.RFC3339)}, now) {
		t.Fatal("expected RFC3339 future lease not to be expired")
	}

	root := t.TempDir()
	if lease, ok := ActiveConversationLease("", "conv-1", now, nil, nil); ok || lease != nil {
		t.Fatalf("expected false for empty projectRoot, got (%+v, %v)", lease, ok)
	}
	if lease, ok := ActiveConversationLease(root, "  ", now, nil, nil); ok || lease != nil {
		t.Fatalf("expected false for empty conversationID, got (%+v, %v)", lease, ok)
	}
	if lease, ok := ActiveConversationLease(root, "conv-none", now, nil, nil); ok || lease != nil {
		t.Fatalf("expected false when no leases exist, got (%+v, %v)", lease, ok)
	}

	// Expired alive lease must not match.
	if _, err := WriteWakeLease(root, WakeLease{
		PID:            61001,
		ProjectRoot:    root,
		ConversationID: "conv-expired",
		StartTime:      "T-61001",
		StartedAt:      now.Add(-10 * time.Minute).Format(time.RFC3339Nano),
		ExpiresAt:      now.Add(-1 * time.Minute).Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatalf("write expired lease: %v", err)
	}
	alwaysAlive := func(int) bool { return true }
	matchStart := func(int) string { return "T-61001" }
	if lease, ok := ActiveConversationLease(root, "conv-expired", now, alwaysAlive, matchStart); ok || lease != nil {
		t.Fatalf("expected expired lease not to match, got (%+v, %v)", lease, ok)
	}

	// nil isAlive treats lease as dead and prunes it.
	nilAlivePath, err := WriteWakeLease(root, WakeLease{
		PID:            61002,
		ProjectRoot:    root,
		ConversationID: "conv-nil-alive",
		StartedAt:      now.Format(time.RFC3339Nano),
		ExpiresAt:      now.Add(5 * time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("write nil-alive lease: %v", err)
	}
	if lease, ok := ActiveConversationLease(root, "conv-nil-alive", now, nil, nil); ok || lease != nil {
		t.Fatalf("expected nil isAlive not to match, got (%+v, %v)", lease, ok)
	}
	if _, statErr := fileutil.Stat(nilAlivePath); !os.IsNotExist(statErr) {
		t.Fatalf("expected dead lease pruned when isAlive is nil, stat err = %v", statErr)
	}

	// Alive lease with empty StartTime and nil startTimeFn succeeds.
	if _, err := WriteWakeLease(root, WakeLease{
		PID:            61003,
		ProjectRoot:    root,
		ConversationID: "conv-no-starttime",
		StartedAt:      now.Format(time.RFC3339Nano),
		ExpiresAt:      now.Add(5 * time.Minute).Format(time.RFC3339Nano),
	}); err != nil {
		t.Fatalf("write no-starttime lease: %v", err)
	}
	if lease, ok := ActiveConversationLease(root, "conv-no-starttime", now, alwaysAlive, nil); !ok || lease == nil || lease.PID != 61003 {
		t.Fatalf("expected active lease 61003 without startTimeFn, got (%+v, %v)", lease, ok)
	}
}

func newWakeLeaseTestEnv(t *testing.T) (string, time.Time) {
	t.Helper()
	return t.TempDir(), time.Now().UTC()
}

func newActiveWakeLease(projectRoot string, pid int, convID, startTime string, now time.Time) WakeLease {
	return WakeLease{
		SchemaVersion:  WakeLeaseSchemaVersion,
		PID:            pid,
		ProjectRoot:    projectRoot,
		ConversationID: convID,
		StartTime:      startTime,
		StartedAt:      now.Format(time.RFC3339Nano),
		ExpiresAt:      now.Add(5 * time.Minute).Format(time.RFC3339Nano),
	}
}

func TestActiveConversationLease_PruneRemoveErrorFailsClosed(t *testing.T) {
	t.Parallel()

	root, now := newWakeLeaseTestEnv(t)
	leasesDir := paths.WakeLeasesDir(root)
	if err := fileutil.EnsureDir(leasesDir); err != nil {
		t.Fatalf("ensure leases dir: %v", err)
	}

	// Alias lease files whose canonical <pid>.json targets are non-empty directories force RemoveWakeLease errors
	// during both dead-PID pruning and recycled-PID pruning; ActiveConversationLease must fail closed without panicking.
	for _, tc := range []struct {
		file string
		pid  int
		conv string
	}{
		{file: "alias-dead.json", pid: 62001, conv: "conv-rm-dead"},
		{file: "alias-recycled.json", pid: 62002, conv: "conv-rm-recycled"},
	} {
		blockerDir := paths.WakeLeasePath(root, tc.pid)
		if err := fileutil.EnsureDir(blockerDir); err != nil {
			t.Fatalf("ensure blocker dir: %v", err)
		}
		if err := fileutil.WriteSecureFile(filepath.Join(blockerDir, "keep.txt"), []byte("x")); err != nil {
			t.Fatalf("write blocker child: %v", err)
		}
		raw, err := json.Marshal(newActiveWakeLease(CanonicalProjectRoot(root), tc.pid, tc.conv, "T-OLD", now))
		if err != nil {
			t.Fatalf("marshal alias lease: %v", err)
		}
		if err := fileutil.WriteSecureFile(filepath.Join(leasesDir, tc.file), raw); err != nil {
			t.Fatalf("write alias lease: %v", err)
		}
	}

	if lease, ok := ActiveConversationLease(root, "conv-rm-dead", now, func(int) bool { return false }, nil); ok || lease != nil {
		t.Fatalf("expected dead alias lease not to match, got (%+v, %v)", lease, ok)
	}
	if lease, ok := ActiveConversationLease(root, "conv-rm-recycled", now, func(int) bool { return true }, func(int) string { return "T-NEW" }); ok || lease != nil {
		t.Fatalf("expected recycled alias lease not to match, got (%+v, %v)", lease, ok)
	}
}

func TestWakeLease_ConcurrentRaceClean(t *testing.T) {
	t.Parallel()

	root, now := newWakeLeaseTestEnv(t)
	errCh := make(chan error, 16)

	wg := goroutinelabels.StartTestGoroutines(t, 4, "wake_lease_race", "concurrent wake lease lifecycle", func(id int) {
		pid := 70000 + id
		conv := "conv-race-" + string(rune('a'+id))
		if _, err := WriteWakeLease(root, newActiveWakeLease(root, pid, conv, "T-RACE", now)); err != nil {
			errCh <- err
			return
		}
		if _, err := ListWakeLeases(root); err != nil {
			errCh <- err
			return
		}
		if _, ok := ActiveConversationLease(root, conv, now, func(p int) bool { return p == pid }, func(int) string { return "T-RACE" }); !ok {
			errCh <- errors.New("expected active race lease")
			return
		}
		if err := RemoveWakeLease(root, pid); err != nil {
			errCh <- err
		}
	})
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Fatalf("concurrent wake lease operation failed: %v", err)
	}
}
