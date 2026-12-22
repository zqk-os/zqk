package observer

import (
	"math"
	"time"
)

// StreamEventCommon holds the canonical JSON wire fields shared between the
// StreamTee producer (StreamEvent) and InterpretStream consumer (StreamEventRecord).
type StreamEventCommon struct {
	Hook        string         `json:"hook,omitempty"`
	Vendor      string         `json:"vendor,omitempty"`
	ToolName    string         `json:"tool_name,omitempty"`
	Decision    string         `json:"decision,omitempty"`
	Reason      string         `json:"reason,omitempty"`
	CommandLine string         `json:"command_line,omitempty"`
	TargetPath  string         `json:"target_path,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

func cloneStreamEventCommon(c StreamEventCommon) StreamEventCommon {
	if c.Metadata == nil {
		return c
	}
	c.Metadata = cloneStreamMetadataMap(c.Metadata)
	return c
}

func cloneStreamMetadataMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneStreamMetadataValue(v)
	}
	return out
}

func cloneStreamMetadataValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return cloneStreamMetadataMap(typed)
	case []any:
		cp := make([]any, len(typed))
		for i := range typed {
			cp[i] = cloneStreamMetadataValue(typed[i])
		}
		return cp
	default:
		return v
	}
}

// ToRecord converts a producer StreamEvent into a normalized interpreter
// StreamEventRecord without loss of shared wire fields. Non-zero timestamps
// are formatted in UTC using time.RFC3339Nano, and sequence numbers above
// math.MaxInt64 saturate safely without integer overflow.
func (e StreamEvent) ToRecord() StreamEventRecord {
	rec := StreamEventRecord{
		Seq:               safeStreamSeqToInt64(e.Seq),
		StreamEventCommon: cloneStreamEventCommon(e.StreamEventCommon),
	}
	if !e.Timestamp.IsZero() {
		rec.Timestamp = e.Timestamp.UTC().Format(time.RFC3339Nano)
	}
	return normalizeStreamEventRecord(rec)
}

func safeStreamSeqToInt64(seq uint64) int64 {
	if seq > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(seq) //nolint:gosec // G115: value is explicitly bounded to <= math.MaxInt64
}
