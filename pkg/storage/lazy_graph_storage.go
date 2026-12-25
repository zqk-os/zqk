package storage

import (
	"context"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/graph/rpcpool"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// ErrGraphNotAvailable is returned when the graph backend is requested but not connected.
var ErrGraphNotAvailable = errfmt.Errorf("graph backend not available")

// LazyGraphStorage implements ObjectStorageProvider by deferring the acquisition
// of the graph connection pool until the first operation is performed.
// This prevents slow graph connections from blocking CLI initialization.
type LazyGraphStorage struct {
	provider     GraphConnectionProvider
	projectRoot  string
	useMockGraph bool

	initOnce sync.Once
	real     ObjectStorageProvider
	initErr  error
}

// NewLazyGraphStorage creates a new lazy graph storage.
func NewLazyGraphStorage(p GraphConnectionProvider, projectRoot string, useMockGraph bool) *LazyGraphStorage {
	return &LazyGraphStorage{
		provider:     p,
		projectRoot:  projectRoot,
		useMockGraph: useMockGraph,
	}
}

func isSchedulerDaemonProcess() bool {
	return len(os.Args) >= 3 && os.Args[1] == "scheduler" && os.Args[2] == "start"
}

func connectRPCPoolWithRetry(sockPath string) (provider.ConnectionPool, error) {
	var rpcPool provider.ConnectionPool
	var rpcErr error
	// Retry for up to 3 seconds if connection is refused (daemon might be booting)
	for i := 0; i < 30; i++ {
		rpcPool, rpcErr = rpcpool.ConnectClient(sockPath)
		if rpcErr == nil {
			return rpcPool, nil
		}
		// If error is not connection refused, break immediately
		if !strings.Contains(rpcErr.Error(), "connection refused") && !strings.Contains(rpcErr.Error(), "no such file or directory") {
			return nil, rpcErr
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil, rpcErr
}

func (l *LazyGraphStorage) fallbackPool(ctx context.Context, missingErr error) (provider.ConnectionPool, error) {
	if l.provider != nil {
		return l.provider.GetPool(ctx)
	}
	return nil, missingErr
}

func (l *LazyGraphStorage) connectRPCPoolOrFallback(ctx context.Context) (provider.ConnectionPool, error) {
	sockPath := paths.RPCPoolSocketPath(l.projectRoot)
	if _, statErr := fileutil.Stat(sockPath); statErr != nil {
		return l.fallbackPool(ctx, errfmt.Errorf("no graph provider available and rpc socket not found"))
	}
	rpcPool, rpcErr := connectRPCPoolWithRetry(sockPath)
	if rpcErr == nil {
		return rpcPool, nil
	}
	return l.fallbackPool(ctx, errfmt.Errorf("rpc pool connection failed and no fallback provider: %w", rpcErr))
}

func (l *LazyGraphStorage) resolvePool(ctx context.Context) (provider.ConnectionPool, error) {
	if l.useMockGraph {
		mockProvider := provider.NewMockGraphProvider()
		// Use a default config for mock
		return mockProvider.CreatePool(ctx, provider.ConnectionConfig{MaxConns: 10})
	}
	if isSchedulerDaemonProcess() {
		return l.fallbackPool(ctx, errfmt.Errorf("no graph provider available for scheduler daemon"))
	}
	return l.connectRPCPoolOrFallback(ctx)
}

func (l *LazyGraphStorage) ensureInitialized(ctx context.Context) error {
	l.initOnce.Do(func() {
		pool, err := l.resolvePool(ctx)
		if err != nil {
			l.initErr = err
			return
		}
		if pool != nil {
			l.real = NewPoolAwareGraphStorage(pool, l.projectRoot)
		}
	})
	return l.initErr
}

func withLazyStorage[T any](l *LazyGraphStorage, ctx context.Context, fn func(ObjectStorageProvider) (T, error)) (T, error) {
	var zero T
	if err := l.ensureInitialized(ctx); err != nil {
		return zero, err
	}
	if l.real == nil {
		return zero, ErrGraphNotAvailable
	}
	return fn(l.real)
}

func withLazyStorageErr(l *LazyGraphStorage, ctx context.Context, fn func(ObjectStorageProvider) error) error {
	_, err := withLazyStorage(l, ctx, func(real ObjectStorageProvider) (struct{}, error) {
		return struct{}{}, fn(real)
	})
	return err
}

func (l *LazyGraphStorage) GetPool() provider.ConnectionPool {
	if err := l.ensureInitialized(context.Background()); err != nil {
		return nil
	}
	if l.real == nil {
		return nil
	}
	if p, ok := l.real.(interface {
		GetPool() provider.ConnectionPool
	}); ok {
		return p.GetPool()
	}
	return nil
}

func (l *LazyGraphStorage) Create(ctx context.Context, secCtx *SecurityContext, obj map[string]any) error {
	return withLazyStorageErr(l, ctx, func(s ObjectStorageProvider) error {
		return s.Create(ctx, secCtx, obj)
	})
}

func (l *LazyGraphStorage) Read(ctx context.Context, secCtx *SecurityContext, id string) (map[string]any, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (map[string]any, error) {
		return s.Read(ctx, secCtx, id)
	})
}

func (l *LazyGraphStorage) Update(ctx context.Context, secCtx *SecurityContext, id string, updates map[string]any) error {
	return withLazyStorageErr(l, ctx, func(s ObjectStorageProvider) error {
		return s.Update(ctx, secCtx, id, updates)
	})
}

func (l *LazyGraphStorage) Move(ctx context.Context, secCtx *SecurityContext, id, newKind string, updateReferences bool) error {
	return withLazyStorageErr(l, ctx, func(s ObjectStorageProvider) error {
		return s.Move(ctx, secCtx, id, newKind, updateReferences)
	})
}

func (l *LazyGraphStorage) Rename(ctx context.Context, secCtx *SecurityContext, oldID, newID string, updateReferences bool) error {
	return withLazyStorageErr(l, ctx, func(s ObjectStorageProvider) error {
		return s.Rename(ctx, secCtx, oldID, newID, updateReferences)
	})
}

func (l *LazyGraphStorage) Delete(ctx context.Context, secCtx *SecurityContext, id string, cascade bool) error {
	return withLazyStorageErr(l, ctx, func(s ObjectStorageProvider) error {
		return s.Delete(ctx, secCtx, id, cascade)
	})
}

func (l *LazyGraphStorage) List(ctx context.Context, secCtx *SecurityContext, storageCtx *StorageContext, filter ListFilter) (*QueryResult, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (*QueryResult, error) {
		return s.List(ctx, secCtx, storageCtx, filter)
	})
}

func (l *LazyGraphStorage) Query(ctx context.Context, secCtx *SecurityContext, storageCtx *StorageContext, query Query) (*QueryResult, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (*QueryResult, error) {
		return s.Query(ctx, secCtx, storageCtx, query)
	})
}

func (l *LazyGraphStorage) Count(ctx context.Context, secCtx *SecurityContext, filter ListFilter) (int, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (int, error) {
		return s.Count(ctx, secCtx, filter)
	})
}

func (l *LazyGraphStorage) Aggregate(ctx context.Context, secCtx *SecurityContext, storageCtx *StorageContext, filter ListFilter, aggregations []Aggregation) (*AggregateResult, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (*AggregateResult, error) {
		return s.Aggregate(ctx, secCtx, storageCtx, filter, aggregations)
	})
}

func (l *LazyGraphStorage) Search(ctx context.Context, secCtx *SecurityContext, storageCtx *StorageContext, query SearchQuery) (*SearchResult, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (*SearchResult, error) {
		return s.Search(ctx, secCtx, storageCtx, query)
	})
}

func (l *LazyGraphStorage) Exists(ctx context.Context, secCtx *SecurityContext, id string) (bool, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (bool, error) {
		return s.Exists(ctx, secCtx, id)
	})
}

func (l *LazyGraphStorage) GetRelated(ctx context.Context, secCtx *SecurityContext, id string, relationshipType string, depth int) ([]map[string]any, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) ([]map[string]any, error) {
		return s.GetRelated(ctx, secCtx, id, relationshipType, depth)
	})
}

func (l *LazyGraphStorage) GetPath(ctx context.Context, secCtx *SecurityContext, fromID, toID string) ([]map[string]any, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) ([]map[string]any, error) {
		return s.GetPath(ctx, secCtx, fromID, toID)
	})
}

func (l *LazyGraphStorage) GetNeighbors(ctx context.Context, secCtx *SecurityContext, id string, direction string) ([]map[string]any, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) ([]map[string]any, error) {
		return s.GetNeighbors(ctx, secCtx, id, direction)
	})
}

func (l *LazyGraphStorage) BulkCreate(ctx context.Context, secCtx *SecurityContext, objects []map[string]any) (*BulkResult, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (*BulkResult, error) {
		return s.BulkCreate(ctx, secCtx, objects)
	})
}

func (l *LazyGraphStorage) BulkUpdate(ctx context.Context, secCtx *SecurityContext, updates []BulkUpdateItem) (*BulkResult, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (*BulkResult, error) {
		return s.BulkUpdate(ctx, secCtx, updates)
	})
}

func (l *LazyGraphStorage) BulkGet(ctx context.Context, secCtx *SecurityContext, ids []string) (*BulkResult, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (*BulkResult, error) {
		return s.BulkGet(ctx, secCtx, ids)
	})
}

func (l *LazyGraphStorage) BulkDelete(ctx context.Context, secCtx *SecurityContext, ids []string, cascade bool) (*BulkResult, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (*BulkResult, error) {
		return s.BulkDelete(ctx, secCtx, ids, cascade)
	})
}

func (l *LazyGraphStorage) BeginTransaction(ctx context.Context) (ObjectTransaction, error) {
	return withLazyStorage(l, ctx, func(s ObjectStorageProvider) (ObjectTransaction, error) {
		return s.BeginTransaction(ctx)
	})
}

func (l *LazyGraphStorage) Shutdown(ctx context.Context) error {
	return nil
}
