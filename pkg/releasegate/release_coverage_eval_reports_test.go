package releasegate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestReleaseCoverageDetectEvalReportKind(t *testing.T) {
	cases := []struct {
		name string
		raw  map[string]any
		want string
	}{
		{"results", map[string]any{"results": []any{}}, "parity_report"},
		{"all pass", map[string]any{"all_parity_pass": true}, "parity_report"},
		{"kind", map[string]any{"kind": evalParityRecordKind}, "parity_gate_record"},
		{"object verdict", map[string]any{"object_id": "SKILL-1", "verdict": "at_least_as_good"}, "parity_gate_record"},
		{"object without verdict", map[string]any{"object_id": "SKILL-1"}, ""},
		{"reduction accepted", map[string]any{"skill_id": "skill", "accepted": true}, "reduction_result"},
		{"reduction recommendation", map[string]any{"skill_id": "skill", "recommendation": "keep"}, "reduction_result"},
		{"reduction held out", map[string]any{"skill_id": "skill", "held_out_scenarios_count": 2}, "reduction_result"},
		{"skill only", map[string]any{"skill_id": "skill"}, ""},
		{"unknown", map[string]any{"other": 1}, ""},
	}
	for _, tc := range cases {
		if got := detectEvalReportKind(tc.raw); got != tc.want {
			t.Errorf("%s: detectEvalReportKind = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestReleaseCoverageVerifyStandaloneEvalReport(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := fileutil.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	check := func(path string) *evalCheckAccumulator {
		acc := &evalCheckAccumulator{}
		verifyStandaloneEvalReport(path, acc)
		return acc
	}

	missing := check(filepath.Join(dir, "missing.json"))
	if len(missing.failures) != 1 || !strings.Contains(missing.failures[0], "eval report") {
		t.Errorf("missing report failures = %v", missing.failures)
	}

	malformed := check(write("malformed.json", "{"))
	if len(malformed.failures) != 1 || !strings.Contains(malformed.failures[0], "malformed JSON/YAML") {
		t.Errorf("malformed report failures = %v", malformed.failures)
	}

	empty := check(write("empty.json", "{}"))
	if len(empty.failures) != 1 || !strings.Contains(empty.failures[0], "is empty") {
		t.Errorf("empty report failures = %v", empty.failures)
	}

	unknown := check(write("unknown.json", `{"other": true}`))
	if len(unknown.failures) != 1 || !strings.Contains(unknown.failures[0], "unrecognized eval report schema") {
		t.Errorf("unknown report failures = %v", unknown.failures)
	}

	noResults := check(write("parity-empty.json", `{"all_parity_pass": true, "results": []}`))
	if len(noResults.failures) != 1 || !strings.Contains(noResults.failures[0], "contains 0 results") {
		t.Errorf("empty parity report failures = %v", noResults.failures)
	}

	gate := check(write("gate.json", `{"kind": "skill_parity_record", "verdict": "worse"}`))
	if gate.parityChecked != 1 {
		t.Errorf("parity gate checked = %d, want 1", gate.parityChecked)
	}
	if len(gate.failures) == 0 || !strings.Contains(strings.Join(gate.failures, "\n"), "missing object_id") {
		t.Errorf("parity gate failures = %v", gate.failures)
	}

	reduction := check(write("reduction.json", `{"skill_id": "demo", "accepted": false, "recommendation": "reject"}`))
	if reduction.reductionsChecked != 1 {
		t.Errorf("reductions checked = %d, want 1", reduction.reductionsChecked)
	}

	yamlReport := check(write("report.yaml", "skill_id: demo\naccepted: false\n"))
	if yamlReport.reductionsChecked != 1 {
		t.Errorf("YAML reductions checked = %d, want 1", yamlReport.reductionsChecked)
	}
}
