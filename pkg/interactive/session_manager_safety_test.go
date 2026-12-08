// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package interactive

import (
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestInteractiveSessionManager_NilReceiver(t *testing.T) {
	var ism *InteractiveSessionManager
	if id := ism.GenerateSessionID(); id == "" {
		t.Fatal("expected non-empty fallback session ID for nil manager")
	}
	if id := ism.CreateSession("goal", nil); id != "" {
		t.Fatalf("expected empty session ID from nil manager, got %q", id)
	}
	if s, ok := ism.GetSession("any"); ok || s != nil {
		t.Fatalf("expected (nil, false) from nil manager, got (%v, %v)", s, ok)
	}
	if err := ism.UpdateSession("any", nil); err == nil {
		t.Fatal("expected error from nil manager UpdateSession")
	}
	ism.DeleteSession("any")
	if got := ism.CleanupExpiredSessions(); got != 0 {
		t.Fatalf("expected 0 from nil manager CleanupExpiredSessions, got %d", got)
	}
}

func TestInteractiveSessionManager_GetAndUpdateConcurrentRaceFree(t *testing.T) {
	ism := NewInteractiveSessionManager(5 * time.Minute)
	id := ism.CreateSessionWithBuilder("goal", &LoopState{}, "b0", "v1")

	var wg sync.WaitGroup
	wg.Add(2)

	goroutinelabels.NewGoroutine("interactive_test", "get_session").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			snap, ok := ism.GetSession(id)
			if !ok || snap == nil {
				t.Errorf("expected active session on iteration %d", i)
				return
			}
			// Mutate returned snapshot to confirm caller cannot corrupt internal state.
			snap.SchemaVersion = "mutated-by-caller"
			_ = snap.LastUpdatedAt
		}
	})

	goroutinelabels.NewGoroutine("interactive_test", "update_session").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			if err := ism.UpdateSessionWithBuilder(id, &LoopState{}, "b1", "v2"); err != nil {
				t.Errorf("unexpected update error on iteration %d: %v", i, err)
				return
			}
		}
	})

	wg.Wait()

	finalSnap, ok := ism.GetSession(id)
	if !ok || finalSnap == nil {
		t.Fatal("expected session to remain active")
	}
	if finalSnap.SchemaVersion != "v2" {
		t.Fatalf("expected SchemaVersion v2, got %q", finalSnap.SchemaVersion)
	}
}
