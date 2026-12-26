package traversal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestReleaseCoveragePortableFrameRoundTrip(t *testing.T) {
	rows := 3
	elapsed := 12.5
	header := StreamFrame{
		Type: FrameTypeHeader,
		Header: &HeaderFrame{
			QueryHash:    QueryHash("MATCH (n) RETURN n"),
			Columns:      []string{"id", "kind"},
			Types:        InferColumnTypes([]string{"id", "kind"}),
			Plan:         &PhysicalPlan{TotalCost: 4, IndexSeekUsed: true},
			RowsReturned: &rows,
			ElapsedMs:    &elapsed,
			Operators:    []HeaderOperatorActual{{OpType: "scan", ID: "op-1", Rows: &rows}},
		},
	}
	portable, err := StreamFrameToPortable(header)
	if err != nil {
		t.Fatalf("header to portable: %v", err)
	}
	for _, key := range []string{"frame_type", "query_hash", "columns", "types", "physical_plan", "rows_returned", "elapsed_ms", "operators"} {
		if _, ok := portable[key]; !ok {
			t.Errorf("portable header missing %q: %v", key, portable)
		}
	}

	encoded, err := json.Marshal(portable)
	if err != nil {
		t.Fatal(err)
	}
	var decoded PortableFrame
	dec := json.NewDecoder(bytes.NewReader(encoded))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	restored, err := PortableFrameToStream(decoded)
	if err != nil {
		t.Fatalf("portable header to stream: %v", err)
	}
	if restored.Type != FrameTypeHeader || restored.Header == nil {
		t.Fatalf("restored header = %+v", restored)
	}
	if restored.Header.QueryHash != header.Header.QueryHash {
		t.Errorf("query hash = %q, want %q", restored.Header.QueryHash, header.Header.QueryHash)
	}
	if strings.Join(restored.Header.Columns, ",") != "id,kind" {
		t.Errorf("columns = %v", restored.Header.Columns)
	}
	if restored.Header.Types["id"] != "string" {
		t.Errorf("types = %v", restored.Header.Types)
	}
	if restored.Header.Plan == nil || restored.Header.Plan.TotalCost != 4 || !restored.Header.Plan.IndexSeekUsed {
		t.Errorf("physical plan = %+v", restored.Header.Plan)
	}
	if restored.Header.RowsReturned == nil || *restored.Header.RowsReturned != rows {
		t.Errorf("rows returned = %v", restored.Header.RowsReturned)
	}
	if restored.Header.ElapsedMs == nil || *restored.Header.ElapsedMs != elapsed {
		t.Errorf("elapsed = %v", restored.Header.ElapsedMs)
	}
	if len(restored.Header.Operators) != 1 || restored.Header.Operators[0].ID != "op-1" {
		t.Errorf("operators = %+v", restored.Header.Operators)
	}

	chunk := StreamFrame{Type: FrameTypeChunk, Chunk: &ChunkFrame{Sequence: 2, Records: []map[string]any{{"id": "BLI-1"}}}}
	portableChunk, err := StreamFrameToPortable(chunk)
	if err != nil {
		t.Fatalf("chunk to portable: %v", err)
	}
	backChunk, err := PortableFrameToStream(portableChunk)
	if err != nil {
		t.Fatalf("portable chunk to stream: %v", err)
	}
	if backChunk.Chunk == nil || backChunk.Chunk.Sequence != 2 || len(backChunk.Chunk.Records) != 1 || backChunk.Chunk.Records[0]["id"] != "BLI-1" {
		t.Fatalf("restored chunk = %+v", backChunk.Chunk)
	}

	trailer := StreamFrame{Type: FrameTypeTrailer, Trailer: &TrailerFrame{TotalRecords: 1, Checksum: "abc", EndToken: "END"}}
	portableTrailer, err := StreamFrameToPortable(trailer)
	if err != nil {
		t.Fatalf("trailer to portable: %v", err)
	}
	backTrailer, err := PortableFrameToStream(portableTrailer)
	if err != nil {
		t.Fatalf("portable trailer to stream: %v", err)
	}
	if backTrailer.Trailer == nil || backTrailer.Trailer.TotalRecords != 1 || backTrailer.Trailer.Checksum != "abc" || backTrailer.Trailer.EndToken != "END" {
		t.Fatalf("restored trailer = %+v", backTrailer.Trailer)
	}
}

func TestReleaseCoveragePortableFrameErrors(t *testing.T) {
	invalid := []StreamFrame{
		{Type: FrameTypeHeader},
		{Type: FrameTypeChunk},
		{Type: FrameTypeChunk, Chunk: &ChunkFrame{Sequence: 0}},
		{Type: FrameTypeTrailer},
		{Type: FrameTypeTrailer, Trailer: &TrailerFrame{}},
		{Type: FrameType("mystery")},
	}
	for _, frame := range invalid {
		if _, err := StreamFrameToPortable(frame); !errors.Is(err, ErrStreamInvalidFrame) {
			t.Errorf("StreamFrameToPortable(%+v) error = %v, want invalid frame", frame, err)
		}
	}

	for _, pf := range []PortableFrame{
		{},
		{"frame_type": "mystery"},
		{"frame_type": string(FrameTypeHeader), "physical_plan": "not-a-plan"},
		{"frame_type": string(FrameTypeHeader), "operators": "not-operators"},
	} {
		if _, err := PortableFrameToStream(pf); !errors.Is(err, ErrStreamInvalidFrame) {
			t.Errorf("PortableFrameToStream(%v) error = %v, want invalid frame", pf, err)
		}
	}

	if err := WritePortableFrame(nil, StreamFrame{}); err == nil {
		t.Fatal("nil writer should fail")
	}
	if err := StreamFramesToWriter(context.Background(), nil, make(chan StreamFrame)); err == nil {
		t.Fatal("nil stream writer should fail")
	}
	if err := StreamFramesToWriter(context.Background(), &bytes.Buffer{}, nil); !errors.Is(err, ErrStreamTruncated) {
		t.Fatalf("nil stream error = %v", err)
	}

	frames := make(chan StreamFrame, 2)
	frames <- StreamFrame{Type: FrameTypeChunk, Chunk: &ChunkFrame{Sequence: 1, Records: []map[string]any{{"id": "BLI-2"}}}}
	frames <- StreamFrame{Type: FrameTypeTrailer, Trailer: &TrailerFrame{TotalRecords: 1, EndToken: "END"}}
	close(frames)
	var out bytes.Buffer
	var nilCtx context.Context
	if err := StreamFramesToWriter(nilCtx, &out, frames); err != nil {
		t.Fatalf("write stream: %v", err)
	}
	if lines := strings.Count(strings.TrimSpace(out.String()), "\n") + 1; lines != 2 {
		t.Fatalf("wrote %d lines:\n%s", lines, out.String())
	}
	if !strings.Contains(out.String(), `"end_token":"END"`) {
		t.Fatalf("stream output missing trailer:\n%s", out.String())
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := StreamFramesToWriter(cancelled, &bytes.Buffer{}, make(chan StreamFrame)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled stream error = %v", err)
	}
}

func TestReleaseCoveragePortableConversions(t *testing.T) {
	if got := stringSliceFromAny([]string{"a", "b"}); strings.Join(got, ",") != "a,b" {
		t.Errorf("string slice = %v", got)
	}
	if got := stringSliceFromAny([]any{"a", 1, "b"}); strings.Join(got, ",") != "a,b" {
		t.Errorf("any slice = %v", got)
	}
	if got := stringSliceFromAny(3); got != nil {
		t.Errorf("unsupported slice = %v", got)
	}
	if got := stringMapFromAny(map[string]string{"id": "string"}); got["id"] != "string" {
		t.Errorf("string map = %v", got)
	}
	if got := stringMapFromAny(map[string]any{"id": "string", "n": 2}); got["id"] != "string" || len(got) != 1 {
		t.Errorf("any map = %v", got)
	}

	ints := map[string]int{}
	for name, value := range map[string]any{
		"int": 4, "int64": int64(5), "float64": 6.0, "number": json.Number("7"),
	} {
		ints[name] = intFromAny(value)
	}
	wantInts := map[string]int{"int": 4, "int64": 5, "float64": 6, "number": 7}
	for name, want := range wantInts {
		if ints[name] != want {
			t.Errorf("intFromAny %s = %d, want %d", name, ints[name], want)
		}
	}
	if intFromAny(json.Number("x")) != 0 || intFromAny("no") != 0 {
		t.Error("invalid integer values should convert to zero")
	}

	floats := []struct {
		value any
		want  float64
	}{
		{1.5, 1.5},
		{float32(2.5), 2.5},
		{3, 3},
		{int64(4), 4},
		{json.Number("5.5"), 5.5},
		{json.Number("bad"), 0},
		{"bad", 0},
	}
	for _, tc := range floats {
		if got := float64FromAny(tc.value); got != tc.want {
			t.Errorf("float64FromAny(%v) = %v, want %v", tc.value, got, tc.want)
		}
	}

	header := HeaderFromQueryResult("MATCH (n)", nil)
	if len(header.Columns) != 0 || !strings.HasPrefix(header.QueryHash, "sha256:") {
		t.Errorf("nil result header = %+v", header)
	}
}
