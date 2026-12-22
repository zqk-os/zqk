package storage

import (
	"testing"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestWarmReverseReferenceIndex(t *testing.T) {
	tmpDir := t.TempDir()

	revIndex := NewReverseReferenceIndex()
	revIndex.AddReference("OBJ-1", "OBJ-TARGET")
	if err := revIndex.SaveCache(tmpDir); err != nil {
		t.Fatalf("failed to save cache: %v", err)
	}

	BindReverseReferenceIndexProjectRoot(tmpDir)
	WarmReverseReferenceIndex(tmpDir)

	// Wait up to 1 second for background warming
	warmTimer := time.NewTimer(1 * time.Second)
	defer warmTimer.Stop()
	warmTicker := time.NewTicker(10 * time.Millisecond)
	defer warmTicker.Stop()
	warmed := false
	for !warmed {
		if GetGlobalReverseReferenceIndex().IsReady() {
			warmed = true
			break
		}
		select {
		case <-warmTimer.C:
			goto warmDone
		case <-warmTicker.C:
		}
	}
warmDone:

	if !warmed {
		t.Fatalf("expected reverse reference index to be warmed within 1s")
	}

	FlushReverseReferenceIndexPersist()
	_ = fileutil.RemoveAll(tmpDir)
}
