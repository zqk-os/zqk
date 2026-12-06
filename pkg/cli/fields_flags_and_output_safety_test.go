package cli

import (
	"testing"
)

func TestFieldsFlagsAndOutputNilSafety(t *testing.T) {
	AddFieldsFlags(nil, true)
	if _, err := ParseFieldsFlags(nil); err == nil {
		t.Fatalf("ParseFieldsFlags(nil) should return error")
	}

	if got := FormatKindFieldsSegregatedTable(nil); got != nil {
		t.Fatalf("FormatKindFieldsSegregatedTable(nil) = %q, want nil", string(got))
	}
	if got := KindFieldsSegregatedData(nil); len(got) != 0 {
		t.Fatalf("KindFieldsSegregatedData(nil) = %#v, want empty", got)
	}
	if data, err := FormatKindFieldsSegregatedJSON(nil); err != nil || string(data) != "{}" {
		t.Fatalf("FormatKindFieldsSegregatedJSON(nil) = (%q, %v), want ({}, nil)", string(data), err)
	}
	if data, err := FormatKindFieldsSegregatedYAML(nil); err != nil || len(data) == 0 {
		t.Fatalf("FormatKindFieldsSegregatedYAML(nil) = (%q, %v), want non-empty YAML", string(data), err)
	}
}
