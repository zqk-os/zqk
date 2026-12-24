// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package zqksession

import (
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSessionFileUnderLock_TimeoutReturnsFalseAndDoesNotPoisonCache(t *testing.T) {
	root := t.TempDir()
	stateDir := sessionStateDir(root)
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if !writeSessionFileUnderLock(root, "ZQK-ORIGINAL-001") {
		t.Fatalf("initial writeSessionFileUnderLock failed")
	}

	origTimeout := sessionFileLockTimeout
	sessionFileLockTimeout = 30 * time.Millisecond
	t.Cleanup(func() { sessionFileLockTimeout = origTimeout })

	// Hold the file lock from another handle so both write and read time out.
	holder, err := storage.NewFileLock(sessionLockPath(root))
	if err != nil {
		t.Fatalf("NewFileLock failed: %v", err)
	}
	locked := false
	defer func() {
		if locked {
			if unlockErr := holder.Unlock(); unlockErr != nil {
				t.Errorf("holder.Unlock cleanup failed: %v", unlockErr)
			}
		}
		if closeErr := holder.Close(); closeErr != nil {
			t.Errorf("holder.Close failed: %v", closeErr)
		}
	}()

	if err := holder.Lock(); err != nil {
		t.Fatalf("holder.Lock failed: %v", err)
	}
	locked = true

	// Write must fail closed (return false) on lock timeout instead of falsely succeeding.
	if ok := writeSessionFileUnderLock(root, "ZQK-OVERWRITE-002"); ok {
		t.Fatalf("expected writeSessionFileUnderLock to return false on lock timeout")
	}

	// Read on lock timeout must return empty without poisoning persistedIDs cache.
	if got := readSessionFileUnderLock(root); got != EmptyValue {
		t.Fatalf("expected empty read on lock timeout, got %q", got)
	}

	if err := holder.Unlock(); err != nil {
		t.Fatalf("holder.Unlock failed: %v", err)
	}
	locked = false

	// Once unlocked, reading must recover the original persisted ID (not a cached empty string).
	if got := readSessionFileUnderLock(root); got != "ZQK-ORIGINAL-001" {
		t.Fatalf("expected ZQK-ORIGINAL-001 after unlock, got %q", got)
	}
}
