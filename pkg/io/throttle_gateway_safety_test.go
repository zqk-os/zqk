package io

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestThrottler_WaitDomain_PreCancelledDoesNotPoisonSlot(t *testing.T) {
	t.Parallel()

	tr := NewThrottler(5 * time.Second)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	if err := tr.WaitDomain(cancelled, "example.com"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if !tr.GetLastAccess("example.com").IsZero() {
		t.Fatal("pre-cancelled request should not reserve a throttle slot")
	}

	// A nil throttler should be a no-op rather than panicking.
	var nilTr *Throttler
	if err := nilTr.WaitDomain(context.Background(), "example.com"); err != nil {
		t.Fatalf("nil throttler returned error: %v", err)
	}
}

func TestSaveToIoIndex_ConcurrentWritesPreserveAllEntries(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	const workers = 12
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		idx := i
		wg.Add(1)
		goroutinelabels.NewGoroutine("io_index_concurrent_writer", fmt.Sprintf("worker-%d", idx)).
			StartSimple(func() {
				defer wg.Done()
				u := fmt.Sprintf("https://example.com/page-%d", idx)
				saveToIoIndex(root, u, &IoCacheRecord{
					ID:        fmt.Sprintf("IOC-%d", idx),
					URL:       u,
					CleanHash: fmt.Sprintf("hash-%d", idx),
				})
			})
	}
	wg.Wait()

	data, err := fileutil.ReadFile(getIoIndexPath(root))
	if err != nil {
		t.Fatalf("ReadFile io_index.json: %v", err)
	}
	var got map[string]*IoCacheRecord
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("Unmarshal io_index.json: %v", err)
	}
	if len(got) != workers {
		t.Fatalf("expected %d preserved entries after concurrent writes, got %d", workers, len(got))
	}
}
