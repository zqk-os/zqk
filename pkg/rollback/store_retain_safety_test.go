package rollback

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStoreRetain_Preserves0600PermissionsAndClampsNegativeKeepCount(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	now := time.Now().UTC()
	for _, id := range []string{"rp-1", "rp-2", "rp-3"} {
		if err := store.Append(&RollbackPoint{
			ID:        id,
			Timestamp: now,
			ScopeType: "plan",
			ScopeID:   "PRI-TEST",
		}); err != nil {
			t.Fatalf("Append %s: %v", id, err)
		}
	}

	// Retain down to 2 entries so rewrite occurs, then verify mode stays 0600.
	if err := store.Retain(2, time.Hour); err != nil {
		t.Fatalf("Retain(2): %v", err)
	}
	metas, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 2 {
		t.Fatalf("expected 2 entries after Retain(2), got %d", len(metas))
	}
	if runtime.GOOS != "windows" {
		fi, err := fileutil.Stat(store.path)
		if err != nil {
			t.Fatalf("Stat rollback store: %v", err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Fatalf("expected rollback store permissions 0600 after Retain, got %#o", got)
		}
	}

	// Negative keepCount must clamp to 0 instead of panicking on slice bounds.
	if err := store.Retain(-5, time.Hour); err != nil {
		t.Fatalf("Retain(-5): %v", err)
	}
	metas, err = store.List()
	if err != nil {
		t.Fatalf("List after Retain(-5): %v", err)
	}
	if len(metas) != 0 {
		t.Fatalf("expected 0 entries after Retain(-5), got %d", len(metas))
	}
}

func TestStoreRetain_ConcurrentAppendAndRetainAcrossInstances(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	const (
		appenders  = 4
		retainers  = 4
		iterations = 15
	)

	var wg sync.WaitGroup
	errCh := make(chan error, (appenders+retainers)*iterations)

	for a := 0; a < appenders; a++ {
		workerID := a
		goroutinelabels.NewGoroutine("test_store_append", "concurrent Store.Append across instances").
			WithWaitGroup(&wg).
			StartSimple(func() {
				s, err := NewStore(root)
				if err != nil {
					errCh <- err
					return
				}
				for i := 0; i < iterations; i++ {
					p := &RollbackPoint{
						ID:        fmt.Sprintf("rb-inst-%d-%d", workerID, i),
						Timestamp: time.Now().UTC(),
						ScopeType: ScopeTypeLifecycle,
						ScopeID:   fmt.Sprintf("PRI-%d", workerID),
						ObjectStates: []ObjectState{
							{
								Kind:  "goal",
								ID:    fmt.Sprintf("G-%d-%d", workerID, i),
								State: map[string]any{objects.FieldKeyStatus: "active"},
							},
						},
					}
					if err := s.Append(p); err != nil {
						errCh <- err
						return
					}
				}
			})
	}

	for r := 0; r < retainers; r++ {
		goroutinelabels.NewGoroutine("test_store_retain", "concurrent Store.Retain across instances").
			WithWaitGroup(&wg).
			StartSimple(func() {
				s, err := NewStore(root)
				if err != nil {
					errCh <- err
					return
				}
				for i := 0; i < iterations; i++ {
					if err := s.Retain(5, time.Hour); err != nil {
						errCh <- err
						return
					}
					if _, err := s.List(); err != nil {
						errCh <- err
						return
					}
				}
			})
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent store error: %v", err)
	}

	verifyStore, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore verify: %v", err)
	}
	report, err := verifyStore.Verify("")
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if !report.Valid || report.CorruptLines != 0 || report.InvalidPoints != 0 {
		t.Fatalf("store corrupted after concurrent Append+Retain: %+v", report)
	}
	if runtime.GOOS != "windows" {
		fi, err := fileutil.Stat(verifyStore.path)
		if err != nil {
			t.Fatalf("Stat store: %v", err)
		}
		if got := fi.Mode().Perm(); got != 0o600 {
			t.Fatalf("expected 0600 permissions after concurrent Retain, got %#o", got)
		}
	}

	entries, err := fileutil.ReadDir(filepath.Dir(verifyStore.path))
	if err != nil {
		t.Fatalf("ReadDir wal dir: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp-") {
			t.Fatalf("leftover temp file in wal dir: %s", entry.Name())
		}
	}
}
