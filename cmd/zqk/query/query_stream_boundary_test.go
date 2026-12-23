package query

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/traversal"
)

// Boundary & error-recovery coverage for ZPARQL portable result streaming
// (CRIT-1797588592340234000-c6ddda9d / TST-1797588592340233001-40b49725).
// Tests live under cmd/zqk/query per the bound test suite path.

func TestQueryStream_TruncatedWithoutEOSFailsClosed(t *testing.T) {
	t.Parallel()

	frames := make(chan traversal.StreamFrame, 2)
	frames <- traversal.StreamFrame{
		Type:   traversal.FrameTypeHeader,
		Header: &traversal.HeaderFrame{QueryHash: "sha256:q", Columns: []string{"id"}},
	}
	frames <- traversal.StreamFrame{
		Type: traversal.FrameTypeChunk,
		Chunk: &traversal.ChunkFrame{
			Sequence: 1,
			Records:  []map[string]any{{"id": "OBJ-1"}},
		},
	}
	close(frames) // no EOS_FINALIZED trailer

	_, err := ConsumeZPARQLResultStream(context.Background(), frames)
	require.Error(t, err)
	require.True(t, errors.Is(err, traversal.ErrStreamTruncated))
	require.Contains(t, err.Error(), "ERR_ZPARQL_STREAM_TRUNCATED")
}

func TestQueryStream_InvalidPortableFramesRejected(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  []byte
	}{
		{name: "empty", raw: nil},
		{name: "malformed", raw: []byte(`{"frame_type":`)},
		{name: "missing_type", raw: []byte(`{"columns":["id"]}`)},
		{name: "unknown_type", raw: []byte(`{"frame_type":"footer"}`)},
		{name: "bad_sequence", raw: []byte(`{"frame_type":"chunk","sequence":-1,"records":[]}`)},
		{name: "trailer_no_token", raw: []byte(`{"frame_type":"trailer","total_records":0,"checksum":"x"}`)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodePortableStreamFrame(tc.raw)
			require.Error(t, err)
			require.True(t, errors.Is(err, traversal.ErrStreamInvalidFrame),
				"expected ErrStreamInvalidFrame, got %v", err)
		})
	}
}

func TestQueryStream_ConsumerLagBackpressureThenRecover(t *testing.T) {
	t.Parallel()

	const (
		n         = 30
		chunkSize = 1
		bufferCap = 2
	)
	records := make([]map[string]any, n)
	for i := 0; i < n; i++ {
		records[i] = map[string]any{"id": fmt.Sprintf("Q-%02d", i+1)}
	}
	header := traversal.HeaderFrame{
		QueryHash: "sha256:query-lag",
		Columns:   []string{"id"},
		Types:     map[string]string{"id": "string"},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	stream := traversal.NewStreamProducer().Stream(ctx, header, records, chunkSize, bufferCap)

	// Intentionally lag: take only the header, then pause.
	select {
	case frame := <-stream:
		require.Equal(t, traversal.FrameTypeHeader, frame.Type)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Wait deterministically for producer backpressure to saturate the bounded buffer.
	testkit.Eventually(t, 2*time.Second, time.Millisecond, func() bool {
		return len(stream) == bufferCap
	})

	// Buffer must remain bounded while we lag.
	require.LessOrEqual(t, len(stream), bufferCap)

	// Recover: reassemble a valid stream for the query-layer consumer.
	merged := make(chan traversal.StreamFrame, bufferCap)
	goroutinelabels.NewGoroutine("query_stream_lag_resume", "resume query stream after lag").StartSimple(func() {
		defer close(merged)
		merged <- traversal.StreamFrame{Type: traversal.FrameTypeHeader, Header: &header}
		for frame := range stream {
			select {
			case <-ctx.Done():
				return
			case merged <- frame:
			}
		}
	})

	result, err := ConsumeZPARQLResultStream(ctx, merged)
	require.NoError(t, err)
	require.True(t, result.Finalized)
	require.Equal(t, n, result.TotalRecords)
	require.Equal(t, traversal.ComputeChecksum(records), result.Checksum)
}

func TestQueryStream_HappyPortableWireThenConsume(t *testing.T) {
	t.Parallel()

	records := []map[string]any{{"id": "A"}, {"id": "B"}}
	frames := []traversal.StreamFrame{
		{
			Type: traversal.FrameTypeHeader,
			Header: &traversal.HeaderFrame{
				QueryHash: "sha256:ok",
				Columns:   []string{"id"},
				Types:     map[string]string{"id": "string"},
			},
		},
		{
			Type:  traversal.FrameTypeChunk,
			Chunk: &traversal.ChunkFrame{Sequence: 1, Records: records},
		},
		{
			Type: traversal.FrameTypeTrailer,
			Trailer: &traversal.TrailerFrame{
				TotalRecords: len(records),
				Checksum:     traversal.ComputeChecksum(records),
				EndToken:     traversal.EOSTokenFinalized,
			},
		},
	}

	ch := make(chan traversal.StreamFrame, len(frames))
	for _, f := range frames {
		raw, err := EncodePortableStreamFrame(f)
		require.NoError(t, err)
		decoded, err := DecodePortableStreamFrame(raw)
		require.NoError(t, err)
		ch <- decoded
	}
	close(ch)

	result, err := ConsumeZPARQLResultStream(context.Background(), ch)
	require.NoError(t, err)
	require.True(t, result.Finalized)
	require.Equal(t, 2, result.TotalRecords)
}
