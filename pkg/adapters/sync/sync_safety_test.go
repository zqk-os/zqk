package sync

import (
	"context"
	"testing"
)

func TestSyncSafety_NilMappersEngineAndStore(t *testing.T) {
	t.Parallel()

	if got := MapKernelToGitHub(nil); got.Title != "" || got.State != "" {
		t.Fatalf("expected zero GitHubIssue for nil item, got %+v", got)
	}
	if got := MapKernelToLinear(nil); got.ID != "" || got.State != "" {
		t.Fatalf("expected zero LinearIssue for nil item, got %+v", got)
	}

	var nilEng *SyncEngine
	if _, err := nilEng.IngestGitHub(context.Background()); err == nil {
		t.Fatal("expected error for nil SyncEngine.IngestGitHub")
	}
	if _, err := nilEng.IngestLinear(context.Background()); err == nil {
		t.Fatal("expected error for nil SyncEngine.IngestLinear")
	}

	var nilStore *KernelSyncStore
	if items, err := nilStore.ListBacklogItems(context.Background()); err != nil || len(items) != 0 {
		t.Fatalf("expected empty list for nil KernelSyncStore, got (%v, %v)", items, err)
	}
	if got, err := nilStore.GetBacklogItemByExternalID(context.Background(), SourceGitHub, "42"); err != nil || got != nil {
		t.Fatalf("expected (nil, nil) for nil KernelSyncStore.GetBacklogItemByExternalID, got (%v, %v)", got, err)
	}
	if err := nilStore.UpsertBacklogItem(context.Background(), &BacklogItemSyncData{ID: "BLI-1"}); err != nil {
		t.Fatalf("expected nil error for nil KernelSyncStore.UpsertBacklogItem, got %v", err)
	}
}

func TestKernelSyncStore_EmptyExtIDAndNilContext(t *testing.T) {
	t.Parallel()

	sp := newMockStorageProvider()
	store := NewKernelSyncStore(sp, nil)

	var nilCtx context.Context
	if err := store.UpsertBacklogItem(nilCtx, &BacklogItemSyncData{
		ID:             "BLI-GH-99",
		Title:          "Nil ctx upsert",
		ExternalSource: SourceGitHub,
		ExternalID:     "gh-99",
	}); err != nil {
		t.Fatalf("UpsertBacklogItem with nil ctx failed: %v", err)
	}

	if got, err := store.GetBacklogItemByExternalID(context.Background(), SourceGitHub, "   "); err != nil || got != nil {
		t.Fatalf("expected (nil, nil) for whitespace extID, got (%v, %v)", got, err)
	}
}

func TestPushKernelToLinear_SkipsNilAndNonPrefixedIDs(t *testing.T) {
	t.Parallel()

	store := &failingStore{
		items: []*BacklogItemSyncData{
			nil,
			{ExternalSource: SourceLinear, ExternalID: "non-prefixed-id"},
			{ExternalSource: SourceLinear, ExternalID: "linear-   "},
		},
	}
	eng := NewSyncEngine(nil, &failingLinearClient{}, store)
	stats, err := eng.PushKernelToLinear(context.Background())
	if err != nil {
		t.Fatalf("PushKernelToLinear failed: %v", err)
	}
	if stats.PushedCount != 0 {
		t.Fatalf("expected 0 pushed for nil/non-prefixed/blank linear IDs, got %d", stats.PushedCount)
	}
}
