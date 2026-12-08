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

func TestGatewayDispatcher_MissingNodeReturnsImmediatelyWithoutTimeoutHang(t *testing.T) {
	t.Parallel()

	g := NewGatewayDispatcher(nil, 2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g.Start(ctx)
	defer g.Stop()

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
	g := NewGatewayDispatcher(nil, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g.Start(ctx)
	defer g.Stop()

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
			_, _ = g.Dispatch(ctx, routerObj, "payload")
		}
	})
	goroutinelabels.NewGoroutine("shockwave.test", "concurrent global").StartSimple(func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			SetGlobalDispatcher(g)
			_ = GetGlobalDispatcher()
		}
	})
	wg.Wait()
	SetGlobalDispatcher(nil)
}
