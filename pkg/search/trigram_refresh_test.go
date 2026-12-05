package search

import (
	"bytes"
	"context"
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// refreshTestBulkFileCount exceeds trigramIndexMinFiles so Engine.Search
	// automatically engages the cached trigram index without needing explicit flags.
	refreshTestBulkFileCount = 55
	refreshTestPastOffset    = -10 * time.Second
)

func seedIndexedWorkspace(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	for i := 0; i < refreshTestBulkFileCount; i++ {
		name := fmt.Sprintf("filler_%03d.txt", i)
		content := fmt.Sprintf("filler line %d\n", i)
		if err := fileutil.WriteFile(filepath.Join(ws, name), []byte(content), paths.FilePerm644); err != nil {
			t.Fatalf("failed writing %s: %v", name, err)
		}
	}
	if err := fileutil.WriteFile(filepath.Join(ws, "edit.txt"), []byte("needle_v1\n"), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing edit.txt: %v", err)
	}
	return ws
}

func TestTrigramIndex_IncrementalRefresh_AddModifyDelete(t *testing.T) {
	t.Parallel()
	ws := seedIndexedWorkspace(t)
	ctx := context.Background()

	// 1. Initial search builds and persists the trigram index cache.
	eng1 := NewEngine(ws)
	res1, err := eng1.Search(ctx, SearchOptions{Query: "needle_v1", OutputFormat: "compact"})
	if err != nil {
		t.Fatalf("initial search failed: %v", err)
	}
	if len(res1.Matches) != 1 || res1.Matches[0].File != "edit.txt" {
		t.Fatalf("expected 1 match in edit.txt, got %+v", res1.Matches)
	}
	if !fileutil.Exists(eng1.CachePath()) {
		t.Fatalf("expected trigram index cache to exist at %s", eng1.CachePath())
	}

	// 2. Add new.txt and edit edit.txt (same 10-byte length, rapid same-second edit).
	if err := fileutil.WriteFile(filepath.Join(ws, "new.txt"), []byte("brand_new\n"), paths.FilePerm644); err != nil {
		t.Fatalf("failed writing new.txt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(ws, "edit.txt"), []byte("needle_v2\n"), paths.FilePerm644); err != nil {
		t.Fatalf("failed updating edit.txt: %v", err)
	}

	// 3. Fresh Engine loads the on-disk cache and must refresh incrementally without --reindex.
	eng2 := NewEngine(ws)
	resNew, err := eng2.Search(ctx, SearchOptions{Query: "brand_new", OutputFormat: "compact"})
	if err != nil {
		t.Fatalf("search for brand_new failed: %v", err)
	}
	if len(resNew.Matches) != 1 || resNew.Matches[0].File != "new.txt" {
		t.Fatalf("expected brand_new in new.txt without --reindex, got %+v", resNew.Matches)
	}

	resV2, err := eng2.Search(ctx, SearchOptions{Query: "needle_v2", OutputFormat: "compact"})
	if err != nil {
		t.Fatalf("search for needle_v2 failed: %v", err)
	}
	if len(resV2.Matches) != 1 || resV2.Matches[0].File != "edit.txt" {
		t.Fatalf("expected needle_v2 in edit.txt without --reindex, got %+v", resV2.Matches)
	}

	// Old content must no longer match.
	resV1, err := eng2.Search(ctx, SearchOptions{Query: "needle_v1", OutputFormat: "compact"})
	if err != nil {
		t.Fatalf("search for needle_v1 failed: %v", err)
	}
	if len(resV1.Matches) != 0 {
		t.Fatalf("expected 0 matches for stale needle_v1, got %+v", resV1.Matches)
	}

	// 4. Delete new.txt and verify it disappears cleanly on next cold load.
	if err := fileutil.Remove(filepath.Join(ws, "new.txt")); err != nil {
		t.Fatalf("failed removing new.txt: %v", err)
	}
	eng3 := NewEngine(ws)
	resDeleted, err := eng3.Search(ctx, SearchOptions{Query: "brand_new", OutputFormat: "compact"})
	if err != nil {
		t.Fatalf("search after delete failed: %v", err)
	}
	if len(resDeleted.Matches) != 0 {
		t.Fatalf("expected 0 matches after deleting new.txt, got %+v", resDeleted.Matches)
	}
}

func TestTrigramIndex_IncrementalRefresh_SameSecondSameSizeExplicitMtime(t *testing.T) {
	t.Parallel()
	ws := seedIndexedWorkspace(t)
	ctx := context.Background()

	editPath := filepath.Join(ws, "edit.txt")
	origInfo, err := fileutil.Stat(editPath)
	if err != nil {
		t.Fatalf("stat edit.txt failed: %v", err)
	}
	origModTime := origInfo.ModTime()

	eng1 := NewEngine(ws)
	res1, err := eng1.Search(ctx, SearchOptions{Query: "needle_v1"})
	if err != nil || len(res1.Matches) != 1 {
		t.Fatalf("initial search failed: err=%v matches=%+v", err, res1)
	}

	// Overwrite with identical length (10 bytes) AND restore exact same mtime to
	// simulate coarse 1-second filesystem timestamp granularity.
	if err := fileutil.WriteFile(editPath, []byte("needle_v2\n"), paths.FilePerm644); err != nil {
		t.Fatalf("overwrite edit.txt failed: %v", err)
	}
	if err := os.Chtimes(editPath, origModTime, origModTime); err != nil {
		t.Fatalf("chtimes edit.txt failed: %v", err)
	}

	eng2 := NewEngine(ws)
	res2, err := eng2.Search(ctx, SearchOptions{Query: "needle_v2"})
	if err != nil {
		t.Fatalf("search after same-mtime overwrite failed: %v", err)
	}
	if len(res2.Matches) != 1 || res2.Matches[0].File != "edit.txt" {
		t.Fatalf("expected needle_v2 to be found despite identical mtime+size, got %+v", res2.Matches)
	}
}

func TestTrigramIndex_IncrementalRefresh_UnchangedFastPath(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	samplePath := filepath.Join(ws, "stable.txt")
	if err := fileutil.WriteFile(samplePath, []byte("stable_content_token\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write stable.txt failed: %v", err)
	}
	past := time.Now().Add(refreshTestPastOffset)
	if err := os.Chtimes(samplePath, past, past); err != nil {
		t.Fatalf("chtimes stable.txt failed: %v", err)
	}

	collected, err := collectFilesWithMeta(ws, SearchOptions{})
	if err != nil {
		t.Fatalf("collectFilesWithMeta failed: %v", err)
	}
	idx, err := buildIndexFromCollected(collected)
	if err != nil {
		t.Fatalf("buildIndexFromCollected failed: %v", err)
	}

	changed, err := idx.Refresh(collected, nil)
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if changed {
		t.Fatalf("expected changed=false when no files were added, modified, or deleted")
	}
}

func TestTrigramIndex_IncrementalRefresh_SymlinkEscapeNotFollowed(t *testing.T) {
	t.Parallel()
	ws := seedIndexedWorkspace(t)
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := fileutil.WriteFile(outsideFile, []byte("outside_escape_secret_token\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write outsideFile failed: %v", err)
	}

	ctx := context.Background()
	eng1 := NewEngine(ws)
	if _, err := eng1.Search(ctx, SearchOptions{Query: "needle_v1"}); err != nil {
		t.Fatalf("initial search failed: %v", err)
	}

	// Create symlinks pointing outside the repo root after cache is built.
	if err := os.Symlink(outsideFile, filepath.Join(ws, "escape_file.txt")); err != nil {
		t.Fatalf("symlink file failed: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(ws, "escape_dir")); err != nil {
		t.Fatalf("symlink dir failed: %v", err)
	}

	eng2 := NewEngine(ws)
	res, err := eng2.Search(ctx, SearchOptions{Query: "outside_escape_secret_token"})
	if err != nil {
		t.Fatalf("search with symlinks failed: %v", err)
	}
	if len(res.Matches) != 0 {
		t.Fatalf("expected symlinks outside repo root to be ignored during refresh, got %+v", res.Matches)
	}
}

func TestTrigramIndex_LegacyV1CacheInvalidatedAndRebuilt(t *testing.T) {
	t.Parallel()
	ws := seedIndexedWorkspace(t)
	eng := NewEngine(ws)
	cachePath := eng.CachePath()
	if err := fileutil.EnsureDir(filepath.Dir(cachePath)); err != nil {
		t.Fatalf("ensure cache dir failed: %v", err)
	}

	// Write a legacy v1 cache (Version: 0, no FileMeta).
	legacyPayload := SerializedTrigramIndex{
		Version:  0,
		Files:    []string{filepath.Join(ws, "edit.txt")},
		Postings: map[uint32][]int32{},
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(&legacyPayload); err != nil {
		t.Fatalf("encode legacy cache failed: %v", err)
	}
	if err := fileutil.WriteDurableFile(cachePath, buf.Bytes(), paths.FilePerm644); err != nil {
		t.Fatalf("write legacy cache failed: %v", err)
	}

	if _, err := LoadIndexFromFile(cachePath); err == nil {
		t.Fatalf("expected LoadIndexFromFile to reject legacy v1 cache")
	}

	// Engine.Search must transparently rebuild the cache and find current files.
	res, err := eng.Search(context.Background(), SearchOptions{Query: "needle_v1"})
	if err != nil {
		t.Fatalf("search with legacy cache failed: %v", err)
	}
	if len(res.Matches) != 1 || res.Matches[0].File != "edit.txt" {
		t.Fatalf("expected needle_v1 after auto-rebuilding legacy cache, got %+v", res.Matches)
	}
	reloaded, err := LoadIndexFromFile(cachePath)
	if err != nil || reloaded == nil {
		t.Fatalf("expected rebuilt cache to load cleanly as v2, got err=%v", err)
	}
}
