// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package testdrive

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestEngine_NilReceiverAndCancelledContext(t *testing.T) {
	var nilEngine *Engine
	if _, err := nilEngine.Run(context.Background()); err == nil {
		t.Fatal("expected error from nil Engine.Run")
	}

	var out bytes.Buffer
	eng, err := NewEngine(TestDriveOptions{
		Writer:         &out,
		NonInteractive: true,
		Speed:          SpeedNormal,
	})
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}

	// Pre-cancelled context must abort immediately.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := eng.Run(cctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}

	// Context cancellation during sleep must abort promptly without waiting full delay.
	eng.delay = 5 * time.Second
	tctx, tcancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer tcancel()
	start := time.Now()
	if _, err := eng.Run(tctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded during sleep, got: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("expected sleep to cancel promptly, took %v", elapsed)
	}
}
