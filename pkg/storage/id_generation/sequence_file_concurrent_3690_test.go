// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package id_generation

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/syscallutil"
)

func TestSequenceFile_StaticFloor_TimeoutAndBackoff(t *testing.T) {
	t.Parallel()

	if sequenceFlockTimeout < 30*time.Second {
		t.Fatalf("sequenceFlockTimeout = %v, want >= 30s", sequenceFlockTimeout)
	}
	if d := jitteredSequenceFlockBackoff(20*time.Millisecond, 5*time.Millisecond); d > 5*time.Millisecond {
		t.Fatalf("jitteredSequenceFlockBackoff exceeded remaining: %v", d)
	}
	if d := jitteredSequenceFlockBackoff(20*time.Millisecond, 0); d != 0 {
		t.Fatalf("jitteredSequenceFlockBackoff with 0 remaining = %v, want 0", d)
	}
}

func TestSequenceFile_OperationalProof_ConcurrentAllocationsUnique(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	const workers = 32
	start := make(chan struct{})
	var wg sync.WaitGroup
	ids := make([]string, workers)
	errs := make([]error, workers)

	for i := 0; i < workers; i++ {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("test_concurrent_seq_alloc", fmt.Sprintf("worker-%d", idx)).StartSimple(func() {
			defer wg.Done()
			<-start
			allocated, err := AllocateSequenceRange(dir, "ZQK", 3, 1, 1, nil)
			if err != nil {
				errs[idx] = err
				return
			}
			if len(allocated) == 1 {
				ids[idx] = allocated[0]
			}
		})
	}
	close(start)
	wg.Wait()

	seen := make(map[string]struct{}, workers)
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("worker %d AllocateSequenceRange failed: %v", i, errs[i])
		}
		if ids[i] == "" {
			t.Fatalf("worker %d got empty ID", i)
		}
		if _, dup := seen[ids[i]]; dup {
			t.Fatalf("duplicate sequence ID %q", ids[i])
		}
		seen[ids[i]] = struct{}{}
	}
}

func TestSequenceFile_NegativeBoundary_FlockTimeoutFailsClosed(t *testing.T) {
	dir := t.TempDir()
	seqPath, err := resolveSequenceFilePath(dir, "ZQK")
	if err != nil {
		t.Fatalf("resolveSequenceFilePath: %v", err)
	}
	holder, closeHolder, err := openSequenceFile(seqPath)
	if err != nil {
		t.Fatalf("openSequenceFile: %v", err)
	}
	defer closeHolder()

	if err := syscallutil.FileFlock(holder, syscallutil.LockEx|syscallutil.LockNB); err != nil {
		t.Fatalf("holder FileFlock: %v", err)
	}
	defer func() {
		if unlockErr := syscallutil.FileFlock(holder, syscallutil.LockUn); unlockErr != nil {
			t.Logf("unlock holder FileFlock: %v", unlockErr)
		}
	}()

	origTimeout := sequenceFlockTimeout
	sequenceFlockTimeout = 40 * time.Millisecond
	t.Cleanup(func() { sequenceFlockTimeout = origTimeout })

	contender, closeContender, err := openSequenceFile(seqPath)
	if err != nil {
		t.Fatalf("openSequenceFile contender: %v", err)
	}
	defer closeContender()

	if err := acquireSequenceFlock(contender); err == nil {
		t.Fatal("expected acquireSequenceFlock to fail closed on lock timeout")
	}
}
