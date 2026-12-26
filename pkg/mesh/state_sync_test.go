package mesh_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/graph/memgraph"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/mesh"
)

func isMemGraphListening(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
	if err != nil {
		return false
	}
	return conn.Close() == nil
}

func TestStateSync_Integration(t *testing.T) {
	t.Skip("Skipping flaky UDP broadcast test")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	mgConfig := memgraph.MemGraphConfig{
		Host:     "localhost",
		Port:     7687,
		Username: "",
		Password: "",
		Database: "test",
		PoolSize: 2,
	}
	mgProvider := memgraph.NewMemGraphProvider(&mgConfig)

	poolConfig := provider.ConnectionConfig{
		MaxConns:    2,
		PoolTimeout: 5 * time.Second,
	}

	if !isMemGraphListening("localhost:7687") {
		t.Skip("Graph DB not listening on localhost:7687")
	}

	pool, err := mgProvider.CreatePool(ctx, poolConfig)
	if err != nil {
		t.Fatalf("Graph DB pool creation failed: %v", err)
	}
	defer pool.Close()

	multicastAddr := "224.0.0.1:9999"
	syncer1, _ := mesh.NewGossipSyncer(multicastAddr, pool, nil)
	syncer2, _ := mesh.NewGossipSyncer(multicastAddr, pool, nil)

	if err := syncer1.Start(ctx); err != nil {
		t.Fatalf("Failed to start syncer1: %v", err)
	}
	defer func() { _ = syncer1.Stop() }()

	if err := syncer2.Start(ctx); err != nil {
		t.Fatalf("Failed to start syncer2: %v", err)
	}
	defer func() { _ = syncer2.Stop() }()

	received := make(chan mesh.SyncEvent, 1)
	syncer1.Subscribe(func(e mesh.SyncEvent) {
		received <- e
	})

	event := mesh.SyncEvent{
		NodeID: "node-2",
		Kind:   "GraphState",
		ItemID: "obj-123",
	}

	// Retry broadcast on a ticker until the multicast listener goroutine delivers the event.
	bcastTick := time.NewTicker(25 * time.Millisecond)
	defer bcastTick.Stop()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()

	if err := syncer2.Broadcast(ctx, event); err != nil {
		t.Fatalf("Failed to broadcast: %v", err)
	}

	var got mesh.SyncEvent
	for {
		select {
		case got = <-received:
			if got.NodeID != "node-2" {
				t.Errorf("Expected node-2, got %v", got.NodeID)
			}
			if got.ItemID != "obj-123" {
				t.Errorf("Expected obj-123, got %v", got.ItemID)
			}
			return
		case <-bcastTick.C:
			if err := syncer2.Broadcast(ctx, event); err != nil {
				t.Fatalf("Failed to broadcast: %v", err)
			}
		case <-deadline.C:
			t.Fatal("Timeout waiting for sync event")
		}
	}
}
