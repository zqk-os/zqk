package fitness_test

import (
	"testing"

	"github.com/zqk-os/zqk/pkg/fitness"
)

func TestShouldDemoteToError_IntegritySkippedAndFallthrough(t *testing.T) {
	t.Parallel()

	integrityOnly := []fitness.IssueInput{
		{Tier: 1, Category: "integrity", Message: "Invalid lifecycle status 'bogus'"},
		{Tier: 1, Category: " INTEGRITY ", Message: "Precondition not met for status 'complete'"},
	}
	if dec := fitness.ShouldDemoteToError("backlog_item", "in_progress", integrityOnly); dec.Demote {
		t.Fatalf("integrity category must never trigger demote, got %+v", dec)
	}

	mixed := []fitness.IssueInput{
		{Tier: 1, Category: "integrity", Message: "CAS checksum mismatch"},
		{Tier: 1, Category: "instance_validation", Message: "title is required"},
		{Tier: 1, Category: "lifecycle", Message: "Precondition not met for transition to complete"},
	}
	dec := fitness.ShouldDemoteToError("backlog_item", "in_progress", mixed)
	if !dec.Demote || dec.Class != fitness.IssueClassProcessFailure {
		t.Fatalf("expected demote on process failure after skipping integrity/completeness, got %+v", dec)
	}
	if dec.Reason != "Precondition not met for transition to complete" {
		t.Fatalf("unexpected demote reason: %q", dec.Reason)
	}

	// Terminal statuses skip non-illegal-status lifecycle failures and return zero DemoteDecision.
	for _, terminal := range []string{"archived", "rejected", "deferred", "deprecated", "superseded", "answered", "resolved"} {
		d := fitness.ShouldDemoteToError("backlog_item", terminal, []fitness.IssueInput{
			{Category: "lifecycle", Message: "Precondition not met for status 'complete'"},
		})
		if d.Demote {
			t.Fatalf("terminal status %q must not demote on precondition issue, got %+v", terminal, d)
		}
	}
}

func TestDemoteReasonFromIssues_FallbackAndFilteringBoundaries(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		issues []fitness.IssueInput
		want   string
	}{
		{
			name:   "nil_issues_default_reason",
			issues: nil,
			want:   "process_failure",
		},
		{
			name: "skips_integrity_non_process_and_empty_message",
			issues: []fitness.IssueInput{
				{Category: "integrity", Message: "Invalid lifecycle status 'bad'"},
				{Category: "instance_validation", Message: "title is missing"},
				{Category: "policy", Message: "forbidden action"},
				{Category: "lifecycle", Message: ""},
			},
			want: "process_failure",
		},
		{
			name: "returns_first_lifecycle_fallback_when_no_high_signal",
			issues: []fitness.IssueInput{
				{Category: "instance_validation", Message: "description is empty"},
				{Category: "lifecycle", Message: ""},
				{Category: "lifecycle", Message: "custom lifecycle invariant violated"},
				{Category: "lifecycle", Message: "second lifecycle invariant violated"},
			},
			want: "custom lifecycle invariant violated",
		},
		{
			name: "high_signal_invalid_status_overrides_earlier_fallback",
			issues: []fitness.IssueInput{
				{Category: "lifecycle", Message: "first generic lifecycle error"},
				{Category: "lifecycle", Message: "Invalid lifecycle status 'ghost' for kind 'backlog_item'"},
			},
			want: "Invalid lifecycle status 'ghost' for kind 'backlog_item'",
		},
		{
			name: "high_signal_precondition_overrides_earlier_fallback",
			issues: []fitness.IssueInput{
				{Category: "lifecycle", Message: "first generic lifecycle error"},
				{Category: "lifecycle", Message: "Precondition not met for status 'complete'"},
			},
			want: "Precondition not met for status 'complete'",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := fitness.DemoteReasonFromIssues(tc.issues); got != tc.want {
				t.Fatalf("DemoteReasonFromIssues() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestClassifyIssue_DefaultAndTrimmedBoundaries(t *testing.T) {
	t.Parallel()

	if got := fitness.ClassifyIssue(fitness.IssueInput{Category: "  ", Message: "unrecognized shape defect"}); got != fitness.IssueClassDataCompleteness {
		t.Fatalf("expected default IssueClassDataCompleteness, got %q", got)
	}
	if got := fitness.ClassifyIssue(fitness.IssueInput{Message: "Precondition not met for transition from active"}); got != fitness.IssueClassProcessFailure {
		t.Fatalf("expected transition precondition -> process_failure, got %q", got)
	}
	if got := fitness.ClassifyIssue(fitness.IssueInput{Message: "missing credential token"}); got != fitness.IssueClassEmploymentFitness {
		t.Fatalf("expected credential -> employment_fitness, got %q", got)
	}
	if got := fitness.FilterClasses(fitness.SurfaceListDefault, []fitness.IssueClass{}); got != nil {
		t.Fatalf("expected nil for empty slice, got %v", got)
	}
}
