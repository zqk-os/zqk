package observability

import "testing"

func TestInMemoryRecorder_NilBuilderAndSnapshotIsolation(t *testing.T) {
	t.Parallel()

	rec := NewInMemoryRecorder(true)
	if err := rec.Record("op", nil); err == nil {
		t.Fatal("expected error for nil builder, got nil")
	}

	b := NewBuilder("snapshot_op").WithTags("t1").WithField("k", "v1")
	if err := rec.Record("snapshot_op", b); err != nil {
		t.Fatalf("Record failed: %v", err)
	}

	// Mutating the builder after Build/Record must not alter the recorded snapshot.
	b.WithTags("t2").WithField("k", "v2")

	records := rec.Records()
	if len(records) != 1 {
		t.Fatalf("expected 1 record, got %d", len(records))
	}
	if records[0].Fields["k"] != "v1" {
		t.Fatalf("recorded field mutated via builder alias: got %v, want v1", records[0].Fields["k"])
	}
	if len(records[0].Tags) != 1 || records[0].Tags[0] != "t1" {
		t.Fatalf("recorded tags mutated via builder alias: got %v, want [t1]", records[0].Tags)
	}

	rec.Clear()
	if len(rec.Records()) != 0 {
		t.Fatalf("expected 0 records after Clear, got %d", len(rec.Records()))
	}
}
