package domain_infra

// Consolidated Domain Infrastructure, Security & Schema Enums.
// Owns concrete, typed status enums for core infrastructure, security, integrity,
// journaling, namespace, and schema specification kinds with zero dependencies
// on legacy bldr_enum_v1 micro-packages.

// TDEEnvelopeStatus represents lifecycle states for internal TDE envelope objects.
type TDEEnvelopeStatus string

const (
	TDEEnvelopeStatusApproved   TDEEnvelopeStatus = "approved"
	TDEEnvelopeStatusConceptual TDEEnvelopeStatus = "conceptual"
	TDEEnvelopeStatusError      TDEEnvelopeStatus = "error"
	TDEEnvelopeStatusOriginated TDEEnvelopeStatus = "originated"
	TDEEnvelopeStatusPending    TDEEnvelopeStatus = "pending"
	TDEEnvelopeStatusRejected   TDEEnvelopeStatus = "rejected"
)

// String returns the canonical string representation of the TDEEnvelopeStatus.
func (s TDEEnvelopeStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical TDEEnvelopeStatus value.
func (s TDEEnvelopeStatus) IsValid() bool {
	switch s {
	case TDEEnvelopeStatusApproved, TDEEnvelopeStatusConceptual, TDEEnvelopeStatusError,
		TDEEnvelopeStatusOriginated, TDEEnvelopeStatusPending, TDEEnvelopeStatusRejected:
		return true
	default:
		return false
	}
}

// Values returns all canonical TDEEnvelopeStatus values in deterministic order.
func (TDEEnvelopeStatus) Values() []TDEEnvelopeStatus {
	return []TDEEnvelopeStatus{
		TDEEnvelopeStatusApproved,
		TDEEnvelopeStatusConceptual,
		TDEEnvelopeStatusError,
		TDEEnvelopeStatusOriginated,
		TDEEnvelopeStatusPending,
		TDEEnvelopeStatusRejected,
	}
}

// AllTDEEnvelopeStatuses returns all canonical TDEEnvelopeStatus values in deterministic order.
func AllTDEEnvelopeStatuses() []TDEEnvelopeStatus {
	return TDEEnvelopeStatus("").Values()
}

// AuditEventAggregationStatus represents lifecycle states for audit event aggregations.
type AuditEventAggregationStatus string

const (
	AuditEventAggregationStatusAggregated  AuditEventAggregationStatus = "aggregated"
	AuditEventAggregationStatusAggregating AuditEventAggregationStatus = "aggregating"
	AuditEventAggregationStatusArchived    AuditEventAggregationStatus = "archived"
	AuditEventAggregationStatusConceptual  AuditEventAggregationStatus = "conceptual"
	AuditEventAggregationStatusDeleted     AuditEventAggregationStatus = "deleted"
	AuditEventAggregationStatusOriginated  AuditEventAggregationStatus = "originated"
	AuditEventAggregationStatusPending     AuditEventAggregationStatus = "pending"
)

// String returns the canonical string representation of the AuditEventAggregationStatus.
func (s AuditEventAggregationStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical AuditEventAggregationStatus value.
func (s AuditEventAggregationStatus) IsValid() bool {
	switch s {
	case AuditEventAggregationStatusAggregated, AuditEventAggregationStatusAggregating,
		AuditEventAggregationStatusArchived, AuditEventAggregationStatusConceptual,
		AuditEventAggregationStatusDeleted, AuditEventAggregationStatusOriginated,
		AuditEventAggregationStatusPending:
		return true
	default:
		return false
	}
}

// Values returns all canonical AuditEventAggregationStatus values in deterministic order.
func (AuditEventAggregationStatus) Values() []AuditEventAggregationStatus {
	return []AuditEventAggregationStatus{
		AuditEventAggregationStatusAggregated,
		AuditEventAggregationStatusAggregating,
		AuditEventAggregationStatusArchived,
		AuditEventAggregationStatusConceptual,
		AuditEventAggregationStatusDeleted,
		AuditEventAggregationStatusOriginated,
		AuditEventAggregationStatusPending,
	}
}

// AllAuditEventAggregationStatuses returns all canonical AuditEventAggregationStatus values in deterministic order.
func AllAuditEventAggregationStatuses() []AuditEventAggregationStatus {
	return AuditEventAggregationStatus("").Values()
}

// AuthStrategyStatus represents lifecycle states for authentication strategies.
type AuthStrategyStatus string

const (
	AuthStrategyStatusActive     AuthStrategyStatus = "active"
	AuthStrategyStatusArchived   AuthStrategyStatus = "archived"
	AuthStrategyStatusConceptual AuthStrategyStatus = "conceptual"
	AuthStrategyStatusDisabled   AuthStrategyStatus = "disabled"
	AuthStrategyStatusError      AuthStrategyStatus = "error"
	AuthStrategyStatusOriginated AuthStrategyStatus = "originated"
)

// String returns the canonical string representation of the AuthStrategyStatus.
func (s AuthStrategyStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical AuthStrategyStatus value.
func (s AuthStrategyStatus) IsValid() bool {
	switch s {
	case AuthStrategyStatusActive, AuthStrategyStatusArchived, AuthStrategyStatusConceptual,
		AuthStrategyStatusDisabled, AuthStrategyStatusError, AuthStrategyStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical AuthStrategyStatus values in deterministic order.
func (AuthStrategyStatus) Values() []AuthStrategyStatus {
	return []AuthStrategyStatus{
		AuthStrategyStatusActive,
		AuthStrategyStatusArchived,
		AuthStrategyStatusConceptual,
		AuthStrategyStatusDisabled,
		AuthStrategyStatusError,
		AuthStrategyStatusOriginated,
	}
}

// AllAuthStrategyStatuses returns all canonical AuthStrategyStatus values in deterministic order.
func AllAuthStrategyStatuses() []AuthStrategyStatus {
	return AuthStrategyStatus("").Values()
}

// BucketingStrategyStatus represents lifecycle states for bucketing strategies.
type BucketingStrategyStatus string

const (
	BucketingStrategyStatusActive     BucketingStrategyStatus = "active"
	BucketingStrategyStatusArchived   BucketingStrategyStatus = "archived"
	BucketingStrategyStatusConceptual BucketingStrategyStatus = "conceptual"
	BucketingStrategyStatusError      BucketingStrategyStatus = "error"
	BucketingStrategyStatusOriginated BucketingStrategyStatus = "originated"
)

// String returns the canonical string representation of the BucketingStrategyStatus.
func (s BucketingStrategyStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical BucketingStrategyStatus value.
func (s BucketingStrategyStatus) IsValid() bool {
	switch s {
	case BucketingStrategyStatusActive, BucketingStrategyStatusArchived,
		BucketingStrategyStatusConceptual, BucketingStrategyStatusError,
		BucketingStrategyStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical BucketingStrategyStatus values in deterministic order.
func (BucketingStrategyStatus) Values() []BucketingStrategyStatus {
	return []BucketingStrategyStatus{
		BucketingStrategyStatusActive,
		BucketingStrategyStatusArchived,
		BucketingStrategyStatusConceptual,
		BucketingStrategyStatusError,
		BucketingStrategyStatusOriginated,
	}
}

// AllBucketingStrategyStatuses returns all canonical BucketingStrategyStatus values in deterministic order.
func AllBucketingStrategyStatuses() []BucketingStrategyStatus {
	return BucketingStrategyStatus("").Values()
}

// CertificateStatus represents lifecycle states for cryptographic certificates.
type CertificateStatus string

const (
	CertificateStatusApproved    CertificateStatus = "approved"
	CertificateStatusArchived    CertificateStatus = "archived"
	CertificateStatusConceptual  CertificateStatus = "conceptual"
	CertificateStatusError       CertificateStatus = "error"
	CertificateStatusImplemented CertificateStatus = "implemented"
	CertificateStatusInProgress  CertificateStatus = "in_progress"
	CertificateStatusOriginated  CertificateStatus = "originated"
	CertificateStatusProposed    CertificateStatus = "proposed"
)

// String returns the canonical string representation of the CertificateStatus.
func (s CertificateStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical CertificateStatus value.
func (s CertificateStatus) IsValid() bool {
	switch s {
	case CertificateStatusApproved, CertificateStatusArchived, CertificateStatusConceptual,
		CertificateStatusError, CertificateStatusImplemented, CertificateStatusInProgress,
		CertificateStatusOriginated, CertificateStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical CertificateStatus values in deterministic order.
func (CertificateStatus) Values() []CertificateStatus {
	return []CertificateStatus{
		CertificateStatusApproved,
		CertificateStatusArchived,
		CertificateStatusConceptual,
		CertificateStatusError,
		CertificateStatusImplemented,
		CertificateStatusInProgress,
		CertificateStatusOriginated,
		CertificateStatusProposed,
	}
}

// AllCertificateStatuses returns all canonical CertificateStatus values in deterministic order.
func AllCertificateStatuses() []CertificateStatus {
	return CertificateStatus("").Values()
}

// ChangeJournalEntryStatus represents lifecycle states for change journal entries.
type ChangeJournalEntryStatus string

const (
	ChangeJournalEntryStatusAggregated ChangeJournalEntryStatus = "aggregated"
	ChangeJournalEntryStatusArchived   ChangeJournalEntryStatus = "archived"
	ChangeJournalEntryStatusCompleted  ChangeJournalEntryStatus = "completed"
	ChangeJournalEntryStatusConceptual ChangeJournalEntryStatus = "conceptual"
	ChangeJournalEntryStatusError      ChangeJournalEntryStatus = "error"
	ChangeJournalEntryStatusFailed     ChangeJournalEntryStatus = "failed"
	ChangeJournalEntryStatusOriginated ChangeJournalEntryStatus = "originated"
	ChangeJournalEntryStatusPending    ChangeJournalEntryStatus = "pending"
	ChangeJournalEntryStatusReverted   ChangeJournalEntryStatus = "reverted"
)

// String returns the canonical string representation of the ChangeJournalEntryStatus.
func (s ChangeJournalEntryStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical ChangeJournalEntryStatus value.
func (s ChangeJournalEntryStatus) IsValid() bool {
	switch s {
	case ChangeJournalEntryStatusAggregated, ChangeJournalEntryStatusArchived,
		ChangeJournalEntryStatusCompleted, ChangeJournalEntryStatusConceptual,
		ChangeJournalEntryStatusError, ChangeJournalEntryStatusFailed,
		ChangeJournalEntryStatusOriginated, ChangeJournalEntryStatusPending,
		ChangeJournalEntryStatusReverted:
		return true
	default:
		return false
	}
}

// Values returns all canonical ChangeJournalEntryStatus values in deterministic order.
func (ChangeJournalEntryStatus) Values() []ChangeJournalEntryStatus {
	return []ChangeJournalEntryStatus{
		ChangeJournalEntryStatusAggregated,
		ChangeJournalEntryStatusArchived,
		ChangeJournalEntryStatusCompleted,
		ChangeJournalEntryStatusConceptual,
		ChangeJournalEntryStatusError,
		ChangeJournalEntryStatusFailed,
		ChangeJournalEntryStatusOriginated,
		ChangeJournalEntryStatusPending,
		ChangeJournalEntryStatusReverted,
	}
}

// AllChangeJournalEntryStatuses returns all canonical ChangeJournalEntryStatus values in deterministic order.
func AllChangeJournalEntryStatuses() []ChangeJournalEntryStatus {
	return ChangeJournalEntryStatus("").Values()
}

// ExtensibleObjectStatus represents lifecycle states for extensible objects.
type ExtensibleObjectStatus string

const (
	ExtensibleObjectStatusApproved    ExtensibleObjectStatus = "approved"
	ExtensibleObjectStatusArchived    ExtensibleObjectStatus = "archived"
	ExtensibleObjectStatusConceptual  ExtensibleObjectStatus = "conceptual"
	ExtensibleObjectStatusError       ExtensibleObjectStatus = "error"
	ExtensibleObjectStatusImplemented ExtensibleObjectStatus = "implemented"
	ExtensibleObjectStatusInProgress  ExtensibleObjectStatus = "in_progress"
	ExtensibleObjectStatusOriginated  ExtensibleObjectStatus = "originated"
	ExtensibleObjectStatusProposed    ExtensibleObjectStatus = "proposed"
)

// String returns the canonical string representation of the ExtensibleObjectStatus.
func (s ExtensibleObjectStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical ExtensibleObjectStatus value.
func (s ExtensibleObjectStatus) IsValid() bool {
	switch s {
	case ExtensibleObjectStatusApproved, ExtensibleObjectStatusArchived,
		ExtensibleObjectStatusConceptual, ExtensibleObjectStatusError,
		ExtensibleObjectStatusImplemented, ExtensibleObjectStatusInProgress,
		ExtensibleObjectStatusOriginated, ExtensibleObjectStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical ExtensibleObjectStatus values in deterministic order.
func (ExtensibleObjectStatus) Values() []ExtensibleObjectStatus {
	return []ExtensibleObjectStatus{
		ExtensibleObjectStatusApproved,
		ExtensibleObjectStatusArchived,
		ExtensibleObjectStatusConceptual,
		ExtensibleObjectStatusError,
		ExtensibleObjectStatusImplemented,
		ExtensibleObjectStatusInProgress,
		ExtensibleObjectStatusOriginated,
		ExtensibleObjectStatusProposed,
	}
}

// AllExtensibleObjectStatuses returns all canonical ExtensibleObjectStatus values in deterministic order.
func AllExtensibleObjectStatuses() []ExtensibleObjectStatus {
	return ExtensibleObjectStatus("").Values()
}

// IntegrityManifestStatus represents lifecycle states for integrity manifests.
type IntegrityManifestStatus string

const (
	IntegrityManifestStatusApproved    IntegrityManifestStatus = "approved"
	IntegrityManifestStatusArchived    IntegrityManifestStatus = "archived"
	IntegrityManifestStatusConceptual  IntegrityManifestStatus = "conceptual"
	IntegrityManifestStatusError       IntegrityManifestStatus = "error"
	IntegrityManifestStatusImplemented IntegrityManifestStatus = "implemented"
	IntegrityManifestStatusInProgress  IntegrityManifestStatus = "in_progress"
	IntegrityManifestStatusOriginated  IntegrityManifestStatus = "originated"
	IntegrityManifestStatusProposed    IntegrityManifestStatus = "proposed"
)

// String returns the canonical string representation of the IntegrityManifestStatus.
func (s IntegrityManifestStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical IntegrityManifestStatus value.
func (s IntegrityManifestStatus) IsValid() bool {
	switch s {
	case IntegrityManifestStatusApproved, IntegrityManifestStatusArchived,
		IntegrityManifestStatusConceptual, IntegrityManifestStatusError,
		IntegrityManifestStatusImplemented, IntegrityManifestStatusInProgress,
		IntegrityManifestStatusOriginated, IntegrityManifestStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical IntegrityManifestStatus values in deterministic order.
func (IntegrityManifestStatus) Values() []IntegrityManifestStatus {
	return []IntegrityManifestStatus{
		IntegrityManifestStatusApproved,
		IntegrityManifestStatusArchived,
		IntegrityManifestStatusConceptual,
		IntegrityManifestStatusError,
		IntegrityManifestStatusImplemented,
		IntegrityManifestStatusInProgress,
		IntegrityManifestStatusOriginated,
		IntegrityManifestStatusProposed,
	}
}

// AllIntegrityManifestStatuses returns all canonical IntegrityManifestStatus values in deterministic order.
func AllIntegrityManifestStatuses() []IntegrityManifestStatus {
	return IntegrityManifestStatus("").Values()
}

// KeystoreEntryStatus represents lifecycle states for keystore entries.
type KeystoreEntryStatus string

const (
	KeystoreEntryStatusActive     KeystoreEntryStatus = "active"
	KeystoreEntryStatusArchived   KeystoreEntryStatus = "archived"
	KeystoreEntryStatusConceptual KeystoreEntryStatus = "conceptual"
	KeystoreEntryStatusError      KeystoreEntryStatus = "error"
	KeystoreEntryStatusOriginated KeystoreEntryStatus = "originated"
	KeystoreEntryStatusRevoked    KeystoreEntryStatus = "revoked"
)

// String returns the canonical string representation of the KeystoreEntryStatus.
func (s KeystoreEntryStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical KeystoreEntryStatus value.
func (s KeystoreEntryStatus) IsValid() bool {
	switch s {
	case KeystoreEntryStatusActive, KeystoreEntryStatusArchived,
		KeystoreEntryStatusConceptual, KeystoreEntryStatusError,
		KeystoreEntryStatusOriginated, KeystoreEntryStatusRevoked:
		return true
	default:
		return false
	}
}

// Values returns all canonical KeystoreEntryStatus values in deterministic order.
func (KeystoreEntryStatus) Values() []KeystoreEntryStatus {
	return []KeystoreEntryStatus{
		KeystoreEntryStatusActive,
		KeystoreEntryStatusArchived,
		KeystoreEntryStatusConceptual,
		KeystoreEntryStatusError,
		KeystoreEntryStatusOriginated,
		KeystoreEntryStatusRevoked,
	}
}

// AllKeystoreEntryStatuses returns all canonical KeystoreEntryStatus values in deterministic order.
func AllKeystoreEntryStatuses() []KeystoreEntryStatus {
	return KeystoreEntryStatus("").Values()
}

// KindSynonymStatus represents lifecycle states for object kind synonyms.
type KindSynonymStatus string

const (
	KindSynonymStatusActive     KindSynonymStatus = "active"
	KindSynonymStatusArchived   KindSynonymStatus = "archived"
	KindSynonymStatusConceptual KindSynonymStatus = "conceptual"
	KindSynonymStatusError      KindSynonymStatus = "error"
	KindSynonymStatusOriginated KindSynonymStatus = "originated"
)

// String returns the canonical string representation of the KindSynonymStatus.
func (s KindSynonymStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical KindSynonymStatus value.
func (s KindSynonymStatus) IsValid() bool {
	switch s {
	case KindSynonymStatusActive, KindSynonymStatusArchived,
		KindSynonymStatusConceptual, KindSynonymStatusError,
		KindSynonymStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical KindSynonymStatus values in deterministic order.
func (KindSynonymStatus) Values() []KindSynonymStatus {
	return []KindSynonymStatus{
		KindSynonymStatusActive,
		KindSynonymStatusArchived,
		KindSynonymStatusConceptual,
		KindSynonymStatusError,
		KindSynonymStatusOriginated,
	}
}

// AllKindSynonymStatuses returns all canonical KindSynonymStatus values in deterministic order.
func AllKindSynonymStatuses() []KindSynonymStatus {
	return KindSynonymStatus("").Values()
}

// NamespaceRegistryStatus represents lifecycle states for namespace registries.
type NamespaceRegistryStatus string

const (
	NamespaceRegistryStatusActive     NamespaceRegistryStatus = "active"
	NamespaceRegistryStatusArchived   NamespaceRegistryStatus = "archived"
	NamespaceRegistryStatusConceptual NamespaceRegistryStatus = "conceptual"
	NamespaceRegistryStatusDeprecated NamespaceRegistryStatus = "deprecated"
	NamespaceRegistryStatusOriginated NamespaceRegistryStatus = "originated"
)

// String returns the canonical string representation of the NamespaceRegistryStatus.
func (s NamespaceRegistryStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical NamespaceRegistryStatus value.
func (s NamespaceRegistryStatus) IsValid() bool {
	switch s {
	case NamespaceRegistryStatusActive, NamespaceRegistryStatusArchived,
		NamespaceRegistryStatusConceptual, NamespaceRegistryStatusDeprecated,
		NamespaceRegistryStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical NamespaceRegistryStatus values in deterministic order.
func (NamespaceRegistryStatus) Values() []NamespaceRegistryStatus {
	return []NamespaceRegistryStatus{
		NamespaceRegistryStatusActive,
		NamespaceRegistryStatusArchived,
		NamespaceRegistryStatusConceptual,
		NamespaceRegistryStatusDeprecated,
		NamespaceRegistryStatusOriginated,
	}
}

// AllNamespaceRegistryStatuses returns all canonical NamespaceRegistryStatus values in deterministic order.
func AllNamespaceRegistryStatuses() []NamespaceRegistryStatus {
	return NamespaceRegistryStatus("").Values()
}

// NamespaceStatus represents lifecycle states for namespace objects.
type NamespaceStatus string

const (
	NamespaceStatusActive     NamespaceStatus = "active"
	NamespaceStatusArchived   NamespaceStatus = "archived"
	NamespaceStatusConceptual NamespaceStatus = "conceptual"
	NamespaceStatusDeprecated NamespaceStatus = "deprecated"
	NamespaceStatusOriginated NamespaceStatus = "originated"
)

// String returns the canonical string representation of the NamespaceStatus.
func (s NamespaceStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical NamespaceStatus value.
func (s NamespaceStatus) IsValid() bool {
	switch s {
	case NamespaceStatusActive, NamespaceStatusArchived, NamespaceStatusConceptual,
		NamespaceStatusDeprecated, NamespaceStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical NamespaceStatus values in deterministic order.
func (NamespaceStatus) Values() []NamespaceStatus {
	return []NamespaceStatus{
		NamespaceStatusActive,
		NamespaceStatusArchived,
		NamespaceStatusConceptual,
		NamespaceStatusDeprecated,
		NamespaceStatusOriginated,
	}
}

// AllNamespaceStatuses returns all canonical NamespaceStatus values in deterministic order.
func AllNamespaceStatuses() []NamespaceStatus {
	return NamespaceStatus("").Values()
}

// ObjectSpecStatus represents lifecycle states for object specifications.
type ObjectSpecStatus string

const (
	ObjectSpecStatusApproved    ObjectSpecStatus = "approved"
	ObjectSpecStatusArchived    ObjectSpecStatus = "archived"
	ObjectSpecStatusConceptual  ObjectSpecStatus = "conceptual"
	ObjectSpecStatusError       ObjectSpecStatus = "error"
	ObjectSpecStatusImplemented ObjectSpecStatus = "implemented"
	ObjectSpecStatusInProgress  ObjectSpecStatus = "in_progress"
	ObjectSpecStatusOriginated  ObjectSpecStatus = "originated"
	ObjectSpecStatusProposed    ObjectSpecStatus = "proposed"
)

// String returns the canonical string representation of the ObjectSpecStatus.
func (s ObjectSpecStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical ObjectSpecStatus value.
func (s ObjectSpecStatus) IsValid() bool {
	switch s {
	case ObjectSpecStatusApproved, ObjectSpecStatusArchived, ObjectSpecStatusConceptual,
		ObjectSpecStatusError, ObjectSpecStatusImplemented, ObjectSpecStatusInProgress,
		ObjectSpecStatusOriginated, ObjectSpecStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical ObjectSpecStatus values in deterministic order.
func (ObjectSpecStatus) Values() []ObjectSpecStatus {
	return []ObjectSpecStatus{
		ObjectSpecStatusApproved,
		ObjectSpecStatusArchived,
		ObjectSpecStatusConceptual,
		ObjectSpecStatusError,
		ObjectSpecStatusImplemented,
		ObjectSpecStatusInProgress,
		ObjectSpecStatusOriginated,
		ObjectSpecStatusProposed,
	}
}

// AllObjectSpecStatuses returns all canonical ObjectSpecStatus values in deterministic order.
func AllObjectSpecStatuses() []ObjectSpecStatus {
	return ObjectSpecStatus("").Values()
}
