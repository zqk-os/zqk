package eval

import (
	"errors"
	"strings"
	"testing"
)

func TestCEFFindingsGate_OpenP0SecurityOrVerificationFailsClosed(t *testing.T) {
	t.Parallel()

	findings := []CEFFinding{
		{
			FindingID:   "F-SEC-001",
			Severity:    "critical",
			LensID:      "L-SECURITY",
			DiamondAxes: []string{"SEC", "ROB"},
			Title:       "MCP authentication bypass",
		},
		{
			FindingID:   "F-MNT-010",
			Severity:    "high",
			LensID:      "L-CODE-QUALITY",
			DiamondAxes: []string{"MNT"},
			Title:       "non-P0 maintainability debt",
		},
	}

	result := EvaluateCEFFindingsGate(findings)
	if result == nil {
		t.Fatal("expected non-nil gate result")
	}
	if result.Passed {
		t.Fatal("expected fail-closed when unresolved P0 security finding remains open")
	}
	if result.ExitCode == 0 {
		t.Fatalf("expected non-zero exit code on open P0 findings, got %d", result.ExitCode)
	}
	if len(result.OpenP0Findings) != 1 || result.OpenP0Findings[0].FindingID != "F-SEC-001" {
		t.Fatalf("expected only F-SEC-001 as open P0, got %+v", result.OpenP0Findings)
	}
	if len(result.Violations) == 0 {
		t.Fatal("expected at least one violation describing the open P0 finding")
	}

	gateErr := result.Err()
	if gateErr == nil {
		t.Fatal("expected Err() to be non-nil on fail-closed decision")
	}
	var exitCoder interface{ ExitCode() int }
	if !errors.As(gateErr, &exitCoder) {
		t.Fatalf("expected ExitCode() error, got %T: %v", gateErr, gateErr)
	}
	if exitCoder.ExitCode() == 0 {
		t.Fatalf("expected non-zero ExitCode(), got %d", exitCoder.ExitCode())
	}
}

func TestCEFFindingsGate_OpenP0VerificationFailsClosed(t *testing.T) {
	t.Parallel()

	findings := []CEFFinding{
		{
			FindingID:   "F-TST-004",
			Severity:    "critical",
			LensID:      "L-TESTING",
			DiamondAxes: []string{"TST", "ROB"},
			Title:       "VDS done-gate false green",
		},
	}

	result := EvaluateCEFFindingsGate(findings)
	if result.Passed || result.ExitCode == 0 {
		t.Fatalf("expected fail-closed on open P0 verification finding, pass=%v exit=%d", result.Passed, result.ExitCode)
	}
	if len(result.OpenP0Findings) != 1 {
		t.Fatalf("expected 1 open P0 finding, got %d", len(result.OpenP0Findings))
	}
}

func TestCEFFindingsGate_CleanPathSucceeds(t *testing.T) {
	t.Parallel()

	findings := []CEFFinding{
		{
			FindingID:         "F-SEC-001",
			Severity:          "critical",
			LensID:            "L-SECURITY",
			DiamondAxes:       []string{"SEC"},
			Title:             "MCP auth bypass remediated",
			RemediationStatus: RemediationStatusVerified,
		},
		{
			FindingID:   "F-SEC-002",
			Severity:    "high",
			LensID:      "L-SECURITY",
			DiamondAxes: []string{"SEC"},
			Title:       "non-P0 security finding may remain open",
		},
		{
			FindingID:             "F-TST-009",
			Severity:              "critical",
			LensID:                "L-TESTING",
			DiamondAxes:           []string{"TST"},
			Title:                 "retracted verification finding",
			AdversarialResolution: AdversarialResolutionRetract,
		},
		{
			FindingID:   "F-MNT-001",
			Severity:    "critical",
			LensID:      "L-CODE-QUALITY",
			DiamondAxes: []string{"MNT"},
			Title:       "critical but not security/verification stays out of this gate",
		},
	}

	result := EvaluateCEFFindingsGate(findings)
	if !result.Passed {
		t.Fatalf("expected clean path to pass, violations=%v open=%+v", result.Violations, result.OpenP0Findings)
	}
	if result.ExitCode != 0 {
		t.Fatalf("expected exit code 0 on clean path, got %d", result.ExitCode)
	}
	if result.Err() != nil {
		t.Fatalf("expected nil Err() on clean path, got %v", result.Err())
	}
	if len(result.OpenP0Findings) != 0 {
		t.Fatalf("expected no open P0 findings, got %+v", result.OpenP0Findings)
	}
}

func TestCEFFindingsGate_EmptyFindingsPass(t *testing.T) {
	t.Parallel()

	result := EvaluateCEFFindingsGate(nil)
	if !result.Passed || result.ExitCode != 0 || result.Err() != nil {
		t.Fatalf("empty findings must pass closed-clean, got pass=%v exit=%d err=%v", result.Passed, result.ExitCode, result.Err())
	}
}

func TestParseCEFFindingsJSONL_RoundTripAndGate(t *testing.T) {
	t.Parallel()

	raw := strings.Join([]string{
		`{"finding_id":"F-SEC-001","severity":"critical","lens_id":"L-SECURITY","diamond_axes":["SEC"],"title":"open P0 security","remediation_status":""}`,
		`{"finding_id":"F-TST-001","severity":"critical","lens_id":"L-TESTING","diamond_axes":["TST"],"title":"closed P0 verification","remediation_status":"verified_remediated"}`,
		`# comment line ignored`,
		``,
		`{"finding_id":"F-SEC-003","severity":"moderate","lens_id":"L-SECURITY","diamond_axes":["SEC"],"title":"non-P0 open security"}`,
	}, "\n")

	findings, err := ParseCEFFindingsJSONL(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("ParseCEFFindingsJSONL: %v", err)
	}
	if len(findings) != 3 {
		t.Fatalf("expected 3 findings, got %d", len(findings))
	}

	result := EvaluateCEFFindingsGate(findings)
	if result.Passed || result.ExitCode == 0 {
		t.Fatalf("JSONL-backed gate must fail closed on open P0 security finding")
	}
	if len(result.OpenP0Findings) != 1 || result.OpenP0Findings[0].FindingID != "F-SEC-001" {
		t.Fatalf("expected F-SEC-001 only, got %+v", result.OpenP0Findings)
	}
}

func TestCEFFindingsGate_AxisOnlyClassification(t *testing.T) {
	t.Parallel()

	// Lens may be specialist-local; diamond axis SEC/TST still classifies the finding.
	findings := []CEFFinding{
		{
			FindingID:   "F-X-001",
			Severity:    "P0",
			LensID:      "L-RELIABILITY",
			DiamondAxes: []string{"SEC", "REL"},
			Title:       "axis-classified P0 security",
		},
	}
	result := EvaluateCEFFindingsGate(findings)
	if result.Passed {
		t.Fatal("SEC-axis P0 finding must fail closed even when lens is not L-SECURITY")
	}
}
