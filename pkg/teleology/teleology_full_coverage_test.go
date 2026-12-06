package teleology

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestTeleology_FullCoverageEdgeBranches(t *testing.T) {
	t.Parallel()

	// EvaluateWorkItemsTeleologicalDrift with nil/disabled taxonomy and empty items.
	nilReport := EvaluateWorkItemsTeleologicalDrift([]map[string]any{{"id": "BLI-1"}}, nil)
	if nilReport.Status != "ALIGNED" || nilReport.AlignedCount != 1 || nilReport.TaxonomyBoundary != "MIS-*" {
		t.Fatalf("unexpected nil taxonomy drift report: %+v", nilReport)
	}
	disabledTax := &TaxonomyConfig{Enabled: false, MissionRef: "MIS-CUSTOM", InScope: []string{"core"}}
	disabledReport := EvaluateWorkItemsTeleologicalDrift([]map[string]any{{"id": "BLI-1"}}, disabledTax)
	if disabledReport.Status != "ALIGNED" || disabledReport.TaxonomyBoundary != "MIS-CUSTOM" {
		t.Fatalf("unexpected disabled taxonomy drift report: %+v", disabledReport)
	}

	// EvaluateTeleologicalAlignment: nil/disabled taxonomy and enabled taxonomy with empty InScope (prohibited-only).
	if r := EvaluateTeleologicalAlignment(map[string]any{"title": "any"}, nil); r.Status != "TELEOLOGICAL_ALIGNED" {
		t.Errorf("expected TELEOLOGICAL_ALIGNED for nil taxonomy, got %+v", r)
	}
	prohibitedOnly := &TaxonomyConfig{
		Enabled:    true,
		MissionRef: "MIS-001",
		Prohibited: []string{"crypto"},
	}
	if r := EvaluateTeleologicalAlignment(map[string]any{"title": "kernel: clean"}, prohibitedOnly); r.Status != "TELEOLOGICAL_ALIGNED" {
		t.Errorf("expected TELEOLOGICAL_ALIGNED when InScope empty and not prohibited, got %+v", r)
	}

	// ExtractCandidateDomains across []any and []string variants for components, code_location, tags, plus title [bracket] and prefix:.
	objAny := map[string]any{
		objects.FieldKeyCategory:     "storage",
		objects.FieldKeyComponents:   []any{"cas", "wal"},
		objects.FieldKeyCodeLocation: []any{"./pkg/telemetry/collector.go"},
		"tags":                       []any{"observability"},
		objects.FieldKeyTitle:        "[kernel] graph: harden validation",
	}
	domainsAny := ExtractCandidateDomains(objAny)
	wantAny := map[string]bool{
		"storage": true, "cas": true, "wal": true,
		"telemetry": true, "observability": true, "kernel": true, "[kernel] graph": true,
	}
	for _, d := range domainsAny {
		delete(wantAny, d)
	}
	if len(wantAny) != 0 {
		t.Errorf("missing expected domains from []any object: %v (got %v)", wantAny, domainsAny)
	}

	objStr := map[string]any{
		objects.FieldKeyComponents:   []string{"scheduler"},
		objects.FieldKeyCodeLocation: []string{"pkg/daemon/overseer.go"},
		"tags":                       []string{"reliability"},
		objects.FieldKeyTitle:        "[cli] support yaml output",
	}
	domainsStr := ExtractCandidateDomains(objStr)
	wantStr := map[string]bool{
		"scheduler": true, "daemon": true, "reliability": true, "cli": true,
	}
	for _, d := range domainsStr {
		delete(wantStr, d)
	}
	if len(wantStr) != 0 {
		t.Errorf("missing expected domains from []string object: %v (got %v)", wantStr, domainsStr)
	}

	// extractPackageDomain fallback when path reduces to empty first segment.
	if got := extractPackageDomain("./pkg/"); got != "" {
		t.Errorf("expected empty string for ./pkg/, got %q", got)
	}
	if got := extractPackageDomain("/leading/slash"); got != "/leading/slash" {
		t.Errorf("expected fallback /leading/slash, got %q", got)
	}
}
