package sync

import (
	"context"
	"testing"
	"time"
)

func TestSyncEngineAndStore_NilAndContextGuards(t *testing.T) {
	t.Run("MapKernelToGitHub and MapKernelToLinear handle nil item", func(t *testing.T) {
		gh := MapKernelToGitHub(nil)
		if gh.State != "open" {
			t.Fatalf("expected open state for nil item, got %q", gh.State)
		}
		lin := MapKernelToLinear(nil)
		if lin.State != "Todo" || lin.Priority != 3 {
			t.Fatalf("expected Todo/3 for nil item, got %+v", lin)
		}
	})

	t.Run("nil SyncEngine receiver fails closed", func(t *testing.T) {
		var eng *SyncEngine
		ctx := context.Background()
		if _, err := eng.IngestGitHub(ctx); err == nil {
			t.Fatal("expected error for nil engine IngestGitHub")
		}
		if _, err := eng.IngestLinear(ctx); err == nil {
			t.Fatal("expected error for nil engine IngestLinear")
		}
		if _, err := eng.PushKernelToGitHub(ctx); err == nil {
			t.Fatal("expected error for nil engine PushKernelToGitHub")
		}
		if _, err := eng.PushKernelToLinear(ctx); err == nil {
			t.Fatal("expected error for nil engine PushKernelToLinear")
		}
	})

	t.Run("cancelled context fails closed before client or store calls", func(t *testing.T) {
		eng := NewSyncEngine(nil, nil, nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := eng.IngestGitHub(ctx); err == nil {
			t.Fatal("expected cancelled context error in IngestGitHub")
		}
		if _, err := eng.IngestLinear(ctx); err == nil {
			t.Fatal("expected cancelled context error in IngestLinear")
		}
		if _, err := eng.PushKernelToGitHub(ctx); err == nil {
			t.Fatal("expected cancelled context error in PushKernelToGitHub")
		}
		if _, err := eng.PushKernelToLinear(ctx); err == nil {
			t.Fatal("expected cancelled context error in PushKernelToLinear")
		}
	})

	t.Run("nil KernelSyncStore receiver and empty extID safe", func(t *testing.T) {
		var nilStore *KernelSyncStore
		if got, err := nilStore.GetBacklogItemByExternalID(context.Background(), SourceGitHub, "gh-1"); err != nil || got != nil {
			t.Fatalf("expected nil,nil for nil store, got %v, %v", got, err)
		}
		if err := nilStore.UpsertBacklogItem(context.Background(), &BacklogItemSyncData{ID: "BLI-1"}); err != nil {
			t.Fatalf("expected nil error for nil store upsert, got %v", err)
		}
		store := NewKernelSyncStore(nil, nil)
		if got, err := store.GetBacklogItemByExternalID(context.Background(), SourceGitHub, "   "); err != nil || got != nil {
			t.Fatalf("expected nil,nil for blank extID, got %v, %v", got, err)
		}
		mapped := mapObjectToSyncData(map[string]any{"id": "BLI-GH-1"}, SourceGitHub, "")
		if mapped.UpdatedAt.Location() != time.UTC {
			t.Fatalf("expected UTC UpdatedAt, got %v", mapped.UpdatedAt.Location())
		}
	})
}
