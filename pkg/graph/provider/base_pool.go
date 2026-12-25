package provider

import (
	"context"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
)

// BasePool provides shared connection pool logic that can be embedded by provider implementations.
// It handles connection acquisition, release, statistics, and transaction safety.
type BasePool struct {
	connections chan ConnectionWrapper
	maxSize     int
	mu          sync.RWMutex
	stats       poolStatsInternal
	config      ConnectionConfig
	recorder    any // observability.Recorder - stored as any to avoid import cycles
}

// ConnectionWrapper is an interface that provider connections must implement
// to work with the base pool. This allows the pool to manage transaction state
// and connection lifecycle without knowing provider-specific details.
type ConnectionWrapper interface {
	GraphConnection

	// Internal methods for pool management
	HasOpenTransaction() bool
	GetOpenTransaction() GraphTransaction
	Reset()               // Reset connection state for reuse
	CloseInternal() error // Close the underlying connection
}

// poolStatsInternal tracks internal pool statistics
type poolStatsInternal struct {
	active    int
	idle      int
	maxSize   int
	waitCount int64
}

// NewBasePool creates a new base pool with shared connection management logic
func NewBasePool(config *ConnectionConfig, maxSize int) *BasePool {
	if maxSize <= 0 {
		maxSize = 10 // Default
	}
	var cfg ConnectionConfig
	if config != nil {
		cfg = *config
	}

	return &BasePool{
		connections: make(chan ConnectionWrapper, maxSize),
		maxSize:     maxSize,
		stats: poolStatsInternal{
			maxSize: maxSize,
		},
		config: cfg,
	}
}

func (p *BasePool) runInLock(lockName string, fn func()) {
	if err := concurrency.RunInLockWithLogger(
		&p.mu, lockName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (p *BasePool) runInRLock(lockName string, fn func()) {
	if err := concurrency.RunInRLockWithLogger(
		&p.mu, lockName, logging.GetLockLoggerFromProfile(string(pkgctx.ProfileSystem)),
		func() error {
			fn()
			return nil
		},
	); err != nil {
		logging.LogSwallowedError(err)
	}
}

func (p *BasePool) markConnectionAcquired(lockName string) {
	p.runInLock(lockName, func() {
		p.stats.idle--
		p.stats.active++
	})
}

func rollbackOpenTransaction(conn ConnectionWrapper) {
	if !conn.HasOpenTransaction() {
		return
	}
	if tx := conn.GetOpenTransaction(); tx != nil {
		if err := tx.Rollback(pkgctx.NewSystemContext()); err != nil {
			logging.LogSwallowedError(err)
		}
	}
}

func (p *BasePool) tryCreateConnection(createFn func() (ConnectionWrapper, error)) (ConnectionWrapper, bool, error) {
	var currentActive int
	p.runInRLock(LockNameBasePoolGetCheckActive, func() {
		currentActive = p.stats.active
	})

	if currentActive >= p.maxSize {
		return nil, false, nil
	}
	if createFn == nil {
		return nil, true, &GraphError{
			Code:    ErrorCodeConnectionFailed,
			Message: "connection factory is nil",
		}
	}
	conn, err := createFn()
	if err != nil {
		return nil, true, err
	}
	p.runInLock(LockNameBasePoolGetNewConn, func() {
		p.stats.active++
	})
	return conn, true, nil
}

func (p *BasePool) waitForConnection(ctx context.Context) (ConnectionWrapper, error) {
	p.runInLock(LockNameBasePoolGetWaitInc, func() {
		p.stats.waitCount++
	})

	waitStart := time.Now()
	select {
	case <-ctx.Done():
		waitDuration := time.Since(waitStart)
		p.recordPoolMetric("pool_wait", buildPoolWaitMetric(waitDuration))
		return nil, &GraphError{
			Code:    ErrorCodeTimeout,
			Message: "timeout waiting for connection from pool",
			Cause:   ctx.Err(),
		}
	case conn := <-p.connections:
		waitDuration := time.Since(waitStart)
		p.recordPoolMetric("pool_wait", buildPoolWaitMetric(waitDuration))
		p.recordPoolMetric("connection_acquired", buildConnectionAcquiredMetric(waitDuration))
		p.markConnectionAcquired(LockNameBasePoolGetWaitUpdate)
		return conn, nil
	}
}

// GetConnection acquires a connection from the pool
// Provider implementations should call this and then wrap the result
func (p *BasePool) GetConnection(ctx context.Context, createFn func() (ConnectionWrapper, error)) (ConnectionWrapper, error) {
	if p == nil {
		return nil, &GraphError{
			Code:    ErrorCodeConnectionFailed,
			Message: "connection pool is nil",
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if p.config.PoolTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, p.config.PoolTimeout)
		defer cancel()
	}

	select {
	case conn := <-p.connections:
		p.markConnectionAcquired(LockNameBasePoolGetUpdateStats)
		return conn, nil
	default:
		conn, handled, err := p.tryCreateConnection(createFn)
		if handled {
			return conn, err
		}
		return p.waitForConnection(ctx)
	}
}

// ReturnConnection returns a connection to the pool with transaction safety
func (p *BasePool) ReturnConnection(conn ConnectionWrapper) error {
	rollbackOpenTransaction(conn)
	conn.Reset()

	select {
	case p.connections <- conn:
		p.recordPoolMetric("connection_released", buildConnectionReleasedMetric())
		var active, idle, maxSize int
		p.runInLock(LockNameBasePoolReturnUpdate, func() {
			p.stats.active--
			p.stats.idle++
			active = p.stats.active
			idle = p.stats.idle
			maxSize = p.maxSize
		})
		p.recordPoolMetric("pool_size_change", buildPoolSizeChangeMetric(active, idle, maxSize))
		return nil
	default:
		return conn.CloseInternal()
	}
}

// Execute executes an operation using a connection from the pool
func (p *BasePool) Execute(ctx context.Context, createFn func() (ConnectionWrapper, error), fn func(GraphConnection) error) error {
	conn, err := p.GetConnection(ctx, createFn)
	if err != nil {
		return err
	}
	defer func() {
		if retErr := p.ReturnConnection(conn); retErr != nil {
			logging.LogSwallowedError(retErr)
		}
	}()
	return fn(conn)
}

// Stats returns pool statistics
func (p *BasePool) Stats() PoolStats {
	var stats PoolStats
	p.runInRLock(LockNameBasePoolStats, func() {
		stats = PoolStats{
			Active:    p.stats.active,
			Idle:      p.stats.idle,
			MaxSize:   p.stats.maxSize,
			WaitCount: p.stats.waitCount,
		}
	})
	return stats
}

// Close closes the pool and all connections
func (p *BasePool) Close() error {
	close(p.connections)

	for conn := range p.connections {
		rollbackOpenTransaction(conn)
		if err := conn.CloseInternal(); err != nil {
			logging.LogSwallowedError(err)
		}
	}

	return nil
}

// PrePopulate pre-populates the pool with initial connections
func (p *BasePool) PrePopulate(ctx context.Context, createFn func() (ConnectionWrapper, error), count int) error {
	if count <= 0 {
		count = p.maxSize / 2
	}
	if count > p.maxSize {
		count = p.maxSize
	}

	for i := 0; i < count; i++ {
		conn, err := createFn()
		if err != nil {
			continue
		}

		select {
		case p.connections <- conn:
			p.runInLock(LockNameBasePoolPrepopulate, func() {
				p.stats.idle++
			})
		default:
			if closeErr := conn.CloseInternal(); closeErr != nil {
				logging.LogSwallowedError(closeErr)
			}
		}
	}

	return nil
}
