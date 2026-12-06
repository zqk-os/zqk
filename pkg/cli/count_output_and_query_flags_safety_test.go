package cli

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestOutputCountNilResultSafety(t *testing.T) {
	for _, format := range []string{OutputFormatJSON, OutputFormatYAML, OutputFormatTable} {
		out, err := OutputCount(nil, format, "goal", "")
		if err != nil || len(out) == 0 {
			t.Fatalf("OutputCount(nil, %q) = (%q, %v), want non-empty output", format, string(out), err)
		}
	}
}

func TestQueryFlagsNilSafety(t *testing.T) {
	AddQueryFlags(nil)
	AddCountFlags(nil)

	data := BuildListFilterData("goal", nil, 50)
	if data["kind"] != "goal" || data["limit"] != 0 {
		t.Fatalf("BuildListFilterData(nil flags) = %#v", data)
	}

	cmd := &cobra.Command{Use: "list"}
	AddQueryFlags(cmd)
	if err := cmd.Flags().Set("filter", "status=active"); err != nil {
		t.Fatalf("set filter: %v", err)
	}
	if _, err := ParseQueryFlags(cmd, nil, nil); err == nil {
		t.Fatalf("ParseQueryFlags with filter and nil parser should fail")
	}

	countCmd := &cobra.Command{Use: "count"}
	AddCountFlags(countCmd)
	if err := countCmd.Flags().Set("filter", "status=active"); err != nil {
		t.Fatalf("set filter: %v", err)
	}
	if _, _, err := ParseCountFlags(countCmd, nil, nil); err == nil {
		t.Fatalf("ParseCountFlags with filter and nil parser should fail")
	}
}
