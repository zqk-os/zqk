// BLI-STARTER-COMMUNITY-043 / PRI-STARTER-COMMUNITY-043 coverage elevation
package sync

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/testkit"
)

type countingMemoryStore struct {
	*mockMemoryStore
	findCalls atomic.Int32
}

func (c *countingMemoryStore) FindObjectsMissingVectors(ctx context.Context, limit int) ([]string, error) {
	c.findCalls.Add(1)
	return c.mockMemoryStore.FindObjectsMissingVectors(ctx, limit)
}

func TestExtraSyncNowBranchesAndHeartbeat(t *testing.T) {
	ctx := context.Background()
	empty := NewHiveMindSynchronizer(&mockMemoryStore{}, &mockIndexerWorker{}, &mockObjectLoader{})
	if err := empty.SyncNow(ctx); err != nil {
		t.Fatal(err)
	}

	store := &mockMemoryStore{missingIDs: []string{"OBJ-1", "OBJ-2", "OBJ-3"}}
	worker := &mockIndexerWorker{indexErr: errors.New("index")}
	loader := &mockObjectLoader{loadErr: errors.New("load")}
	if err := NewHiveMindSynchronizer(store, worker, loader).SyncNow(ctx); err != nil {
		t.Fatal(err)
	}

	store = &mockMemoryStore{missingIDs: []string{"OBJ-1"}, linkErr: errors.New("link")}
	worker = &mockIndexerWorker{}
	loader = &mockObjectLoader{}
	if err := NewHiveMindSynchronizer(store, worker, loader).SyncNow(ctx); err != nil {
		t.Fatal(err)
	}

	store = &mockMemoryStore{missingIDs: []string{"OBJ-1"}}
	worker = &mockIndexerWorker{indexErr: errors.New("index")}
	if err := NewHiveMindSynchronizer(store, worker, loader).SyncNow(ctx); err != nil {
		t.Fatal(err)
	}

	hbStore := &countingMemoryStore{mockMemoryStore: &mockMemoryStore{missingIDs: []string{"OBJ-1"}}}
	s := NewHiveMindSynchronizer(hbStore, &mockIndexerWorker{}, &mockObjectLoader{})
	s.Start(ctx, 15*time.Millisecond)
	testkit.Eventually(t, 2*time.Second, 5*time.Millisecond, func() bool {
		return hbStore.findCalls.Load() >= 2
	})
	s.Stop()
	empty.Stop()
}
