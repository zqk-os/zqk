package validation

import (
	"testing"
)

func TestReleaseCoverageInferKindFast(t *testing.T) {
	var nilValidator *IDValidator
	if got := nilValidator.InferKindFast("BLI-1"); got != "" {
		t.Fatalf("nil validator inferred %q", got)
	}

	v := NewIDValidatorWithConfigs(t.TempDir(), &IDPrefixesConfig{
		KindToPrefixes: map[string][]string{
			"backlog_item": {"BLI-"},
			"goal":         {"GOAL-"},
			"requirement":  {"REQ-", "REQUIREMENT-"},
		},
	}, nil)
	if got := v.InferKindFast(""); got != "" {
		t.Fatalf("empty id inferred %q", got)
	}

	cases := map[string]string{
		"BLI-123":       "backlog_item",
		"bli-123":       "backlog_item",
		"GOAL-9":        "goal",
		"REQUIREMENT-4": "requirement",
		"UNKNOWN-1":     "",
	}
	for id, want := range cases {
		if got := v.InferKindFast(id); got != want {
			t.Errorf("InferKindFast(%q) = %q, want %q", id, got, want)
		}
	}

	if got := v.InferKindFast("zqk:kernel:goal:GOAL-123"); got != "goal" {
		t.Errorf("namespaced goal inferred %q, want goal", got)
	}
}
