package domain_agent_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_agent"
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

func TestDomainAgentEnums_AllValuesAndDefensiveCopy(t *testing.T) {
	t.Parallel()

	assertAllValuesValid(t, "AgentArchitectureStatus",
		domain_agent.AgentArchitectureStatus("").Values(),
		domain_agent.AllAgentArchitectureStatuses(),
		[]string{"active", "archived", "conceptual", "design", "error", "implementation", "originated"})

	assertAllValuesValid(t, "AgentFeedStatus",
		domain_agent.AgentFeedStatus("").Values(),
		domain_agent.AllAgentFeedStatuses(),
		[]string{"active", "archived", "conceptual", "error", "originated"})

	assertAllValuesValid(t, "AgentOnboardingPreparationStatus",
		domain_agent.AgentOnboardingPreparationStatus("").Values(),
		domain_agent.AllAgentOnboardingPreparationStatuses(),
		[]string{"active", "archived", "complete", "conceptual", "error", "in_progress", "originated", "pending"})

	assertAllValuesValid(t, "AgentSkillStatus",
		domain_agent.AgentSkillStatus("").Values(),
		domain_agent.AllAgentSkillStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "AgentTaskStatus",
		domain_agent.AgentTaskStatus("").Values(),
		domain_agent.AllAgentTaskStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "pending_verification", "proposed"})

	assertAllValuesValid(t, "PersonaStatus",
		domain_agent.PersonaStatus("").Values(),
		domain_agent.AllPersonaStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "PromptTemplateStatus",
		domain_agent.PromptTemplateStatus("").Values(),
		domain_agent.AllPromptTemplateStatuses(),
		[]string{"active", "archived", "conceptual", "deprecated", "draft", "error", "originated"})

	assertAllValuesValid(t, "RoleStatus",
		domain_agent.RoleStatus("").Values(),
		domain_agent.AllRoleStatuses(),
		[]string{"active", "archived", "conceptual", "draft", "error", "originated"})

	assertAllValuesValid(t, "TeamConfigurationStatus",
		domain_agent.TeamConfigurationStatus("").Values(),
		domain_agent.AllTeamConfigurationStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	assertAllValuesValid(t, "TeamStatus",
		domain_agent.TeamStatus("").Values(),
		domain_agent.AllTeamStatuses(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"})

	mutated := domain_agent.AllAgentTaskStatuses()
	mutated[0] = domain_agent.AgentTaskStatus("tampered")
	assert.Equal(t, domain_agent.AgentTaskStatusApproved, domain_agent.AllAgentTaskStatuses()[0])
}

func TestDomainAgentEnums_RejectInvalidValues(t *testing.T) {
	t.Parallel()

	invalid := []string{"", " ", "ACTIVE", "unknown", "pending_review", "active; DROP TABLE"}
	for _, bad := range invalid {
		assert.False(t, domain_agent.AgentArchitectureStatus(bad).IsValid())
		assert.False(t, domain_agent.AgentFeedStatus(bad).IsValid())
		assert.False(t, domain_agent.AgentOnboardingPreparationStatus(bad).IsValid())
		assert.False(t, domain_agent.AgentSkillStatus(bad).IsValid())
		assert.False(t, domain_agent.AgentTaskStatus(bad).IsValid())
		assert.False(t, domain_agent.PersonaStatus(bad).IsValid())
		assert.False(t, domain_agent.PromptTemplateStatus(bad).IsValid())
		assert.False(t, domain_agent.RoleStatus(bad).IsValid())
		assert.False(t, domain_agent.TeamConfigurationStatus(bad).IsValid())
		assert.False(t, domain_agent.TeamStatus(bad).IsValid())
	}
}
