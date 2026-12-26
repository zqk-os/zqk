// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package relay

import (
	"context"
	"net"
	"net/http"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func reserveLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback ephemeral port: %v", err)
	}
	addr := ln.Addr().String()
	if cerr := ln.Close(); cerr != nil {
		t.Fatalf("close ephemeral listener: %v", cerr)
	}
	return addr
}

func waitForRelayHealth(t *testing.T, addr string) {
	t.Helper()
	client := &http.Client{Timeout: 200 * time.Millisecond}
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	url := "http://" + addr + "/health"
	for {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
		if err != nil {
			t.Fatalf("build health request: %v", err)
		}
		resp, err := client.Do(req)
		if err == nil {
			closeErr := resp.Body.Close()
			if closeErr != nil {
				t.Errorf("close health response body: %v", closeErr)
			}
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		select {
		case <-deadline.C:
			t.Fatalf("timed out waiting for relay server %s to answer /health", addr)
		case <-ticker.C:
		}
	}
}

func TestRelayServer_Allow_PartialTokenRefill(t *testing.T) {
	t.Parallel()

	s := NewServer("127.0.0.1:0")
	defer func() {
		if err := s.Close(); err != nil {
			t.Errorf("close server: %v", err)
		}
	}()

	clientID := "partial-refill-client"
	for i := 0; i < MaxRateLimitTokens; i++ {
		if !s.Allow(clientID) {
			t.Fatalf("expected token %d to be allowed", i)
		}
	}
	if s.Allow(clientID) {
		t.Fatal("expected bucket to be exhausted after MaxRateLimitTokens requests")
	}

	// Simulate 450ms elapsed at 5 tokens/sec => tokensToAdd = 2 (< MaxRateLimitTokens).
	origRefill := time.Now().Add(-450 * time.Millisecond)
	s.rateMu.Lock()
	s.limiters[clientID].lastRefill = origRefill
	s.rateMu.Unlock()

	if !s.Allow(clientID) {
		t.Fatal("expected first request after partial refill to succeed")
	}

	s.rateMu.RLock()
	remaining := s.limiters[clientID].tokens
	updatedRefill := s.limiters[clientID].lastRefill
	s.rateMu.RUnlock()

	if remaining != 1 {
		t.Fatalf("expected 1 remaining token after 2 refilled and 1 consumed, got %d", remaining)
	}
	expectedRefill := origRefill.Add(400 * time.Millisecond)
	if !updatedRefill.Equal(expectedRefill) {
		t.Fatalf("expected lastRefill=%v, got %v", expectedRefill, updatedRefill)
	}

	if !s.Allow(clientID) {
		t.Fatal("expected second partially refilled token to succeed")
	}
	if s.Allow(clientID) {
		t.Fatal("expected bucket to be exhausted again after consuming both refilled tokens")
	}
}

func startRelayServerAndWaitReady(t *testing.T, label, desc string) (*RelayServer, <-chan error) {
	t.Helper()
	addr := reserveLoopbackAddr(t)
	s := NewServer(addr)
	startErrCh := make(chan error, 1)
	goroutinelabels.NewGoroutine(label, desc).StartSimple(func() {
		startErrCh <- s.Start()
	})
	waitForRelayHealth(t, addr)
	return s, startErrCh
}

func TestRelayServer_Start_GracefulShutdownViaClose(t *testing.T) {
	s, startErrCh := startRelayServerAndWaitReady(t, "test.relay.start_close", "start relay server for close test")

	if err := s.Close(); err != nil {
		t.Fatalf("Close returned error: %v", err)
	}

	select {
	case err := <-startErrCh:
		if err != nil {
			t.Fatalf("expected Start to return nil on graceful Close, got: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Start to return after Close")
	}
}

func TestRelayServer_Start_GracefulShutdownViaSIGTERM(t *testing.T) {
	s, startErrCh := startRelayServerAndWaitReady(t, "test.relay.start_sigterm", "start relay server for SIGTERM test")

	proc, err := os.FindProcess(os.Getpid())
	if err != nil {
		t.Fatalf("find self process: %v", err)
	}
	if sigErr := proc.Signal(syscall.SIGTERM); sigErr != nil {
		t.Fatalf("send SIGTERM to self: %v", sigErr)
	}

	select {
	case startErr := <-startErrCh:
		if startErr != nil {
			t.Fatalf("expected Start to return nil on graceful SIGTERM, got: %v", startErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Start to return after SIGTERM")
	}

	// Ensure server cleanup goroutine is fully closed.
	if closeErr := s.Close(); closeErr != nil {
		t.Fatalf("post-SIGTERM Close returned error: %v", closeErr)
	}
}
