// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package sync

import (
	"context"
	stdsync "sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestHiveMindSynchronizer_NilGuardsNonPositiveIntervalAndRace(t *testing.T) {
	t.Parallel()

	var nilSync *HiveMindSynchronizer
	nilSync.Start(context.Background(), time.Millisecond)
	nilSync.Stop()
	if err := nilSync.SyncNow(context.Background()); err == nil {
		t.Fatalf("expected error on nil synchronizer SyncNow")
	}

	// Nil dependencies must return an error instead of panicking.
	s := NewHiveMindSynchronizer(nil, nil, nil)
	if err := s.SyncNow(context.Background()); err == nil {
		t.Fatalf("expected error on nil dependencies SyncNow")
	}

	// Non-positive interval and nil ctx must not panic; concurrent Start/Stop must be race-free.
	var wg stdsync.WaitGroup
	for i := 0; i < 4; i++ {
		goroutinelabels.NewGoroutine("hivemind_sync_race", "concurrent synchronizer start/stop").WithWaitGroup(&wg).StartSimple(func() {
			s.Start(nilContext, 0)
			s.Stop()
		})
	}
	wg.Wait()
	s.Stop()
}
