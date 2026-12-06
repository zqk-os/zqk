package rollback

import (
	"runtime"
	"testing"
	"time"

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
