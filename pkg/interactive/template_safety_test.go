package interactive

import (
	"math"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestTemplateGeneratorAndLoop_SafetyAndDeterminism(t *testing.T) {
	var nilGen *TemplateGenerator
	if nilGen.GetFieldRegistry() != nil {
		t.Fatal("expected nil registry from nil TemplateGenerator")
	}
	if nilGen.GetSchemaVersion("goal") != objects.DefaultSchemaVersion {
		t.Fatal("expected default schema version from nil TemplateGenerator")
	}
	if _, err := nilGen.GenerateTemplateWithTokens("goal"); err == nil {
		t.Fatal("expected error from nil TemplateGenerator.GenerateTemplateWithTokens")
	}

	if missing, invalid := ValidateFieldCompleteness(nil, map[string]any{"a": 1}); len(missing) != 0 || len(invalid) != 0 {
		t.Fatalf("expected empty results for nil TemplateWithTokens, got missing=%v invalid=%v", missing, invalid)
	}

	// NaN and Inf must be rejected for numeric fields.
	tpl := &TemplateWithTokens{
		FieldInfo: map[string]*FieldTokenInfo{
			"z_score": {Name: "z_score", Type: fieldTypeNumber},
			"a_score": {Name: "a_score", Type: fieldTypeNumber},
		},
	}
	_, invalid := ValidateFieldCompleteness(tpl, map[string]any{
		"z_score": math.NaN(),
		"a_score": math.Inf(1),
	})
	if len(invalid) != 2 {
		t.Fatalf("expected NaN and +Inf to be rejected, got invalid=%v", invalid)
	}

	// Multi-line description must not break out of YAML comment.
	var sb strings.Builder
	writeFieldWithToken(&sb, &objects.FieldInfo{
		Name:        "title",
		Type:        fieldTypeString,
		Required:    true,
		Description: "line1\ninjected_key: bad",
	}, nil)
	if strings.Contains(sb.String(), "\ninjected_key:") {
		t.Fatalf("expected newline in description to be sanitized, got:\n%s", sb.String())
	}

	// TemplateLoop nil guards and deterministic invalid field elicitation order.
	var nilLoop *TemplateLoop
	if _, err := nilLoop.ProcessLoop("goal", nil); err == nil {
		t.Fatal("expected error from nil TemplateLoop.ProcessLoop")
	}
	if got := nilLoop.GetFieldsToElicit(nil); len(got) != 0 {
		t.Fatalf("expected empty slice for nil LoopState, got %v", got)
	}

	loop := NewTemplateLoop(nil)
	elicit := loop.GetFieldsToElicit(&LoopState{
		Template:      tpl,
		InvalidFields: invalid,
	})
	if len(elicit) != 2 || elicit[0].Name != "a_score" || elicit[1].Name != "z_score" {
		t.Fatalf("expected deterministic sorted elicitation [a_score z_score], got %+v", elicit)
	}
}
