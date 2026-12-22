package storage

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/objects"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
)

func TestPlaceholder_object_storage_file_cas_impl_test(t *testing.T) {}

// TestGetContentAddressableStorage_NoSetStoragePingPong verifies that two FileObjectStorage
// instances sharing the same project root do not ping-pong ListingIndexWriteQueue.SetStorage
// state-change callbacks on repeated CAS lookups, and that the initial project_root_set
// callback receives a non-nil storageProvider (TDE-1795581372405537000-4af96eb2).
func TestGetContentAddressableStorage_NoSetStoragePingPong(t *testing.T) {
	caspkg.SetListingIndexWriteQueueFactoryToPerProjectRoot()

	projectRoot := t.TempDir()
	t.Cleanup(func() {
		caspkg.RemoveListingIndexWriteQueueForProjectRoot(projectRoot)
	})

	type stateEvent struct {
		changeType string
		hasStorage bool
	}
	var mu sync.Mutex
	var events []stateEvent
	firstEvent := make(chan struct{}, 1)

	caspkg.SetListingIndexStateChangeEventCallback(func(_ context.Context, root string, sp caspkg.CASFacade, changeType string) {
		if root != projectRoot {
			return
		}
		mu.Lock()
		events = append(events, stateEvent{
			changeType: changeType,
			hasStorage: sp != nil,
		})
		mu.Unlock()
		select {
		case firstEvent <- struct{}{}:
		default:
		}
	})
	t.Cleanup(func() {
		caspkg.SetListingIndexStateChangeEventCallback(nil)
	})

	fs1, err := NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest(fs1): %v", err)
	}
	t.Cleanup(func() { _ = fs1.Close() })

	fs2, err := NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest(fs2): %v", err)
	}
	t.Cleanup(func() { _ = fs2.Close() })

	for i := range 10 {
		if _, err := fs1.GetContentAddressableStorage(objects.KindAuditEvent); err != nil {
			t.Fatalf("fs1.GetContentAddressableStorage iter %d: %v", i, err)
		}
		if _, err := fs2.GetContentAddressableStorage(objects.KindAuditEvent); err != nil {
			t.Fatalf("fs2.GetContentAddressableStorage iter %d: %v", i, err)
		}
	}

	select {
	case <-firstEvent:
	case <-time.After(2 * time.Second):
		t.Fatal("expected initial project_root_set state-change callback")
	}

	// Intentional negative-assertion window confirming no stray second async state-change callback arrives.
	time.Sleep(50 * time.Millisecond)

	mu.Lock()
	got := append([]stateEvent(nil), events...)
	mu.Unlock()

	if len(got) != 1 {
		t.Fatalf("expected exactly 1 state-change callback (no SetStorage ping-pong), got %d: %+v", len(got), got)
	}
	if got[0].changeType != "project_root_set" {
		t.Errorf("expected changeType=project_root_set, got %q", got[0].changeType)
	}
	if !got[0].hasStorage {
		t.Errorf("expected non-nil storageProvider on initial project_root_set callback")
	}
}
