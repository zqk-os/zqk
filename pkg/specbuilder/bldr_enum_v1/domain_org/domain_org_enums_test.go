package domain_org_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_org"
)

type validatable interface {
	String() string
	IsValid() bool
}

func assertAllValuesValid[T validatable](t *testing.T, label string, values, all []T, want []string) {
	t.Helper()
	require.Len(t, values, len(want), "%s Values() length mismatch", label)
	require.Equal(t, values, all, "%s Values() and All*() must match", label)
	got := make([]string, 0, len(values))
	for _, v := range values {
		assert.True(t, v.IsValid(), "%s value %q must be valid", label, v.String())
		got = append(got, v.String())
	}
	assert.Equal(t, want, got, "%s canonical values mismatch", label)
}

func TestDomainOrgEnums_AllValuesAndDefensiveCopy(t *testing.T) {
	t.Parallel()

	assertAllValuesValid(t, "CorporateInitiativeStatus",
		domain_org.CorporateInitiativeStatus("").Values(),
		domain_org.AllCorporateInitiativeStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "DepartmentStatus",
		domain_org.DepartmentStatus("").Values(),
		domain_org.AllDepartmentStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "DivisionStatus",
		domain_org.DivisionStatus("").Values(),
		domain_org.AllDivisionStatuses(),
		[]string{"active", "conceptual", "inactive", "originated", "suspended"})

	assertAllValuesValid(t, "DomainRegistryStatus",
		domain_org.DomainRegistryStatus("").Values(),
		domain_org.AllDomainRegistryStatuses(),
		[]string{"active", "archived", "conceptual", "deprecated", "originated"})

	assertAllValuesValid(t, "ImportantDateStatus",
		domain_org.ImportantDateStatus("").Values(),
		domain_org.AllImportantDateStatuses(),
		[]string{"active", "archived", "conceptual", "draft", "error", "originated", "passed"})

	assertAllValuesValid(t, "OrganizationalChangeStatus",
		domain_org.OrganizationalChangeStatus("").Values(),
		domain_org.AllOrganizationalChangeStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "OrganizationStatus",
		domain_org.OrganizationStatus("").Values(),
		domain_org.AllOrganizationStatuses(),
		[]string{"active", "conceptual", "inactive", "originated", "suspended"})

	assertAllValuesValid(t, "PartnershipStatus",
		domain_org.PartnershipStatus("").Values(),
		domain_org.AllPartnershipStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "StakeholderProfileStatus",
		domain_org.StakeholderProfileStatus("").Values(),
		domain_org.AllStakeholderProfileStatuses(),
		[]string{"active", "archived", "conceptual", "draft", "error", "originated"})

	assertAllValuesValid(t, "WorkstreamTransitionStatus",
		domain_org.WorkstreamTransitionStatus("").Values(),
		domain_org.AllWorkstreamTransitionStatuses(),
		[]string{"active", "archived", "complete", "conceptual", "error", "originated", "planned"})

	orgs := domain_org.AllOrganizationStatuses()
	orgs[0] = domain_org.OrganizationStatus("mutated")
	assert.Equal(t, domain_org.OrganizationStatusActive, domain_org.AllOrganizationStatuses()[0])

	transitions := domain_org.WorkstreamTransitionStatus("").Values()
	transitions[0] = domain_org.WorkstreamTransitionStatus("mutated")
	assert.Equal(t, domain_org.WorkstreamTransitionStatusActive, domain_org.WorkstreamTransitionStatus("").Values()[0])
}

func TestDomainOrgEnums_RejectInvalidValues(t *testing.T) {
	t.Parallel()

	invalid := []string{"", " ", "ACTIVE", "Approved", "unknown", "active; DROP TABLE objects;", "../shared_organizations"}
	for _, bad := range invalid {
		assert.False(t, domain_org.CorporateInitiativeStatus(bad).IsValid())
		assert.False(t, domain_org.DepartmentStatus(bad).IsValid())
		assert.False(t, domain_org.DivisionStatus(bad).IsValid())
		assert.False(t, domain_org.DomainRegistryStatus(bad).IsValid())
		assert.False(t, domain_org.ImportantDateStatus(bad).IsValid())
		assert.False(t, domain_org.OrganizationalChangeStatus(bad).IsValid())
		assert.False(t, domain_org.OrganizationStatus(bad).IsValid())
		assert.False(t, domain_org.PartnershipStatus(bad).IsValid())
		assert.False(t, domain_org.StakeholderProfileStatus(bad).IsValid())
		assert.False(t, domain_org.WorkstreamTransitionStatus(bad).IsValid())
	}
}
