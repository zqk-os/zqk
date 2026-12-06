package rollback

import (
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStoreSafety_NilBlankAndNegativeKeepCount(t *testing.T) {
	t.Parallel()

	if _, err := NewStore("   "); err == nil {
		t.Fatalf("expected error for whitespace-only project root")
	}

	var nilStore *Store
	if err := nilStore.Append(&RollbackPoint{ID: "rp-1"}); err == nil {
		t.Fatalf("expected error for nil Store.Append")
	}
	if _, err := nilStore.List(); err == nil {
		t.Fatalf("expected error for nil Store.List")
	}
	if _, err := nilStore.Get("rp-1"); err == nil {
		t.Fatalf("expected error for nil Store.Get")
	}
	if err := nilStore.Retain(1, time.Hour); err == nil {
		t.Fatalf("expected error for nil Store.Retain")
	}

	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := store.Append(nil); err == nil {
		t.Fatalf("expected error for Store.Append(nil)")
	}

	now := time.Now().UTC()
	for _, id := range []string{"rp-1", "rp-2"} {
		if err := store.Append(&RollbackPoint{ID: id, Timestamp: now}); err != nil {
			t.Fatalf("Append %s: %v", id, err)
		}
	}

	// Retain with keepCount=1 preserves 0600 permissions on rewritten WAL.
	if err := store.Retain(1, time.Hour); err != nil {
		t.Fatalf("Retain(1): %v", err)
	}
	info, err := fileutil.Stat(store.path)
	if err != nil {
		t.Fatalf("Stat rollback WAL: %v", err)
	}
	if got := info.Mode().Perm(); got != paths.FilePerm600 {
		t.Fatalf("expected rewritten rollback WAL perm %o, got %o", paths.FilePerm600, got)
	}

	// Retain with negative keepCount must not panic and must clamp to 0.
	if err := store.Retain(-5, time.Hour); err != nil {
		t.Fatalf("Retain(-5): %v", err)
	}
	metas, err := store.List()
	if err != nil {
		t.Fatalf("List after Retain(-5): %v", err)
	}
	if len(metas) != 0 {
		t.Fatalf("expected 0 rollback points after Retain(-5), got %d", len(metas))
	}
}
