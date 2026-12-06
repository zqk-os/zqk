package chunking

import (
	"bytes"
	"strings"
	"testing"
)

func TestChunker_NilGuards(t *testing.T) {
	t.Parallel()

	if err := Chunker(strings.NewReader("abc"), 4, nil); err == nil {
		t.Fatal("expected error for nil output channel")
	}

	ch := make(chan Chunk, 1)
	if err := Chunker(nil, 4, ch); err == nil {
		t.Fatal("expected error for nil reader")
	}
	if _, ok := <-ch; ok {
		t.Fatal("expected output channel to be closed on nil reader error")
	}
}

func TestReassembler_NilAndSequenceBounds(t *testing.T) {
	t.Parallel()

	var nilR *Reassembler
	if nilR.IsComplete() {
		t.Fatal("expected nil Reassembler.IsComplete() == false")
	}
	if err := nilR.AddChunk(Chunk{SequenceID: 0, Hash: ComputeHash(nil)}); err == nil {
		t.Fatal("expected error for nil Reassembler.AddChunk")
	}

	noWriter := NewReassembler(nil)
	if err := noWriter.AddChunk(Chunk{SequenceID: 0, Hash: ComputeHash(nil)}); err == nil {
		t.Fatal("expected error for nil writer")
	}

	var buf bytes.Buffer
	r := NewReassembler(&buf)

	// Negative sequence ID must be rejected without leaking into r.chunks.
	neg := Chunk{SequenceID: -1, Data: []byte("bad"), Hash: ComputeHash([]byte("bad"))}
	if err := r.AddChunk(neg); err == nil {
		t.Fatal("expected error for negative SequenceID")
	}
	if len(r.chunks) != 0 {
		t.Fatalf("expected 0 buffered chunks after negative SequenceID, got %d", len(r.chunks))
	}

	// Write chunk 0 (non-last) and chunk 1 (last).
	c0 := Chunk{SequenceID: 0, Data: []byte("hello "), Hash: ComputeHash([]byte("hello "))}
	if err := r.AddChunk(c0); err != nil {
		t.Fatalf("AddChunk(0): %v", err)
	}
	// Duplicate already-written chunk 0 must be rejected without leaking into r.chunks.
	if err := r.AddChunk(c0); err == nil {
		t.Fatal("expected error for already-written SequenceID")
	}
	if len(r.chunks) != 0 {
		t.Fatalf("expected 0 buffered chunks after duplicate SequenceID, got %d", len(r.chunks))
	}

	c1 := Chunk{SequenceID: 1, IsLast: true, Data: []byte("world"), Hash: ComputeHash([]byte("world"))}
	if err := r.AddChunk(c1); err != nil {
		t.Fatalf("AddChunk(1): %v", err)
	}
	if !r.IsComplete() || buf.String() != "hello world" {
		t.Fatalf("unexpected state: complete=%v data=%q", r.IsComplete(), buf.String())
	}

	// Chunk beyond lastSeq must be rejected without leaking into r.chunks.
	c2 := Chunk{SequenceID: 2, Data: []byte("!"), Hash: ComputeHash([]byte("!"))}
	if err := r.AddChunk(c2); err == nil {
		t.Fatal("expected error for SequenceID > lastSeq")
	}
	if len(r.chunks) != 0 {
		t.Fatalf("expected 0 buffered chunks after post-last SequenceID, got %d", len(r.chunks))
	}
}
