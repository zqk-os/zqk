package domain_governance_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_governance"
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

func TestDomainGovernanceEnums_AllValuesAndDefensiveCopy(t *testing.T) {
	t.Parallel()

	assertAllValuesValid(t, "AutoFixRuleStatus",
		domain_governance.AutoFixRuleStatus("").Values(),
		domain_governance.AllAutoFixRuleStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "DecisionStatus",
		domain_governance.DecisionStatus("").Values(),
		domain_governance.AllDecisionStatuses(),
		[]string{"active", "approved", "archived", "conceptual", "draft", "originated", "rejected", "under_review"})

	assertAllValuesValid(t, "DocEntryStatus",
		domain_governance.DocEntryStatus("").Values(),
		domain_governance.AllDocEntryStatuses(),
		[]string{"active", "archived", "conceptual", "deprecated", "draft", "error", "originated", "published", "review"})

	assertAllValuesValid(t, "EvolutionManagementStatus",
		domain_governance.EvolutionManagementStatus("").Values(),
		domain_governance.AllEvolutionManagementStatuses(),
		[]string{"active", "archived", "complete", "conceptual", "error", "originated", "planning"})

	assertAllValuesValid(t, "GlossaryTermRelationStatus",
		domain_governance.GlossaryTermRelationStatus("").Values(),
		domain_governance.AllGlossaryTermRelationStatuses(),
		[]string{"active", "archived", "conceptual", "error", "originated"})

	assertAllValuesValid(t, "GlossaryTermStatus",
		domain_governance.GlossaryTermStatus("").Values(),
		domain_governance.AllGlossaryTermStatuses(),
		[]string{"active", "archived", "conceptual", "error", "originated"})

	assertAllValuesValid(t, "ImpactAnalysisStatus",
		domain_governance.ImpactAnalysisStatus("").Values(),
		domain_governance.AllImpactAnalysisStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "LifecycleStatus",
		domain_governance.LifecycleStatus("").Values(),
		domain_governance.AllLifecycleStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "MaturationReportStatus",
		domain_governance.MaturationReportStatus("").Values(),
		domain_governance.AllMaturationReportStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "QuestionStatus",
		domain_governance.QuestionStatus("").Values(),
		domain_governance.AllQuestionStatuses(),
		[]string{"answered", "conceptual", "deferred", "error", "open", "originated", "resolved"})

	assertAllValuesValid(t, "TestCommandRuleStatus",
		domain_governance.TestCommandRuleStatus("").Values(),
		domain_governance.AllTestCommandRuleStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "VocabularySchemeStatus",
		domain_governance.VocabularySchemeStatus("").Values(),
		domain_governance.AllVocabularySchemeStatuses(),
		[]string{"active", "archived", "conceptual", "error", "originated"})

	mutated := domain_governance.AllDecisionStatuses()
	mutated[0] = domain_governance.DecisionStatus("tampered")
	assert.Equal(t, domain_governance.DecisionStatusActive, domain_governance.AllDecisionStatuses()[0])
}

func TestDomainGovernanceEnums_RejectInvalidValues(t *testing.T) {
	t.Parallel()

	invalid := []string{"", " ", "ACTIVE", "unknown", "pending_review", "active; DROP TABLE"}
	for _, bad := range invalid {
		assert.False(t, domain_governance.AutoFixRuleStatus(bad).IsValid())
		assert.False(t, domain_governance.DecisionStatus(bad).IsValid())
		assert.False(t, domain_governance.DocEntryStatus(bad).IsValid())
		assert.False(t, domain_governance.EvolutionManagementStatus(bad).IsValid())
		assert.False(t, domain_governance.GlossaryTermRelationStatus(bad).IsValid())
		assert.False(t, domain_governance.GlossaryTermStatus(bad).IsValid())
		assert.False(t, domain_governance.ImpactAnalysisStatus(bad).IsValid())
		assert.False(t, domain_governance.LifecycleStatus(bad).IsValid())
		assert.False(t, domain_governance.MaturationReportStatus(bad).IsValid())
		assert.False(t, domain_governance.QuestionStatus(bad).IsValid())
		assert.False(t, domain_governance.TestCommandRuleStatus(bad).IsValid())
		assert.False(t, domain_governance.VocabularySchemeStatus(bad).IsValid())
	}
}
