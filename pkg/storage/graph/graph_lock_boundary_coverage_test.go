package graph

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/graph/provider"
)

type stubGraphConn struct {
	provider.GraphConnection
	execRes *provider.QueryResult
	execErr error
}

func (c *stubGraphConn) ExecuteQuery(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
	return c.execRes, c.execErr
}

type stubGraphPool struct {
	provider.ConnectionPool
	conn    provider.GraphConnection
	getErr  error
	returns int
}

func (p *stubGraphPool) GetConnection(_ context.Context) (provider.GraphConnection, error) {
	if p.getErr != nil {
		return nil, p.getErr
	}
	return p.conn, nil
}

func (p *stubGraphPool) ReturnConnection(_ provider.GraphConnection) error {
	p.returns++
	return nil
}

func TestGraphLock_ErrorAndCancellationBoundaries(t *testing.T) {
	ctx := context.Background()

	// 1. TryLock: GetConnection error
	pGetErr := &stubGraphPool{getErr: errors.New("pool exhausted")}
	gl := NewGraphLock(pGetErr, "res-1", "owner-1")
	acq, err := gl.TryLock(ctx)
	require.Error(t, err)
	assert.False(t, acq)
	assert.Contains(t, err.Error(), "pool exhausted")

	// 2. TryLock: ExecuteQuery error
	pExecErr := &stubGraphPool{conn: &stubGraphConn{execErr: errors.New("cypher boom")}}
	gl = NewGraphLock(pExecErr, "res-1", "owner-1")
	acq, err = gl.TryLock(ctx)
	require.Error(t, err)
	assert.False(t, acq)
	assert.Contains(t, err.Error(), "cypher boom")

	// 3. TryLock: ExtractBooleanField error (missing/invalid field)
	pBadField := &stubGraphPool{conn: &stubGraphConn{execRes: &provider.QueryResult{
		Rows: []map[string]any{{"acquired": "not-a-bool"}},
	}}}
	gl = NewGraphLock(pBadField, "res-1", "owner-1")
	acq, err = gl.TryLock(ctx)
	require.Error(t, err)
	assert.False(t, acq)

	// 4. Unlock: GetConnection error when lock is held
	glHeld := NewGraphLock(pGetErr, "res-1", "owner-1")
	glHeld.locked.Store(true)
	err = glHeld.Unlock(ctx)
	require.Error(t, err)
	assert.True(t, glHeld.IsLocked())

	// 5. Unlock: ExecuteQuery error when lock is held
	glHeld2 := NewGraphLock(pExecErr, "res-1", "owner-1")
	glHeld2.locked.Store(true)
	err = glHeld2.Unlock(ctx)
	require.Error(t, err)
	assert.True(t, glHeld2.IsLocked())

	// 6. LockWithTimeout: TryLock error propagates immediately
	glErr := NewGraphLock(pGetErr, "res-1", "owner-1")
	err = glErr.LockWithTimeout(ctx, 200*time.Millisecond)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pool exhausted")

	// 7. LockWithTimeout: context cancellation exits cleanly
	pBusy := &stubGraphPool{conn: &stubGraphConn{execRes: &provider.QueryResult{
		Rows: []map[string]any{{"acquired": false}},
	}}}
	glCancel := NewGraphLock(pBusy, "res-1", "owner-1")
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	err = glCancel.LockWithTimeout(cancelCtx, 5*time.Second)
	require.ErrorIs(t, err, context.Canceled)
}

type cancelOnExecConn struct {
	provider.GraphConnection
	cancel context.CancelFunc
}

func (c *cancelOnExecConn) ExecuteQuery(_ context.Context, _ provider.Query) (*provider.QueryResult, error) {
	c.cancel()
	return &provider.QueryResult{Rows: []map[string]any{{"acquired": false}}}, nil
}

func TestGraphLock_NilContextNotHeldAndSelectCancel(t *testing.T) {
	acquiredPool := &stubGraphPool{conn: &stubGraphConn{execRes: &provider.QueryResult{
		Rows: []map[string]any{{"acquired": true}},
	}}}

	// 1. Unlock when lock is not held returns error.
	gl := NewGraphLock(acquiredPool, "res-unheld", "owner-1")
	err := gl.Unlock(context.Background())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "lock not held")

	// 2. TryLock, Unlock, and LockWithTimeout handle nil context safely.
	acq, err := gl.TryLock(nil) //nolint:staticcheck // intentionally testing nil context fallback
	require.NoError(t, err)
	assert.True(t, acq)
	assert.True(t, gl.IsLocked())

	err = gl.Unlock(nil) //nolint:staticcheck // intentionally testing nil context fallback
	require.NoError(t, err)
	assert.False(t, gl.IsLocked())

	err = gl.LockWithTimeout(nil, time.Second) //nolint:staticcheck // intentionally testing nil context fallback
	require.NoError(t, err)
	assert.True(t, gl.IsLocked())

	// 3. LockWithTimeout cancels inside select wait loop deterministically.
	cancelCtx, cancel := context.WithCancel(context.Background())
	pCancelInLoop := &stubGraphPool{conn: &cancelOnExecConn{cancel: cancel}}
	glLoop := NewGraphLock(pCancelInLoop, "res-loop", "owner-2")
	err = glLoop.LockWithTimeout(cancelCtx, 5*time.Second)
	require.ErrorIs(t, err, context.Canceled)
}
