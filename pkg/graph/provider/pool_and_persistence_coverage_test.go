package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestMockStore_SaveAndLoadFromDiskRoundTrip(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", t.TempDir())
	ctx := context.Background()

	store1 := NewMockStore()
	conn1 := &MockConnection{store: store1}

	if err := conn1.CreateNode(ctx, Node{
		ID:         "n-persist-1",
		Labels:     []string{"Goal"},
		Properties: map[string]any{"title": "Persist Me"},
	}); err != nil {
		t.Fatalf("CreateNode 1: %v", err)
	}
	if err := conn1.CreateNode(ctx, Node{
		ID:         "n-persist-2",
		Labels:     []string{"Requirement"},
		Properties: map[string]any{"title": "Child Req"},
	}); err != nil {
		t.Fatalf("CreateNode 2: %v", err)
	}
	if err := conn1.CreateEdge(ctx, Edge{
		FromID:     "n-persist-1",
		ToID:       "n-persist-2",
		Type:       "HAS_REQ",
		Properties: map[string]any{"weight": 1},
	}); err != nil {
		t.Fatalf("CreateEdge: %v", err)
	}

	// Second store reading from the same ZQK_PROJECT_ROOT exercises loadFromDisk + re-indexing.
	store2 := NewMockStore()
	conn2 := &MockConnection{store: store2}

	gotNode, err := conn2.GetNode(ctx, "n-persist-1", nil)
	if err != nil {
		t.Fatalf("GetNode after reload: %v", err)
	}
	if gotNode.Properties["title"] != "Persist Me" {
		t.Fatalf("unexpected reloaded node title: %v", gotNode.Properties["title"])
	}
	gotEdge, err := conn2.GetEdge(ctx, "n-persist-1", "n-persist-2", "HAS_REQ")
	if err != nil {
		t.Fatalf("GetEdge after reload: %v", err)
	}
	if gotEdge.Type != "HAS_REQ" {
		t.Fatalf("unexpected reloaded edge type: %s", gotEdge.Type)
	}
}

func TestBasePool_TimeoutWaitReturnRollbackAndClose(t *testing.T) {
	ctx := context.Background()
	store := NewMockStore()
	newConn := func() (ConnectionWrapper, error) {
		return &MockConnection{store: store}, nil
	}

	// 1. createFn error path and Execute error path
	poolErr := NewBasePool(&ConnectionConfig{MaxConns: 1}, 1)
	boom := errors.New("dial failed")
	if err := poolErr.Execute(ctx, func() (ConnectionWrapper, error) {
		return nil, boom
	}, func(GraphConnection) error {
		return nil
	}); !errors.Is(err, boom) {
		t.Fatalf("expected dial error, got %v", err)
	}
	_ = poolErr.Close()

	// 2. Pool timeout when at max capacity
	pool := NewBasePool(&ConnectionConfig{MaxConns: 1, PoolTimeout: 25 * time.Millisecond}, 1)
	c1, err := pool.GetConnection(ctx, newConn)
	if err != nil {
		t.Fatalf("GetConnection c1: %v", err)
	}
	if _, err := pool.GetConnection(ctx, newConn); err == nil {
		t.Fatal("expected timeout waiting for connection at max capacity")
	} else {
		var ge *GraphError
		if !errors.As(err, &ge) || ge.Code != ErrorCodeTimeout {
			t.Fatalf("expected GraphError timeout, got %v", err)
		}
	}

	// 3. Wait-then-acquire when connection is returned while another caller waits
	waitPool := NewBasePool(&ConnectionConfig{MaxConns: 1, PoolTimeout: 2 * time.Second}, 1)
	wc1, err := waitPool.GetConnection(ctx, newConn)
	if err != nil {
		t.Fatalf("waitPool GetConnection: %v", err)
	}
	// Open a transaction on wc1 so ReturnConnection exercises open-tx rollback.
	if _, err := wc1.BeginTransaction(ctx); err != nil {
		t.Fatalf("BeginTransaction: %v", err)
	}
	prevWait := waitPool.Stats().WaitCount
	done := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_pool_waiter", "testing BasePool wait-then-acquire").StartSimple(func() {
		wc2, gerr := waitPool.GetConnection(ctx, newConn)
		if gerr != nil {
			done <- gerr
			return
		}
		done <- waitPool.ReturnConnection(wc2)
	})
	waitDeadline := time.NewTimer(2 * time.Second)
	defer waitDeadline.Stop()
	waitPoll := time.NewTicker(2 * time.Millisecond)
	defer waitPoll.Stop()
	for waitPool.Stats().WaitCount <= prevWait {
		select {
		case <-waitDeadline.C:
			t.Fatal("timed out waiting for waiter goroutine to register on pool")
		case <-waitPoll.C:
		}
	}
	if err := waitPool.ReturnConnection(wc1); err != nil {
		t.Fatalf("ReturnConnection wc1: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("waiting GetConnection/ReturnConnection failed: %v", err)
	}

	// 4. ReturnConnection when pool buffer is full closes excess connection
	extra, _ := newConn()
	if err := waitPool.ReturnConnection(extra); err != nil {
		t.Fatalf("ReturnConnection extra: %v", err)
	}
	if err := waitPool.Close(); err != nil {
		t.Fatalf("waitPool.Close: %v", err)
	}

	// 5. Pool Close rolls back open transaction on an idle pooled connection
	closePool := NewBasePool(&ConnectionConfig{MaxConns: 1}, 1)
	cc, err := newConn()
	if err != nil {
		t.Fatalf("newConn: %v", err)
	}
	if _, err := cc.BeginTransaction(ctx); err != nil {
		t.Fatalf("BeginTransaction: %v", err)
	}
	closePool.connections <- cc
	if err := closePool.Close(); err != nil {
		t.Fatalf("closePool.Close: %v", err)
	}

	_ = pool.ReturnConnection(c1)
	_ = pool.Close()
}

func TestDefaultMetricsCollector_UpdateConfigAsyncAndSampling(t *testing.T) {
	cfg := DefaultMetricsConfig()
	cfg.Enabled = true
	cfg.AsyncRecording = false
	cfg.SampleRate = 0.5
	cfg.BufferSize = 16
	rec := NewDefaultMetricsCollector()
	rec.UpdateConfig(&cfg)
	defer rec.Stop()

	rec.RecordOperation("create_node", time.Millisecond, nil)
	rec.RecordBatch(3, time.Millisecond, 1, true, errors.New("batch err"))
	rec.RecordTransactionRolledBack(time.Millisecond, "conflict")
	rec.RecordTransactionError(errors.New("tx err"))

	// Transition from sync to async via UpdateConfig to exercise asyncRecorder startup + drain.
	asyncCfg := cfg
	asyncCfg.AsyncRecording = true
	asyncCfg.SampleRate = 1.0
	rec.UpdateConfig(&asyncCfg)
	if !rec.shouldSample() {
		t.Fatal("expected shouldSample=true when SampleRate is 1.0")
	}
	rec.RecordOperation("async_op", 2*time.Millisecond, nil)
	rec.RecordConnectionAcquired(time.Millisecond)
	rec.RecordConnectionReleased()
	rec.RecordConnectionError(errors.New("conn err"))

	// Disable metrics and verify shouldSample=false + recordAsync early return.
	disabledCfg := asyncCfg
	disabledCfg.Enabled = false
	disabledCfg.SampleRate = 0.0
	rec.UpdateConfig(&disabledCfg)
	if rec.shouldSample() {
		t.Fatal("expected shouldSample=false when disabled")
	}
	rec.RecordOperation("ignored_op", time.Millisecond, nil)
}
