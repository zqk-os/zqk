package domain_delivery_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_delivery"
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

func TestDomainDeliveryEnums_AllValuesAndDefensiveCopy(t *testing.T) {
	t.Parallel()

	assertAllValuesValid(t, "CodeReferenceStatus",
		domain_delivery.CodeReferenceStatus("").Values(),
		domain_delivery.AllCodeReferenceStatuses(),
		[]string{"active", "archived", "complete", "conceptual", "originated", "verified"})

	assertAllValuesValid(t, "ComponentStatus",
		domain_delivery.ComponentStatus("").Values(),
		domain_delivery.AllComponentStatuses(),
		[]string{"archived", "conceptual", "created", "error", "originated", "placed", "rendered", "validated"})

	assertAllValuesValid(t, "ImportTrackingStatus",
		domain_delivery.ImportTrackingStatus("").Values(),
		domain_delivery.AllImportTrackingStatuses(),
		[]string{"archived", "conceptual", "error", "failed", "originated", "ready", "translated"})

	assertAllValuesValid(t, "PipelineDefinitionStatus",
		domain_delivery.PipelineDefinitionStatus("").Values(),
		domain_delivery.AllPipelineDefinitionStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "PipelineExecutionStatus",
		domain_delivery.PipelineExecutionStatus("").Values(),
		domain_delivery.AllPipelineExecutionStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "PipelineStatus",
		domain_delivery.PipelineStatus("").Values(),
		domain_delivery.AllPipelineStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "ReleaseStatus",
		domain_delivery.ReleaseStatus("").Values(),
		domain_delivery.AllReleaseStatuses(),
		[]string{"archived", "cancelled", "conceptual", "error", "in_progress", "originated", "planned", "released"})

	assertAllValuesValid(t, "RollbackReportStatus",
		domain_delivery.RollbackReportStatus("").Values(),
		domain_delivery.AllRollbackReportStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "ScenarioStatus",
		domain_delivery.ScenarioStatus("").Values(),
		domain_delivery.AllScenarioStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "TechnicalDebtStatus",
		domain_delivery.TechnicalDebtStatus("").Values(),
		domain_delivery.AllTechnicalDebtStatuses(),
		[]string{"archived", "conceptual", "deferred", "error", "identified", "in_progress", "originated", "planned", "resolved", "verifying"})

	assertAllValuesValid(t, "TechnicalSpecStatus",
		domain_delivery.TechnicalSpecStatus("").Values(),
		domain_delivery.AllTechnicalSpecStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "WorkflowStatus",
		domain_delivery.WorkflowStatus("").Values(),
		domain_delivery.AllWorkflowStatuses(),
		[]string{"active", "archived", "conceptual", "deprecated", "draft", "error", "originated"})

	releases := domain_delivery.AllReleaseStatuses()
	releases[0] = domain_delivery.ReleaseStatus("mutated")
	assert.Equal(t, domain_delivery.ReleaseStatusArchived, domain_delivery.AllReleaseStatuses()[0])

	workflows := domain_delivery.WorkflowStatus("").Values()
	workflows[0] = domain_delivery.WorkflowStatus("mutated")
	assert.Equal(t, domain_delivery.WorkflowStatusActive, domain_delivery.WorkflowStatus("").Values()[0])
}

func TestDomainDeliveryEnums_RejectInvalidValues(t *testing.T) {
	t.Parallel()

	invalid := []string{"", " ", "ACTIVE", "Approved", "unknown", "active; DROP TABLE objects;", "../shared_releases"}
	for _, bad := range invalid {
		assert.False(t, domain_delivery.CodeReferenceStatus(bad).IsValid())
		assert.False(t, domain_delivery.ComponentStatus(bad).IsValid())
		assert.False(t, domain_delivery.ImportTrackingStatus(bad).IsValid())
		assert.False(t, domain_delivery.PipelineDefinitionStatus(bad).IsValid())
		assert.False(t, domain_delivery.PipelineExecutionStatus(bad).IsValid())
		assert.False(t, domain_delivery.PipelineStatus(bad).IsValid())
		assert.False(t, domain_delivery.ReleaseStatus(bad).IsValid())
		assert.False(t, domain_delivery.RollbackReportStatus(bad).IsValid())
		assert.False(t, domain_delivery.ScenarioStatus(bad).IsValid())
		assert.False(t, domain_delivery.TechnicalDebtStatus(bad).IsValid())
		assert.False(t, domain_delivery.TechnicalSpecStatus(bad).IsValid())
		assert.False(t, domain_delivery.WorkflowStatus(bad).IsValid())
	}
}
