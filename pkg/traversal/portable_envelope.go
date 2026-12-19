package traversal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
)

// DefaultStreamChunkSize is the default number of records per chunk frame (B).
const DefaultStreamChunkSize = 50

// DefaultStreamBufferCapacity is the bounded channel capacity (C_cap) for backpressure.
const DefaultStreamBufferCapacity = 2

// QueryHash returns a portable sha256:<hex> digest of the query text.
func QueryHash(query string) string {
	sum := sha256.Sum256([]byte(query))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// InferColumnTypes builds a column->type map; unknown columns default to "string".
func InferColumnTypes(columns []string) map[string]string {
	types := make(map[string]string, len(columns))
	for _, col := range columns {
		types[col] = "string"
	}
	return types
}

// HeaderFromQueryResult builds a portable header frame for a QueryResult.
func HeaderFromQueryResult(query string, result *QueryResult) HeaderFrame {
	columns := []string{}
	if result != nil {
		columns = append([]string{}, result.Headers...)
	}
	return HeaderFrame{
		QueryHash: QueryHash(query),
		Columns:   columns,
		Types:     InferColumnTypes(columns),
	}
}

// PortableFrame is the SPEC-ZPARQL-RESULT-STREAMING wire shape (flat NDJSON object).
type PortableFrame map[string]any

// WritePortableFrame writes one SPEC-compliant NDJSON frame line.
func WritePortableFrame(w io.Writer, frame StreamFrame) error {
	if w == nil {
		return fmt.Errorf("nil writer")
	}
	payload, err := StreamFrameToPortable(frame)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	return enc.Encode(payload)
}

// StreamFrameToPortable flattens an internal StreamFrame into a portable envelope object.
func StreamFrameToPortable(frame StreamFrame) (PortableFrame, error) {
	switch frame.Type {
	case FrameTypeHeader:
		if frame.Header == nil {
			return nil, fmt.Errorf("%w: nil header frame", ErrStreamInvalidFrame)
		}
		pf := PortableFrame{
			"frame_type": string(FrameTypeHeader),
			"query_hash": frame.Header.QueryHash,
			"columns":    frame.Header.Columns,
			"types":      frame.Header.Types,
		}
		if frame.Header.Plan != nil {
			pf["physical_plan"] = frame.Header.Plan
		}
		if frame.Header.RowsReturned != nil {
			pf["rows_returned"] = *frame.Header.RowsReturned
		}
		if frame.Header.ElapsedMs != nil {
			pf["elapsed_ms"] = *frame.Header.ElapsedMs
		}
		if len(frame.Header.Operators) > 0 {
			pf["operators"] = frame.Header.Operators
		}
		return pf, nil
	case FrameTypeChunk:
		if frame.Chunk == nil {
			return nil, fmt.Errorf("%w: nil chunk frame", ErrStreamInvalidFrame)
		}
		if frame.Chunk.Sequence <= 0 {
			return nil, fmt.Errorf("%w: chunk sequence must be positive", ErrStreamInvalidFrame)
		}
		return PortableFrame{
			"frame_type": string(FrameTypeChunk),
			"sequence":   frame.Chunk.Sequence,
			"records":    frame.Chunk.Records,
		}, nil
	case FrameTypeTrailer:
		if frame.Trailer == nil {
			return nil, fmt.Errorf("%w: nil trailer frame", ErrStreamInvalidFrame)
		}
		if frame.Trailer.EndToken == "" {
			return nil, fmt.Errorf("%w: trailer end_token required", ErrStreamInvalidFrame)
		}
		return PortableFrame{
			"frame_type":    string(FrameTypeTrailer),
			"total_records": frame.Trailer.TotalRecords,
			"checksum":      frame.Trailer.Checksum,
			"end_token":     frame.Trailer.EndToken,
		}, nil
	default:
		return nil, fmt.Errorf("%w: unknown frame type %q", ErrStreamInvalidFrame, frame.Type)
	}
}

// PortableFrameToStream converts a portable wire object back into an internal StreamFrame.
func PortableFrameToStream(pf PortableFrame) (StreamFrame, error) {
	frameType, _ := pf["frame_type"].(string)
	switch FrameType(frameType) {
	case FrameTypeHeader:
		cols := stringSliceFromAny(pf["columns"])
		types := stringMapFromAny(pf["types"])
		qh, _ := pf["query_hash"].(string)
		hdr := &HeaderFrame{
			QueryHash: qh,
			Columns:   cols,
			Types:     types,
		}
		if rawPlan, ok := pf["physical_plan"]; ok && rawPlan != nil {
			b, err := json.Marshal(rawPlan)
			if err != nil {
				return StreamFrame{}, fmt.Errorf("%w: physical_plan marshal: %v", ErrStreamInvalidFrame, err)
			}
			var plan PhysicalPlan
			if err := json.Unmarshal(b, &plan); err != nil {
				return StreamFrame{}, fmt.Errorf("%w: physical_plan decode: %v", ErrStreamInvalidFrame, err)
			}
			hdr.Plan = &plan
		}
		if rawRows, ok := pf["rows_returned"]; ok && rawRows != nil {
			rows := intFromAny(rawRows)
			hdr.RowsReturned = &rows
		}
		if rawElapsed, ok := pf["elapsed_ms"]; ok && rawElapsed != nil {
			elapsed := float64FromAny(rawElapsed)
			hdr.ElapsedMs = &elapsed
		}
		if rawOps, ok := pf["operators"]; ok && rawOps != nil {
			b, err := json.Marshal(rawOps)
			if err != nil {
				return StreamFrame{}, fmt.Errorf("%w: operators marshal: %v", ErrStreamInvalidFrame, err)
			}
			var ops []HeaderOperatorActual
			if err := json.Unmarshal(b, &ops); err != nil {
				return StreamFrame{}, fmt.Errorf("%w: operators decode: %v", ErrStreamInvalidFrame, err)
			}
			hdr.Operators = ops
		}
		return StreamFrame{Type: FrameTypeHeader, Header: hdr}, nil
	case FrameTypeChunk:
		seq := intFromAny(pf["sequence"])
		records := recordsFromAny(pf["records"])
		return StreamFrame{
			Type: FrameTypeChunk,
			Chunk: &ChunkFrame{
				Sequence: seq,
				Records:  records,
			},
		}, nil
	case FrameTypeTrailer:
		total := intFromAny(pf["total_records"])
		checksum, _ := pf["checksum"].(string)
		endToken, _ := pf["end_token"].(string)
		return StreamFrame{
			Type: FrameTypeTrailer,
			Trailer: &TrailerFrame{
				TotalRecords: total,
				Checksum:     checksum,
				EndToken:     endToken,
			},
		}, nil
	case "":
		return StreamFrame{}, fmt.Errorf("%w: missing frame_type", ErrStreamInvalidFrame)
	default:
		return StreamFrame{}, fmt.Errorf("%w: unknown frame_type %q", ErrStreamInvalidFrame, frameType)
	}
}

// StreamFramesToWriter drains a StreamFrame channel and writes portable NDJSON envelopes.
// Bounded-channel backpressure from the producer is preserved: a slow writer stalls the drain.
func StreamFramesToWriter(ctx context.Context, w io.Writer, stream <-chan StreamFrame) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if w == nil {
		return fmt.Errorf("nil writer")
	}
	if stream == nil {
		return fmt.Errorf("%w: nil stream channel", ErrStreamTruncated)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case frame, ok := <-stream:
			if !ok {
				return nil
			}
			if err := WritePortableFrame(w, frame); err != nil {
				return err
			}
		}
	}
}

// StreamRecordsToWriter streams records as portable envelopes with bounded-buffer backpressure.
func StreamRecordsToWriter(
	ctx context.Context,
	w io.Writer,
	header HeaderFrame,
	records []map[string]any,
	chunkSize int,
	bufferCapacity int,
) error {
	if chunkSize <= 0 {
		chunkSize = DefaultStreamChunkSize
	}
	if bufferCapacity <= 0 {
		bufferCapacity = DefaultStreamBufferCapacity
	}
	producer := NewStreamProducer()
	stream := producer.Stream(ctx, header, records, chunkSize, bufferCapacity)
	return StreamFramesToWriter(ctx, w, stream)
}

func stringSliceFromAny(v any) []string {
	switch typed := v.(type) {
	case []string:
		return append([]string{}, typed...)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func stringMapFromAny(v any) map[string]string {
	out := make(map[string]string)
	switch typed := v.(type) {
	case map[string]string:
		for k, val := range typed {
			out[k] = val
		}
	case map[string]any:
		for k, val := range typed {
			if s, ok := val.(string); ok {
				out[k] = s
			}
		}
	}
	return out
}

func intFromAny(v any) int {
	switch typed := v.(type) {
	case int:
		return typed
	case int64:
		return int(typed)
	case float64:
		return int(typed)
	case json.Number:
		i, err := typed.Int64()
		if err != nil {
			return 0
		}
		return int(i)
	default:
		return 0
	}
}

func float64FromAny(v any) float64 {
	switch typed := v.(type) {
	case float64:
		return typed
	case float32:
		return float64(typed)
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case json.Number:
		f, err := typed.Float64()
		if err != nil {
			return 0
		}
		return f
	default:
		return 0
	}
}

func recordsFromAny(v any) []map[string]any {
	switch typed := v.(type) {
	case []map[string]any:
		return typed
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, item := range typed {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}
