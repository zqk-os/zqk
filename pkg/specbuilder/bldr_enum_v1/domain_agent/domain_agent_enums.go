package domain_agent

// Consolidated Domain Agent & Team Enums.
// Owns concrete, typed status enums for agent architectures, agent feeds,
// agent onboarding preparations, agent skills, agent tasks, personas,
// prompt templates, roles, team configurations, and teams with zero
// dependencies on legacy bldr_enum_v1 micro-packages.

// AgentArchitectureStatus represents lifecycle states for agent architecture objects.
type AgentArchitectureStatus string

const (
	AgentArchitectureStatusActive         AgentArchitectureStatus = "active"
	AgentArchitectureStatusArchived       AgentArchitectureStatus = "archived"
	AgentArchitectureStatusConceptual     AgentArchitectureStatus = "conceptual"
	AgentArchitectureStatusDesign         AgentArchitectureStatus = "design"
	AgentArchitectureStatusError          AgentArchitectureStatus = "error"
	AgentArchitectureStatusImplementation AgentArchitectureStatus = "implementation"
	AgentArchitectureStatusOriginated     AgentArchitectureStatus = "originated"
)

// String returns the canonical string representation of the AgentArchitectureStatus.
func (s AgentArchitectureStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical AgentArchitectureStatus value.
func (s AgentArchitectureStatus) IsValid() bool {
	switch s {
	case AgentArchitectureStatusActive, AgentArchitectureStatusArchived, AgentArchitectureStatusConceptual,
		AgentArchitectureStatusDesign, AgentArchitectureStatusError, AgentArchitectureStatusImplementation,
		AgentArchitectureStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical AgentArchitectureStatus values in deterministic order.
func (AgentArchitectureStatus) Values() []AgentArchitectureStatus {
	return AllAgentArchitectureStatuses()
}

// AllAgentArchitectureStatuses returns all canonical AgentArchitectureStatus values in deterministic order.
func AllAgentArchitectureStatuses() []AgentArchitectureStatus {
	return []AgentArchitectureStatus{
		AgentArchitectureStatusActive,
		AgentArchitectureStatusArchived,
		AgentArchitectureStatusConceptual,
		AgentArchitectureStatusDesign,
		AgentArchitectureStatusError,
		AgentArchitectureStatusImplementation,
		AgentArchitectureStatusOriginated,
	}
}

// AgentFeedStatus represents lifecycle states for agent feed objects.
type AgentFeedStatus string

const (
	AgentFeedStatusActive     AgentFeedStatus = "active"
	AgentFeedStatusArchived   AgentFeedStatus = "archived"
	AgentFeedStatusConceptual AgentFeedStatus = "conceptual"
	AgentFeedStatusError      AgentFeedStatus = "error"
	AgentFeedStatusOriginated AgentFeedStatus = "originated"
)

// String returns the canonical string representation of the AgentFeedStatus.
func (s AgentFeedStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical AgentFeedStatus value.
func (s AgentFeedStatus) IsValid() bool {
	switch s {
	case AgentFeedStatusActive, AgentFeedStatusArchived, AgentFeedStatusConceptual,
		AgentFeedStatusError, AgentFeedStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical AgentFeedStatus values in deterministic order.
func (AgentFeedStatus) Values() []AgentFeedStatus {
	return AllAgentFeedStatuses()
}

// AllAgentFeedStatuses returns all canonical AgentFeedStatus values in deterministic order.
func AllAgentFeedStatuses() []AgentFeedStatus {
	return []AgentFeedStatus{
		AgentFeedStatusActive,
		AgentFeedStatusArchived,
		AgentFeedStatusConceptual,
		AgentFeedStatusError,
		AgentFeedStatusOriginated,
	}
}

// AgentOnboardingPreparationStatus represents lifecycle states for agent onboarding preparation objects.
type AgentOnboardingPreparationStatus string

const (
	AgentOnboardingPreparationStatusActive     AgentOnboardingPreparationStatus = "active"
	AgentOnboardingPreparationStatusArchived   AgentOnboardingPreparationStatus = "archived"
	AgentOnboardingPreparationStatusComplete   AgentOnboardingPreparationStatus = "complete"
	AgentOnboardingPreparationStatusConceptual AgentOnboardingPreparationStatus = "conceptual"
	AgentOnboardingPreparationStatusError      AgentOnboardingPreparationStatus = "error"
	AgentOnboardingPreparationStatusInProgress AgentOnboardingPreparationStatus = "in_progress"
	AgentOnboardingPreparationStatusOriginated AgentOnboardingPreparationStatus = "originated"
	AgentOnboardingPreparationStatusPending    AgentOnboardingPreparationStatus = "pending"
)

// String returns the canonical string representation of the AgentOnboardingPreparationStatus.
func (s AgentOnboardingPreparationStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical AgentOnboardingPreparationStatus value.
func (s AgentOnboardingPreparationStatus) IsValid() bool {
	switch s {
	case AgentOnboardingPreparationStatusActive, AgentOnboardingPreparationStatusArchived,
		AgentOnboardingPreparationStatusComplete, AgentOnboardingPreparationStatusConceptual,
		AgentOnboardingPreparationStatusError, AgentOnboardingPreparationStatusInProgress,
		AgentOnboardingPreparationStatusOriginated, AgentOnboardingPreparationStatusPending:
		return true
	default:
		return false
	}
}

// Values returns all canonical AgentOnboardingPreparationStatus values in deterministic order.
func (AgentOnboardingPreparationStatus) Values() []AgentOnboardingPreparationStatus {
	return AllAgentOnboardingPreparationStatuses()
}

// AllAgentOnboardingPreparationStatuses returns all canonical AgentOnboardingPreparationStatus values in deterministic order.
func AllAgentOnboardingPreparationStatuses() []AgentOnboardingPreparationStatus {
	return []AgentOnboardingPreparationStatus{
		AgentOnboardingPreparationStatusActive,
		AgentOnboardingPreparationStatusArchived,
		AgentOnboardingPreparationStatusComplete,
		AgentOnboardingPreparationStatusConceptual,
		AgentOnboardingPreparationStatusError,
		AgentOnboardingPreparationStatusInProgress,
		AgentOnboardingPreparationStatusOriginated,
		AgentOnboardingPreparationStatusPending,
	}
}

// AgentSkillStatus represents lifecycle states for agent skill objects.
type AgentSkillStatus string

const (
	AgentSkillStatusApproved    AgentSkillStatus = "approved"
	AgentSkillStatusArchived    AgentSkillStatus = "archived"
	AgentSkillStatusConceptual  AgentSkillStatus = "conceptual"
	AgentSkillStatusError       AgentSkillStatus = "error"
	AgentSkillStatusImplemented AgentSkillStatus = "implemented"
	AgentSkillStatusInProgress  AgentSkillStatus = "in_progress"
	AgentSkillStatusOriginated  AgentSkillStatus = "originated"
	AgentSkillStatusProposed    AgentSkillStatus = "proposed"
)

// String returns the canonical string representation of the AgentSkillStatus.
func (s AgentSkillStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical AgentSkillStatus value.
func (s AgentSkillStatus) IsValid() bool {
	switch s {
	case AgentSkillStatusApproved, AgentSkillStatusArchived, AgentSkillStatusConceptual,
		AgentSkillStatusError, AgentSkillStatusImplemented, AgentSkillStatusInProgress,
		AgentSkillStatusOriginated, AgentSkillStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical AgentSkillStatus values in deterministic order.
func (AgentSkillStatus) Values() []AgentSkillStatus {
	return AllAgentSkillStatuses()
}

// AllAgentSkillStatuses returns all canonical AgentSkillStatus values in deterministic order.
func AllAgentSkillStatuses() []AgentSkillStatus {
	return []AgentSkillStatus{
		AgentSkillStatusApproved,
		AgentSkillStatusArchived,
		AgentSkillStatusConceptual,
		AgentSkillStatusError,
		AgentSkillStatusImplemented,
		AgentSkillStatusInProgress,
		AgentSkillStatusOriginated,
		AgentSkillStatusProposed,
	}
}

// AgentTaskStatus represents lifecycle states for agent task objects.
type AgentTaskStatus string

const (
	AgentTaskStatusApproved            AgentTaskStatus = "approved"
	AgentTaskStatusArchived            AgentTaskStatus = "archived"
	AgentTaskStatusConceptual          AgentTaskStatus = "conceptual"
	AgentTaskStatusError               AgentTaskStatus = "error"
	AgentTaskStatusImplemented         AgentTaskStatus = "implemented"
	AgentTaskStatusInProgress          AgentTaskStatus = "in_progress"
	AgentTaskStatusOriginated          AgentTaskStatus = "originated"
	AgentTaskStatusPendingVerification AgentTaskStatus = "pending_verification"
	AgentTaskStatusProposed            AgentTaskStatus = "proposed"
)

// String returns the canonical string representation of the AgentTaskStatus.
func (s AgentTaskStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical AgentTaskStatus value.
func (s AgentTaskStatus) IsValid() bool {
	switch s {
	case AgentTaskStatusApproved, AgentTaskStatusArchived, AgentTaskStatusConceptual,
		AgentTaskStatusError, AgentTaskStatusImplemented, AgentTaskStatusInProgress,
		AgentTaskStatusOriginated, AgentTaskStatusPendingVerification, AgentTaskStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical AgentTaskStatus values in deterministic order.
func (AgentTaskStatus) Values() []AgentTaskStatus {
	return AllAgentTaskStatuses()
}

// AllAgentTaskStatuses returns all canonical AgentTaskStatus values in deterministic order.
func AllAgentTaskStatuses() []AgentTaskStatus {
	return []AgentTaskStatus{
		AgentTaskStatusApproved,
		AgentTaskStatusArchived,
		AgentTaskStatusConceptual,
		AgentTaskStatusError,
		AgentTaskStatusImplemented,
		AgentTaskStatusInProgress,
		AgentTaskStatusOriginated,
		AgentTaskStatusPendingVerification,
		AgentTaskStatusProposed,
	}
}

// PersonaStatus represents lifecycle states for agent persona objects.
type PersonaStatus string

const (
	PersonaStatusApproved    PersonaStatus = "approved"
	PersonaStatusArchived    PersonaStatus = "archived"
	PersonaStatusConceptual  PersonaStatus = "conceptual"
	PersonaStatusError       PersonaStatus = "error"
	PersonaStatusImplemented PersonaStatus = "implemented"
	PersonaStatusInProgress  PersonaStatus = "in_progress"
	PersonaStatusOriginated  PersonaStatus = "originated"
	PersonaStatusProposed    PersonaStatus = "proposed"
)

// String returns the canonical string representation of the PersonaStatus.
func (s PersonaStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical PersonaStatus value.
func (s PersonaStatus) IsValid() bool {
	switch s {
	case PersonaStatusApproved, PersonaStatusArchived, PersonaStatusConceptual,
		PersonaStatusError, PersonaStatusImplemented, PersonaStatusInProgress,
		PersonaStatusOriginated, PersonaStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical PersonaStatus values in deterministic order.
func (PersonaStatus) Values() []PersonaStatus {
	return AllPersonaStatuses()
}

// AllPersonaStatuses returns all canonical PersonaStatus values in deterministic order.
func AllPersonaStatuses() []PersonaStatus {
	return []PersonaStatus{
		PersonaStatusApproved,
		PersonaStatusArchived,
		PersonaStatusConceptual,
		PersonaStatusError,
		PersonaStatusImplemented,
		PersonaStatusInProgress,
		PersonaStatusOriginated,
		PersonaStatusProposed,
	}
}

// PromptTemplateStatus represents lifecycle states for prompt template objects.
type PromptTemplateStatus string

const (
	PromptTemplateStatusActive     PromptTemplateStatus = "active"
	PromptTemplateStatusArchived   PromptTemplateStatus = "archived"
	PromptTemplateStatusConceptual PromptTemplateStatus = "conceptual"
	PromptTemplateStatusDeprecated PromptTemplateStatus = "deprecated"
	PromptTemplateStatusDraft      PromptTemplateStatus = "draft"
	PromptTemplateStatusError      PromptTemplateStatus = "error"
	PromptTemplateStatusOriginated PromptTemplateStatus = "originated"
)

// String returns the canonical string representation of the PromptTemplateStatus.
func (s PromptTemplateStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical PromptTemplateStatus value.
func (s PromptTemplateStatus) IsValid() bool {
	switch s {
	case PromptTemplateStatusActive, PromptTemplateStatusArchived, PromptTemplateStatusConceptual,
		PromptTemplateStatusDeprecated, PromptTemplateStatusDraft, PromptTemplateStatusError,
		PromptTemplateStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical PromptTemplateStatus values in deterministic order.
func (PromptTemplateStatus) Values() []PromptTemplateStatus {
	return AllPromptTemplateStatuses()
}

// AllPromptTemplateStatuses returns all canonical PromptTemplateStatus values in deterministic order.
func AllPromptTemplateStatuses() []PromptTemplateStatus {
	return []PromptTemplateStatus{
		PromptTemplateStatusActive,
		PromptTemplateStatusArchived,
		PromptTemplateStatusConceptual,
		PromptTemplateStatusDeprecated,
		PromptTemplateStatusDraft,
		PromptTemplateStatusError,
		PromptTemplateStatusOriginated,
	}
}

// RoleStatus represents lifecycle states for role objects.
type RoleStatus string

const (
	RoleStatusActive     RoleStatus = "active"
	RoleStatusArchived   RoleStatus = "archived"
	RoleStatusConceptual RoleStatus = "conceptual"
	RoleStatusDraft      RoleStatus = "draft"
	RoleStatusError      RoleStatus = "error"
	RoleStatusOriginated RoleStatus = "originated"
)

// String returns the canonical string representation of the RoleStatus.
func (s RoleStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical RoleStatus value.
func (s RoleStatus) IsValid() bool {
	switch s {
	case RoleStatusActive, RoleStatusArchived, RoleStatusConceptual,
		RoleStatusDraft, RoleStatusError, RoleStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical RoleStatus values in deterministic order.
func (RoleStatus) Values() []RoleStatus {
	return AllRoleStatuses()
}

// AllRoleStatuses returns all canonical RoleStatus values in deterministic order.
func AllRoleStatuses() []RoleStatus {
	return []RoleStatus{
		RoleStatusActive,
		RoleStatusArchived,
		RoleStatusConceptual,
		RoleStatusDraft,
		RoleStatusError,
		RoleStatusOriginated,
	}
}

// TeamConfigurationStatus represents lifecycle states for team configuration objects.
type TeamConfigurationStatus string

const (
	TeamConfigurationStatusApproved    TeamConfigurationStatus = "approved"
	TeamConfigurationStatusArchived    TeamConfigurationStatus = "archived"
	TeamConfigurationStatusConceptual  TeamConfigurationStatus = "conceptual"
	TeamConfigurationStatusError       TeamConfigurationStatus = "error"
	TeamConfigurationStatusImplemented TeamConfigurationStatus = "implemented"
	TeamConfigurationStatusInProgress  TeamConfigurationStatus = "in_progress"
	TeamConfigurationStatusOriginated  TeamConfigurationStatus = "originated"
	TeamConfigurationStatusProposed    TeamConfigurationStatus = "proposed"
)

// String returns the canonical string representation of the TeamConfigurationStatus.
func (s TeamConfigurationStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical TeamConfigurationStatus value.
func (s TeamConfigurationStatus) IsValid() bool {
	switch s {
	case TeamConfigurationStatusApproved, TeamConfigurationStatusArchived, TeamConfigurationStatusConceptual,
		TeamConfigurationStatusError, TeamConfigurationStatusImplemented, TeamConfigurationStatusInProgress,
		TeamConfigurationStatusOriginated, TeamConfigurationStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical TeamConfigurationStatus values in deterministic order.
func (TeamConfigurationStatus) Values() []TeamConfigurationStatus {
	return AllTeamConfigurationStatuses()
}

// AllTeamConfigurationStatuses returns all canonical TeamConfigurationStatus values in deterministic order.
func AllTeamConfigurationStatuses() []TeamConfigurationStatus {
	return []TeamConfigurationStatus{
		TeamConfigurationStatusApproved,
		TeamConfigurationStatusArchived,
		TeamConfigurationStatusConceptual,
		TeamConfigurationStatusError,
		TeamConfigurationStatusImplemented,
		TeamConfigurationStatusInProgress,
		TeamConfigurationStatusOriginated,
		TeamConfigurationStatusProposed,
	}
}

// TeamStatus represents lifecycle states for team objects.
type TeamStatus string

const (
	TeamStatusApproved    TeamStatus = "approved"
	TeamStatusArchived    TeamStatus = "archived"
	TeamStatusConceptual  TeamStatus = "conceptual"
	TeamStatusError       TeamStatus = "error"
	TeamStatusImplemented TeamStatus = "implemented"
	TeamStatusInProgress  TeamStatus = "in_progress"
	TeamStatusOriginated  TeamStatus = "originated"
	TeamStatusProposed    TeamStatus = "proposed"
)

// String returns the canonical string representation of the TeamStatus.
func (s TeamStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical TeamStatus value.
func (s TeamStatus) IsValid() bool {
	switch s {
	case TeamStatusApproved, TeamStatusArchived, TeamStatusConceptual,
		TeamStatusError, TeamStatusImplemented, TeamStatusInProgress,
		TeamStatusOriginated, TeamStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical TeamStatus values in deterministic order.
func (TeamStatus) Values() []TeamStatus {
	return AllTeamStatuses()
}

// AllTeamStatuses returns all canonical TeamStatus values in deterministic order.
func AllTeamStatuses() []TeamStatus {
	return []TeamStatus{
		TeamStatusApproved,
		TeamStatusArchived,
		TeamStatusConceptual,
		TeamStatusError,
		TeamStatusImplemented,
		TeamStatusInProgress,
		TeamStatusOriginated,
		TeamStatusProposed,
	}
}
