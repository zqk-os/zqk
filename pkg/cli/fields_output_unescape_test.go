package cli

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestFormatKindFieldsSegregatedTableUnescapesDescriptions(t *testing.T) {
	fields := &objects.KindFields{
		Kind: "backlog_item",
		SpecializedFields: []objects.FieldInfo{
			{Name: "actual_effort", Type: "string", Description: `Actual effort expended (e.g., \\\"5.2 days\\\").`},
		},
	}
	out := string(FormatKindFieldsSegregatedTable(fields))
	if !strings.Contains(out, `Actual effort expended (e.g., "5.2 days").`) {
		t.Fatalf("description still escaped:\n%s", out)
	}
	data := KindFieldsSegregatedData(fields)
	rows := data["specialized_fields"].([]map[string]any)
	if got := rows[0][objects.FieldKeyDescription]; got != `Actual effort expended (e.g., "5.2 days").` {
		t.Fatalf("structured description = %v", got)
	}
}
