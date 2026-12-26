package memgraph

import (
	"context"
	"sync"

	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/logging"
)

// MemGraphConnectionPool implements the ConnectionPool interface for MemGraph
type MemGraphConnectionPool struct {
	config      MemGraphConfig
	connections chan *memgraphConnection
	maxSize     int
	mu          sync.RWMutex
	stats       poolStats
	closed      bool
	closeOnce   sync.Once
}

// poolStats tracks pool statistics
type poolStats struct {
	active    int
	idle      int
	maxSize   int
	waitCount int64
}

// NewMemGraphConnectionPool creates a new MemGraph connection pool
func NewMemGraphConnectionPool(config *MemGraphConfig) (*MemGraphConnectionPool, error) {
	maxSize := config.PoolSize
	if maxSize <= 0 {
		maxSize = 10 // Default pool size
	}

	pool := &MemGraphConnectionPool{
		config:      *config,
		connections: make(chan *memgraphConnection, maxSize),
		maxSize:     maxSize,
		stats: poolStats{
			maxSize: maxSize,
		},
	}

	// Pre-populate pool with initial connections (lazy initialization)
	// Connections will be created on-demand in GetConnection

	return pool, nil
}

// newConnection creates a new MemGraph connection
func newConnection(config *MemGraphConfig) (*memgraphConnection, error) {
	boltClient, err := newBoltClient(config)
	if err != nil {
		return nil, errfmt.Newf("failed to create Bolt client").Wrap(err)
	}

	return &memgraphConnection{
		BaseConnection: &provider.BaseConnection{},
		boltClient:     boltClient,
		config:         *config,
	}, nil
}

func (p *MemGraphConnectionPool) runInLock(lockName string, fn func()) {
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

func (p *MemGraphConnectionPool) runInRLock(lockName string, fn func()) {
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

func (p *MemGraphConnectionPool) markAcquired(lockName string) {
	p.runInLock(lockName, func() {
		if p.stats.idle > 0 {
			p.stats.idle--
		}
		p.stats.active++
	})
}

func (p *MemGraphConnectionPool) discardConnection(mgConn *memgraphConnection) {
	p.runInLock(LockNameMemgraphPoolReturnFull, func() {
		p.stats.active--
		if p.stats.active < 0 {
			p.stats.active = 0
		}
	})
	if err := mgConn.CloseInternal(); err != nil {
		logging.LogSwallowedError(err)
	}
}

// GetConnection acquires a connection from the pool
func (p *MemGraphConnectionPool) GetConnection(ctx context.Context) (provider.GraphConnection, error) {
	// Try to get from channel (non-blocking)
	select {
	case conn, ok := <-p.connections:
		if !ok {
			return nil, errfmt.Errorf("connection pool is closed")
		}
		p.markAcquired(LockNameMemgraphPoolGetFromPool)
		return conn, nil
	default:
		var currentActive int
		var isClosed bool
		p.runInRLock(LockNameMemgraphPoolCheckActive, func() {
			currentActive = p.stats.active
			isClosed = p.closed
		})
		if isClosed {
			return nil, errfmt.Errorf("connection pool is closed")
		}

		if currentActive < p.maxSize {
			conn, err := newConnection(&p.config)
			if err != nil {
				return nil, err
			}
			p.runInLock(LockNameMemgraphPoolIncActiveNew, func() {
				p.stats.active++
			})
			return conn, nil
		}

		p.runInLock(LockNameMemgraphPoolIncWait, func() {
			p.stats.waitCount++
		})

		select {
		case conn, ok := <-p.connections:
			if !ok {
				return nil, errfmt.Errorf("connection pool is closed")
			}
			p.markAcquired(LockNameMemgraphPoolGetFromWait)
			return conn, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// ReturnConnection returns a connection to the pool
func (p *MemGraphConnectionPool) ReturnConnection(conn provider.GraphConnection) error {
	mgConn, ok := conn.(*memgraphConnection)
	if !ok {
		return errfmt.Errorf("invalid connection type")
	}

	// Rollback any open transaction
	if mgConn.HasOpenTransaction() {
		if tx := mgConn.GetOpenTransaction(); tx != nil {
			if err := tx.Rollback(pkgctx.NewSystemContext()); err != nil {
				logging.LogSwallowedError(err)
			}
		}
	}

	mgConn.Reset()

	// Return to pool atomically with stats update so concurrent GetConnection
	// cannot observe the connection before idle is incremented.
	returned := false
	p.runInLock(LockNameMemgraphPoolReturnUpdate, func() {
		if p.closed {
			p.stats.active--
			if p.stats.active < 0 {
				p.stats.active = 0
			}
			return
		}
		select {
		case p.connections <- mgConn:
			returned = true
			p.stats.active--
			p.stats.idle++
			if p.stats.idle > p.maxSize {
				p.stats.idle = p.maxSize
			}
			if p.stats.active < 0 {
				p.stats.active = 0
			}
		default:
			p.stats.active--
			if p.stats.active < 0 {
				p.stats.active = 0
			}
		}
	})
	if !returned {
		return mgConn.CloseInternal()
	}
	return nil
}

// Execute executes an operation using a connection from the pool
func (p *MemGraphConnectionPool) Execute(ctx context.Context, fn func(conn provider.GraphConnection) error) error {
	conn, err := p.GetConnection(ctx)
	if err != nil {
		return err
	}

	err = fn(conn)

	// If context was canceled or timed out, the underlying socket might be blocked
	// reading a stream, so we must discard it to prevent driver panics (e.g., racingReader).
	if ctx.Err() != nil {
		if mgConn, ok := conn.(*memgraphConnection); ok {
			p.discardConnection(mgConn)
			return err
		}
	}
	if retErr := p.ReturnConnection(conn); retErr != nil {
		logging.LogSwallowedError(retErr)
	}

	return err
}

// Stats returns pool statistics
func (p *MemGraphConnectionPool) Stats() provider.PoolStats {
	var stats poolStats
	p.runInRLock(LockNameMemgraphPoolStats, func() {
		stats = p.stats
	})
	return provider.PoolStats{
		Active:    stats.active,
		Idle:      stats.idle,
		MaxSize:   stats.maxSize,
		WaitCount: stats.waitCount,
	}
}

// Close closes the pool and all connections idempotently.
func (p *MemGraphConnectionPool) Close() error {
	p.closeOnce.Do(func() {
		p.runInLock(LockNameMemgraphPoolReturnUpdate, func() {
			p.closed = true
		})

		for {
			select {
			case conn, ok := <-p.connections:
				if !ok {
					return
				}
				if conn != nil {
					if err := conn.CloseInternal(); err != nil {
						logging.LogSwallowedError(err)
					}
				}
			default:
				close(p.connections)
				return
			}
		}
	})

	return nil
}
