package cli

import (
	"slices"
	"strings"
	"testing"
)

func TestCommandSpecBuilder_BuildArgsAllBranches(t *testing.T) {
	b := &CommandSpecBuilder{}

	validCases := []struct {
		name string
		spec ArgsSpec
	}{
		{name: "exact", spec: ArgsSpec{Type: "exact", Count: intPtr(2)}},
		{name: "minimum", spec: ArgsSpec{Type: "minimum", Min: intPtr(1)}},
		{name: "maximum", spec: ArgsSpec{Type: "maximum", Max: intPtr(3)}},
		{name: "range", spec: ArgsSpec{Type: "range", Min: intPtr(1), Max: intPtr(3)}},
		{name: "no_args", spec: ArgsSpec{Type: "no_args"}},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			fn, err := b.buildArgs(&tc.spec)
			if err != nil {
				t.Fatalf("buildArgs(%+v) unexpected error: %v", tc.spec, err)
			}
			if fn == nil {
				t.Fatalf("expected non-nil PositionalArgs")
			}
		})
	}

	errorCases := []struct {
		name string
		spec ArgsSpec
	}{
		{name: "exact missing count", spec: ArgsSpec{Type: "exact"}},
		{name: "minimum missing min", spec: ArgsSpec{Type: "minimum"}},
		{name: "maximum missing max", spec: ArgsSpec{Type: "maximum"}},
		{name: "range missing max", spec: ArgsSpec{Type: "range", Min: intPtr(1)}},
		{name: "range missing min", spec: ArgsSpec{Type: "range", Max: intPtr(2)}},
		{name: "unknown type", spec: ArgsSpec{Type: "bogus"}},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := b.buildArgs(&tc.spec); err == nil {
				t.Fatalf("expected error for %+v", tc.spec)
			}
		})
	}
}

func TestGenerateArgsCode_AllBranches(t *testing.T) {
	cases := []struct {
		name string
		spec ArgsSpec
		want string
	}{
		{name: "exact", spec: ArgsSpec{Type: "exact", Count: intPtr(2)}, want: "cobra.ExactArgs(2)"},
		{name: "exact_args default", spec: ArgsSpec{Type: "exact_args"}, want: "cobra.ExactArgs(0)"},
		{name: "minimum", spec: ArgsSpec{Type: "minimum", Min: intPtr(1)}, want: "cobra.MinimumNArgs(1)"},
		{name: "maximum with max", spec: ArgsSpec{Type: "maximum", Max: intPtr(4)}, want: "cobra.MaximumNArgs(4)"},
		{name: "maximum with count fallback", spec: ArgsSpec{Type: "maximum", Count: intPtr(5)}, want: "cobra.MaximumNArgs(5)"},
		{name: "range", spec: ArgsSpec{Type: "range", Min: intPtr(1), Max: intPtr(3)}, want: "cobra.RangeArgs(1, 3)"},
		{name: "arbitrary", spec: ArgsSpec{Type: "arbitrary"}, want: "cobra.ArbitraryArgs"},
		{name: "none", spec: ArgsSpec{Type: "none"}, want: "cobra.NoArgs"},
		{name: "default unknown", spec: ArgsSpec{Type: "unknown"}, want: "cobra.NoArgs"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := generateArgsCode(&tc.spec); got != tc.want {
				t.Fatalf("generateArgsCode(%+v) = %q, want %q", tc.spec, got, tc.want)
			}
		})
	}
}

func TestEquivalentCommandIDs_AllAliasesAndPrefixes(t *testing.T) {
	pairs := [][2]string{
		{"do", "workflow_do"},
		{"inspect", "object_inspect"},
		{"get", "object_get"},
		{"mutate", "object_mutate"},
		{"query", "graph_query"},
		{"rollback", "object_rollback"},
		{"completion", "system_completion"},
		{"learn", "agent_learn"},
		{"new", "object_new"},
		{"join", "graph_join"},
		{"mcp_cursor_adapter", "vendor_cursor_adapter"},
		{"onboard", "system_agent_onboard"},
		{"pplan", "object_pplan"},
		{"pplan_list", "object_pplan_list"},
		{"spec", "object_spec"},
		{"spec_list", "object_spec_list"},
		{"sync", "mesh_sync"},
		{"sync_status", "mesh_sync_status"},
		{"pre_commit", "system_pre_commit"},
		{"reports", "system_reports"},
		{"tray", "service_tray"},
		{"validate", "system_validate"},
		{"feed", "agent_feed"},
		{"feed_ack", "agent_feed_ack"},
	}
	for _, pair := range pairs {
		a, b := pair[0], pair[1]
		if got := EquivalentCommandIDs(a); !slices.Contains(got, b) {
			t.Fatalf("EquivalentCommandIDs(%q) = %v, missing %q", a, got, b)
		}
		if got := EquivalentCommandIDs(b); !slices.Contains(got, a) {
			t.Fatalf("EquivalentCommandIDs(%q) = %v, missing %q", b, got, a)
		}
	}

	if !DynamicCommandGroup("object_list") || !DynamicCommandGroup("internal_get") || !DynamicCommandGroup("new_goal") {
		t.Fatalf("expected dynamic command groups to return true")
	}
	if DynamicCommandGroup("system_doctor") {
		t.Fatalf("expected system_doctor to return false for DynamicCommandGroup")
	}
	if !AdminCommandGroup("healthchk") || !AdminCommandGroup("healthchk_list") || !AdminCommandGroup("utility_version") {
		t.Fatalf("expected admin command groups to return true")
	}
	if AdminCommandGroup("system_doctor") {
		t.Fatalf("expected system_doctor to return false for AdminCommandGroup")
	}
}

func TestOutputBulkResultYAML_SuccessAndTableHelpers(t *testing.T) {
	out, err := OutputBulkResultYAML(map[string]any{
		"operation": "create",
		"total":     2,
		"success":   2,
	}, "create", 2, 2, 0)
	if err != nil {
		t.Fatalf("OutputBulkResultYAML failed: %v", err)
	}
	if !strings.Contains(string(out), "operation: create") {
		t.Fatalf("unexpected YAML output: %s", string(out))
	}

	tbl, err := OutputBulkResultTable(2, 1, 1, []map[string]any{{"id": "OBJ-1"}}, []BulkErrorInfo{
		{ID: "OBJ-2", Index: 1, Message: "boom"},
		{ID: "", Index: 2, Message: "missing id"},
	}, "create")
	if err != nil {
		t.Fatalf("OutputBulkResultTable failed: %v", err)
	}
	s := string(tbl)
	if !strings.Contains(s, "Retrieved 1 object(s)") || !strings.Contains(s, "OBJ-2") || !strings.Contains(s, "Index 2") {
		t.Fatalf("unexpected table output: %s", s)
	}
}
