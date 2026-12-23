package cli

import (
	"context"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/process"
)

func TestExecuteCommandWithTimeout_ActiveAtomicCommit_CompletesWithExitZero(t *testing.T) {
	hook := NewTimeoutHook()
	hook.SetEnabled(true)

	enteredGrace := make(chan struct{})
	hook.onCommitGraceWait = func() { close(enteredGrace) }

	ctx := pkgctx.NewSystemContext()
	timeoutCtx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer cancel()

	commitCompleted := false
	timedOut, exitCode, err := hook.executeCommandWithTimeout(
		timeoutCtx,
		80*time.Millisecond,
		"object_ref_add",
		"zqk object ref add",
		func() error {
			endCommit := process.BeginAtomicCommit()
			defer endCommit()
			// Exceed the command deadline while the durable commit is in flight.
			<-enteredGrace
			commitCompleted = true
			process.MarkCommandCommitted()
			return nil
		},
	)

	if !commitCompleted {
		t.Fatal("expected active atomic commit to finish before executeCommandWithTimeout returned")
	}
	if timedOut {
		t.Error("expected timedOut=false when active atomic commit finishes cleanly")
	}
	if exitCode != 0 {
		t.Errorf("expected exitCode=0 for committed mutation, got %d", exitCode)
	}
	if err != nil {
		t.Errorf("expected nil error for committed mutation, got %v", err)
	}
}

func TestExecuteCommandWithTimeout_PostPrintCleanupAfterCommit_CompletesWithExitZero(t *testing.T) {
	hook := NewTimeoutHook()
	hook.SetEnabled(true)

	enteredGrace := make(chan struct{})
	hook.onCommitGraceWait = func() { close(enteredGrace) }

	ctx := pkgctx.NewSystemContext()
	timeoutCtx, cancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer cancel()

	cleanupFinished := false
	timedOut, exitCode, err := hook.executeCommandWithTimeout(
		timeoutCtx,
		80*time.Millisecond,
		"object_ref_add",
		"zqk object ref add",
		func() error {
			// Simulate commit + printing "✓ Successfully added reference(s)"
			process.MarkCommandCommitted()
			// Simulate post-print cleanup/processor close/PersistentPostRunE exceeding deadline.
			<-enteredGrace
			cleanupFinished = true
			return nil
		},
	)

	if !cleanupFinished {
		t.Fatal("expected post-print cleanup to finish cleanly")
	}
	if timedOut {
		t.Error("expected timedOut=false after command already committed and printed success")
	}
	if exitCode != 0 {
		t.Errorf("expected exitCode=0 matching printed success, got %d", exitCode)
	}
	if err != nil {
		t.Errorf("expected nil error matching printed success, got %v", err)
	}
}
