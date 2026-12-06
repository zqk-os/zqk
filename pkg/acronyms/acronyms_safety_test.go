package acronyms

import (
	"context"
	"errors"
	"testing"
)

func TestFindClosest_EmptyAndWhitespaceQueryReturnsNil(t *testing.T) {
	t.Parallel()

	for _, q := range []string{"", "   ", "\t\n"} {
		if got := FindClosest(q); len(got) != 0 {
			t.Fatalf("FindClosest(%q) = %v, want empty", q, got)
		}
		gotStore, err := FindClosestInStore(context.Background(), nil, nil, q, KernelAcronymsSchemeID)
		if err != nil {
			t.Fatalf("FindClosestInStore(%q) returned unexpected error: %v", q, err)
		}
		if len(gotStore) != 0 {
			t.Fatalf("FindClosestInStore(%q) = %v, want empty", q, gotStore)
		}
	}
}

func TestLookupInStore_EmptyQueryFailsClosed(t *testing.T) {
	t.Parallel()

	if _, found := Lookup("   "); found {
		t.Fatal("expected Lookup on whitespace query to return found=false")
	}
	if _, found, err := LookupInStore(context.Background(), nil, nil, "  \t ", KernelAcronymsSchemeID); err != nil || found {
		t.Fatalf("expected LookupInStore on whitespace query to return (false, nil), got (%v, %v)", found, err)
	}
}

func TestLookupAndListAll_CloneRelatedRefs(t *testing.T) {
	t.Parallel()

	first, found := Lookup("BLI")
	if !found || len(first.RelatedRefs) == 0 {
		t.Fatalf("expected BLI with RelatedRefs, got found=%v refs=%v", found, first.RelatedRefs)
	}
	origRef := first.RelatedRefs[0]
	first.RelatedRefs[0] = "MUTATED_BY_CALLER"

	second, found := Lookup("BLI")
	if !found {
		t.Fatal("expected BLI to remain in registry")
	}
	if second.RelatedRefs[0] != origRef {
		t.Fatalf("Lookup leaked internal RelatedRefs slice: got %q, want %q", second.RelatedRefs[0], origRef)
	}

	all := ListAll()
	for i := range all {
		if all[i].Code == "BLI" && len(all[i].RelatedRefs) > 0 {
			all[i].RelatedRefs[0] = "MUTATED_FROM_LISTALL"
			break
		}
	}
	third, _ := Lookup("BLI")
	if third.RelatedRefs[0] != origRef {
		t.Fatalf("ListAll leaked internal RelatedRefs slice: got %q, want %q", third.RelatedRefs[0], origRef)
	}
}

func TestSyncToKernel_CanceledContextFailsClosed(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Use any non-nil provider stub from existing test file; even with nil store it fails,
	// and with a canceled context + non-nil store it must return context.Canceled before touching store.
	sp := newMockStorageProvider()
	n, err := SyncToKernel(ctx, nil, sp)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got n=%d err=%v", n, err)
	}
	if n != 0 {
		t.Fatalf("expected 0 synced on canceled context, got %d", n)
	}
}
