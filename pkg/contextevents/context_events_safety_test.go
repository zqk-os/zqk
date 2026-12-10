package contextevents

import (
	"encoding/json"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestUnmarshalJSON_ResetsReusedRecordAndGuardsNil(t *testing.T) {
	var nilRec *Record
	if err := nilRec.UnmarshalJSON([]byte(`{}`)); err == nil {
		t.Fatalf("expected error when unmarshaling into nil *Record")
	}

	// Simulate decoding two JSONL lines into the same Record variable.
	line1, err := json.Marshal(Record{
		TsRFC3339:     "2026-01-01T00:00:00Z",
		SchemaVersion: SchemaVersionV1,
		EventType:     "first",
		JobID:         "SCH-1",
		Note:          "stale note",
		CriteriaRefs:  []string{"CRIT-1"},
		Payload:       map[string]any{"k": "v"},
	})
	if err != nil {
		t.Fatal(err)
	}
	line2, err := json.Marshal(Record{
		TsRFC3339:     "2026-01-01T00:00:01Z",
		SchemaVersion: SchemaVersionV1,
		EventType:     "second",
	})
	if err != nil {
		t.Fatal(err)
	}

	var rec Record
	if err := json.Unmarshal(line1, &rec); err != nil {
		t.Fatalf("unmarshal line1: %v", err)
	}
	if err := json.Unmarshal(line2, &rec); err != nil {
		t.Fatalf("unmarshal line2: %v", err)
	}
	if rec.EventType != "second" {
		t.Fatalf("expected second, got %q", rec.EventType)
	}
	if rec.JobID != "" || rec.Note != "" || len(rec.CriteriaRefs) != 0 || len(rec.Payload) != 0 {
		t.Fatalf("stale fields leaked across UnmarshalJSON reuse: %+v", rec)
	}

	// Failed payload unmarshal must not corrupt existing receiver state.
	badPayload := []byte(`{"` + objects.FieldKeyEventType + `":"bad","` + objects.FieldKeyPayload + `":"not-an-object"}`)
	if err := json.Unmarshal(badPayload, &rec); err == nil {
		t.Fatalf("expected error for non-object payload")
	}
	if rec.EventType != "second" {
		t.Fatalf("failed unmarshal mutated receiver: %+v", rec)
	}
}

func TestWhitespaceProjectRootAndNullMerge(t *testing.T) {
	if got := ContextEventsJSONLPath("   \t\n "); got != "" {
		t.Fatalf("expected empty path for whitespace projectRoot, got %q", got)
	}
	if err := Append("   ", &Record{EventType: "ignored"}); err != nil {
		t.Fatalf("expected nil error for whitespace projectRoot, got %v", err)
	}
	got, err := MergePayloadJSON(nil, []byte("null"))
	if err != nil {
		t.Fatalf("MergePayloadJSON(nil, null) error: %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil map for null JSON merge into nil dst, got %#v", got)
	}
}
