package traversal_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Satisfies CRIT-1797588592340234000-c6ddda9d: portable wire frames fail closed on
// truncated streams, invalid frames, and checksum/sequence integrity violations.
func TestZPARQL_PortableWireFrame_BoundaryValidation(t *testing.T) {
	t.Parallel()

	t.Run("decode valid header/chunk/trailer round-trip", func(t *testing.T) {
		header := traversal.StreamFrame{
			Type: traversal.FrameTypeHeader,
			Header: &traversal.HeaderFrame{
				QueryHash: "sha256:abc",
				Columns:   []string{"id", "title"},
				Types:     map[string]string{"id": "string", "title": "string"},
			},
		}
		raw, err := traversal.EncodePortableFrame(header)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"frame_type":"header"`)

		decoded, err := traversal.DecodePortableFrame(raw)
		require.NoError(t, err)
		require.Equal(t, traversal.FrameTypeHeader, decoded.Type)
		require.NotNil(t, decoded.Header)
		require.Equal(t, "sha256:abc", decoded.Header.QueryHash)
		require.Equal(t, []string{"id", "title"}, decoded.Header.Columns)

		chunk := traversal.StreamFrame{
			Type: traversal.FrameTypeChunk,
			Chunk: &traversal.ChunkFrame{
				Sequence: 1,
				Records:  []map[string]any{{"id": "BLI-1", "title": "t"}},
			},
		}
		chunkRaw, err := traversal.EncodePortableFrame(chunk)
		require.NoError(t, err)
		require.Contains(t, string(chunkRaw), `"frame_type":"chunk"`)
		decodedChunk, err := traversal.DecodePortableFrame(chunkRaw)
		require.NoError(t, err)
		require.Equal(t, 1, decodedChunk.Chunk.Sequence)

		recs := []map[string]any{{"id": "BLI-1"}}
		trailer := traversal.StreamFrame{
			Type: traversal.FrameTypeTrailer,
			Trailer: &traversal.TrailerFrame{
				TotalRecords: 1,
				Checksum:     traversal.ComputeChecksum(recs),
				EndToken:     traversal.EOSTokenFinalized,
			},
		}
		trailerRaw, err := traversal.EncodePortableFrame(trailer)
		require.NoError(t, err)
		require.Contains(t, string(trailerRaw), `"end_token":"EOS_FINALIZED"`)
		decodedTrailer, err := traversal.DecodePortableFrame(trailerRaw)
		require.NoError(t, err)
		require.Equal(t, traversal.EOSTokenFinalized, decodedTrailer.Trailer.EndToken)
	})

	t.Run("reject malformed JSON", func(t *testing.T) {
		_, err := traversal.DecodePortableFrame([]byte(`{not-json`))
		require.Error(t, err)
		require.True(t, errors.Is(err, traversal.ErrStreamInvalidFrame))
	})

	t.Run("reject missing frame_type", func(t *testing.T) {
		_, err := traversal.DecodePortableFrame([]byte(`{"query_hash":"sha256:x","columns":["id"]}`))
		require.Error(t, err)
		require.True(t, errors.Is(err, traversal.ErrStreamInvalidFrame))
	})

	t.Run("reject unknown frame_type", func(t *testing.T) {
		_, err := traversal.DecodePortableFrame([]byte(`{"frame_type":"meta","query_hash":"x"}`))
		require.Error(t, err)
		require.True(t, errors.Is(err, traversal.ErrStreamInvalidFrame))
	})

	t.Run("reject chunk with non-positive sequence", func(t *testing.T) {
		_, err := traversal.DecodePortableFrame([]byte(`{"frame_type":"chunk","sequence":0,"records":[{"id":"R1"}]}`))
		require.Error(t, err)
		require.True(t, errors.Is(err, traversal.ErrStreamInvalidFrame))
	})

	t.Run("reject trailer missing EOS end_token", func(t *testing.T) {
		_, err := traversal.DecodePortableFrame([]byte(`{"frame_type":"trailer","total_records":0,"checksum":"deadbeef"}`))
		require.Error(t, err)
		require.True(t, errors.Is(err, traversal.ErrStreamInvalidFrame))
	})

	t.Run("reject empty payload", func(t *testing.T) {
		_, err := traversal.DecodePortableFrame(nil)
		require.Error(t, err)
		require.True(t, errors.Is(err, traversal.ErrStreamInvalidFrame))
	})
}

func TestZPARQL_StreamConsumer_InvalidFramesFailClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	consumer := traversal.NewStreamConsumer()

	t.Run("unknown frame type wraps ErrStreamTruncated", func(t *testing.T) {
		ch := make(chan traversal.StreamFrame, 1)
		ch <- traversal.StreamFrame{Type: traversal.FrameType("bogus")}
		close(ch)
		_, err := consumer.Consume(ctx, ch)
		require.Error(t, err)
		require.True(t, errors.Is(err, traversal.ErrStreamTruncated),
			"unknown frames must fail closed as ERR_ZPARQL_STREAM_TRUNCATED, got %v", err)
	})

	t.Run("empty end_token is truncated", func(t *testing.T) {
		ch := make(chan traversal.StreamFrame, 2)
		ch <- traversal.StreamFrame{Type: traversal.FrameTypeHeader, Header: &traversal.HeaderFrame{Columns: []string{"id"}}}
		ch <- traversal.StreamFrame{
			Type: traversal.FrameTypeTrailer,
			Trailer: &traversal.TrailerFrame{
				TotalRecords: 0,
				Checksum:     traversal.ComputeChecksum(nil),
				EndToken:     "",
			},
		}
		close(ch)
		_, err := consumer.Consume(ctx, ch)
		require.Error(t, err)
		require.True(t, errors.Is(err, traversal.ErrStreamTruncated))
	})

	t.Run("checksum mismatch with matching count", func(t *testing.T) {
		rec := []map[string]any{{"id": "REC-1"}}
		ch := make(chan traversal.StreamFrame, 3)
		ch <- traversal.StreamFrame{Type: traversal.FrameTypeHeader, Header: &traversal.HeaderFrame{Columns: []string{"id"}}}
		ch <- traversal.StreamFrame{Type: traversal.FrameTypeChunk, Chunk: &traversal.ChunkFrame{Sequence: 1, Records: rec}}
		ch <- traversal.StreamFrame{
			Type: traversal.FrameTypeTrailer,
			Trailer: &traversal.TrailerFrame{
				TotalRecords: 1,
				Checksum:     "0000000000000000000000000000000000000000000000000000000000000000",
				EndToken:     traversal.EOSTokenFinalized,
			},
		}
		close(ch)
		_, err := consumer.Consume(ctx, ch)
		require.Error(t, err)
		require.True(t, errors.Is(err, traversal.ErrStreamChecksumMismatch))
	})

	t.Run("mid-stream sequence gap", func(t *testing.T) {
		ch := make(chan traversal.StreamFrame, 3)
		ch <- traversal.StreamFrame{Type: traversal.FrameTypeHeader, Header: &traversal.HeaderFrame{Columns: []string{"id"}}}
		ch <- traversal.StreamFrame{
			Type:  traversal.FrameTypeChunk,
			Chunk: &traversal.ChunkFrame{Sequence: 1, Records: []map[string]any{{"id": "A"}}},
		}
		ch <- traversal.StreamFrame{
			Type:  traversal.FrameTypeChunk,
			Chunk: &traversal.ChunkFrame{Sequence: 3, Records: []map[string]any{{"id": "C"}}},
		}
		close(ch)
		_, err := consumer.Consume(ctx, ch)
		require.Error(t, err)
		require.True(t, errors.Is(err, traversal.ErrStreamSequenceGap))
	})

	t.Run("premature close after header only is truncated", func(t *testing.T) {
		ch := make(chan traversal.StreamFrame, 1)
		ch <- traversal.StreamFrame{Type: traversal.FrameTypeHeader, Header: &traversal.HeaderFrame{Columns: []string{"id"}}}
		close(ch)
		_, err := consumer.Consume(ctx, ch)
		require.Error(t, err)
		require.True(t, errors.Is(err, traversal.ErrStreamTruncated))
		require.Contains(t, err.Error(), "ERR_ZPARQL_STREAM_TRUNCATED")
	})
}

// Satisfies SPEC §3.2: when the consumer lags, the bounded buffer fills and the
// producer send blocks (backpressure) instead of unbounded buffering.
func TestZPARQL_ConsumerLag_BackpressureBlocksProducer(t *testing.T) {
	t.Parallel()

	const (
		totalRecords = 20
		chunkSize    = 1
		bufferCap    = 1
	)

	records := make([]map[string]any, totalRecords)
	for i := 0; i < totalRecords; i++ {
		records[i] = map[string]any{"id": fmt.Sprintf("LAG-%02d", i+1)}
	}
	header := traversal.HeaderFrame{
		QueryHash: "sha256:lag",
		Columns:   []string{"id"},
		Types:     map[string]string{"id": "string"},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	producer := traversal.NewStreamProducer()
	stream := producer.Stream(ctx, header, records, chunkSize, bufferCap)

	// Drain only the header so the producer can attempt to fill the buffer with chunks.
	select {
	case frame := <-stream:
		require.Equal(t, traversal.FrameTypeHeader, frame.Type)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for header frame")
	}

	// Under lag, channel occupancy must stay within C_cap and the stream must remain open
	// (producer blocked on send rather than finishing the full result set).
	deadline := time.Now().Add(200 * time.Millisecond)
	sawBuffered := false
	for time.Now().Before(deadline) {
		n := len(stream)
		require.LessOrEqual(t, n, bufferCap, "bounded buffer must not exceed C_cap under consumer lag")
		if n > 0 {
			sawBuffered = true
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	require.True(t, sawBuffered, "producer should park at least one chunk in the bounded buffer")

	pending := make([]traversal.StreamFrame, 0, bufferCap+1)
	select {
	case frame, ok := <-stream:
		require.True(t, ok, "producer must not close the stream while the consumer still lags")
		pending = append(pending, frame)
	default:
		t.Fatal("expected a buffered chunk while producer is backpressured")
	}
	time.Sleep(30 * time.Millisecond)
	require.LessOrEqual(t, len(stream), bufferCap, "occupancy must remain capped after partial drain")

	// Resume consumption: prepend the already-read header and drain the remainder.
	merge := make(chan traversal.StreamFrame, bufferCap)
	goroutinelabels.NewGoroutine("zparql_lag_resume", "resume lagged stream consumer").StartSimple(func() {
		defer close(merge)
		merge <- traversal.StreamFrame{Type: traversal.FrameTypeHeader, Header: &header}
		for _, frame := range pending {
			merge <- frame
		}
		for frame := range stream {
			select {
			case <-ctx.Done():
				return
			case merge <- frame:
			}
		}
	})

	result, err := traversal.NewStreamConsumer().Consume(ctx, merge)
	require.NoError(t, err)
	require.True(t, result.Finalized)
	require.Equal(t, totalRecords, result.TotalRecords)
}
