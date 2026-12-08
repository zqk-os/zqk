package relay

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestRelayServer_BufferPayloadInPlaceShiftBoundedCap(t *testing.T) {
	srv := NewServer("127.0.0.1:0")
	defer func() { _ = srv.Close() }()

	total := MaxBufferQueueSize * 3
	for i := 0; i < total; i++ {
		srv.BufferPayload("client-1", []byte(fmt.Sprintf("msg-%d", i)))
	}

	srv.bufferMu.RLock()
	q := srv.buffers["client-1"]
	qLen := len(q)
	qCap := cap(q)
	srv.bufferMu.RUnlock()

	if qLen != MaxBufferQueueSize {
		t.Fatalf("expected queue len %d, got %d", MaxBufferQueueSize, qLen)
	}
	if qCap > MaxBufferQueueSize*2 {
		t.Fatalf("expected bounded queue capacity (<= %d), got %d", MaxBufferQueueSize*2, qCap)
	}

	got := srv.GetBufferedPayloads("client-1")
	if len(got) != MaxBufferQueueSize {
		t.Fatalf("expected %d payloads, got %d", MaxBufferQueueSize, len(got))
	}
	wantFirst := fmt.Sprintf("msg-%d", total-MaxBufferQueueSize)
	wantLast := fmt.Sprintf("msg-%d", total-1)
	if string(got[0]) != wantFirst || string(got[len(got)-1]) != wantLast {
		t.Fatalf("unexpected FIFO window: first=%q (want %q), last=%q (want %q)", got[0], wantFirst, got[len(got)-1], wantLast)
	}
}

func TestRelayServer_AllowRefillCapSnapsLastRefill(t *testing.T) {
	srv := NewServer("127.0.0.1:0")
	defer func() { _ = srv.Close() }()

	if !srv.Allow("idle-client") {
		t.Fatal("expected initial request to be allowed")
	}

	// Simulate a client that was idle for 10 minutes.
	srv.rateMu.Lock()
	srv.limiters["idle-client"].lastRefill = time.Now().Add(-10 * time.Minute)
	srv.limiters["idle-client"].tokens = 0
	srv.rateMu.Unlock()

	before := time.Now()
	if !srv.Allow("idle-client") {
		t.Fatal("expected request after long idle to be allowed")
	}

	srv.rateMu.RLock()
	rl := srv.limiters["idle-client"]
	tokens := rl.tokens
	lastRefill := rl.lastRefill
	srv.rateMu.RUnlock()

	if tokens != MaxRateLimitTokens-1 {
		t.Fatalf("expected tokens=%d after refill+consume, got %d", MaxRateLimitTokens-1, tokens)
	}
	if lastRefill.Before(before.Add(-time.Second)) {
		t.Fatalf("expected lastRefill to snap near now (%v), got %v", before, lastRefill)
	}
}

func TestClient_NilValidatorAndConcurrentStateAccess(t *testing.T) {
	c := NewClient("wss://relay.example.invalid", nil)
	err := c.Connect(context.Background(), "dummy-token")
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for nil validator, got %v", err)
	}

	impl := c.(*clientImpl)
	impl.connected.Store(true)

	var wg sync.WaitGroup
	wg.Add(2)

	goroutinelabels.NewGoroutine("relay", "test_client_listen").StartSimple(func() {
		defer wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_ = c.Listen(ctx, nil)
	})

	goroutinelabels.NewGoroutine("relay", "test_client_disconnect").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 16; i++ {
			_ = c.Disconnect(context.Background())
		}
	})

	wg.Wait()
}
