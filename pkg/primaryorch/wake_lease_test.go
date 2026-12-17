// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package primaryorch

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/process"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAntigravityAdapter_RecordsWakeLeaseAndDeduplicatesConcurrentConversation(t *testing.T) {
	root := t.TempDir()
	invocationsPath := filepath.Join(root, "invocations.log")
	startedMarker := filepath.Join(root, "started.marker")
	releaseMarker := filepath.Join(root, "release.marker")

	t.Setenv("ANTIGRAVITY_LS_ADDRESS", "")
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "")
	t.Setenv("AGY_CONVERSATION_ID", "")
	t.Setenv("ANTIGRAVITY_PID", "")

	// Mock agy binary that signals start, waits for release marker, and logs each invocation.
	mockAgy := filepath.Join(root, "agy")
	script := "#!/bin/sh\n" +
		"echo \"$$:$*\" >> \"" + invocationsPath + "\"\n" +
		"echo \"$$\" > \"" + startedMarker + "\"\n" +
		"i=0\n" +
		"while [ ! -f \"" + releaseMarker + "\" ] && [ $i -lt 100 ]; do\n" +
		"  sleep 0.05\n" +
		"  i=$((i+1))\n" +
		"done\n" +
		"echo '{\"status\":\"ok\"}'\n"
	if err := fileutil.WriteFile(mockAgy, []byte(script), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	b := Binding{
		AgentID:        "peer-agent-1",
		Adapter:        AdapterAntigravity,
		LSAddress:      "127.0.0.1:51753",
		CSRFToken:      "csrf-token-test",
		ConversationID: "conv-single-flight-1",
		PID:            9999,
	}
	adapter := AntigravityAdapter{AgentAPIBin: mockAgy}
	req := WakeRequest{TaskID: "ATK-SF-1", Persona: "coder", Message: "continue work"}

	var firstRes WakeResult
	var firstErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		firstRes, firstErr = adapter.Wake(context.Background(), root, b, req)
	}()

	// Wait until the first wake child is running and its wake lease file is on disk.
	deadline := time.Now().Add(5 * time.Second)
	var leases []process.WakeLease
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(startedMarker); statErr == nil {
			leases, _ = process.ListWakeLeases(root)
			if len(leases) == 1 {
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(leases) != 1 {
		_ = fileutil.WriteFile(releaseMarker, []byte("go\n"), paths.FilePerm600)
		wg.Wait()
		t.Fatalf("expected 1 active wake lease on disk while wake is running, got %d", len(leases))
	}
	if leases[0].ConversationID != "conv-single-flight-1" {
		t.Errorf("lease ConversationID = %q, want conv-single-flight-1", leases[0].ConversationID)
	}
	if !process.SameCanonicalProjectRoot(leases[0].ProjectRoot, root) {
		t.Errorf("lease ProjectRoot = %q, want canonical %q", leases[0].ProjectRoot, root)
	}
	if leases[0].StartTime == "" {
		t.Errorf("expected non-empty OS StartTime recorded in wake lease")
	}

	// Second concurrent wake for the exact same conversation MUST be suppressed (single-flight).
	dupRes, dupErr := adapter.Wake(context.Background(), root, b, req)
	if dupErr != nil {
		_ = fileutil.WriteFile(releaseMarker, []byte("go\n"), paths.FilePerm600)
		wg.Wait()
		t.Fatalf("duplicate wake returned unexpected error: %v", dupErr)
	}
	if !dupRes.Skipped || dupRes.SkipReason != wakeSkipReasonActiveLease {
		t.Fatalf("expected duplicate wake skipped with %q, got %+v", wakeSkipReasonActiveLease, dupRes)
	}

	// Release the first wake and confirm it finishes cleanly and removes its lease.
	if err := fileutil.WriteFile(releaseMarker, []byte("go\n"), paths.FilePerm600); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if firstErr != nil {
		t.Fatalf("first wake returned error: %v", firstErr)
	}
	if firstRes.Skipped {
		t.Fatalf("first wake should not have been skipped: %+v", firstRes)
	}

	remaining, err := process.ListWakeLeases(root)
	if err != nil {
		t.Fatalf("ListWakeLeases after completion: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected 0 wake leases after completion, got %d", len(remaining))
	}

	// Verify the mock agy binary was executed exactly once (duplicate was blocked).
	invRaw, err := fileutil.ReadFile(invocationsPath)
	if err != nil {
		t.Fatalf("read invocations log: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(invRaw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected mock agy invoked exactly once, got %d invocations: %v", len(lines), lines)
	}
}
