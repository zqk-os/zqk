package orchestration

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// WorktreeHandle encapsulates an allocated ephemeral worktree.
type WorktreeHandle struct {
	ID          string    `json:"id"`
	Path        string    `json:"path"`
	AgentID     string    `json:"agent_id"`
	LeaseExpiry time.Time `json:"lease_expiry"`
	InUse       bool      `json:"in_use"`
}

// WorktreePool manages a pool of isolated, ephemeral git worktrees.
type WorktreePool struct {
	mu          sync.Mutex
	baseDir     string
	capacity    int
	counter     uint64
	closed      bool
	allocations map[string]*WorktreeHandle
}

// NewWorktreePool creates a worktree pool under baseDir.
func NewWorktreePool(baseDir string, capacity int) *WorktreePool {
	return &WorktreePool{
		baseDir:     baseDir,
		capacity:    capacity,
		allocations: make(map[string]*WorktreeHandle),
	}
}

// Acquire requests an exclusive worktree handle with a lease duration.
func (p *WorktreePool) Acquire(ctx context.Context, agentID string, leaseDuration time.Duration) (*WorktreeHandle, error) {
	if p == nil {
		return nil, errors.New("worktree pool is nil")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if err := strutil.ErrorOnBlank(p.baseDir, "worktree pool baseDir is empty"); err != nil {
		return nil, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return nil, errors.New("worktree pool is closed")
	}
	if p.allocations == nil {
		p.allocations = make(map[string]*WorktreeHandle)
	}

	if len(p.allocations) >= p.capacity {
		return nil, errors.New("worktree pool capacity exceeded")
	}

	seq := atomic.AddUint64(&p.counter, 1)
	now := time.Now().UTC()
	handleID := fmt.Sprintf("wt-%d-%d", now.UnixNano(), seq)
	wtPath := filepath.Join(p.baseDir, handleID)

	if err := fileutil.MkdirAll(wtPath, paths.DirPerm750); err != nil {
		return nil, fmt.Errorf("failed to create worktree directory: %w", err)
	}

	handle := &WorktreeHandle{
		ID:          handleID,
		Path:        wtPath,
		AgentID:     agentID,
		LeaseExpiry: now.Add(leaseDuration),
		InUse:       true,
	}

	p.allocations[handleID] = handle
	return handle, nil
}

// Release yields the worktree back to the pool and removes the ephemeral directory.
func (p *WorktreePool) Release(ctx context.Context, handleID string) error {
	if p == nil {
		return errors.New("worktree pool is nil")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	handle, exists := p.allocations[handleID]
	if !exists {
		return errors.New("handle not found in pool")
	}

	delete(p.allocations, handleID)
	if err := fileutil.RemoveAll(handle.Path); err != nil {
		logging.LogSwallowedError(err)
	}
	return nil
}

// ActiveCount returns the number of worktrees currently checked out.
func (p *WorktreePool) ActiveCount() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.allocations)
}

// Close terminates the pool and cleans up all active allocations.
func (p *WorktreePool) Close() error {
	if p == nil {
		return nil
	}
	return concurrency.WithLocked(&p.mu, func() error {

		p.closed = true
		for id, handle := range p.allocations {
			if err := fileutil.RemoveAll(handle.Path); err != nil {
				logging.LogSwallowedError(err)
			}
			delete(p.allocations, id)
		}
		return nil
	})
}
