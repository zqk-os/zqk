package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestPlan371Group11_RunningJobLeaseWriteAndRemove(t *testing.T) {
	root := t.TempDir()
	for _, noop := range []RunningJobLease{
		{JobID: "j1", PID: 123},
		{JobID: "", PID: 123},
		{JobID: "j1", PID: 0},
	} {
		r := root
		if noop.JobID == "j1" && noop.PID == 123 {
			r = ""
		}
		if err := writeRunningJobLease(r, noop); err != nil {
			t.Fatalf("unexpected error for noop writeRunningJobLease: %v", err)
		}
	}

	lease := RunningJobLease{JobID: "group/sub..job", PID: 4242, PGID: 4242, SchedulerPID: 999999}
	if err := writeRunningJobLease(root, lease); err != nil {
		t.Fatalf("writeRunningJobLease: %v", err)
	}
	lp := runningJobLeasePath(root, lease.JobID)
	if _, err := fileutil.Stat(lp); err != nil {
		t.Fatalf("expected lease file at %s: %v", lp, err)
	}
	removeRunningJobLease("", lease.JobID)
	removeRunningJobLease(root, "")
	removeRunningJobLease(root, lease.JobID)
	if _, err := fileutil.Stat(lp); !fileutil.IsNotExist(err) {
		t.Fatalf("expected lease file removed, got err=%v", err)
	}

	// Non-empty directory triggers non-NotExist error path in removeLeaseFileBestEffort.
	nonEmptyDir := filepath.Join(root, "nonempty")
	if err := fileutil.MkdirAll(nonEmptyDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(nonEmptyDir, "keep"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write: %v", err)
	}
	removeLeaseFileBestEffort(nonEmptyDir)
}

func TestPlan371Group11_WaitUntilProcessGroupGone(t *testing.T) {
	if err := waitUntilProcessGroupGone(context.Background(), time.Millisecond, time.Millisecond, nil); err == nil {
		t.Fatal("expected error for nil probe")
	}
	deadProbe := func() error { return syscall.ESRCH }
	if err := waitUntilProcessGroupGone(context.Background(), time.Millisecond, time.Millisecond, deadProbe); err != nil {
		t.Fatalf("expected nil when already dead, got %v", err)
	}
	aliveProbe := func() error { return nil }
	if err := waitUntilProcessGroupGone(context.Background(), 0, time.Millisecond, aliveProbe); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded for zero timeout, got %v", err)
	}

	var calls atomic.Int32
	eventuallyDead := func() error {
		if calls.Add(1) >= 2 {
			return syscall.ESRCH
		}
		return nil
	}
	var nilCtx context.Context
	if err := waitUntilProcessGroupGone(nilCtx, 200*time.Millisecond, 0, eventuallyDead); err != nil {
		t.Fatalf("expected nil when probe dies on ticker, got %v", err)
	}

	if err := waitUntilProcessGroupGone(context.Background(), 5*time.Millisecond, 2*time.Millisecond, aliveProbe); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded when still alive, got %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var cancelCalls atomic.Int32
	dieOnSecond := func() error {
		if cancelCalls.Add(1) >= 2 {
			return syscall.ESRCH
		}
		return nil
	}
	if err := waitUntilProcessGroupGone(ctx, 50*time.Millisecond, 10*time.Millisecond, dieOnSecond); err != nil {
		t.Fatalf("expected nil when probe dies at Done check, got %v", err)
	}
}

func TestPlan371Group11_ReapOrphanedProcessGroup(t *testing.T) {
	orig := killPID
	t.Cleanup(func() { killPID = orig })

	self := os.Getpid()
	if reapOrphanedProcessGroup(context.Background(), 1, 1) {
		t.Fatal("expected false for pid/pgid <= 1")
	}
	if reapOrphanedProcessGroup(context.Background(), self, self) {
		t.Fatal("expected false for self pid/pgid")
	}

	// Signal 0 fails immediately -> false.
	killPID = func(pid int, sig syscall.Signal) error { return syscall.ESRCH }
	if reapOrphanedProcessGroup(context.Background(), 4242, 4242) {
		t.Fatal("expected false when initial signal 0 fails")
	}

	// SIGTERM fails, probe then fails -> true.
	var probeCount atomic.Int32
	killPID = func(pid int, sig syscall.Signal) error {
		if sig == syscall.SIGTERM {
			return syscall.EPERM
		}
		if probeCount.Add(1) == 1 {
			return nil
		}
		return syscall.ESRCH
	}
	if !reapOrphanedProcessGroup(context.Background(), 4242, 0) {
		t.Fatal("expected true when process disappears after failed SIGTERM")
	}

	// Process survives SIGTERM until cancelled ctx triggers SIGKILL.
	killPID = func(pid int, sig syscall.Signal) error {
		if sig == syscall.SIGKILL && pid == -5000 {
			return nil
		}
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if !reapOrphanedProcessGroup(ctx, 5000, 5000) {
		t.Fatal("expected true when SIGKILL succeeds")
	}

	// SIGKILL fails and probe still returns nil -> false.
	killPID = func(pid int, sig syscall.Signal) error {
		if sig == syscall.SIGKILL {
			return syscall.EPERM
		}
		return nil
	}
	if reapOrphanedProcessGroup(ctx, 5001, 5001) {
		t.Fatal("expected false when SIGKILL fails and process stays alive")
	}
}

func TestPlan371Group11_ReconcileCrashRecoveredRunningJobs(t *testing.T) {
	if got := (*Scheduler)(nil).reconcileCrashRecoveredRunningJobs(context.Background()); len(got) != 0 {
		t.Fatalf("expected empty for nil scheduler, got %v", got)
	}
	if got := (&Scheduler{}).reconcileCrashRecoveredRunningJobs(context.Background()); len(got) != 0 {
		t.Fatalf("expected empty for empty projectRoot, got %v", got)
	}

	root := t.TempDir()
	s := &Scheduler{projectRoot: root, logger: logging.GetLoggerFromProfile("system")}
	if got := s.reconcileCrashRecoveredRunningJobs(context.Background()); len(got) != 0 {
		t.Fatalf("expected empty when dir missing, got %v", got)
	}

	dir := runningJobLeaseDir(root)
	if err := fileutil.MkdirAll(filepath.Join(dir, "subdir.json"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	for name, body := range map[string]string{
		"ignore.txt":    "text",
		"corrupt.json":  "{bad",
		"empty_id.json": `{"job_id":"","pid":123}`,
		"self.json":     "",
	} {
		p := filepath.Join(dir, name)
		if name == "self.json" {
			if err := writeRunningJobLease(root, RunningJobLease{JobID: "self-job", PID: 999998, SchedulerPID: os.Getpid()}); err != nil {
				t.Fatalf("write self lease: %v", err)
			}
			continue
		}
		if err := fileutil.WriteFile(p, []byte(body), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := writeRunningJobLease(root, RunningJobLease{JobID: "orphan-job", PID: 999997, PGID: 999997, SchedulerPID: os.Getpid() + 1000}); err != nil {
		t.Fatalf("write orphan lease: %v", err)
	}

	got := s.reconcileCrashRecoveredRunningJobs(context.Background())
	if len(got) != 1 || got["orphan-job"].PID != 999997 {
		t.Fatalf("expected only orphan-job recovered, got %+v", got)
	}
	if _, err := fileutil.Stat(filepath.Join(dir, "corrupt.json")); !fileutil.IsNotExist(err) {
		t.Fatalf("expected corrupt.json removed, err=%v", err)
	}
	if _, err := fileutil.Stat(runningJobLeasePath(root, "self-job")); err != nil {
		t.Fatalf("expected self.json preserved, err=%v", err)
	}
}

func TestPlan371Group11_RunningJobsSnapshot(t *testing.T) {
	if err := PersistRunningJobsSnapshot("", []string{"a"}); err != nil {
		t.Fatalf("expected nil for empty root, got %v", err)
	}
	if _, _, ok := LoadRunningJobsSnapshot(""); ok {
		t.Fatal("expected ok=false for empty root")
	}

	root := t.TempDir()
	if _, _, ok := LoadRunningJobsSnapshot(root); ok {
		t.Fatal("expected ok=false when snapshot missing")
	}

	if err := PersistRunningJobsSnapshot(root, []string{"job-b", "job-a"}); err != nil {
		t.Fatalf("PersistRunningJobsSnapshot: %v", err)
	}
	ids, updatedAt, ok := LoadRunningJobsSnapshot(root)
	if !ok || len(ids) != 2 || ids[0] != "job-a" || ids[1] != "job-b" || updatedAt.IsZero() {
		t.Fatalf("unexpected loaded snapshot: ids=%v updatedAt=%v ok=%v", ids, updatedAt, ok)
	}

	snapPath := RunningJobsSnapshotPath(root)
	if err := fileutil.WriteFile(snapPath, []byte(`{"updated_at":"not-rfc3339","job_ids":["x"]}`), paths.FilePerm644); err != nil {
		t.Fatalf("write bad timestamp snapshot: %v", err)
	}
	ids, updatedAt, ok = LoadRunningJobsSnapshot(root)
	if !ok || len(ids) != 1 || ids[0] != "x" || !updatedAt.IsZero() {
		t.Fatalf("expected zero updatedAt on invalid timestamp: ids=%v updatedAt=%v ok=%v", ids, updatedAt, ok)
	}

	if err := fileutil.WriteFile(snapPath, []byte("{corrupt"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt snapshot: %v", err)
	}
	if _, _, ok := LoadRunningJobsSnapshot(root); ok {
		t.Fatal("expected ok=false for corrupt JSON")
	}

	fileRoot := filepath.Join(t.TempDir(), "notadir")
	if err := fileutil.WriteFile(fileRoot, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write fileRoot: %v", err)
	}
	if err := PersistRunningJobsSnapshot(fileRoot, []string{"a"}); err == nil {
		t.Fatal("expected error when projectRoot is a regular file")
	}
}

func TestPlan371Group11_GetRuntimeThreadCount(t *testing.T) {
	got := GetRuntimeThreadCount()
	if runtime.GOOS == "linux" {
		if got <= 0 {
			t.Fatalf("expected positive thread count on linux, got %d", got)
		}
	} else if got != 0 {
		t.Fatalf("expected 0 on non-linux (%s), got %d", runtime.GOOS, got)
	}
	if n := parseRuntimeThreadCount(strings.NewReader("Name:\tzqk\nThreads:\t12\n")); n != 12 {
		t.Fatalf("expected 12, got %d", n)
	}
	if n := parseRuntimeThreadCount(strings.NewReader("Threads:\tnotanint\n")); n != 0 {
		t.Fatalf("expected 0 on invalid thread count, got %d", n)
	}
	if n := parseRuntimeThreadCount(strings.NewReader("Name:\tzqk\n")); n != 0 {
		t.Fatalf("expected 0 when Threads line missing, got %d", n)
	}
}

func TestPlan371Group11_ContextHelpers(t *testing.T) {
	base := WithEventData(context.Background(), map[string]any{"k": "v"})
	if base.Value(evtDataKey{}) == nil {
		t.Fatal("expected evtDataKey in context")
	}

	cbCtx := ContextWithOperationCallback(base, nil)
	if _, ok := cbCtx.Value(operationCallbackContextKey{}).(*concurrency.NoOpOperationCallback); !ok {
		t.Fatal("expected NoOpOperationCallback when nil passed")
	}

	var nilCtx context.Context
	if got := ContextWithTriggerOrigin(nilCtx, TriggerOriginPreCommit); got != nil {
		t.Fatal("expected nil for nil ctx")
	}
	if got := ContextWithTriggerOrigin(base, ""); got != base {
		t.Fatal("expected unchanged ctx for empty origin")
	}
	if got := TriggerOriginFromContext(nilCtx); got != "" {
		t.Fatalf("expected empty origin for nil ctx, got %q", got)
	}
	if got := TriggerOriginFromContext(base); got != "" {
		t.Fatalf("expected empty origin when unset, got %q", got)
	}
	badValCtx := context.WithValue(base, triggerOriginContextKey{}, 12345)
	if got := TriggerOriginFromContext(badValCtx); got != "" {
		t.Fatalf("expected empty origin for non-string value, got %q", got)
	}
	originCtx := ContextWithTriggerOrigin(base, TriggerOriginCLISubmit)
	if got := TriggerOriginFromContext(originCtx); got != TriggerOriginCLISubmit {
		t.Fatalf("expected %q, got %q", TriggerOriginCLISubmit, got)
	}

	if got := ContextWithSubmitNonBlocking(nilCtx); got != nil {
		t.Fatal("expected nil for nil ctx")
	}
	if submitNonBlockingFromContext(nilCtx) || submitNonBlockingFromContext(base) {
		t.Fatal("expected false for unset submitNonBlocking")
	}
	if !submitNonBlockingFromContext(ContextWithSubmitNonBlocking(base)) {
		t.Fatal("expected true for submitNonBlocking context")
	}
}

func TestPlan371Group11_ConfigAndDurationHelpers(t *testing.T) {
	if got := parseDurationInRange("bad", 5*time.Second, time.Second, time.Minute); got != 5*time.Second {
		t.Fatalf("expected default on bad duration, got %v", got)
	}
	if got := parseDurationInRange("100ms", 5*time.Second, time.Second, time.Minute); got != 5*time.Second {
		t.Fatalf("expected default below min, got %v", got)
	}
	if got := parseDurationInRange("5m", 5*time.Second, time.Second, time.Minute); got != time.Minute {
		t.Fatalf("expected clamped max, got %v", got)
	}
	if got := parseDurationInRange("15s", 5*time.Second, time.Second, time.Minute); got != 15*time.Second {
		t.Fatalf("expected 15s, got %v", got)
	}

	setDispatchResourceWaitMaxForTest(50 * time.Millisecond)
	t.Cleanup(func() { setDispatchResourceWaitMaxForTest(0) })
	if got := getSchedulerDispatchResourceWaitMax(); got != 50*time.Millisecond {
		t.Fatalf("expected override 50ms, got %v", got)
	}
	setDispatchResourceWaitMaxForTest(0)
	if got := getSchedulerDispatchResourceWaitMax(); got < 5*time.Minute {
		t.Fatalf("expected default >= 5m after clear, got %v", got)
	}

	testAdmissionTimeoutNS.Store(int64(25 * time.Millisecond))
	t.Cleanup(func() { testAdmissionTimeoutNS.Store(0) })
	if got := getSchedulerAdmissionTimeout(); got != 25*time.Millisecond {
		t.Fatalf("expected admission override 25ms, got %v", got)
	}
	testAdmissionTimeoutNS.Store(0)
	if got := getSchedulerAdmissionTimeout(); got < 10*time.Second {
		t.Fatalf("expected default admission timeout >= 10s, got %v", got)
	}

	if got := getSchedulerGoroutineCap(); got < minSchedulerGoroutineCap || got > maxSchedulerGoroutineCap {
		t.Fatalf("unexpected goroutine cap: %d", got)
	}
	if got := getSchedulerTriggeredPoolSize(); got < minSchedulerTriggeredPoolSize || got > maxSchedulerTriggeredPoolSize {
		t.Fatalf("unexpected triggered pool size: %d", got)
	}
	if got := getSchedulerImmediateLoadBatchPause(); got < 0 || got > maxSchedulerImmediateLoadBatchPause {
		t.Fatalf("unexpected batch pause: %v", got)
	}
	if got := getSchedulerDefaultPackageConcurrency(); got < 0 || got > 32 {
		t.Fatalf("unexpected package concurrency: %d", got)
	}
}

func TestPlan371Group11_ImmediateLoadBatchSizeEnv(t *testing.T) {
	envName := zqkenv.SchedulerImmediateLoadBatchSize().Name()
	cases := []struct {
		name string
		val  string
		want int
	}{
		{"valid", "42", 42},
		{"whitespace", "   ", 100},
		{"negative", "-5", 0},
		{"over_max", "999999", maxSchedulerImmediateLoadBatchSize},
		{"invalid", "abc", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envName, tc.val)
			if got := getSchedulerImmediateLoadBatchSize(); got != tc.want {
				t.Fatalf("env=%q: got %d, want %d", tc.val, got, tc.want)
			}
		})
	}
}

func TestPlan371Group11_GlobalSchedulerRegistry(t *testing.T) {
	restore := WithGlobalSchedulerRollback()
	t.Cleanup(restore)

	s := &Scheduler{projectRoot: t.TempDir()}
	RegisterGlobalScheduler(s)
	if got := GetGlobalScheduler(); got != s {
		t.Fatalf("expected registered scheduler %p, got %p", s, got)
	}
	if got, ok := GetGlobalSchedulerIfAvailable(); !ok || got != s {
		t.Fatalf("expected (%p, true), got (%p, %v)", s, got, ok)
	}

	globalSchedulerMu.Lock()
	gotLocked, okLocked := GetGlobalSchedulerIfAvailable()
	globalSchedulerMu.Unlock()
	if okLocked || gotLocked != nil {
		t.Fatalf("expected (nil, false) when write-locked, got (%p, %v)", gotLocked, okLocked)
	}
}

func TestPlan371Group11_SkipWindowSaveLoadClear(t *testing.T) {
	now := time.Now().UTC()
	if got, err := LoadSchedulerSkipWindow("   ", now); err != nil || got != nil {
		t.Fatalf("expected (nil, nil) for blank dir, got (%v, %v)", got, err)
	}
	if err := SaveSchedulerSkipWindow(t.TempDir(), nil); err == nil {
		t.Fatal("expected error for nil skip window")
	}
	if err := ClearSchedulerSkipWindow("  "); err != nil {
		t.Fatalf("expected nil for blank clear dir, got %v", err)
	}

	fileAsDir := filepath.Join(t.TempDir(), "file")
	if err := fileutil.WriteFile(fileAsDir, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := SaveSchedulerSkipWindow(fileAsDir, &SchedulerSkipWindow{Until: now.Add(time.Hour)}); err == nil {
		t.Fatal("expected error when schedulerDir is a file")
	}

	dir := t.TempDir()
	if got, err := LoadSchedulerSkipWindow(dir, now); err != nil || got != nil {
		t.Fatalf("expected (nil, nil) when missing, got (%v, %v)", got, err)
	}
	sw := &SchedulerSkipWindow{Until: now.Add(time.Hour), MatchAll: true}
	if err := SaveSchedulerSkipWindow(dir, sw); err != nil {
		t.Fatalf("SaveSchedulerSkipWindow: %v", err)
	}
	loaded, err := LoadSchedulerSkipWindow(dir, now)
	if err != nil || loaded == nil || !loaded.MatchAll || loaded.SchemaVersion == "" {
		t.Fatalf("unexpected loaded skip window: %+v, err=%v", loaded, err)
	}
	if reason := FormatSkipWindowReason(nil); reason != "scheduler skip_window" {
		t.Fatalf("unexpected nil reason: %q", reason)
	}
	if reason := FormatSkipWindowReason(loaded); reason == "scheduler skip_window" {
		t.Fatalf("expected formatted until reason, got %q", reason)
	}
	if err := ClearSchedulerSkipWindow(dir); err != nil {
		t.Fatalf("ClearSchedulerSkipWindow: %v", err)
	}
	if err := fileutil.WriteFile(schedulerSkipWindowPath(dir), []byte(":::bad_yaml"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if got, err := LoadSchedulerSkipWindow(dir, now); err != nil || got != nil {
		t.Fatalf("expected (nil, nil) on bad yaml, got (%v, %v)", got, err)
	}

	// Directory at skip_window.yaml path triggers ReadFile non-NotExist error in Load and Remove error in Clear.
	if err := fileutil.Remove(schedulerSkipWindowPath(dir)); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(schedulerSkipWindowPath(dir), "child"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if got, err := LoadSchedulerSkipWindow(dir, now); err != nil || got != nil {
		t.Fatalf("expected (nil, nil) on directory read error, got (%v, %v)", got, err)
	}
	if err := ClearSchedulerSkipWindow(dir); err == nil {
		t.Fatal("expected error clearing non-empty directory")
	}
}

func TestPlan371Group11_JobMatchesSchedulerSkipWindow(t *testing.T) {
	job := &ScheduledJob{JobType: "Run_Wrapper", TriggerType: "Timer", Title: "Nightly Smoke Check"}
	cases := []struct {
		name string
		job  *ScheduledJob
		sw   *SchedulerSkipWindow
		want bool
	}{
		{"nil_job", nil, &SchedulerSkipWindow{MatchAll: true}, false},
		{"nil_sw", job, nil, false},
		{"match_all", job, &SchedulerSkipWindow{MatchAll: true}, true},
		{"no_filters", job, &SchedulerSkipWindow{}, false},
		{"job_type_mismatch", job, &SchedulerSkipWindow{JobTypes: []string{"other"}}, false},
		{"job_type_empty_needle", &ScheduledJob{JobType: " "}, &SchedulerSkipWindow{JobTypes: []string{""}}, false},
		{"trigger_mismatch", job, &SchedulerSkipWindow{TriggerTypes: []string{"manual"}}, false},
		{"title_mismatch", job, &SchedulerSkipWindow{TitleContains: "weekly"}, false},
		{"all_match_fold", job, &SchedulerSkipWindow{
			JobTypes:      []string{" run_wrapper "},
			TriggerTypes:  []string{"timer"},
			TitleContains: "smoke",
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := JobMatchesSchedulerSkipWindow(tc.job, tc.sw); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPlan371Group11_CleanStaleLocksByAge(t *testing.T) {
	if _, err := CleanStaleLocksByAge("  ", time.Minute); err == nil {
		t.Fatal("expected error for blank dir")
	}
	if n, err := CleanStaleLocksByAge(t.TempDir(), 0); err != nil || n != 0 {
		t.Fatalf("expected (0, nil) for zero threshold, got (%d, %v)", n, err)
	}
	if n, err := CleanStaleLocksByAge(filepath.Join(t.TempDir(), "missing"), time.Minute); err != nil || n != 0 {
		t.Fatalf("expected (0, nil) for missing dir, got (%d, %v)", n, err)
	}

	fileAsDir := filepath.Join(t.TempDir(), "file")
	if err := fileutil.WriteFile(fileAsDir, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := CleanStaleLocksByAge(fileAsDir, time.Minute); err == nil {
		t.Fatal("expected error when dir is a file")
	}

	dir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(dir, "sub.lock"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	for _, name := range []string{"note.txt", "fresh.lock", "stale.lock", "held.lock"} {
		if err := fileutil.WriteFile(filepath.Join(dir, name), []byte("1"), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	for _, name := range []string{"note.txt", "stale.lock", "held.lock"} {
		if err := fileutil.Chtimes(filepath.Join(dir, name), oldTime, oldTime); err != nil {
			t.Fatalf("chtimes %s: %v", name, err)
		}
	}
	defer mustLockFileForGroup11Test(t, filepath.Join(dir, "held.lock"))()

	removed, err := CleanStaleLocksByAge(dir, time.Hour)
	if err != nil || removed != 1 {
		t.Fatalf("expected (1, nil), got (%d, %v)", removed, err)
	}
	if _, err := fileutil.Stat(filepath.Join(dir, "stale.lock")); !fileutil.IsNotExist(err) {
		t.Fatalf("expected stale.lock removed, err=%v", err)
	}
	if _, err := fileutil.Stat(filepath.Join(dir, "held.lock")); err != nil {
		t.Fatalf("expected held.lock preserved, err=%v", err)
	}
}

func mustLockFileForGroup11Test(t *testing.T, lockPath string) func() {
	t.Helper()
	fl, err := storagepkg.NewFileLock(lockPath)
	if err != nil {
		t.Fatalf("NewFileLock(%s): %v", lockPath, err)
	}
	if err := fl.Lock(); err != nil {
		t.Fatalf("Lock(%s): %v", lockPath, err)
	}
	return func() {
		if err := fl.Unlock(); err != nil {
			t.Errorf("Unlock(%s): %v", lockPath, err)
		}
		if err := fl.Close(); err != nil {
			t.Errorf("Close(%s): %v", lockPath, err)
		}
	}
}

func mustWriteNotADirForGroup11Test(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	fileAsDir := filepath.Join(dir, "notadir")
	if err := fileutil.WriteFile(fileAsDir, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return dir, fileAsDir
}

func TestPlan371Group11_ReconcileStaleLock(t *testing.T) {
	if _, err := ReconcileStaleLock("  ", time.Minute); err == nil {
		t.Fatal("expected error for blank lock path")
	}
	dir, fileAsDir := mustWriteNotADirForGroup11Test(t)
	if _, err := ReconcileStaleLock(filepath.Join(fileAsDir, "child.lock"), time.Minute); err == nil {
		t.Fatal("expected stat error when parent is a file")
	}

	heldPath := filepath.Join(dir, "held.lock")
	if err := WriteLockMetadata(heldPath, &LockMetadata{PID: 999999, CreatedAt: time.Now()}); err != nil {
		t.Fatalf("WriteLockMetadata: %v", err)
	}
	defer mustLockFileForGroup11Test(t, heldPath)()
	if cleaned, err := ReconcileStaleLock(heldPath, 0); err != nil || cleaned {
		t.Fatalf("expected (false, nil) for held lock, got (%v, %v)", cleaned, err)
	}

	livePath := filepath.Join(dir, "live.lock")
	if err := WriteLockMetadata(livePath, &LockMetadata{PID: os.Getpid(), CreatedAt: time.Now()}); err != nil {
		t.Fatalf("WriteLockMetadata live: %v", err)
	}
	if cleaned, err := ReconcileStaleLock(livePath, time.Hour); err != nil || cleaned {
		t.Fatalf("expected (false, nil) for live lock, got (%v, %v)", cleaned, err)
	}
}

func TestPlan371Group11_CleanStaleLocksWithPID(t *testing.T) {
	if _, err := CleanStaleLocksWithPID("  ", time.Minute); err == nil {
		t.Fatal("expected error for blank dir")
	}
	if n, err := CleanStaleLocksWithPID(filepath.Join(t.TempDir(), "missing"), time.Minute); err != nil || n != 0 {
		t.Fatalf("expected (0, nil) for missing dir, got (%d, %v)", n, err)
	}
	dir, fileAsDir := mustWriteNotADirForGroup11Test(t)
	if _, err := CleanStaleLocksWithPID(fileAsDir, time.Minute); err == nil {
		t.Fatal("expected error when dir is a file")
	}

	if err := fileutil.MkdirAll(filepath.Join(dir, "sub.lock"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	expiredPath := filepath.Join(dir, "expired.lock")
	if err := WriteLockMetadata(expiredPath, &LockMetadata{PID: os.Getpid(), CreatedAt: time.Now()}); err != nil {
		t.Fatalf("WriteLockMetadata expired: %v", err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := fileutil.Chtimes(expiredPath, old, old); err != nil {
		t.Fatalf("chtimes expired: %v", err)
	}
	deadPath := filepath.Join(dir, "dead.lock")
	if err := WriteLockMetadata(deadPath, &LockMetadata{PID: 999999, CreatedAt: time.Now()}); err != nil {
		t.Fatalf("WriteLockMetadata dead: %v", err)
	}
	n, err := CleanStaleLocksWithPID(dir, time.Hour)
	if err != nil || n != 2 {
		t.Fatalf("expected (2, nil), got (%d, %v)", n, err)
	}
}

func TestPlan371Group11_AcquireSelfHealingLock(t *testing.T) {
	if _, err := AcquireSelfHealingLock("  ", time.Millisecond, time.Minute); err == nil {
		t.Fatal("expected error for blank path")
	}

	dir := t.TempDir()
	lockPath := filepath.Join(dir, "selfheal.lock")
	if err := WriteLockMetadata(lockPath, &LockMetadata{PID: 999999, CreatedAt: time.Now()}); err != nil {
		t.Fatalf("WriteLockMetadata: %v", err)
	}

	fl, err := AcquireSelfHealingLock(lockPath, 100*time.Millisecond, time.Hour)
	if err != nil {
		t.Fatalf("AcquireSelfHealingLock: %v", err)
	}
	meta, err := ReadLockMetadata(lockPath)
	if err != nil || meta == nil || meta.PID != os.Getpid() {
		t.Fatalf("expected metadata PID %d, got %+v (err=%v)", os.Getpid(), meta, err)
	}

	// While fl holds the lock, another AcquireSelfHealingLock with timeout > 0 must fail with timeout.
	if _, err := AcquireSelfHealingLock(lockPath, 15*time.Millisecond, time.Hour); err == nil {
		t.Fatal("expected timeout error while lock is held")
	}
	if err := fl.Unlock(); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
	if err := fl.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Regular file as parent directory triggers NewFileLock error.
	fileAsDir := filepath.Join(dir, "notadir")
	if err := fileutil.WriteFile(fileAsDir, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write fileAsDir: %v", err)
	}
	badPath := filepath.Join(fileAsDir, "x.lock")
	if _, err := AcquireSelfHealingLock(badPath, 0, time.Minute); err == nil {
		t.Fatal("expected error when parent path is a regular file")
	}

	// Blocking acquire (timeout == 0) succeeds.
	zeroTimeoutPath := filepath.Join(dir, "zero_timeout.lock")
	fl2, err := AcquireSelfHealingLock(zeroTimeoutPath, 0, time.Minute)
	if err != nil {
		t.Fatalf("AcquireSelfHealingLock timeout=0: %v", err)
	}
	if err := fl2.Unlock(); err != nil {
		t.Fatalf("Unlock2: %v", err)
	}
	if err := fl2.Close(); err != nil {
		t.Fatalf("Close2: %v", err)
	}
}
