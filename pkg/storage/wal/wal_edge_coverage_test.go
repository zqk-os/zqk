package wal

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSanitizeTornTailOnOpen_EdgeCases(t *testing.T) {
	dir := t.TempDir()

	// 1. Missing file returns nil.
	if err := sanitizeTornTailOnOpen(filepath.Join(dir, "does-not-exist.wal")); err != nil {
		t.Fatalf("missing file returned error: %v", err)
	}

	// 2. Empty file returns nil.
	emptyPath := filepath.Join(dir, "empty.wal")
	if err := fileutil.WriteFile(emptyPath, nil, paths.FilePerm600); err != nil {
		t.Fatalf("write empty: %v", err)
	}
	if err := sanitizeTornTailOnOpen(emptyPath); err != nil {
		t.Fatalf("empty file returned error: %v", err)
	}

	// 3. Torn tail larger than DefaultWALScanBufferSize with newline in earlier chunk.
	multiPath := filepath.Join(dir, "multi.wal")
	validPrefix := []byte("{\"s\":1,\"op\":\"c\"}\n")
	tornTail := bytes.Repeat([]byte("x"), DefaultWALScanBufferSize+1024)
	if err := fileutil.WriteFile(multiPath, append(append([]byte(nil), validPrefix...), tornTail...), paths.FilePerm600); err != nil {
		t.Fatalf("write multi: %v", err)
	}
	if err := sanitizeTornTailOnOpen(multiPath); err != nil {
		t.Fatalf("sanitize multi-chunk failed: %v", err)
	}
	got, err := fileutil.ReadFile(multiPath)
	if err != nil {
		t.Fatalf("read multi: %v", err)
	}
	if !bytes.Equal(got, validPrefix) {
		t.Fatalf("multi-chunk sanitize left %d bytes, want %d", len(got), len(validPrefix))
	}

	// 4. Torn tail larger than DefaultWALScanBufferSize with NO newline anywhere truncates to 0.
	noNLPath := filepath.Join(dir, "nonl.wal")
	if err := fileutil.WriteFile(noNLPath, bytes.Repeat([]byte("y"), DefaultWALScanBufferSize+256), paths.FilePerm600); err != nil {
		t.Fatalf("write nonl: %v", err)
	}
	if err := sanitizeTornTailOnOpen(noNLPath); err != nil {
		t.Fatalf("sanitize no-newline failed: %v", err)
	}
	gotNoNL, err := fileutil.ReadFile(noNLPath)
	if err != nil {
		t.Fatalf("read nonl: %v", err)
	}
	if len(gotNoNL) != 0 {
		t.Fatalf("expected 0 bytes after no-newline sanitize, got %d", len(gotNoNL))
	}
}

func TestCompactWAL_EdgeAndQuarantinePaths(t *testing.T) {
	// 1. Empty projectRoot returns error.
	if err := CompactWAL(""); err == nil {
		t.Fatal("expected error for empty projectRoot")
	}

	// 2. Missing WAL file returns nil.
	emptyRoot := t.TempDir()
	if err := CompactWAL(emptyRoot); err != nil {
		t.Fatalf("CompactWAL on missing WAL failed: %v", err)
	}

	// 3. appliedSeq == 0 with records returns nil (no removable records).
	root := t.TempDir()
	w, err := NewObjectWAL(root)
	if err != nil {
		t.Fatalf("NewObjectWAL: %v", err)
	}
	if err := w.AppendWithSync(&WALRecord{Op: "create", Kind: "goal", ID: "G1", DataB64: "e2lkOiBHMX0="}); err != nil {
		t.Fatalf("AppendWithSync: %v", err)
	}
	if err := w.AppendBatchWithSync([]*WALRecord{
		{Op: "update", Kind: "goal", ID: "G1", DataB64: "e2lkOiBHMX0="},
	}); err != nil {
		t.Fatalf("AppendBatchWithSync: %v", err)
	}
	// Empty AppendBatch returns nil without error.
	if err := w.AppendBatch(nil); err != nil {
		t.Fatalf("AppendBatch(nil) = %v, want nil", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := CompactWAL(root); err != nil {
		t.Fatalf("CompactWAL(appliedSeq=0) failed: %v", err)
	}

	// 4. Inject a corrupt line and advance checkpoint to seq 1 so CompactWAL compacts & quarantines.
	walPath := filepath.Join(root, paths.ProjectDataDir, paths.WalDir, objectWALFileName)
	raw, err := fileutil.ReadFile(walPath)
	if err != nil {
		t.Fatalf("ReadFile wal: %v", err)
	}
	raw = append(raw, []byte("not-valid-json-line\n")...)
	if err := fileutil.WriteFile(walPath, raw, paths.FilePerm600); err != nil {
		t.Fatalf("WriteFile wal with corrupt line: %v", err)
	}
	if err := WriteAppliedSeq(root, 1); err != nil {
		t.Fatalf("WriteAppliedSeq: %v", err)
	}
	if err := CompactWAL(root); err != nil {
		t.Fatalf("CompactWAL with corrupt line failed: %v", err)
	}

	// Verify quarantine directory received a file.
	qDir := filepath.Join(filepath.Dir(walPath), "quarantine")
	qEntries, err := fileutil.ReadDir(qDir)
	if err != nil || len(qEntries) == 0 {
		t.Fatalf("expected quarantine file in %s, got entries=%d err=%v", qDir, len(qEntries), err)
	}

	// 5. CompactInPlace + ReopenAfterCompact on a live ObjectWAL.
	w2, err := NewObjectWAL(root)
	if err != nil {
		t.Fatalf("NewObjectWAL 2: %v", err)
	}
	defer func() { _ = w2.Close() }()
	if err := w2.Append(&WALRecord{Op: "create", Kind: "goal", ID: "G2", DataB64: "e2lkOiBHMX0="}); err != nil {
		t.Fatalf("Append G2: %v", err)
	}
	if err := w2.Sync(); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	if err := WriteAppliedSeq(root, 2); err != nil {
		t.Fatalf("WriteAppliedSeq 2: %v", err)
	}
	if err := w2.CompactInPlace(root); err != nil {
		t.Fatalf("CompactInPlace: %v", err)
	}
	if err := w2.ReopenAfterCompact(); err != nil {
		t.Fatalf("ReopenAfterCompact: %v", err)
	}
	if !strings.HasSuffix(w2.GetPath(), objectWALFileName) {
		t.Fatalf("unexpected WAL path: %s", w2.GetPath())
	}
}
