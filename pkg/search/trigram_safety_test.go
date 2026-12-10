package search

import (
	"bytes"
	"encoding/gob"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestTrigramIndex_FilterCandidates_NegativeDocIDAndSortedOrder(t *testing.T) {
	tg := PackTrigram('a', 'b', 'c')
	idx := &TrigramIndex{
		version:  TrigramIndexFormatVersion,
		files:    []string{"z.go", "a.go"},
		fileMeta: make([]IndexedFileMeta, 2),
		postings: map[uint32][]int32{
			tg: {-1, 99, 0, 1},
		},
	}

	got := idx.FilterCandidates("abc")
	if len(got) != 2 || got[0] != "a.go" || got[1] != "z.go" {
		t.Fatalf("expected sorted valid candidates [a.go z.go], got %v", got)
	}
}

func TestIsWordBoundaryAndLineSearch_BoundsAndNilGuards(t *testing.T) {
	line := []byte("hello")
	// Out-of-bounds indices must not panic.
	_ = IsWordBoundary(line, -1, 10)
	_ = IsWordBoundary(line, 10, -1)

	if matches := LineSearch("a.go", line, nil, 1); matches != nil {
		t.Fatalf("expected nil matches for nil matcher, got %v", matches)
	}
}

func TestTrigramIndex_SaveNilAndLoadCorruptMetaMismatch(t *testing.T) {
	var nilIdx *TrigramIndex
	if err := nilIdx.SaveToFile(filepath.Join(t.TempDir(), "idx")); err == nil {
		t.Fatal("expected error saving nil TrigramIndex")
	}

	// Write a gob cache where len(Files) != len(FileMeta).
	var buf bytes.Buffer
	payload := SerializedTrigramIndex{
		Version:  TrigramIndexFormatVersion,
		Files:    []string{"a.go", "b.go"},
		FileMeta: make([]IndexedFileMeta, 1),
		Postings: map[uint32][]int32{},
	}
	if err := gob.NewEncoder(&buf).Encode(&payload); err != nil {
		t.Fatalf("encode gob: %v", err)
	}
	cachePath := filepath.Join(t.TempDir(), "corrupt.idx")
	if err := fileutil.WriteFile(cachePath, buf.Bytes(), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupt cache: %v", err)
	}
	if _, err := LoadIndexFromFile(cachePath); err == nil {
		t.Fatal("expected error loading corrupt cache with mismatched Files/FileMeta lengths")
	}
}
