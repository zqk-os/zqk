package tsdb

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type cancelAfterNErrChecksCtx struct {
	context.Context
	failAt int32
	calls  atomic.Int32
}

func (c *cancelAfterNErrChecksCtx) Err() error {
	if c.calls.Add(1) >= c.failAt {
		return context.Canceled
	}
	return nil
}

func TestFileTSDB_AcquireRootStateReopensClosedEntry(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "reopen-closed-root")
	if err := fileutil.EnsureDir(root); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	key := fileTSDBRootKey(root)
	stale := &fileTSDBRootState{
		refs:   0,
		closed: true,
	}
	fileTSDBRoots.Store(key, stale)
	t.Cleanup(func() { fileTSDBRoots.Delete(key) })

	db, err := OpenFileTSDB(root)
	if err != nil {
		t.Fatalf("OpenFileTSDB: %v", err)
	}
	if db.state != stale {
		t.Fatalf("expected OpenFileTSDB to reopen existing closed root state")
	}
	if db.state.closed || db.state.refs != 1 || db.state.writers == nil {
		t.Fatalf("expected reopened state closed=false refs=1 writers!=nil, got %+v", db.state)
	}

	now := time.Now().UTC().Truncate(time.Second)
	if err := db.Write(context.Background(), "reopened_metric", DataPoint{Timestamp: now, Value: 12.5}); err != nil {
		t.Fatalf("Write after reopen: %v", err)
	}
	pts, err := db.Read(context.Background(), "reopened_metric", now.Add(-time.Minute), now.Add(time.Minute))
	if err != nil || len(pts) != 1 || pts[0].Value != 12.5 {
		t.Fatalf("Read after reopen = (%+v, %v), want 1 point of 12.5", pts, err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestFileTSDB_AcquireRootStateConcurrentLoadOrStore(t *testing.T) {
	t.Parallel()

	const (
		rounds  = 12
		workers = 8
	)
	baseDir := t.TempDir()
	for round := 0; round < rounds; round++ {
		root := filepath.Join(baseDir, fmt.Sprintf("concurrent-root-%d", round))
		if err := fileutil.EnsureDir(root); err != nil {
			t.Fatalf("EnsureDir round %d: %v", round, err)
		}
		key := fileTSDBRootKey(root)
		stale := &fileTSDBRootState{closed: true}
		stale.mu.Lock()
		fileTSDBRoots.Store(key, stale)

		ready := make(chan struct{}, workers)
		results := make([]*fileTSDBRootState, workers)
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			idx := i
			wg.Add(1)
			goroutinelabels.NewGoroutine("tsdb_test", "concurrent-acquire-root-state").StartSimple(func() {
				defer wg.Done()
				ready <- struct{}{}
				results[idx] = acquireFileTSDBRootState(root)
			})
		}
		for i := 0; i < workers; i++ {
			<-ready
		}
		for i := 0; i < 64; i++ {
			runtime.Gosched()
		}
		stale.mu.Unlock()
		wg.Wait()

		for i, st := range results {
			if st != stale {
				t.Fatalf("round %d worker %d got distinct state pointer", round, i)
			}
		}
		for i := 0; i < workers; i++ {
			if err := (&FileTSDB{root: root, state: stale}).Close(); err != nil {
				t.Fatalf("round %d close %d: %v", round, i, err)
			}
		}
		if _, exists := fileTSDBRoots.Load(key); exists {
			t.Fatalf("round %d: expected root state to be removed after all handles closed", round)
		}
	}
}

func TestFileTSDB_RootLockOpenFailureAndClosePropagation(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "lock-dir-failure")
	db, err := OpenFileTSDB(root)
	if err != nil {
		t.Fatalf("OpenFileTSDB: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	if err := db.Write(context.Background(), "cpu_lock", DataPoint{Timestamp: now, Value: 3.5}); err != nil {
		t.Fatalf("initial Write: %v", err)
	}

	lockPath := filepath.Join(root, fileTSDBRootLockName)
	if err := os.Remove(lockPath); err != nil {
		t.Fatalf("remove lock file: %v", err)
	}
	if err := fileutil.EnsureDir(lockPath); err != nil {
		t.Fatalf("create blocking lock directory: %v", err)
	}

	if err := db.Write(context.Background(), "cpu_lock", DataPoint{Timestamp: now.Add(time.Second), Value: 4.5}); err == nil {
		t.Fatal("expected Write to fail when root lock path is a directory")
	}
	if _, err := db.Read(context.Background(), "cpu_lock", now.Add(-time.Minute), now.Add(time.Minute)); err == nil {
		t.Fatal("expected Read to fail when root lock path is a directory")
	}
	if err := db.Close(); err == nil {
		t.Fatal("expected Close to propagate root lock open error")
	}

	if err := os.Remove(lockPath); err != nil {
		t.Fatalf("remove blocking lock directory: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("final Close after restoring lock path: %v", err)
	}
}

func TestFileTSDB_NilStateAndWriterForLockedBoundaries(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	nilStateDB := &FileTSDB{root: t.TempDir(), state: nil}
	if err := nilStateDB.Write(ctx, "cpu", DataPoint{Timestamp: now, Value: 1.0}); err == nil {
		t.Fatal("expected Write to fail when FileTSDB.state is nil")
	}
	if _, err := nilStateDB.Read(ctx, "cpu", now.Add(-time.Minute), now.Add(time.Minute)); err == nil {
		t.Fatal("expected Read to fail when FileTSDB.state is nil")
	}

	root := filepath.Join(t.TempDir(), "nil-writers-map")
	if err := fileutil.EnsureDir(root); err != nil {
		t.Fatalf("EnsureDir: %v", err)
	}
	lazyDB := &FileTSDB{
		root:  root,
		state: &fileTSDBRootState{refs: 1},
	}
	if err := lazyDB.Write(ctx, "lazy_metric", DataPoint{Timestamp: now, Value: 7.25}); err != nil {
		t.Fatalf("Write with nil writers map: %v", err)
	}

	lazyDB.state.mu.Lock()
	_, badWriterErr := lazyDB.writerForLocked("")
	lazyDB.state.mu.Unlock()
	if badWriterErr == nil {
		t.Fatal("expected writerForLocked with empty series to fail")
	}

	if err := lazyDB.Close(); err != nil {
		t.Fatalf("Close lazyDB: %v", err)
	}
}

func TestFileTSDB_ReadContextCanceledMidQueryCallback(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "cancel-callback")
	db, err := OpenFileTSDB(root)
	if err != nil {
		t.Fatalf("OpenFileTSDB: %v", err)
	}
	t.Cleanup(func() {
		if cerr := db.Close(); cerr != nil {
			t.Errorf("Close: %v", cerr)
		}
	})

	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if err := db.Write(context.Background(), "cb_cancel", DataPoint{Timestamp: now, Value: 1.5}); err != nil {
		t.Fatalf("Write 1: %v", err)
	}
	if err := db.Write(context.Background(), "cb_cancel", DataPoint{Timestamp: now.Add(time.Second), Value: 2.5}); err != nil {
		t.Fatalf("Write 2: %v", err)
	}

	// Checks before callback: Read entry (#1), QueryRangePoints entry (#2),
	// chunk loop (#3); check #4 occurs inside FileTSDB.Read's point callback.
	ctx := &cancelAfterNErrChecksCtx{Context: context.Background(), failAt: 4}
	_, err = db.Read(ctx, "cb_cancel", now.Add(-time.Minute), now.Add(time.Minute))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from callback, got: %v", err)
	}
}
