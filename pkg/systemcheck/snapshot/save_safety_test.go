// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package snapshot

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/systemcheck"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCreateLatestSymlink_AtomicSwapAndNilContext(t *testing.T) {
	CreateLatestSymlink(nil, "snap.json")
	createLatestCompressedSymlink(nil, "snap.csnap")

	dir := t.TempDir()
	ctx := &SnapshotSaveContext{SnapshotPath: dir}

	CreateLatestSymlink(ctx, filepath.Join(dir, "check-snapshot-1.json"))
	CreateLatestSymlink(ctx, filepath.Join(dir, "check-snapshot-2.json"))

	target, err := fileutil.Readlink(filepath.Join(dir, "check-snapshot-latest.json"))
	if err != nil {
		t.Fatalf("readlink latest json: %v", err)
	}
	if target != "check-snapshot-2.json" {
		t.Fatalf("expected latest symlink target check-snapshot-2.json, got %q", target)
	}

	entries, err := fileutil.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".check-snapshot-latest") {
			t.Fatalf("unexpected leftover temp symlink: %s", e.Name())
		}
	}
}

func TestSaveCheckSnapshot_CopiesResultsSliceBeforeBackground(t *testing.T) {
	dir := t.TempDir()
	results := []systemcheck.CheckResult{
		{ObjectID: "OBJ-1", ObjectKind: "goal"},
	}
	if err := SaveCheckSnapshot(results, dir, dir, "check", nil); err != nil {
		t.Fatalf("SaveCheckSnapshot: %v", err)
	}
	// Mutating caller's slice immediately after SaveCheckSnapshot returns must not race.
	results[0].ObjectID = "MUTATED"

	// Wait deterministically for background goroutine to finish writing latest compressed snapshot before TempDir cleanup.
	latestCsnap := filepath.Join(dir, "check-snapshot-latest.csnap")
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		if _, err := fileutil.Stat(latestCsnap); err == nil {
			break
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", latestCsnap)
		}
	}
	snap, err := LoadCheckSnapshot(filepath.Join(dir, "check-snapshot-latest.json"))
	if err != nil {
		t.Fatalf("LoadCheckSnapshot: %v", err)
	}
	if len(snap.Results) != 1 || snap.Results[0].ObjectID != "OBJ-1" {
		t.Fatalf("expected persisted ObjectID OBJ-1, got %+v", snap.Results)
	}
}
