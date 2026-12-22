package domain_platform

// Consolidated Domain Platform Enums.
// Owns concrete, typed platform audit, policy, rule, and scheduler job enums
// with zero dependencies on legacy bldr_enum_v1 micro-packages.

// AuditStatus represents lifecycle states for audit events.
type AuditStatus string

const (
	AuditStatusArchived   AuditStatus = "archived"
	AuditStatusCompleted  AuditStatus = "completed"
	AuditStatusConceptual AuditStatus = "conceptual"
	AuditStatusError      AuditStatus = "error"
	AuditStatusFailed     AuditStatus = "failed"
	AuditStatusOriginated AuditStatus = "originated"
	AuditStatusPending    AuditStatus = "pending"
	AuditStatusReverted   AuditStatus = "reverted"
)

// String returns the canonical string representation of the AuditStatus.
func (s AuditStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical AuditStatus value.
func (s AuditStatus) IsValid() bool {
	switch s {
	case AuditStatusArchived, AuditStatusCompleted, AuditStatusConceptual, AuditStatusError,
		AuditStatusFailed, AuditStatusOriginated, AuditStatusPending, AuditStatusReverted:
		return true
	default:
		return false
	}
}

// Values returns all canonical AuditStatus values in deterministic order.
func (AuditStatus) Values() []AuditStatus {
	return []AuditStatus{
		AuditStatusArchived,
		AuditStatusCompleted,
		AuditStatusConceptual,
		AuditStatusError,
		AuditStatusFailed,
		AuditStatusOriginated,
		AuditStatusPending,
		AuditStatusReverted,
	}
}

// PolicyStatus represents lifecycle states for system and security policies.
type PolicyStatus string

const (
	PolicyStatusActive      PolicyStatus = "active"
	PolicyStatusArchived    PolicyStatus = "archived"
	PolicyStatusConceptual  PolicyStatus = "conceptual"
	PolicyStatusDeprecated  PolicyStatus = "deprecated"
	PolicyStatusDraft       PolicyStatus = "draft"
	PolicyStatusOriginated  PolicyStatus = "originated"
	PolicyStatusSuperseded  PolicyStatus = "superseded"
	PolicyStatusUnderReview PolicyStatus = "under_review"
)

// String returns the canonical string representation of the PolicyStatus.
func (s PolicyStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical PolicyStatus value.
func (s PolicyStatus) IsValid() bool {
	switch s {
	case PolicyStatusActive, PolicyStatusArchived, PolicyStatusConceptual, PolicyStatusDeprecated,
		PolicyStatusDraft, PolicyStatusOriginated, PolicyStatusSuperseded, PolicyStatusUnderReview:
		return true
	default:
		return false
	}
}

// Values returns all canonical PolicyStatus values in deterministic order.
func (PolicyStatus) Values() []PolicyStatus {
	return []PolicyStatus{
		PolicyStatusActive,
		PolicyStatusArchived,
		PolicyStatusConceptual,
		PolicyStatusDeprecated,
		PolicyStatusDraft,
		PolicyStatusOriginated,
		PolicyStatusSuperseded,
		PolicyStatusUnderReview,
	}
}

// RuleStatus represents lifecycle states for validation and auto-fix rules.
type RuleStatus string

const (
	RuleStatusApproved    RuleStatus = "approved"
	RuleStatusArchived    RuleStatus = "archived"
	RuleStatusConceptual  RuleStatus = "conceptual"
	RuleStatusError       RuleStatus = "error"
	RuleStatusImplemented RuleStatus = "implemented"
	RuleStatusInProgress  RuleStatus = "in_progress"
	RuleStatusOriginated  RuleStatus = "originated"
	RuleStatusProposed    RuleStatus = "proposed"
)

// String returns the canonical string representation of the RuleStatus.
func (s RuleStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical RuleStatus value.
func (s RuleStatus) IsValid() bool {
	switch s {
	case RuleStatusApproved, RuleStatusArchived, RuleStatusConceptual, RuleStatusError,
		RuleStatusImplemented, RuleStatusInProgress, RuleStatusOriginated, RuleStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical RuleStatus values in deterministic order.
func (RuleStatus) Values() []RuleStatus {
	return []RuleStatus{
		RuleStatusApproved,
		RuleStatusArchived,
		RuleStatusConceptual,
		RuleStatusError,
		RuleStatusImplemented,
		RuleStatusInProgress,
		RuleStatusOriginated,
		RuleStatusProposed,
	}
}

// SchedulerJobStatus represents execution states for background scheduler jobs.
type SchedulerJobStatus string

const (
	SchedulerJobStatusActive     SchedulerJobStatus = "active"
	SchedulerJobStatusArchived   SchedulerJobStatus = "archived"
	SchedulerJobStatusConceptual SchedulerJobStatus = "conceptual"
	SchedulerJobStatusDisabled   SchedulerJobStatus = "disabled"
	SchedulerJobStatusError      SchedulerJobStatus = "error"
	SchedulerJobStatusOriginated SchedulerJobStatus = "originated"
	SchedulerJobStatusPending    SchedulerJobStatus = "pending"
)

// String returns the canonical string representation of the SchedulerJobStatus.
func (s SchedulerJobStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical SchedulerJobStatus value.
func (s SchedulerJobStatus) IsValid() bool {
	switch s {
	case SchedulerJobStatusActive, SchedulerJobStatusArchived, SchedulerJobStatusConceptual, SchedulerJobStatusDisabled,
		SchedulerJobStatusError, SchedulerJobStatusOriginated, SchedulerJobStatusPending:
		return true
	default:
		return false
	}
}

// Values returns all canonical SchedulerJobStatus values in deterministic order.
func (SchedulerJobStatus) Values() []SchedulerJobStatus {
	return []SchedulerJobStatus{
		SchedulerJobStatusActive,
		SchedulerJobStatusArchived,
		SchedulerJobStatusConceptual,
		SchedulerJobStatusDisabled,
		SchedulerJobStatusError,
		SchedulerJobStatusOriginated,
		SchedulerJobStatusPending,
	}
}
