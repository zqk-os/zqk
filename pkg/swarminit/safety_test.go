// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package swarminit

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestRegistry_ZeroValueAndConcurrentSafety(t *testing.T) {
	var zero Registry
	noop := func(_ context.Context, _ *Env, _ Stage) (Result, error) { return Result{OK: true}, nil }
	zero.Register("stage-a", noop)
	if _, err := zero.Lookup("stage-a"); err != nil {
		t.Fatalf("expected stage-a in zero-value Registry, got: %v", err)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("swarminit_test", "register").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			zero.Register("stage-a", noop)
		}
	})
	goroutinelabels.NewGoroutine("swarminit_test", "lookup").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			if _, err := zero.Lookup("stage-a"); err != nil {
				t.Errorf("lookup failed on iter %d: %v", i, err)
				return
			}
		}
	})
	wg.Wait()
}

func TestProbeConversationViaAgentAPI_RejectsLeadingDashAndHandlesNilCtx(t *testing.T) {
	//nolint:staticcheck // intentionally testing nil context safety guard
	err := ProbeConversationViaAgentAPI(nil, "/bin/true", "", "--help")
	if err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected leading-dash rejection error, got: %v", err)
	}

	//nolint:staticcheck // intentionally testing nil context safety guard
	if got := DiscoverLSHTTP(nil, "", 0); got != "" {
		t.Fatalf("expected empty result for pid=0 and nil ctx, got %q", got)
	}
}
