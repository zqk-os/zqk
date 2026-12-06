package chunking

import (
	"bytes"
	"testing"
)

func TestChunker_NilGuards(t *testing.T) {
	if err := Chunker(bytes.NewReader([]byte("abc")), 4, nil); err == nil {
		t.Fatal("expected error for nil output channel")
	}
	ch := make(chan Chunk, 1)
	if err := Chunker(nil, 4, ch); err == nil {
		t.Fatal("expected error for nil reader")
	}
	if _, open := <-ch; open {
		t.Fatal("expected output channel to be closed on error")
	}
}

func TestReassembler_NilAndSequenceGuards(t *testing.T) {
	var nilR *Reassembler
	if nilR.IsComplete() {
		t.Fatal("nil reassembler must not be complete")
	}
	if err := nilR.AddChunk(Chunk{SequenceID: 0, Hash: ComputeHash(nil)}); err == nil {
		t.Fatal("expected error on nil reassembler")
	}

	noWriter := NewReassembler(nil)
	if err := noWriter.AddChunk(Chunk{SequenceID: 0, Hash: ComputeHash(nil)}); err == nil {
		t.Fatal("expected error on nil writer")
	}

	var buf bytes.Buffer
	r := NewReassembler(&buf)
	if err := r.AddChunk(Chunk{SequenceID: -1, Data: []byte("x"), Hash: ComputeHash([]byte("x"))}); err == nil {
		t.Fatal("expected error for negative sequence ID")
	}

	c0 := Chunk{SequenceID: 0, Data: []byte("hello"), Hash: ComputeHash([]byte("hello"))}
	if err := r.AddChunk(c0); err != nil {
		t.Fatalf("unexpected error on chunk 0: %v", err)
	}
	// Replay of already-written sequence ID must fail and not leak into r.chunks.
	if err := r.AddChunk(c0); err == nil {
		t.Fatal("expected error for replayed sequence ID")
	}
	if len(r.chunks) != 0 {
		t.Fatalf("expected 0 buffered chunks after replay rejection, got %d", len(r.chunks))
	}

	c1 := Chunk{SequenceID: 1, IsLast: true, Data: []byte("!"), Hash: ComputeHash([]byte("!"))}
	if err := r.AddChunk(c1); err != nil {
		t.Fatalf("unexpected error on chunk 1: %v", err)
	}
	if !r.IsComplete() {
		t.Fatal("expected reassembler to be complete")
	}
	// Chunk beyond lastSeq must fail.
	c2 := Chunk{SequenceID: 2, Data: []byte("extra"), Hash: ComputeHash([]byte("extra"))}
	if err := r.AddChunk(c2); err == nil {
		t.Fatal("expected error for chunk beyond lastSeq")
	}
}
