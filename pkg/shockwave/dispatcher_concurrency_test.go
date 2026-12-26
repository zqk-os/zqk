package shockwave

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
)

type echoNode struct{}

func (echoNode) Deliver(_ context.Context, payload interface{}, _ TierMask) (interface{}, error) {
	return payload, nil
}

func startConcurrencyTestDispatcher(t *testing.T, workers int) (*GatewayDispatcher, context.Context) {
	t.Helper()
	g := NewGatewayDispatcher(nil, workers)
	ctx, cancel := context.WithCancel(context.Background())
	g.Start(ctx)
	t.Cleanup(func() {
		g.Stop()
		cancel()
	})
	return g, ctx
}

func TestGatewayDispatcher_MissingNodeReturnsImmediatelyWithoutTimeoutHang(t *testing.T) {
	t.Parallel()

	g, ctx := startConcurrencyTestDispatcher(t, 2)

	// Registering a nil node must remove it rather than panic on delivery.
	g.RegisterNode("missing-node", echoNode{})
	g.RegisterNode("missing-node", nil)

	routerObj := map[string]interface{}{
		objects.FieldKeyKind: "shockwave_router",
		objects.FieldKeySpec: map[string]interface{}{
			"routes": []interface{}{
				map[string]interface{}{"node_id": "missing-node"},
			},
			objects.FieldKeyReduceStrategy: map[string]interface{}{
				"require_all":             true,
				objects.FieldKeyTimeoutMs: 5000,
			},
		},
	}

	start := time.Now()
	_, err := g.Dispatch(ctx, routerObj, "hello")
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected error for missing node with require_all=true, got nil")
	}
	if elapsed > time.Second {
		t.Fatalf("Dispatch hung waiting for missing-node timeout: elapsed=%v", elapsed)
	}
}

func TestGatewayDispatcher_ConcurrentRegisterDispatchAndGlobalAccess(t *testing.T) {
	g, ctx := startConcurrencyTestDispatcher(t, 4)

	g.RegisterNode("n1", echoNode{})

	routerObj := map[string]interface{}{
		objects.FieldKeyKind: "shockwave_router",
		objects.FieldKeySpec: map[string]interface{}{
			"routes": []interface{}{
				map[string]interface{}{"node_id": "n1"},
			},
		},
	}

	var wg sync.WaitGroup
	wg.Add(3)
	goroutinelabels.NewGoroutine("shockwave.test", "concurrent register").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			g.RegisterNode("dynamic", echoNode{})
			g.RegisterNode("dynamic", nil)
		}
	})
	goroutinelabels.NewGoroutine("shockwave.test", "concurrent dispatch").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			if _, err := g.Dispatch(ctx, routerObj, "payload"); err != nil {
				t.Errorf("concurrent dispatch failed: %v", err)
			}
		}
	})
	goroutinelabels.NewGoroutine("shockwave.test", "concurrent global").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			SetGlobalDispatcher(g)
			if got := GetGlobalDispatcher(); got == nil {
				t.Errorf("expected non-nil global dispatcher")
			}
		}
	})
	wg.Wait()
	SetGlobalDispatcher(nil)
}
