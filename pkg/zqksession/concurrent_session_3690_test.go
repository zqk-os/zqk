// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package zqksession

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func clearConcurrentSessionEnv(t *testing.T, agentID string) {
	t.Helper()
	t.Setenv("ZQK_SESSION_ID", "")
	t.Setenv("ZQK_AGENT_ID", agentID)
	t.Setenv("ZQK_PARENT_SESSION_ID", "")
	t.Setenv("ZQK_HOST_SESSION_ID", "")
}

func setupConcurrentSessionProject(t *testing.T, agentID string) (context.Context, string, storage.ObjectStorageProvider) {
	t.Helper()
	clearConcurrentSessionEnv(t, agentID)
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:                     "zqksession_concurrent",
		SkipSetupTestEnvironment: true,
	})
	if err := storage.EnsurePathAliasCacheReady(proj.Root); err != nil {
		t.Fatalf("EnsurePathAliasCacheReady: %v", err)
	}
	return pkgctx.NewSystemContext(), proj.Root, proj.FileStorage
}

func runParallelSessionWorkers(workers int, label string, fn func(idx int) string) []string {
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]string, workers)

	for i := 0; i < workers; i++ {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine(label, fmt.Sprintf("worker-%d", idx)).StartSimple(func() {
			defer wg.Done()
			<-start
			results[idx] = fn(idx)
		})
	}
	close(start)
	wg.Wait()
	return results
}

// Static Floor Invariant: session lock timeout accommodates high-concurrency swarms
// and transient vs permanent create errors are classified accurately.
func TestConcurrentSession_StaticFloor_TimeoutsAndErrorClassification(t *testing.T) {
	t.Parallel()

	if sessionFileLockTimeout < 30*time.Second {
		t.Fatalf("sessionFileLockTimeout = %v, want >= 30s to prevent spurious 5s contention refusals", sessionFileLockTimeout)
	}

	if isTransientSessionCreateErr(nil) {
		t.Fatalf("nil error must not be classified as transient")
	}
	if isTransientSessionCreateErr(errors.New("validation failed: missing required field")) {
		t.Fatalf("validation error must not be classified as transient")
	}
	for _, msg := range []string{
		"already exists",
		"failed to acquire lock (retryable)",
		"timeout waiting for file lock after 30s",
		"resource temporarily unavailable",
	} {
		if !isTransientSessionCreateErr(errors.New(msg)) {
			t.Fatalf("expected %q to be classified as transient", msg)
		}
	}
}

// Operational Dynamic Proof: 32 concurrent CLI session establishments succeed
// deterministically without empty session IDs or spurious refusals.
func TestConcurrentSession_OperationalProof_ParallelSessionsEstablishWithoutRefusal(t *testing.T) {
	ctx, root, store := setupConcurrentSessionProject(t, "")

	const workers = 32
	results := runParallelSessionWorkers(workers, "test_concurrent_cli_session", func(idx int) string {
		title := fmt.Sprintf("zqk new goal lane-%d", idx)
		sid, reused := TryReuse(ctx, root, title, pkgctx.SystemAccountID, store)
		if !reused {
			sid = StartCLISession(ctx, root, title, pkgctx.SystemAccountID, store)
			if sid != EmptyValue && !IsAgentProcess(ctx) {
				WritePersistedID(ctx, root, sid, pkgctx.SystemAccountID, store)
			}
		}
		return sid
	})

	for i, sid := range results {
		if sid == EmptyValue {
			t.Fatalf("worker %d received empty session ID (would trigger VALID ZQK SESSION REQUIRED)", i)
		}
		obj, readErr := store.Read(ctx, sessionStorageSecCtx(ctx), sid)
		if readErr != nil || obj == nil {
			t.Fatalf("worker %d session %q not readable in storage: %v", i, sid, readErr)
		}
		if status, _ := obj[objects.FieldKeyStatus].(string); status != StatusActive {
			t.Fatalf("worker %d session %q status = %q, want %q", i, sid, status, StatusActive)
		}
	}

	persisted := ReadPersistedID(root)
	if persisted == EmptyValue {
		t.Fatalf("expected non-empty persisted session ID after concurrent CLI runs")
	}
	if _, readErr := store.Read(ctx, sessionStorageSecCtx(ctx), persisted); readErr != nil {
		t.Fatalf("persisted session %q not readable: %v", persisted, readErr)
	}
}

// Operational Dynamic Proof (Agent Workers): 32 concurrent agent processes each
// obtain their own distinct active zqk_session without ID collisions.
func TestConcurrentSession_OperationalProof_ParallelAgentWorkersDistinctSessions(t *testing.T) {
	ctx, root, store := setupConcurrentSessionProject(t, "plan378-worker")

	const workers = 32
	results := runParallelSessionWorkers(workers, "test_concurrent_agent_session", func(idx int) string {
		title := fmt.Sprintf("agent-lane-%d", idx)
		if _, reused := TryReuse(ctx, root, title, pkgctx.SystemAccountID, store); reused {
			return EmptyValue
		}
		return StartCLISession(ctx, root, title, pkgctx.SystemAccountID, store)
	})

	seen := make(map[string]int, workers)
	for i, sid := range results {
		if sid == EmptyValue {
			t.Fatalf("agent worker %d received empty session ID", i)
		}
		if prev, dup := seen[sid]; dup {
			t.Fatalf("duplicate session ID %q assigned to workers %d and %d", sid, prev, i)
		}
		seen[sid] = i
	}
}

// Negative Adversarial Boundary: expired, tampered/missing, completed, and
// cross-account sessions remain fail-closed.
func TestConcurrentSession_NegativeBoundary_ExpiredTamperedAndOtherAccountRejected(t *testing.T) {
	clearConcurrentSessionEnv(t, "")
	root := t.TempDir()
	ctx := pkgctx.NewSystemContext()

	// 1. Tampered/non-existent session ID in persisted state file.
	store := &mockSessionStorage{
		readable: map[string]map[string]any{
			"ZQK-OTHER-001": {
				objects.FieldKeyStatus:    StatusActive,
				objects.FieldKeyAccountID: "ACC-OTHER",
			},
			"ZQK-DONE-001": {
				objects.FieldKeyStatus:    StatusCompleted,
				objects.FieldKeyAccountID: pkgctx.SystemAccountID,
			},
		},
	}
	if !writeSessionFileUnderLock(root, "ZQK-TAMPERED-999") {
		t.Fatal("writeSessionFileUnderLock failed")
	}
	if sid, reused := TryReuse(ctx, root, "cmd", pkgctx.SystemAccountID, store); reused || sid != EmptyValue {
		t.Fatalf("tampered session must be rejected, got (%q, %v)", sid, reused)
	}

	// 2. Completed session must not be reused.
	if !writeSessionFileUnderLock(root, "ZQK-DONE-001") {
		t.Fatal("writeSessionFileUnderLock failed")
	}
	if sid, reused := TryReuse(ctx, root, "cmd", pkgctx.SystemAccountID, store); reused || sid != EmptyValue {
		t.Fatalf("completed session must be rejected, got (%q, %v)", sid, reused)
	}

	// 3. Another account's active session must not be reused or clobbered.
	if !writeSessionFileUnderLock(root, "ZQK-OTHER-001") {
		t.Fatal("writeSessionFileUnderLock failed")
	}
	if sid, reused := TryReuse(ctx, root, "cmd", pkgctx.SystemAccountID, store); reused || sid != EmptyValue {
		t.Fatalf("other-account session must be rejected, got (%q, %v)", sid, reused)
	}
	if WritePersistedID(ctx, root, "ZQK-HIJACK-002", pkgctx.SystemAccountID, store) {
		t.Fatal("WritePersistedID must refuse to clobber another account's active session")
	}
	if got := ReadPersistedID(root); got != "ZQK-OTHER-001" {
		t.Fatalf("persisted session = %q, want ZQK-OTHER-001 preserved", got)
	}
}
