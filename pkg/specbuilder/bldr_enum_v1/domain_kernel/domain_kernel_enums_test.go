package domain_kernel

import (
	"slices"
	"testing"
)

type kernelEnum[T any] interface {
	~string
	String() string
	IsValid() bool
	Values() []T
}

func assertKernelEnumContract[T kernelEnum[T]](t *testing.T, label string, zero T, want []T, invalids []T) {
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

func TestPlaneEnum(t *testing.T) {
	t.Parallel()
	assertKernelEnumContract(
		t,
		"Plane",
		Plane(""),
		[]Plane{PlaneApoptotic, PlaneDraft, PlanePromoted, PlaneStaged},
		[]Plane{"", "unknown", "DRAFT", "promoted "},
	)
}

func TestPriorityTierEnum(t *testing.T) {
	t.Parallel()
	assertKernelEnumContract(
		t,
		"PriorityTier",
		PriorityTier(""),
		[]PriorityTier{PriorityTierP0, PriorityTierP1, PriorityTierP2, PriorityTierP3},
		[]PriorityTier{"", "P4", "p0", "urgent"},
	)
}

func TestSourceTypeEnum(t *testing.T) {
	t.Parallel()
	assertKernelEnumContract(
		t,
		"SourceType",
		SourceType(""),
		[]SourceType{SourceTypeExternal, SourceTypeImported, SourceTypeInternal},
		[]SourceType{"", "manual", "EXTERNAL", "internal_v2"},
	)
}

func TestAccountStatusEnum(t *testing.T) {
	t.Parallel()
	assertKernelEnumContract(
		t,
		"AccountStatus",
		AccountStatus(""),
		[]AccountStatus{
			AccountStatusActive,
			AccountStatusConceptual,
			AccountStatusInactive,
			AccountStatusOriginated,
			AccountStatusSuspended,
		},
		[]AccountStatus{"", "deleted", "ACTIVE", "pending"},
	)
}

func TestQASuccessStatusEnum(t *testing.T) {
	t.Parallel()
	assertKernelEnumContract(
		t,
		"QASuccessStatus",
		QASuccessStatus(""),
		[]QASuccessStatus{
			QASuccessStatusArchived,
			QASuccessStatusConceptual,
			QASuccessStatusFailure,
			QASuccessStatusOriginated,
			QASuccessStatusSuccess,
		},
		[]QASuccessStatus{"", "passed", "SUCCESS", "failed"},
	)
}

func TestZqkSessionStatusEnum(t *testing.T) {
	t.Parallel()
	assertKernelEnumContract(
		t,
		"ZqkSessionStatus",
		ZqkSessionStatus(""),
		[]ZqkSessionStatus{
			SessionStatusActive,
			SessionStatusArchived,
			SessionStatusCompleted,
			SessionStatusConceptual,
			SessionStatusError,
			SessionStatusOriginated,
		},
		[]ZqkSessionStatus{"", "running", "ERROR", "closed"},
	)
}
