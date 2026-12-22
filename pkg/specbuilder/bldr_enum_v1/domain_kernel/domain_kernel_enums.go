package domain_kernel

// Consolidated Domain Kernel Enums.
// Owns concrete, typed kernel lifecycle, priority, source, account, QA, and session enums
// with zero dependencies on legacy bldr_enum_v1 micro-packages.

// Plane represents the CAS membrane lifecycle plane.
type Plane string

const (
	PlaneApoptotic Plane = "apoptotic"
	PlaneDraft     Plane = "draft"
	PlanePromoted  Plane = "promoted"
	PlaneStaged    Plane = "staged"
)

// String returns the canonical string representation of the Plane.
func (p Plane) String() string {
	return string(p)
}

// IsValid reports whether p is a canonical Plane value.
func (p Plane) IsValid() bool {
	switch p {
	case PlaneApoptotic, PlaneDraft, PlanePromoted, PlaneStaged:
		return true
	default:
		return false
	}
}

// Values returns all canonical Plane values in deterministic order.
func (Plane) Values() []Plane {
	return []Plane{
		PlaneApoptotic,
		PlaneDraft,
		PlanePromoted,
		PlaneStaged,
	}
}

// PriorityTier represents ontological priority categorization.
type PriorityTier string

const (
	PriorityTierP0 PriorityTier = "P0"
	PriorityTierP1 PriorityTier = "P1"
	PriorityTierP2 PriorityTier = "P2"
	PriorityTierP3 PriorityTier = "P3"
)

// String returns the canonical string representation of the PriorityTier.
func (p PriorityTier) String() string {
	return string(p)
}

// IsValid reports whether p is a canonical PriorityTier value.
func (p PriorityTier) IsValid() bool {
	switch p {
	case PriorityTierP0, PriorityTierP1, PriorityTierP2, PriorityTierP3:
		return true
	default:
		return false
	}
}

// Values returns all canonical PriorityTier values in deterministic order.
func (PriorityTier) Values() []PriorityTier {
	return []PriorityTier{
		PriorityTierP0,
		PriorityTierP1,
		PriorityTierP2,
		PriorityTierP3,
	}
}

// SourceType represents the origin channel for kernel objects.
type SourceType string

const (
	SourceTypeExternal SourceType = "external"
	SourceTypeImported SourceType = "imported"
	SourceTypeInternal SourceType = "internal"
)

// String returns the canonical string representation of the SourceType.
func (s SourceType) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical SourceType value.
func (s SourceType) IsValid() bool {
	switch s {
	case SourceTypeExternal, SourceTypeImported, SourceTypeInternal:
		return true
	default:
		return false
	}
}

// Values returns all canonical SourceType values in deterministic order.
func (SourceType) Values() []SourceType {
	return []SourceType{
		SourceTypeExternal,
		SourceTypeImported,
		SourceTypeInternal,
	}
}

// AccountStatus represents lifecycle states for Account objects.
type AccountStatus string

const (
	AccountStatusActive     AccountStatus = "active"
	AccountStatusConceptual AccountStatus = "conceptual"
	AccountStatusInactive   AccountStatus = "inactive"
	AccountStatusOriginated AccountStatus = "originated"
	AccountStatusSuspended  AccountStatus = "suspended"
)

// String returns the canonical string representation of the AccountStatus.
func (s AccountStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical AccountStatus value.
func (s AccountStatus) IsValid() bool {
	switch s {
	case AccountStatusActive, AccountStatusConceptual, AccountStatusInactive, AccountStatusOriginated, AccountStatusSuspended:
		return true
	default:
		return false
	}
}

// Values returns all canonical AccountStatus values in deterministic order.
func (AccountStatus) Values() []AccountStatus {
	return []AccountStatus{
		AccountStatusActive,
		AccountStatusConceptual,
		AccountStatusInactive,
		AccountStatusOriginated,
		AccountStatusSuspended,
	}
}

// QASuccessStatus represents the verification lifecycle states for QA success tokens.
type QASuccessStatus string

const (
	QASuccessStatusArchived   QASuccessStatus = "archived"
	QASuccessStatusConceptual QASuccessStatus = "conceptual"
	QASuccessStatusFailure    QASuccessStatus = "failure"
	QASuccessStatusOriginated QASuccessStatus = "originated"
	QASuccessStatusSuccess    QASuccessStatus = "success"
)

// String returns the canonical string representation of the QASuccessStatus.
func (s QASuccessStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical QASuccessStatus value.
func (s QASuccessStatus) IsValid() bool {
	switch s {
	case QASuccessStatusArchived, QASuccessStatusConceptual, QASuccessStatusFailure, QASuccessStatusOriginated, QASuccessStatusSuccess:
		return true
	default:
		return false
	}
}

// Values returns all canonical QASuccessStatus values in deterministic order.
func (QASuccessStatus) Values() []QASuccessStatus {
	return []QASuccessStatus{
		QASuccessStatusArchived,
		QASuccessStatusConceptual,
		QASuccessStatusFailure,
		QASuccessStatusOriginated,
		QASuccessStatusSuccess,
	}
}

// ZqkSessionStatus represents runtime state transitions for agent sessions.
type ZqkSessionStatus string

const (
	SessionStatusActive     ZqkSessionStatus = "active"
	SessionStatusArchived   ZqkSessionStatus = "archived"
	SessionStatusCompleted  ZqkSessionStatus = "completed"
	SessionStatusConceptual ZqkSessionStatus = "conceptual"
	SessionStatusError      ZqkSessionStatus = "error"
	SessionStatusOriginated ZqkSessionStatus = "originated"
)

// String returns the canonical string representation of the ZqkSessionStatus.
func (s ZqkSessionStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical ZqkSessionStatus value.
func (s ZqkSessionStatus) IsValid() bool {
	switch s {
	case SessionStatusActive, SessionStatusArchived, SessionStatusCompleted, SessionStatusConceptual, SessionStatusError, SessionStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical ZqkSessionStatus values in deterministic order.
func (ZqkSessionStatus) Values() []ZqkSessionStatus {
	return []ZqkSessionStatus{
		SessionStatusActive,
		SessionStatusArchived,
		SessionStatusCompleted,
		SessionStatusConceptual,
		SessionStatusError,
		SessionStatusOriginated,
	}
}
