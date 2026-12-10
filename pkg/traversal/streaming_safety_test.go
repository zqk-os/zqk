package traversal

import (
	"context"
	"errors"
	"testing"
)

func TestStreamConsumer_RejectsPostTrailerDuplicateHeaderHeaderlessAndNilStream(t *testing.T) {
	c := NewStreamConsumer()

	// Nil stream channel must fail closed instead of blocking forever.
	if _, err := c.Consume(context.Background(), nil); !errors.Is(err, ErrStreamTruncated) {
		t.Fatalf("expected ErrStreamTruncated for nil stream, got %v", err)
	}

	// Trailer before header must be rejected.
	chHeaderless := make(chan StreamFrame, 1)
	chHeaderless <- StreamFrame{
		Type: FrameTypeTrailer,
		Trailer: &TrailerFrame{
			TotalRecords: 0,
			Checksum:     ComputeChecksum(nil),
			EndToken:     EOSTokenFinalized,
		},
	}
	close(chHeaderless)
	if _, err := c.Consume(context.Background(), chHeaderless); !errors.Is(err, ErrStreamTruncated) {
		t.Fatalf("expected ErrStreamTruncated for trailer before header, got %v", err)
	}

	// Duplicate header frame must be rejected.
	chDupHeader := make(chan StreamFrame, 2)
	chDupHeader <- StreamFrame{Type: FrameTypeHeader, Header: &HeaderFrame{QueryHash: "h1"}}
	chDupHeader <- StreamFrame{Type: FrameTypeHeader, Header: &HeaderFrame{QueryHash: "h2"}}
	close(chDupHeader)
	if _, err := c.Consume(context.Background(), chDupHeader); !errors.Is(err, ErrStreamTruncated) {
		t.Fatalf("expected ErrStreamTruncated for duplicate header, got %v", err)
	}

	// Unverified chunk arriving after trailer must be rejected.
	rec1 := []map[string]any{{"id": "OBJ-1"}}
	chPostTrailer := make(chan StreamFrame, 4)
	chPostTrailer <- StreamFrame{Type: FrameTypeHeader, Header: &HeaderFrame{QueryHash: "h1"}}
	chPostTrailer <- StreamFrame{Type: FrameTypeChunk, Chunk: &ChunkFrame{Sequence: 1, Records: rec1}}
	chPostTrailer <- StreamFrame{
		Type: FrameTypeTrailer,
		Trailer: &TrailerFrame{
			TotalRecords: 1,
			Checksum:     ComputeChecksum(rec1),
			EndToken:     EOSTokenFinalized,
		},
	}
	chPostTrailer <- StreamFrame{Type: FrameTypeChunk, Chunk: &ChunkFrame{Sequence: 2, Records: []map[string]any{{"id": "INJECTED"}}}}
	close(chPostTrailer)
	if _, err := c.Consume(context.Background(), chPostTrailer); !errors.Is(err, ErrStreamTruncated) {
		t.Fatalf("expected ErrStreamTruncated for post-trailer chunk, got %v", err)
	}
}

func TestStreamProducerAndConsumer_NilContextSafe(t *testing.T) {
	p := NewStreamProducer()
	c := NewStreamConsumer()
	records := []map[string]any{{"id": "OBJ-1"}, {"id": "OBJ-2"}}
	stream := p.Stream(context.TODO(), HeaderFrame{QueryHash: "q1"}, records, 1, 2)
	res, err := c.Consume(context.TODO(), stream)
	if err != nil {
		t.Fatalf("Consume failed: %v", err)
	}
	if !res.Finalized || res.TotalRecords != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
}
