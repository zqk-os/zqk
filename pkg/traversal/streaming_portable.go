package traversal

import (
	"encoding/json"
	"fmt"

	"github.com/zqk-os/zqk/pkg/strutil"
)

// portableFrameWire is the SPEC-ZPARQL-RESULT-STREAMING on-the-wire envelope shape
// using a flat "frame_type" discriminator (distinct from the in-process StreamFrame union).
type portableFrameWire struct {
	FrameType    FrameType              `json:"frame_type"`
	QueryHash    string                 `json:"query_hash,omitempty"`
	Columns      []string               `json:"columns,omitempty"`
	Types        map[string]string      `json:"types,omitempty"`
	PhysicalPlan *PhysicalPlan          `json:"physical_plan,omitempty"`
	RowsReturned *int                   `json:"rows_returned,omitempty"`
	ElapsedMs    *float64               `json:"elapsed_ms,omitempty"`
	Operators    []HeaderOperatorActual `json:"operators,omitempty"`
	Sequence     int                    `json:"sequence,omitempty"`
	Records      []map[string]any       `json:"records,omitempty"`
	TotalRecords int                    `json:"total_records,omitempty"`
	Checksum     string                 `json:"checksum,omitempty"`
	EndToken     string                 `json:"end_token,omitempty"`
}

// EncodePortableFrame serializes a StreamFrame into the portable SPEC wire format.
func EncodePortableFrame(frame StreamFrame) ([]byte, error) {
	wire, err := streamFrameToPortable(frame)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		return nil, fmt.Errorf("%w: encode failed: %v", ErrStreamInvalidFrame, err)
	}
	return raw, nil
}

// DecodePortableFrame parses and validates a portable SPEC wire frame into a StreamFrame.
// Invalid JSON, missing/unknown frame_type, and structurally illegal payloads fail closed
// with ErrStreamInvalidFrame.
func DecodePortableFrame(raw []byte) (StreamFrame, error) {
	if len(raw) == 0 {
		return StreamFrame{}, fmt.Errorf("%w: empty payload", ErrStreamInvalidFrame)
	}

	var wire portableFrameWire
	if err := json.Unmarshal(raw, &wire); err != nil {
		return StreamFrame{}, fmt.Errorf("%w: malformed JSON: %v", ErrStreamInvalidFrame, err)
	}
	return portableToStreamFrame(wire)
}

func streamFrameToPortable(frame StreamFrame) (portableFrameWire, error) {
	switch frame.Type {
	case FrameTypeHeader:
		if frame.Header == nil {
			return portableFrameWire{}, fmt.Errorf("%w: nil header payload", ErrStreamInvalidFrame)
		}
		return portableFrameWire{
			FrameType:    FrameTypeHeader,
			QueryHash:    frame.Header.QueryHash,
			Columns:      frame.Header.Columns,
			Types:        frame.Header.Types,
			PhysicalPlan: frame.Header.Plan,
			RowsReturned: frame.Header.RowsReturned,
			ElapsedMs:    frame.Header.ElapsedMs,
			Operators:    frame.Header.Operators,
		}, nil
	case FrameTypeChunk:
		if frame.Chunk == nil {
			return portableFrameWire{}, fmt.Errorf("%w: nil chunk payload", ErrStreamInvalidFrame)
		}
		if frame.Chunk.Sequence <= 0 {
			return portableFrameWire{}, fmt.Errorf("%w: chunk sequence must be positive", ErrStreamInvalidFrame)
		}
		return portableFrameWire{
			FrameType: FrameTypeChunk,
			Sequence:  frame.Chunk.Sequence,
			Records:   frame.Chunk.Records,
		}, nil
	case FrameTypeTrailer:
		if frame.Trailer == nil {
			return portableFrameWire{}, fmt.Errorf("%w: nil trailer payload", ErrStreamInvalidFrame)
		}
		if err := strutil.ErrorOnBlank(frame.Trailer.EndToken, "%w: trailer end_token required", ErrStreamInvalidFrame); err != nil {
			return portableFrameWire{}, err
		}
		return portableFrameWire{
			FrameType:    FrameTypeTrailer,
			TotalRecords: frame.Trailer.TotalRecords,
			Checksum:     frame.Trailer.Checksum,
			EndToken:     frame.Trailer.EndToken,
		}, nil
	default:
		return portableFrameWire{}, fmt.Errorf("%w: unknown frame type %q", ErrStreamInvalidFrame, frame.Type)
	}
}

func portableToStreamFrame(wire portableFrameWire) (StreamFrame, error) {
	switch wire.FrameType {
	case FrameTypeHeader:
		return StreamFrame{
			Type: FrameTypeHeader,
			Header: &HeaderFrame{
				QueryHash:    wire.QueryHash,
				Columns:      wire.Columns,
				Types:        wire.Types,
				Plan:         wire.PhysicalPlan,
				RowsReturned: wire.RowsReturned,
				ElapsedMs:    wire.ElapsedMs,
				Operators:    wire.Operators,
			},
		}, nil
	case FrameTypeChunk:
		if wire.Sequence <= 0 {
			return StreamFrame{}, fmt.Errorf("%w: chunk sequence must be positive", ErrStreamInvalidFrame)
		}
		records := wire.Records
		if records == nil {
			records = []map[string]any{}
		}
		return StreamFrame{
			Type: FrameTypeChunk,
			Chunk: &ChunkFrame{
				Sequence: wire.Sequence,
				Records:  records,
			},
		}, nil
	case FrameTypeTrailer:
		if err := strutil.ErrorOnBlank(wire.EndToken, "%w: trailer end_token required", ErrStreamInvalidFrame); err != nil {
			return StreamFrame{}, err
		}
		return StreamFrame{
			Type: FrameTypeTrailer,
			Trailer: &TrailerFrame{
				TotalRecords: wire.TotalRecords,
				Checksum:     wire.Checksum,
				EndToken:     wire.EndToken,
			},
		}, nil
	case "":
		return StreamFrame{}, fmt.Errorf("%w: missing frame_type", ErrStreamInvalidFrame)
	default:
		return StreamFrame{}, fmt.Errorf("%w: unknown frame_type %q", ErrStreamInvalidFrame, wire.FrameType)
	}
}
