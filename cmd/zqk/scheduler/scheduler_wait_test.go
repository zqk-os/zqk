package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	storagepkg "github.com/zqk-os/zqk/pkg/storage"
)

type waitTestHarness struct {
	tmpDir string
	cmd    *cobra.Command
	out    *bytes.Buffer
	ctx    context.Context
}

func setupWaitHarness(t *testing.T, args ...string) *waitTestHarness {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)
	t.Cleanup(func() {
		_ = coordination.DrainGlobalCoordinator(5 * time.Second)
		_ = lifecycle.CloseLifecycleWAL(tmpDir)
		storagepkg.ScrubProjectRootForTempCleanup(tmpDir, 5, 20*time.Millisecond)
	})

	cmd := NewWaitCmd()
	var out bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &out)
	cmd.SetContext(ctx)
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)

	return &waitTestHarness{
		tmpDir: tmpDir,
		cmd:    cmd,
		out:    &out,
		ctx:    ctx,
	}
}

// dispatchWhenJobWakerSubscribed waits deterministically until a waker subscriber is registered
// for ev.ID (or done closes) before dispatching ev to the global registry.
func dispatchWhenJobWakerSubscribed(done <-chan struct{}, ev *lifecycle.LifecycleEvent) {
	reg := lifecycle.GetGlobalJobWakerRegistry()
	if reg.HasSubscribers(ev.ID) {
		reg.Dispatch(ev)
		return
	}
	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if reg.HasSubscribers(ev.ID) {
				reg.Dispatch(ev)
				return
			}
		}
	}
}

func TestSchedulerWait_DispatchImmediate(t *testing.T) {
	const jobID = "JOB-DISPATCH-001"
	h := setupWaitHarness(t, jobID, "--poll-interval", "20ms", "--timeout", "5s")

	done := make(chan struct{})
	defer close(done)
	goroutinelabels.NewGoroutine("test_wait_dispatch", "dispatch event for wait test").StartSimple(func() {
		dispatchWhenJobWakerSubscribed(done, &lifecycle.LifecycleEvent{
			EventType: lifecycle.EventTypeSchedulerCallback,
			ID:        jobID,
			Kind:      "scheduler_job",
			ToStatus:  "completed",
			Ts:        time.Now(),
			Scope: map[string]string{
				"origin": "test",
			},
		})
	})

	if err := h.cmd.ExecuteContext(h.ctx); err != nil {
		t.Fatalf("unexpected error executing wait command: %v", err)
	}

	output := h.out.String()
	if !strings.Contains(output, jobID) {
		t.Errorf("expected output to contain job ID %s, got: %s", jobID, output)
	}
	if !strings.Contains(output, "completed") {
		t.Errorf("expected output to contain status completed, got: %s", output)
	}
	if !strings.Contains(output, "origin: test") {
		t.Errorf("expected output to contain scope metadata, got: %s", output)
	}
}

func TestSchedulerWait_FormatJSON(t *testing.T) {
	const jobID = "JOB-JSON-001"
	h := setupWaitHarness(t, jobID, "--format", "json", "--poll-interval", "20ms", "--timeout", "5s")

	done := make(chan struct{})
	defer close(done)
	goroutinelabels.NewGoroutine("test_wait_json_dispatch", "dispatch event for json test").StartSimple(func() {
		dispatchWhenJobWakerSubscribed(done, &lifecycle.LifecycleEvent{
			EventType: lifecycle.EventTypeSchedulerCallback,
			ID:        jobID,
			Kind:      "scheduler_job",
			ToStatus:  "completed",
			Ts:        time.Now(),
			Scope: map[string]string{
				"source": "ci_pipeline",
			},
		})
	})

	if err := h.cmd.ExecuteContext(h.ctx); err != nil {
		t.Fatalf("unexpected error executing wait command: %v", err)
	}

	var res WaitResult
	if err := json.Unmarshal(h.out.Bytes(), &res); err != nil {
		t.Fatalf("failed to unmarshal JSON output: %v, raw: %s", err, h.out.String())
	}

	if res.JobID != jobID {
		t.Errorf("expected JobID %s, got %s", jobID, res.JobID)
	}
	if res.Status != "completed" {
		t.Errorf("expected Status completed, got %s", res.Status)
	}
	if res.Scope["source"] != "ci_pipeline" {
		t.Errorf("expected Scope source=ci_pipeline, got %v", res.Scope)
	}
	if res.Duration == "" {
		t.Errorf("expected non-empty duration")
	}
}

func TestSchedulerWait_WALReplay(t *testing.T) {
	const jobID = "JOB-WAL-REPLAY-001"
	h := setupWaitHarness(t, jobID, "--poll-interval", "20ms", "--timeout", "5s")

	wal, err := lifecycle.NewLifecycleEventWAL(h.tmpDir)
	if err != nil {
		t.Fatalf("failed to create WAL: %v", err)
	}
	defer func() { _ = wal.Close() }()

	walEvent := &lifecycle.LifecycleEvent{
		EventType: lifecycle.EventTypeSchedulerCallback,
		ID:        jobID,
		Kind:      "scheduler_job",
		ToStatus:  "completed",
		Ts:        time.Now(),
		Scope: map[string]string{
			"replayed": "true",
		},
	}
	if err := wal.Append(walEvent); err != nil {
		t.Fatalf("failed to append WAL event: %v", err)
	}
	if err := wal.Sync(); err != nil {
		t.Fatalf("failed to sync WAL: %v", err)
	}

	if err := h.cmd.ExecuteContext(h.ctx); err != nil {
		t.Fatalf("unexpected error executing wait command with WAL replay: %v", err)
	}

	output := h.out.String()
	if !strings.Contains(output, jobID) {
		t.Errorf("expected output to contain job ID %s, got: %s", jobID, output)
	}
	if !strings.Contains(output, "replayed: true") {
		t.Errorf("expected output to contain replayed scope, got: %s", output)
	}
}

func TestSchedulerWait_Timeout(t *testing.T) {
	const jobID = "JOB-TIMEOUT-001"
	h := setupWaitHarness(t, jobID, "--poll-interval", "10ms", "--timeout", "50ms")

	err := h.cmd.ExecuteContext(h.ctx)
	if err == nil {
		t.Fatalf("expected error on timeout, got nil")
	}

	if !strings.Contains(err.Error(), "timed out waiting for job completion") {
		t.Errorf("expected timeout error message, got: %v", err)
	}
}

func TestSchedulerWait_ContextCanceled(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)
	t.Cleanup(func() {
		_ = coordination.DrainGlobalCoordinator(5 * time.Second)
		_ = lifecycle.CloseLifecycleWAL(tmpDir)
		storagepkg.ScrubProjectRootForTempCleanup(tmpDir, 5, 20*time.Millisecond)
	})

	const jobID = "JOB-CANCEL-001"
	cmd := NewWaitCmd()
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	cmdCtx := pkgctx.WithCommandOutputWriter(ctx, &out)
	cmd.SetContext(cmdCtx)
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{jobID, "--poll-interval", "10ms", "--timeout", "5s"})

	err := cmd.ExecuteContext(cmdCtx)
	if err == nil {
		t.Fatalf("expected error on canceled context, got nil")
	}

	if !strings.Contains(err.Error(), "canceled") {
		t.Errorf("expected cancellation error message, got: %v", err)
	}
}

func TestSchedulerWait_FailedJobStatus(t *testing.T) {
	const jobID = "JOB-FAILED-001"
	h := setupWaitHarness(t, jobID, "--poll-interval", "20ms", "--timeout", "5s")

	done := make(chan struct{})
	defer close(done)
	goroutinelabels.NewGoroutine("test_wait_failed_dispatch", "dispatch failed event for wait test").StartSimple(func() {
		dispatchWhenJobWakerSubscribed(done, &lifecycle.LifecycleEvent{
			EventType: lifecycle.EventTypeSchedulerCallback,
			ID:        jobID,
			Kind:      "scheduler_job",
			ToStatus:  "failed",
			Ts:        time.Now(),
		})
	})

	if err := h.cmd.ExecuteContext(h.ctx); err != nil {
		t.Fatalf("unexpected error executing wait command: %v", err)
	}

	output := h.out.String()
	if !strings.Contains(output, "failed") {
		t.Errorf("expected output to contain status failed, got: %s", output)
	}
}

func TestSchedulerWait_NonexistentJobFailsFast(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", tmpDir)
	t.Cleanup(func() {
		_ = coordination.DrainGlobalCoordinator(5 * time.Second)
		_ = lifecycle.CloseLifecycleWAL(tmpDir)
		storagepkg.ScrubProjectRootForTempCleanup(tmpDir, 5, 20*time.Millisecond)
	})

	// Initialize project storage (.zqk/process) to mirror a fresh `zqk init` project.
	store, err := storagepkg.NewFileObjectStorageForTest(tmpDir)
	if err != nil {
		t.Fatalf("failed to init storage: %v", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = store.Shutdown(shutCtx)
	}()

	cmd := NewWaitCmd()
	var out bytes.Buffer
	ctx := pkgctx.WithCommandOutputWriter(context.Background(), &out)
	cmd.SetContext(ctx)
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"SCH-nope", "--timeout", "5m"})

	start := time.Now()
	err = cmd.ExecuteContext(ctx)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected error for nonexistent job SCH-nope, got nil")
	}
	if !strings.Contains(err.Error(), "object not found") {
		t.Errorf("expected 'object not found' error, got: %v", err)
	}
	if elapsed > 3*time.Second {
		t.Errorf("expected fast failure for nonexistent job, took %v", elapsed)
	}
}
