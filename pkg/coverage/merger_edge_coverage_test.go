package coverage

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestMergedProfile_AddBlockSortedFormatAndMergeBoundaries(t *testing.T) {
	// 1. AddBlock nil guard, ModeSet aggregation, and custom default mode aggregation.
	mpSet := NewMergedProfile(ModeSet)
	if err := mpSet.AddBlock(nil); !errors.Is(err, ErrNilProfile) {
		t.Fatalf("expected ErrNilProfile, got %v", err)
	}
	b1 := &ProfileBlock{Path: "a.go", StartLine: 10, StartCol: 5, EndLine: 12, EndCol: 2, NumStmt: 2, Count: 0}
	b2 := &ProfileBlock{Path: "a.go", StartLine: 10, StartCol: 5, EndLine: 12, EndCol: 2, NumStmt: 2, Count: 4}
	if err := mpSet.AddBlock(b1); err != nil {
		t.Fatalf("add b1: %v", err)
	}
	if err := mpSet.AddBlock(b2); err != nil {
		t.Fatalf("add b2: %v", err)
	}
	if sorted := mpSet.SortedBlocks(); len(sorted) != 1 || sorted[0].Count != 1 {
		t.Fatalf("expected ModeSet count=1, got %+v", sorted)
	}

	// Default mode branch + Format empty mode fallback + SortedBlocks StartLine/StartCol tie-breakers.
	mpCustom := NewMergedProfile("")
	customBlocks := []*ProfileBlock{
		{Path: "a.go", StartLine: 10, StartCol: 8, EndLine: 10, EndCol: 12, NumStmt: 1, Count: 2},
		{Path: "a.go", StartLine: 10, StartCol: 8, EndLine: 10, EndCol: 12, NumStmt: 1, Count: 3},
		{Path: "a.go", StartLine: 10, StartCol: 2, EndLine: 10, EndCol: 6, NumStmt: 1, Count: 1},
		{Path: "a.go", StartLine: 5, StartCol: 1, EndLine: 6, EndCol: 2, NumStmt: 1, Count: 1},
	}
	for i, blk := range customBlocks {
		if err := mpCustom.AddBlock(blk); err != nil {
			t.Fatalf("add custom block %d: %v", i, err)
		}
	}
	sorted := mpCustom.SortedBlocks()
	if len(sorted) != 3 || sorted[0].StartLine != 5 || sorted[1].StartCol != 2 || sorted[2].Count != 5 {
		t.Fatalf("unexpected sorted order/count: %+v", sorted)
	}
	if formatted := string(mpCustom.Format()); !strings.HasPrefix(formatted, "mode: atomic\n") {
		t.Fatalf("expected default mode: atomic header, got: %s", formatted)
	}

	// 2. MergeShards with EnforceMode, whitespace-only shards, and all-empty shards.
	merger := NewMerger(MergerConfig{EnforceMode: ModeAtomic})
	emptyMerged, err := merger.MergeShards([]byte("   \n\t"))
	if err != nil {
		t.Fatalf("whitespace-only shard should succeed, got %v", err)
	}
	if emptyMerged.Mode != ModeAtomic || emptyMerged.BlockCount() != 0 {
		t.Fatalf("unexpected empty merged profile: %+v", emptyMerged)
	}

	// All-empty shards without EnforceMode default to ModeAtomic.
	defaultMerger := NewMerger(MergerConfig{})
	defMerged, err := defaultMerger.MergeShards([]byte("  \n"))
	if err != nil || defMerged.Mode != ModeAtomic {
		t.Fatalf("expected default atomic mode on blank shard, got mode=%q err=%v", defMerged.Mode, err)
	}

	// 3. MergeGlob invalid pattern and zero-match boundaries.
	if _, err := defaultMerger.MergeGlob("[invalid-glob"); err == nil || !strings.Contains(err.Error(), "invalid glob pattern") {
		t.Fatalf("expected invalid glob pattern error, got %v", err)
	}
	if _, err := defaultMerger.MergeGlob(filepath.Join(t.TempDir(), "*.nonexistent")); !errors.Is(err, ErrEmptyShardSet) {
		t.Fatalf("expected ErrEmptyShardSet for unmatched glob, got %v", err)
	}

	// 4. MergeFiles empty and missing-file boundaries.
	if _, err := defaultMerger.MergeFiles(); !errors.Is(err, ErrEmptyShardSet) {
		t.Fatalf("expected ErrEmptyShardSet for empty MergeFiles, got %v", err)
	}
	if _, err := defaultMerger.MergeFiles(filepath.Join(t.TempDir(), "missing.out")); err == nil || !strings.Contains(err.Error(), "shard profile missing") {
		t.Fatalf("expected shard profile missing error, got %v", err)
	}
}
