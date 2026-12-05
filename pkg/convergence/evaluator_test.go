package convergence

import (
	"errors"
	"testing"
)

func validRule(id string) *PolicyRule {
	return &PolicyRule{
		ID:            id,
		Name:          "Test Rule " + id,
		TargetFilter:  "timeout|deadlock",
		Impact:        ImpactHigh,
		Action:        ActionRetry,
		MaxRetries:    3,
		BackoffBaseMs: 500,
		Weight:        50,
		Enabled:       true,
	}
}

func TestValidateRule_Boundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		mutate func(*PolicyRule)
		nilObj bool
	}{
		{name: "nil rule", nilObj: true},
		{name: "blank id", mutate: func(r *PolicyRule) { r.ID = "   " }},
		{name: "blank name", mutate: func(r *PolicyRule) { r.Name = "" }},
		{name: "unknown impact", mutate: func(r *PolicyRule) { r.Impact = ImpactClassification("extreme") }},
		{name: "unknown action", mutate: func(r *PolicyRule) { r.Action = ActionType("reboot") }},
		{name: "weight too low", mutate: func(r *PolicyRule) { r.Weight = 0 }},
		{name: "weight too high", mutate: func(r *PolicyRule) { r.Weight = 101 }},
		{name: "max retries negative", mutate: func(r *PolicyRule) { r.MaxRetries = -1 }},
		{name: "max retries too high", mutate: func(r *PolicyRule) { r.MaxRetries = 11 }},
		{name: "backoff non-positive", mutate: func(r *PolicyRule) { r.BackoffBaseMs = 0 }},
		{name: "backoff too high", mutate: func(r *PolicyRule) { r.BackoffBaseMs = 60001 }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r *PolicyRule
			if !tc.nilObj {
				r = validRule("R-BOUND")
				tc.mutate(r)
			}
			err := ValidateRule(r)
			if !errors.Is(err, ErrInvalidRuleConfig) {
				t.Fatalf("expected ErrInvalidRuleConfig, got %v", err)
			}
		})
	}

	if err := ValidateRule(validRule("R-OK")); err != nil {
		t.Fatalf("expected valid rule to pass, got %v", err)
	}
}

func TestValidateTelemetry_Boundaries(t *testing.T) {
	t.Parallel()

	if err := ValidateTelemetry(nil); !errors.Is(err, ErrCorruptedTelemetry) {
		t.Fatalf("expected ErrCorruptedTelemetry for nil, got %v", err)
	}
	if err := ValidateTelemetry(&TelemetryPayload{JobID: "J1"}); !errors.Is(err, ErrCorruptedTelemetry) {
		t.Fatalf("expected ErrCorruptedTelemetry for blank session_id, got %v", err)
	}
	if err := ValidateTelemetry(&TelemetryPayload{SessionID: "S1"}); !errors.Is(err, ErrCorruptedTelemetry) {
		t.Fatalf("expected ErrCorruptedTelemetry for blank job_id, got %v", err)
	}
	if err := ValidateTelemetry(&TelemetryPayload{SessionID: "S1", JobID: "J1", ExitCode: -1}); !errors.Is(err, ErrCorruptedTelemetry) {
		t.Fatalf("expected ErrCorruptedTelemetry for negative exit code, got %v", err)
	}
	if err := ValidateTelemetry(&TelemetryPayload{SessionID: "S1", JobID: "J1", ExitCode: 1}); err != nil {
		t.Fatalf("expected valid telemetry to pass, got %v", err)
	}
}

func TestPolicyEvaluator_RegisterEvaluateAndTieBreak(t *testing.T) {
	t.Parallel()

	pe := NewPolicyEvaluator()
	if pe.RuleCount() != 0 {
		t.Fatalf("expected 0 rules, got %d", pe.RuleCount())
	}

	// Register invalid rule fails closed
	if err := pe.RegisterRule(&PolicyRule{}); !errors.Is(err, ErrInvalidRuleConfig) {
		t.Fatalf("expected ErrInvalidRuleConfig, got %v", err)
	}

	rDisabled := validRule("R-DISABLED")
	rDisabled.Enabled = false
	rDisabled.Weight = 100
	rDisabled.TargetFilter = "*"
	if err := pe.RegisterRule(rDisabled); err != nil {
		t.Fatalf("unexpected error registering disabled rule: %v", err)
	}

	// Duplicate ID fails closed
	if err := pe.RegisterRule(validRule("R-DISABLED")); !errors.Is(err, ErrRuleAlreadyExists) {
		t.Fatalf("expected ErrRuleAlreadyExists, got %v", err)
	}

	// Invalid telemetry fails closed
	if _, err := pe.Evaluate(nil); !errors.Is(err, ErrCorruptedTelemetry) {
		t.Fatalf("expected ErrCorruptedTelemetry, got %v", err)
	}

	// No enabled matching rule -> ErrNoMatchingRule
	payload := &TelemetryPayload{
		SessionID: "S1",
		JobID:     "job-build",
		StepName:  "compile",
		ExitCode:  1,
		ErrorMsg:  "context deadline exceeded (timeout)",
	}
	if _, err := pe.Evaluate(payload); !errors.Is(err, ErrNoMatchingRule) {
		t.Fatalf("expected ErrNoMatchingRule, got %v", err)
	}

	// Register low-weight wildcard, equal-weight medium, equal-weight critical
	rWild := validRule("R-WILD")
	rWild.TargetFilter = "*"
	rWild.Weight = 20
	rWild.Impact = ImpactLow
	if err := pe.RegisterRule(rWild); err != nil {
		t.Fatal(err)
	}

	rMed := validRule("R-MED")
	rMed.TargetFilter = "compile,timeout"
	rMed.Weight = 80
	rMed.Impact = ImpactMedium
	if err := pe.RegisterRule(rMed); err != nil {
		t.Fatal(err)
	}

	rCrit := validRule("R-CRIT")
	rCrit.TargetFilter = "deadlock|timeout"
	rCrit.Weight = 80
	rCrit.Impact = ImpactCritical
	if err := pe.RegisterRule(rCrit); err != nil {
		t.Fatal(err)
	}

	if pe.RuleCount() != 4 {
		t.Fatalf("expected 4 rules, got %d", pe.RuleCount())
	}

	got, err := pe.Evaluate(payload)
	if err != nil {
		t.Fatalf("unexpected evaluate error: %v", err)
	}
	if got.ID != "R-CRIT" {
		t.Fatalf("expected R-CRIT via weight+impact tie-break, got %s", got.ID)
	}

	// Verify impactRank ordering including unknown default
	if impactRank(ImpactCritical) <= impactRank(ImpactHigh) ||
		impactRank(ImpactHigh) <= impactRank(ImpactMedium) ||
		impactRank(ImpactMedium) <= impactRank(ImpactLow) ||
		impactRank(ImpactLow) <= impactRank(ImpactClassification("unknown")) {
		t.Fatalf("unexpected impactRank ordering")
	}
}
