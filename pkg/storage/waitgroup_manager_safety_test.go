package storage

import (
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
)

func TestWaitGroupManager_GetGroupInfoAndSortedListGroups(t *testing.T) {
	mgr := NewWaitGroupManager()
	mgr.CreateGroup("grp-z", "op-z")
	mgr.CreateGroup("grp-a", "op-a")
	mgr.CreateGroup("grp-m", "op-m")

	op, created, accessed, exists := mgr.GetGroupInfo("grp-a")
	if !exists {
		t.Fatalf("expected grp-a to exist in GetGroupInfo")
	}
	if op != "op-a" {
		t.Fatalf("expected operation op-a, got %q", op)
	}
	if created.IsZero() || accessed.IsZero() {
		t.Fatalf("expected non-zero timestamps, got created=%v accessed=%v", created, accessed)
	}

	if _, _, _, missing := mgr.GetGroupInfo("grp-missing"); missing {
		t.Fatalf("expected grp-missing to return exists=false")
	}

	ids := mgr.ListGroups()
	want := []string{"grp-a", "grp-m", "grp-z"}
	if !slices.Equal(ids, want) {
		t.Fatalf("expected sorted ListGroups %v, got %v", want, ids)
	}
}

func TestWaitGroupManager_ConcurrentTouchAndGetGroupInfoNoRace(t *testing.T) {
	mgr := NewWaitGroupManager()
	mgr.CreateGroup("hot", "batch")

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		idx := i
		goroutinelabels.NewGoroutine("test", fmt.Sprintf("storage-wg-race-%d", idx)).StartSimple(func() {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				_ = mgr.GetGroup("hot")
				mgr.Add("hot", 1)
				mgr.Done("hot")
				_, _, _, _ = mgr.GetGroupInfo("hot")
			}
		})
	}
	wg.Wait()
}
