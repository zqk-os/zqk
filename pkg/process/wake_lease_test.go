// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package process

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
)

func TestWakeLease_WriteListRemoveAndExpiry(t *testing.T) {
	root := t.TempDir()
	now := time.Now().UTC()

	leasePath, err := WriteWakeLease(root, WakeLease{
		PID:            42421,
		ConversationID: "conv-alpha",
		AgentID:        "peer-agent-1",
		Adapter:        "antigravity",
		Command:        "agy",
		StartTime:      "Wed Dec 16 15:00:00 2026",
		StartedAt:      now.Format(time.RFC3339Nano),
		ExpiresAt:      now.Add(5 * time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("WriteWakeLease() error = %v", err)
	}
	wantPath := paths.WakeLeasePath(root, 42421)
	if leasePath != wantPath {
		t.Fatalf("leasePath = %q, want %q", leasePath, wantPath)
	}

	got, err := ReadWakeLease(leasePath)
	if err != nil {
		t.Fatalf("ReadWakeLease() error = %v", err)
	}
	if got.PID != 42421 || got.ConversationID != "conv-alpha" || !SameCanonicalProjectRoot(got.ProjectRoot, root) {
		t.Fatalf("unexpected lease round-trip: %+v", got)
	}
	if IsLeaseExpired(got, now.Add(1*time.Minute)) {
		t.Fatal("expected lease to be active before ExpiresAt")
	}
	if !IsLeaseExpired(got, now.Add(6*time.Minute)) {
		t.Fatal("expected lease to be expired after ExpiresAt")
	}

	leases, err := ListWakeLeases(root)
	if err != nil || len(leases) != 1 {
		t.Fatalf("ListWakeLeases() = (%d, %v), want (1, nil)", len(leases), err)
	}

	if err := RemoveWakeLease(root, 42421); err != nil {
		t.Fatalf("RemoveWakeLease() error = %v", err)
	}
	if _, err := os.Stat(leasePath); !os.IsNotExist(err) {
		t.Fatalf("expected lease file removed, stat err = %v", err)
	}
}

func TestActiveConversationLease_SingleFlightAndAutoPrune(t *testing.T) {
	root := t.TempDir()
	siblingRoot := t.TempDir()
	now := time.Now().UTC()

	// Active lease owned by this project for conv-1.
	_, err := WriteWakeLease(root, WakeLease{
		PID:            51001,
		ProjectRoot:    root,
		ConversationID: "conv-1",
		StartTime:      "T-51001",
		StartedAt:      now.Format(time.RFC3339Nano),
		ExpiresAt:      now.Add(5 * time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("WriteWakeLease active: %v", err)
	}

	// Foreign/sibling lease planted in directory must be ignored.
	_, err = WriteWakeLease(root, WakeLease{
		PID:            51002,
		ProjectRoot:    siblingRoot,
		ConversationID: "conv-foreign",
		StartTime:      "T-51002",
		StartedAt:      now.Format(time.RFC3339Nano),
		ExpiresAt:      now.Add(5 * time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("WriteWakeLease foreign: %v", err)
	}

	// Recycled-PID lease for conv-recycled must be auto-pruned and NOT block.
	recycledPath, err := WriteWakeLease(root, WakeLease{
		PID:            51003,
		ProjectRoot:    root,
		ConversationID: "conv-recycled",
		StartTime:      "T-OLD",
		StartedAt:      now.Format(time.RFC3339Nano),
		ExpiresAt:      now.Add(5 * time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("WriteWakeLease recycled: %v", err)
	}

	// Dead-PID lease for conv-dead must be auto-pruned and NOT block.
	deadPath, err := WriteWakeLease(root, WakeLease{
		PID:            51004,
		ProjectRoot:    root,
		ConversationID: "conv-dead",
		StartTime:      "T-51004",
		StartedAt:      now.Format(time.RFC3339Nano),
		ExpiresAt:      now.Add(5 * time.Minute).Format(time.RFC3339Nano),
	})
	if err != nil {
		t.Fatalf("WriteWakeLease dead: %v", err)
	}

	alive := func(pid int) bool { return pid != 51004 }
	starts := func(pid int) string {
		switch pid {
		case 51001:
			return "T-51001"
		case 51002:
			return "T-51002"
		case 51003:
			return "T-RECYCLED-NEW"
		default:
			return ""
		}
	}

	if lease, ok := ActiveConversationLease(root, "conv-1", now, alive, starts); !ok || lease == nil || lease.PID != 51001 {
		t.Fatalf("expected active lease PID 51001 for conv-1, got (%+v, %v)", lease, ok)
	}
	if lease, ok := ActiveConversationLease(root, "conv-foreign", now, alive, starts); ok || lease != nil {
		t.Fatalf("foreign project_root lease must not match, got (%+v, %v)", lease, ok)
	}
	if lease, ok := ActiveConversationLease(root, "conv-recycled", now, alive, starts); ok || lease != nil {
		t.Fatalf("recycled PID lease must not match, got (%+v, %v)", lease, ok)
	}
	if _, err := os.Stat(recycledPath); !os.IsNotExist(err) {
		t.Fatalf("expected recycled lease auto-pruned, stat err = %v", err)
	}
	if lease, ok := ActiveConversationLease(root, "conv-dead", now, alive, starts); ok || lease != nil {
		t.Fatalf("dead PID lease must not match, got (%+v, %v)", lease, ok)
	}
	if _, err := os.Stat(deadPath); !os.IsNotExist(err) {
		t.Fatalf("expected dead lease auto-pruned, stat err = %v", err)
	}

	// Ensure SameCanonicalProjectRoot distinguishes sibling prefixes.
	base := t.TempDir()
	if SameCanonicalProjectRoot(filepath.Join(base, "proj"), filepath.Join(base, "proj-2")) {
		t.Fatal("sibling prefix paths must not match")
	}
}
