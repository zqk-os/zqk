package domain_platform

import (
	"slices"
	"testing"
)

type platformEnum[T any] interface {
	~string
	String() string
	IsValid() bool
	Values() []T
}

func assertPlatformEnumContract[T platformEnum[T]](t *testing.T, label string, zero T, want []T, invalids []T) {
	t.Helper()

	got := zero.Values()
	if !slices.Equal(got, want) {
		t.Fatalf("%s.Values() = %v, want %v", label, got, want)
	}

	// Mutating the returned slice must not affect subsequent Values() calls.
	if len(got) > 0 {
		got[0] = T("mutated")
		fresh := zero.Values()
		if !slices.Equal(fresh, want) {
			t.Fatalf("%s.Values() mutated shared backing slice: got %v, want %v", label, fresh, want)
		}
	}

	for _, v := range want {
		if !v.IsValid() {
			t.Errorf("%s(%q).IsValid() = false, want true", label, v)
		}
		if v.String() != string(v) || v.String() == "" {
			t.Errorf("%s(%q).String() = %q, want %q", label, v, v.String(), string(v))
		}
	}

	for _, bad := range invalids {
		if bad.IsValid() {
			t.Errorf("%s(%q).IsValid() = true, want false", label, bad)
		}
		if bad.String() != string(bad) {
			t.Errorf("%s(%q).String() = %q, want %q", label, bad, bad.String(), string(bad))
		}
	}
}

func TestAuditStatusEnum(t *testing.T) {
	t.Parallel()
	assertPlatformEnumContract(
		t,
		"AuditStatus",
		AuditStatus(""),
		[]AuditStatus{
			AuditStatusArchived,
			AuditStatusCompleted,
			AuditStatusConceptual,
			AuditStatusError,
			AuditStatusFailed,
			AuditStatusOriginated,
			AuditStatusPending,
			AuditStatusReverted,
		},
		[]AuditStatus{"", "unknown", "COMPLETED", "running"},
	)
}

func TestPolicyStatusEnum(t *testing.T) {
	t.Parallel()
	assertPlatformEnumContract(
		t,
		"PolicyStatus",
		PolicyStatus(""),
		[]PolicyStatus{
			PolicyStatusActive,
			PolicyStatusArchived,
			PolicyStatusConceptual,
			PolicyStatusDeprecated,
			PolicyStatusDraft,
			PolicyStatusOriginated,
			PolicyStatusSuperseded,
			PolicyStatusUnderReview,
		},
		[]PolicyStatus{"", "under-review", "ACTIVE", "retired"},
	)
}

func TestRuleStatusEnum(t *testing.T) {
	t.Parallel()
	assertPlatformEnumContract(
		t,
		"RuleStatus",
		RuleStatus(""),
		[]RuleStatus{
			RuleStatusApproved,
			RuleStatusArchived,
			RuleStatusConceptual,
			RuleStatusError,
			RuleStatusImplemented,
			RuleStatusInProgress,
			RuleStatusOriginated,
			RuleStatusProposed,
		},
		[]RuleStatus{"", "in-progress", "APPROVED", "rejected"},
	)
}

func TestSchedulerJobStatusEnum(t *testing.T) {
	t.Parallel()
	assertPlatformEnumContract(
		t,
		"SchedulerJobStatus",
		SchedulerJobStatus(""),
		[]SchedulerJobStatus{
			SchedulerJobStatusActive,
			SchedulerJobStatusArchived,
			SchedulerJobStatusConceptual,
			SchedulerJobStatusDisabled,
			SchedulerJobStatusError,
			SchedulerJobStatusOriginated,
			SchedulerJobStatusPending,
		},
		[]SchedulerJobStatus{"", "paused", "DISABLED", "completed"},
	)
}
