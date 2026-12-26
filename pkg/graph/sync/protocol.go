package sync

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"
)

// SyncProtocol manages synchronization of graph backend state with real-time operations
// and the Continuous Alignment & Planning (CAP) loop.
type SyncProtocol interface {
	// Sync performs a synchronization run to align real-time events.
	Sync(ctx context.Context) error

	// RegisterOperation registers a real-time operation for synchronization.
	RegisterOperation(ctx context.Context, op SyncOperation) error

	// AcquireConsensusLock acquires a distributed lock for a resource to ensure consensus.
	AcquireConsensusLock(ctx context.Context, resourceID string, ttl time.Duration) (func() error, error)
}

// SyncOperation represents a state mutation that needs to be synchronized.
type SyncOperation struct {
	ID        string
	Type      string
	TargetID  string
	Payload   map[string]any
	Timestamp time.Time
}

type consensusLock struct {
	expiresAt time.Time
	token     uint64
}

// memorySyncProtocol provides a basic in-memory implementation of SyncProtocol.
type memorySyncProtocol struct {
	mu         sync.Mutex
	operations []SyncOperation
	locks      map[string]consensusLock
	nextToken  uint64
}

// NewMemorySyncProtocol creates a new in-memory SyncProtocol.
func NewMemorySyncProtocol() SyncProtocol {
	return &memorySyncProtocol{
		operations: make([]SyncOperation, 0),
		locks:      make(map[string]consensusLock),
	}
}

func (p *memorySyncProtocol) validateReady(ctx context.Context) error {
	switch {
	case p == nil:
		return fmt.Errorf("sync protocol is nil")
	case ctx != nil && ctx.Err() != nil:
		return ctx.Err()
	default:
		return nil
	}
}

// Sync processes all registered operations.
func (p *memorySyncProtocol) Sync(ctx context.Context) error {
	if err := p.validateReady(ctx); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	// Process operations...
	// In a real implementation, this would apply operations to the graph DB.
	p.operations = nil // Clear after sync
	return nil
}

// RegisterOperation adds an operation to the sync queue.
func (p *memorySyncProtocol) RegisterOperation(ctx context.Context, op SyncOperation) error {
	if err := p.validateReady(ctx); err != nil {
		return err
	}
	if op.Payload != nil {
		op.Payload = maps.Clone(op.Payload)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.operations = append(p.operations, op)
	return nil
}

// ErrLockAcquisitionFailed is returned when a consensus lock cannot be acquired.
var ErrLockAcquisitionFailed = fmt.Errorf("failed to acquire consensus lock")

// AcquireConsensusLock acquires a lock for consensus.
func (p *memorySyncProtocol) AcquireConsensusLock(ctx context.Context, resourceID string, ttl time.Duration) (func() error, error) {
	if err := p.validateReady(ctx); err != nil {
		return nil, err
	}
	resourceID = strings.TrimSpace(resourceID)
	if resourceID == "" {
		return nil, fmt.Errorf("resourceID is required")
	}
	if ttl <= 0 {
		return nil, fmt.Errorf("lock ttl must be positive")
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.locks == nil {
		p.locks = make(map[string]consensusLock)
	}
	now := time.Now()
	if entry, exists := p.locks[resourceID]; exists && now.Before(entry.expiresAt) {
		return nil, ErrLockAcquisitionFailed
	}

	p.nextToken++
	token := p.nextToken
	p.locks[resourceID] = consensusLock{
		expiresAt: now.Add(ttl),
		token:     token,
	}

	release := func() error {
		p.mu.Lock()
		defer p.mu.Unlock()
		if current, exists := p.locks[resourceID]; exists && current.token == token {
			delete(p.locks, resourceID)
		}
		return nil
	}
	return release, nil
}
