// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package compose

import (
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestRegistry_ZeroValueAndDeterministicAllOrder(t *testing.T) {
	var zero Registry
	keys := []CompositionKey{
		{ObjectKind: "milestone", PipelineKind: KindCreate, Intent: "create"},
		{ObjectKind: "backlog_item", PipelineKind: KindCreate, Intent: "create"},
		{ObjectKind: "goal", PipelineKind: KindUpdate, Intent: "update"},
	}
	for _, k := range keys {
		zero.Put(&Definition{Key: k})
	}

	first := zero.All()
	if len(first) != 3 {
		t.Fatalf("expected 3 definitions, got %d", len(first))
	}
	for i := 0; i < 30; i++ {
		got := zero.All()
		for j := range first {
			if got[j].Key.String() != first[j].Key.String() {
				t.Fatalf("non-deterministic All() order on iter %d: got %s, want %s", i, got[j].Key.String(), first[j].Key.String())
			}
		}
	}
}

func TestDefaultRegistry_WarmAndResetConcurrentRaceFree(t *testing.T) {
	defer ResetDefaultForTest()
	emptyRoot := t.TempDir()
	var wg sync.WaitGroup
	wg.Add(2)

	goroutinelabels.NewGoroutine("compose_test", "warm_and_default").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 2; i++ {
			_ = WarmDefaultRegistry(emptyRoot)
			_ = Default().Len()
		}
	})

	goroutinelabels.NewGoroutine("compose_test", "reset_default").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 2; i++ {
			ResetDefaultForTest()
		}
	})

	wg.Wait()
}
