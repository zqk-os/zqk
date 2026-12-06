package cli

import (
	"encoding/json"
	"errors"
	"testing"

	"gopkg.in/yaml.v3"
)

type failingYAMLMarshaler struct{}

func (failingYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("boom \"quoted\"\ninjected: true")
}

func TestOutputBulkResultJSONFallbackProducesValidJSON(t *testing.T) {
	bad := map[string]any{"fn": func() {}}
	op := "bulk\"update\ninjected"

	out, err := OutputBulkResultJSON(bad, op, 3, 1, 2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("fallback JSON is invalid (%v): %s", err, string(out))
	}
	if decoded[bulkOutputKeyOperation] != op {
		t.Fatalf("expected operation %q, got %v", op, decoded[bulkOutputKeyOperation])
	}
	if _, ok := decoded["error"].(string); !ok {
		t.Fatalf("expected string error field in fallback JSON, got %#v", decoded["error"])
	}
}

func TestOutputBulkResultYAMLFallbackBlocksInjectionAndProducesValidYAML(t *testing.T) {
	bad := map[string]any{"bad": failingYAMLMarshaler{}}
	op := "bulk\ninjected_key: evil"

	out, err := OutputBulkResultYAML(bad, op, 4, 2, 2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var decoded map[string]any
	if err := yaml.Unmarshal(out, &decoded); err != nil {
		t.Fatalf("fallback YAML is invalid (%v): %s", err, string(out))
	}
	if _, injected := decoded["injected_key"]; injected {
		t.Fatalf("YAML key injection succeeded via operation field: %s", string(out))
	}
	if _, injected := decoded["injected"]; injected {
		t.Fatalf("YAML key injection succeeded via error message: %s", string(out))
	}
	if decoded[bulkOutputKeyOperation] != op {
		t.Fatalf("expected operation %q, got %v", op, decoded[bulkOutputKeyOperation])
	}
}

func TestPulseMeaningfulActivityWhileWaitingDoubleStopSafe(t *testing.T) {
	stop := pulseMeaningfulActivityWhileWaiting()
	stop()
	stop() // Must be idempotent and not panic on close of closed channel.
}

func TestParagraphBuilderNilReceiverSafety(t *testing.T) {
	var p *ParagraphBuilder
	if p.AddLine("x") != nil ||
		p.AddLinef("%s", "x") != nil ||
		p.AddLineWithIndent(2, "x") != nil ||
		p.AddLineWithIndentf(2, "%s", "x") != nil ||
		p.Add("x") != nil ||
		p.AddIf(true, "x") != nil ||
		p.BlankLine() != nil {
		t.Fatalf("expected nil from nil ParagraphBuilder fluent methods")
	}
	if got := p.Build(); got != emptyValue {
		t.Fatalf("expected empty string from nil ParagraphBuilder.Build(), got %q", got)
	}
}
