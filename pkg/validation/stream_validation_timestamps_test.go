package validation

import (
	"encoding/json"
	"testing"
)

func TestDecodeStreamValidationTimestamps(t *testing.T) {
	raw := []byte(`{"id":"AGI-1","kind":"agent_instruction","created_at":1797654001,"updated_at":1797654001,"status":"proposed"}`)
	var record map[string]any
	if err := json.Unmarshal(decodeStreamValidationTimestamps(raw), &record); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if record["created_at"] != "2026-12-19T04:20:01Z" {
		t.Errorf("created_at = %v, want RFC3339 string", record["created_at"])
	}
	if record["updated_at"] != "2026-12-19T04:20:01Z" {
		t.Errorf("updated_at = %v, want RFC3339 string", record["updated_at"])
	}
	if record["status"] != "proposed" {
		t.Errorf("status = %v, want proposed", record["status"])
	}
}
