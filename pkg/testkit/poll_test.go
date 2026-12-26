// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package testkit_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestEventually(t *testing.T) {
	var count int32
	polledOnce := make(chan struct{})
	var signalOnce sync.Once
	goroutinelabels.NewGoroutine("test_eventually", "increment counter").StartSimple(func() {
		<-polledOnce
		atomic.StoreInt32(&count, 5)
	})

	testkit.Eventually(t, 500*time.Millisecond, 5*time.Millisecond, func() bool {
		signalOnce.Do(func() { close(polledOnce) })
		return atomic.LoadInt32(&count) == 5
	})
}

func TestEventuallyWithContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	var counter int32
	polledOnce := make(chan struct{})
	var signalOnce sync.Once
	goroutinelabels.NewGoroutine("test_eventually_ctx", "increment counter").StartSimple(func() {
		<-polledOnce
		atomic.StoreInt32(&counter, 10)
	})

	err := testkit.EventuallyWithContext(ctx, 5*time.Millisecond, func(ctx context.Context) (bool, error) {
		signalOnce.Do(func() { close(polledOnce) })
		return atomic.LoadInt32(&counter) == 10, nil
	})
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
}
