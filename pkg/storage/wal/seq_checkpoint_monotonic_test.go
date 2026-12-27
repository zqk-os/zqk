package wal

import (
	"testing"
)

const seqTestData = "e2lkOiBHMX0="

func seqTestBatch(ids ...string) []*WALRecord {
	recs := make([]*WALRecord, 0, len(ids))
	for _, id := range ids {
		recs = append(recs, &WALRecord{Op: "update", Kind: "requirement", ID: id, DataB64: seqTestData})
	}
	return recs
}

func replayedIDs(t *testing.T, root string, appliedSeq int64) []string {
	t.Helper()
	var ids []string
	if _, _, err := ReplayWALChunk(root, appliedSeq, 0, func(rec *WALRecord) error {
		ids = append(ids, rec.ID)
		return nil
	}); err != nil {
		t.Fatalf("ReplayWALChunk: %v", err)
	}
	return ids
}

// A compacted WAL restarts empty while the checkpoint keeps the last applied seq.
// New records must sort above that checkpoint, or replay and compaction treat them
// as already applied and the earliest ones are lost (GH #3548: first ID skipped).
func TestObjectWAL_NewRecordsSortAboveAppliedCheckpoint(t *testing.T) {
	cases := []struct {
		name       string
		checkpoint int64
		prior      []string
		batch      []string
		wantFirst  int64
	}{
		{name: "fresh kernel", checkpoint: 0, batch: []string{"REQ-A", "REQ-B"}, wantFirst: 1},
		{name: "compacted wal two ids", checkpoint: 1, batch: []string{"REQ-A", "REQ-B"}, wantFirst: 2},
		{name: "compacted wal three ids", checkpoint: 4, batch: []string{"REQ-A", "REQ-B", "REQ-C"}, wantFirst: 5},
		{name: "unapplied tail above checkpoint", checkpoint: 1, prior: []string{"REQ-P1", "REQ-P2", "REQ-P3"}, batch: []string{"REQ-A", "REQ-B"}, wantFirst: 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if len(tc.prior) > 0 {
				appendBatchAndClose(t, root, tc.prior)
			}
			if err := WriteAppliedSeq(root, tc.checkpoint); err != nil {
				t.Fatalf("WriteAppliedSeq: %v", err)
			}
			recs := seqTestBatch(tc.batch...)
			appendRecsAndClose(t, root, recs)

			if recs[0].Seq != tc.wantFirst {
				t.Fatalf("first new seq = %d, want %d (checkpoint %d)", recs[0].Seq, tc.wantFirst, tc.checkpoint)
			}
			if err := CompactWAL(root); err != nil {
				t.Fatalf("CompactWAL: %v", err)
			}
			assertAllReplayed(t, root, tc.checkpoint, tc.batch)
		})
	}
}

func TestObjectWAL_ReopenAfterCompactKeepsSeqAboveCheckpoint(t *testing.T) {
	root := t.TempDir()
	w, err := NewObjectWAL(root)
	if err != nil {
		t.Fatalf("NewObjectWAL: %v", err)
	}
	defer func() { _ = w.Close() }()
	if err := w.AppendBatchWithSync(seqTestBatch("REQ-OLD1", "REQ-OLD2", "REQ-OLD3")); err != nil {
		t.Fatalf("AppendBatchWithSync: %v", err)
	}
	if err := WriteAppliedSeq(root, 3); err != nil {
		t.Fatalf("WriteAppliedSeq: %v", err)
	}
	if err := w.CompactInPlace(root); err != nil {
		t.Fatalf("CompactInPlace: %v", err)
	}
	recs := seqTestBatch("REQ-A", "REQ-B")
	if err := w.AppendBatchWithSync(recs); err != nil {
		t.Fatalf("AppendBatchWithSync after compact: %v", err)
	}
	if recs[0].Seq != 4 {
		t.Fatalf("first seq after compact = %d, want 4", recs[0].Seq)
	}
	assertAllReplayed(t, root, 3, []string{"REQ-A", "REQ-B"})
}

func appendBatchAndClose(t *testing.T, root string, ids []string) {
	t.Helper()
	appendRecsAndClose(t, root, seqTestBatch(ids...))
}

func appendRecsAndClose(t *testing.T, root string, recs []*WALRecord) {
	t.Helper()
	w, err := NewObjectWAL(root)
	if err != nil {
		t.Fatalf("NewObjectWAL: %v", err)
	}
	if err := w.AppendBatchWithSync(recs); err != nil {
		t.Fatalf("AppendBatchWithSync: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func assertAllReplayed(t *testing.T, root string, checkpoint int64, want []string) {
	t.Helper()
	got := make(map[string]bool)
	for _, id := range replayedIDs(t, root, checkpoint) {
		got[id] = true
	}
	for _, id := range want {
		if !got[id] {
			t.Fatalf("record %s not replayed above checkpoint %d (replayed=%v)", id, checkpoint, got)
		}
	}
}
