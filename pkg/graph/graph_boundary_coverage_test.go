package graph

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/graph/provider"
)

type failingExecConn struct {
	provider.GraphConnection
	execErr error
}

func (c *failingExecConn) ExecuteQuery(context.Context, provider.Query) (*provider.QueryResult, error) {
	return nil, c.execErr
}

type failingExecPool struct {
	provider.ConnectionPool
	conn provider.GraphConnection
}

func (p *failingExecPool) GetConnection(context.Context) (provider.GraphConnection, error) {
	return p.conn, nil
}

func (p *failingExecPool) ReturnConnection(provider.GraphConnection) error {
	return nil
}

func TestGraphStateLocker_LockQueryExecutionError(t *testing.T) {
	t.Parallel()

	execErr := errors.New("synthetic cypher execution error")
	pool := &failingExecPool{conn: &failingExecConn{execErr: execErr}}
	locker := NewGraphStateLocker(pool, "owner-err")

	release, err := locker.Lock(context.Background(), "res-err", time.Second, 100*time.Millisecond)
	if !errors.Is(err, execErr) {
		t.Fatalf("expected execErr, got %v", err)
	}
	if release != nil {
		t.Fatal("expected nil release function on query error")
	}
}

func TestMemoryStateLocker_BoundaryTimeoutCancelAndMissingFence(t *testing.T) {
	t.Parallel()

	locker := NewMemoryStateLocker().(FencedStateLocker)
	ctx := context.Background()

	// ValidateFence returns false when the resource does not exist.
	if locker.ValidateFence("nonexistent-resource", 1) {
		t.Fatal("expected ValidateFence to return false for missing resource")
	}

	// Acquire a lock to exercise contention branches deterministically.
	release, token, err := locker.LockWithFence(ctx, "contended-res", 5*time.Second, time.Second)
	if err != nil {
		t.Fatalf("initial LockWithFence failed: %v", err)
	}
	defer func() {
		if relErr := release(); relErr != nil {
			t.Errorf("release failed: %v", relErr)
		}
	}()
	if !locker.ValidateFence("contended-res", token) {
		t.Fatalf("expected active fence token %d to validate", token)
	}

	// Non-positive waitTimeout returns ErrLockTimeout immediately via remaining <= 0 guard.
	if _, _, err := locker.LockWithFence(ctx, "contended-res", time.Second, 0); !errors.Is(err, ErrLockTimeout) {
		t.Fatalf("expected ErrLockTimeout for zero waitTimeout, got %v", err)
	}

	// Pre-canceled context exits via ctx.Done() while waiting on a held lock.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := locker.LockWithFence(canceledCtx, "contended-res", time.Second, 5*time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
