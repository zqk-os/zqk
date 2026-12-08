package id_generation

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAllocateSequenceRange_EdgeBranches(t *testing.T) {
	if _, err := AllocateSequenceRange("", "BLI", 3, 1, 1, nil); err == nil {
		t.Fatal("expected error for empty dir")
	}

	dir := t.TempDir()
	// count <= 0 defaults to 1; empty prefix uses "seq".
	ids, err := AllocateSequenceRange(dir, "---", 0, 1, 0, nil)
	if err != nil || len(ids) != 1 {
		t.Fatalf("AllocateSequenceRange(empty prefix, count=0) = (%v, %v)", ids, err)
	}

	// Corrupt and negative sequence file contents are clamped to 0.
	seqPath := filepath.Join(dir, sequenceFilePrefix+"NEG"+sequenceFileSuffix)
	if err := fileutil.WriteFile(seqPath, []byte("-42\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write negative seq file: %v", err)
	}
	idsNeg, err := AllocateSequenceRange(dir, "NEG", 3, 1, 2, nil)
	if err != nil || len(idsNeg) != 2 || idsNeg[0] != "NEG-001" {
		t.Fatalf("AllocateSequenceRange(negative) = (%v, %v)", idsNeg, err)
	}

	corruptPath := filepath.Join(dir, sequenceFilePrefix+"BAD"+sequenceFileSuffix)
	if err := fileutil.WriteFile(corruptPath, []byte("not-a-number\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write corrupt seq file: %v", err)
	}
	idsBad, err := AllocateSequenceRange(dir, "BAD", 3, 5, 1, nil)
	if err != nil || len(idsBad) != 1 || idsBad[0] != "BAD-005" {
		t.Fatalf("AllocateSequenceRange(corrupt) = (%v, %v)", idsBad, err)
	}

	// seedMax error falls back gracefully to startAt on empty sequence file.
	idsErr, err := AllocateSequenceRange(dir, "ERR", 3, 1, 1, func() (int, error) {
		return 0, errors.New("seed failed")
	})
	if err != nil || len(idsErr) != 1 || idsErr[0] != "ERR-001" {
		t.Fatalf("AllocateSequenceRange(seedMax error fallback) = (%v, %v)", idsErr, err)
	}

	// Regular file as dir fails OpenFile.
	blocker := filepath.Join(dir, "blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := AllocateSequenceRange(blocker, "BLK", 3, 1, 1, nil); err == nil {
		t.Fatal("expected OpenFile error when dir is a regular file")
	}
}

func TestGenerator_CollectExistingIDsAndQueueEdges(t *testing.T) {
	dir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(dir, "nested_dir"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "ignore.txt"), []byte("x"), paths.FilePerm644); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "BLI-001.yaml"), []byte("id: BLI-001\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write yaml: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "BLI-002.yml"), []byte("id: BLI-002\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write yml: %v", err)
	}

	g := NewGenerator(nil, dir)
	ids, err := g.collectExistingIDs(dir, "backlog_item")
	if err != nil {
		t.Fatalf("collectExistingIDs failed: %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("expected 2 IDs, got %v", ids)
	}

	// Regular file path triggers ReadDir error.
	if _, err := g.collectExistingIDs(filepath.Join(dir, "ignore.txt"), "backlog_item"); err == nil {
		t.Fatal("expected collectExistingIDs error on regular file path")
	}

	// Queue pending count and drained state on fresh queue manager.
	qm := &QueueManager{queues: make(map[string]*IDQueue)}
	if !qm.IsDrained() {
		t.Fatal("expected empty queue manager to report IsDrained == true")
	}
	if n := qm.GetPendingCount(); n != 0 {
		t.Fatalf("expected 0 pending count on empty manager, got %d", n)
	}
	_ = context.Background()
}
