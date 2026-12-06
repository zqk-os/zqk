package relay

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/license"
)

func TestRelayClient_NilValidatorNilCtxAndConcurrentState(t *testing.T) {
	cNoVal := NewClient("wss://relay.example", nil)
	if err := cNoVal.Connect(context.Background(), "tok"); err == nil {
		t.Fatal("expected error for nil validator")
	}

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient("wss://relay.example", license.NewValidator(pub))
	tok := generateTestToken(t, priv, "relay_access")
	if err := c.Connect(context.Background(), tok); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	if err := c.Listen(nil, nil); err == nil { //nolint:staticcheck // testing nil ctx guard
		t.Fatal("expected error for nil ctx in Listen")
	}

	// Concurrent Connect / Listen / Disconnect must not data race.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var wg sync.WaitGroup
	wg.Add(2)
	goroutinelabels.NewGoroutine("relay-test-listen", "concurrent Listen").StartSimple(func() {
		defer wg.Done()
		_ = c.Listen(ctx, nil)
	})
	goroutinelabels.NewGoroutine("relay-test-disconnect", "concurrent Disconnect").StartSimple(func() {
		defer wg.Done()
		_ = c.Disconnect(context.Background())
	})
	wg.Wait()
}

func TestRelayServer_BufferPayloadClonesAndCapsBackingArray(t *testing.T) {
	s := NewServer(":0")
	defer func() { _ = s.Close() }()

	orig := []byte("immutable")
	s.BufferPayload("c1", orig)
	orig[0] = 'X'
	got := s.GetBufferedPayloads("c1")
	if len(got) != 1 || !bytes.Equal(got[0], []byte("immutable")) {
		t.Fatalf("expected cloned payload \"immutable\", got %q", got)
	}

	for i := 0; i < MaxBufferQueueSize+25; i++ {
		s.BufferPayload("c2", []byte("msg"))
	}
	s.bufferMu.RLock()
	qLen := len(s.buffers["c2"])
	qCap := cap(s.buffers["c2"])
	s.bufferMu.RUnlock()
	if qLen != MaxBufferQueueSize {
		t.Fatalf("expected queue len %d, got %d", MaxBufferQueueSize, qLen)
	}
	if qCap > MaxBufferQueueSize*2 {
		t.Fatalf("expected bounded queue capacity, got %d", qCap)
	}

	var nilSrv *RelayServer
	nilSrv.BufferPayload("c1", []byte("x"))
	if err := nilSrv.Close(); err != nil {
		t.Fatalf("expected nil Close to succeed, got %v", err)
	}
}
