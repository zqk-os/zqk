package domain_governance

// Consolidated Domain Governance & Knowledge Enums.
// Owns concrete, typed status enums for auto-fix rules, decisions, doc entries,
// evolution managements, glossary term relations, glossary terms, impact analyses,
// lifecycles, maturation reports, questions, test command rules, and vocabulary
// schemes with zero dependencies on legacy bldr_enum_v1 micro-packages.

// AutoFixRuleStatus represents lifecycle states for auto-fix rule objects.
type AutoFixRuleStatus string

const (
	AutoFixRuleStatusApproved    AutoFixRuleStatus = "approved"
	AutoFixRuleStatusArchived    AutoFixRuleStatus = "archived"
	AutoFixRuleStatusConceptual  AutoFixRuleStatus = "conceptual"
	AutoFixRuleStatusError       AutoFixRuleStatus = "error"
	AutoFixRuleStatusImplemented AutoFixRuleStatus = "implemented"
	AutoFixRuleStatusInProgress  AutoFixRuleStatus = "in_progress"
	AutoFixRuleStatusOriginated  AutoFixRuleStatus = "originated"
	AutoFixRuleStatusProposed    AutoFixRuleStatus = "proposed"
)

// String returns the canonical string representation of the AutoFixRuleStatus.
func (s AutoFixRuleStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical AutoFixRuleStatus value.
func (s AutoFixRuleStatus) IsValid() bool {
	switch s {
	case AutoFixRuleStatusApproved, AutoFixRuleStatusArchived, AutoFixRuleStatusConceptual,
		AutoFixRuleStatusError, AutoFixRuleStatusImplemented, AutoFixRuleStatusInProgress,
		AutoFixRuleStatusOriginated, AutoFixRuleStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical AutoFixRuleStatus values in deterministic order.
func (AutoFixRuleStatus) Values() []AutoFixRuleStatus {
	return AllAutoFixRuleStatuses()
}

// AllAutoFixRuleStatuses returns all canonical AutoFixRuleStatus values in deterministic order.
func AllAutoFixRuleStatuses() []AutoFixRuleStatus {
	return []AutoFixRuleStatus{
		AutoFixRuleStatusApproved,
		AutoFixRuleStatusArchived,
		AutoFixRuleStatusConceptual,
		AutoFixRuleStatusError,
		AutoFixRuleStatusImplemented,
		AutoFixRuleStatusInProgress,
		AutoFixRuleStatusOriginated,
		AutoFixRuleStatusProposed,
	}
}

// DecisionStatus represents lifecycle states for decision objects.
type DecisionStatus string

const (
	DecisionStatusActive      DecisionStatus = "active"
	DecisionStatusApproved    DecisionStatus = "approved"
	DecisionStatusArchived    DecisionStatus = "archived"
	DecisionStatusConceptual  DecisionStatus = "conceptual"
	DecisionStatusDraft       DecisionStatus = "draft"
	DecisionStatusOriginated  DecisionStatus = "originated"
	DecisionStatusRejected    DecisionStatus = "rejected"
	DecisionStatusUnderReview DecisionStatus = "under_review"
)

// String returns the canonical string representation of the DecisionStatus.
func (s DecisionStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical DecisionStatus value.
func (s DecisionStatus) IsValid() bool {
	switch s {
	case DecisionStatusActive, DecisionStatusApproved, DecisionStatusArchived,
		DecisionStatusConceptual, DecisionStatusDraft, DecisionStatusOriginated,
		DecisionStatusRejected, DecisionStatusUnderReview:
		return true
	default:
		return false
	}
}

// Values returns all canonical DecisionStatus values in deterministic order.
func (DecisionStatus) Values() []DecisionStatus {
	return AllDecisionStatuses()
}

// AllDecisionStatuses returns all canonical DecisionStatus values in deterministic order.
func AllDecisionStatuses() []DecisionStatus {
	return []DecisionStatus{
		DecisionStatusActive,
		DecisionStatusApproved,
		DecisionStatusArchived,
		DecisionStatusConceptual,
		DecisionStatusDraft,
		DecisionStatusOriginated,
		DecisionStatusRejected,
		DecisionStatusUnderReview,
	}
}

// DocEntryStatus represents lifecycle states for documentation entry objects.
type DocEntryStatus string

const (
	DocEntryStatusActive     DocEntryStatus = "active"
	DocEntryStatusArchived   DocEntryStatus = "archived"
	DocEntryStatusConceptual DocEntryStatus = "conceptual"
	DocEntryStatusDeprecated DocEntryStatus = "deprecated"
	DocEntryStatusDraft      DocEntryStatus = "draft"
	DocEntryStatusError      DocEntryStatus = "error"
	DocEntryStatusOriginated DocEntryStatus = "originated"
	DocEntryStatusPublished  DocEntryStatus = "published"
	DocEntryStatusReview     DocEntryStatus = "review"
)

// String returns the canonical string representation of the DocEntryStatus.
func (s DocEntryStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical DocEntryStatus value.
func (s DocEntryStatus) IsValid() bool {
	switch s {
	case DocEntryStatusActive, DocEntryStatusArchived, DocEntryStatusConceptual,
		DocEntryStatusDeprecated, DocEntryStatusDraft, DocEntryStatusError,
		DocEntryStatusOriginated, DocEntryStatusPublished, DocEntryStatusReview:
		return true
	default:
		return false
	}
}

// Values returns all canonical DocEntryStatus values in deterministic order.
func (DocEntryStatus) Values() []DocEntryStatus {
	return AllDocEntryStatuses()
}

// AllDocEntryStatuses returns all canonical DocEntryStatus values in deterministic order.
func AllDocEntryStatuses() []DocEntryStatus {
	return []DocEntryStatus{
		DocEntryStatusActive,
		DocEntryStatusArchived,
		DocEntryStatusConceptual,
		DocEntryStatusDeprecated,
		DocEntryStatusDraft,
		DocEntryStatusError,
		DocEntryStatusOriginated,
		DocEntryStatusPublished,
		DocEntryStatusReview,
	}
}

// EvolutionManagementStatus represents lifecycle states for evolution management objects.
type EvolutionManagementStatus string

const (
	EvolutionManagementStatusActive     EvolutionManagementStatus = "active"
	EvolutionManagementStatusArchived   EvolutionManagementStatus = "archived"
	EvolutionManagementStatusComplete   EvolutionManagementStatus = "complete"
	EvolutionManagementStatusConceptual EvolutionManagementStatus = "conceptual"
	EvolutionManagementStatusError      EvolutionManagementStatus = "error"
	EvolutionManagementStatusOriginated EvolutionManagementStatus = "originated"
	EvolutionManagementStatusPlanning   EvolutionManagementStatus = "planning"
)

// String returns the canonical string representation of the EvolutionManagementStatus.
func (s EvolutionManagementStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical EvolutionManagementStatus value.
func (s EvolutionManagementStatus) IsValid() bool {
	switch s {
	case EvolutionManagementStatusActive, EvolutionManagementStatusArchived,
		EvolutionManagementStatusComplete, EvolutionManagementStatusConceptual,
		EvolutionManagementStatusError, EvolutionManagementStatusOriginated,
		EvolutionManagementStatusPlanning:
		return true
	default:
		return false
	}
}

// Values returns all canonical EvolutionManagementStatus values in deterministic order.
func (EvolutionManagementStatus) Values() []EvolutionManagementStatus {
	return AllEvolutionManagementStatuses()
}

// AllEvolutionManagementStatuses returns all canonical EvolutionManagementStatus values in deterministic order.
func AllEvolutionManagementStatuses() []EvolutionManagementStatus {
	return []EvolutionManagementStatus{
		EvolutionManagementStatusActive,
		EvolutionManagementStatusArchived,
		EvolutionManagementStatusComplete,
		EvolutionManagementStatusConceptual,
		EvolutionManagementStatusError,
		EvolutionManagementStatusOriginated,
		EvolutionManagementStatusPlanning,
	}
}

// GlossaryTermRelationStatus represents lifecycle states for glossary term relation objects.
type GlossaryTermRelationStatus string

const (
	GlossaryTermRelationStatusActive     GlossaryTermRelationStatus = "active"
	GlossaryTermRelationStatusArchived   GlossaryTermRelationStatus = "archived"
	GlossaryTermRelationStatusConceptual GlossaryTermRelationStatus = "conceptual"
	GlossaryTermRelationStatusError      GlossaryTermRelationStatus = "error"
	GlossaryTermRelationStatusOriginated GlossaryTermRelationStatus = "originated"
)

// String returns the canonical string representation of the GlossaryTermRelationStatus.
func (s GlossaryTermRelationStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical GlossaryTermRelationStatus value.
func (s GlossaryTermRelationStatus) IsValid() bool {
	switch s {
	case GlossaryTermRelationStatusActive, GlossaryTermRelationStatusArchived,
		GlossaryTermRelationStatusConceptual, GlossaryTermRelationStatusError,
		GlossaryTermRelationStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical GlossaryTermRelationStatus values in deterministic order.
func (GlossaryTermRelationStatus) Values() []GlossaryTermRelationStatus {
	return AllGlossaryTermRelationStatuses()
}

// AllGlossaryTermRelationStatuses returns all canonical GlossaryTermRelationStatus values in deterministic order.
func AllGlossaryTermRelationStatuses() []GlossaryTermRelationStatus {
	return []GlossaryTermRelationStatus{
		GlossaryTermRelationStatusActive,
		GlossaryTermRelationStatusArchived,
		GlossaryTermRelationStatusConceptual,
		GlossaryTermRelationStatusError,
		GlossaryTermRelationStatusOriginated,
	}
}

// GlossaryTermStatus represents lifecycle states for glossary term objects.
type GlossaryTermStatus string

const (
	GlossaryTermStatusActive     GlossaryTermStatus = "active"
	GlossaryTermStatusArchived   GlossaryTermStatus = "archived"
	GlossaryTermStatusConceptual GlossaryTermStatus = "conceptual"
	GlossaryTermStatusError      GlossaryTermStatus = "error"
	GlossaryTermStatusOriginated GlossaryTermStatus = "originated"
)

// String returns the canonical string representation of the GlossaryTermStatus.
func (s GlossaryTermStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical GlossaryTermStatus value.
func (s GlossaryTermStatus) IsValid() bool {
	switch s {
	case GlossaryTermStatusActive, GlossaryTermStatusArchived, GlossaryTermStatusConceptual,
		GlossaryTermStatusError, GlossaryTermStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical GlossaryTermStatus values in deterministic order.
func (GlossaryTermStatus) Values() []GlossaryTermStatus {
	return AllGlossaryTermStatuses()
}

// AllGlossaryTermStatuses returns all canonical GlossaryTermStatus values in deterministic order.
func AllGlossaryTermStatuses() []GlossaryTermStatus {
	return []GlossaryTermStatus{
		GlossaryTermStatusActive,
		GlossaryTermStatusArchived,
		GlossaryTermStatusConceptual,
		GlossaryTermStatusError,
		GlossaryTermStatusOriginated,
	}
}

// ImpactAnalysisStatus represents lifecycle states for impact analysis objects.
type ImpactAnalysisStatus string

const (
	ImpactAnalysisStatusApproved    ImpactAnalysisStatus = "approved"
	ImpactAnalysisStatusArchived    ImpactAnalysisStatus = "archived"
	ImpactAnalysisStatusConceptual  ImpactAnalysisStatus = "conceptual"
	ImpactAnalysisStatusError       ImpactAnalysisStatus = "error"
	ImpactAnalysisStatusImplemented ImpactAnalysisStatus = "implemented"
	ImpactAnalysisStatusInProgress  ImpactAnalysisStatus = "in_progress"
	ImpactAnalysisStatusOriginated  ImpactAnalysisStatus = "originated"
	ImpactAnalysisStatusProposed    ImpactAnalysisStatus = "proposed"
)

// String returns the canonical string representation of the ImpactAnalysisStatus.
func (s ImpactAnalysisStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical ImpactAnalysisStatus value.
func (s ImpactAnalysisStatus) IsValid() bool {
	switch s {
	case ImpactAnalysisStatusApproved, ImpactAnalysisStatusArchived, ImpactAnalysisStatusConceptual,
		ImpactAnalysisStatusError, ImpactAnalysisStatusImplemented, ImpactAnalysisStatusInProgress,
		ImpactAnalysisStatusOriginated, ImpactAnalysisStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical ImpactAnalysisStatus values in deterministic order.
func (ImpactAnalysisStatus) Values() []ImpactAnalysisStatus {
	return AllImpactAnalysisStatuses()
}

// AllImpactAnalysisStatuses returns all canonical ImpactAnalysisStatus values in deterministic order.
func AllImpactAnalysisStatuses() []ImpactAnalysisStatus {
	return []ImpactAnalysisStatus{
		ImpactAnalysisStatusApproved,
		ImpactAnalysisStatusArchived,
		ImpactAnalysisStatusConceptual,
		ImpactAnalysisStatusError,
		ImpactAnalysisStatusImplemented,
		ImpactAnalysisStatusInProgress,
		ImpactAnalysisStatusOriginated,
		ImpactAnalysisStatusProposed,
	}
}

// LifecycleStatus represents lifecycle states for lifecycle specification objects.
type LifecycleStatus string

const (
	LifecycleStatusApproved    LifecycleStatus = "approved"
	LifecycleStatusArchived    LifecycleStatus = "archived"
	LifecycleStatusConceptual  LifecycleStatus = "conceptual"
	LifecycleStatusError       LifecycleStatus = "error"
	LifecycleStatusImplemented LifecycleStatus = "implemented"
	LifecycleStatusInProgress  LifecycleStatus = "in_progress"
	LifecycleStatusOriginated  LifecycleStatus = "originated"
	LifecycleStatusProposed    LifecycleStatus = "proposed"
)

// String returns the canonical string representation of the LifecycleStatus.
func (s LifecycleStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical LifecycleStatus value.
func (s LifecycleStatus) IsValid() bool {
	switch s {
	case LifecycleStatusApproved, LifecycleStatusArchived, LifecycleStatusConceptual,
		LifecycleStatusError, LifecycleStatusImplemented, LifecycleStatusInProgress,
		LifecycleStatusOriginated, LifecycleStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical LifecycleStatus values in deterministic order.
func (LifecycleStatus) Values() []LifecycleStatus {
	return AllLifecycleStatuses()
}

// AllLifecycleStatuses returns all canonical LifecycleStatus values in deterministic order.
func AllLifecycleStatuses() []LifecycleStatus {
	return []LifecycleStatus{
		LifecycleStatusApproved,
		LifecycleStatusArchived,
		LifecycleStatusConceptual,
		LifecycleStatusError,
		LifecycleStatusImplemented,
		LifecycleStatusInProgress,
		LifecycleStatusOriginated,
		LifecycleStatusProposed,
	}
}

// MaturationReportStatus represents lifecycle states for maturation report objects.
type MaturationReportStatus string

const (
	MaturationReportStatusApproved    MaturationReportStatus = "approved"
	MaturationReportStatusArchived    MaturationReportStatus = "archived"
	MaturationReportStatusConceptual  MaturationReportStatus = "conceptual"
	MaturationReportStatusError       MaturationReportStatus = "error"
	MaturationReportStatusImplemented MaturationReportStatus = "implemented"
	MaturationReportStatusInProgress  MaturationReportStatus = "in_progress"
	MaturationReportStatusOriginated  MaturationReportStatus = "originated"
	MaturationReportStatusProposed    MaturationReportStatus = "proposed"
)

// String returns the canonical string representation of the MaturationReportStatus.
func (s MaturationReportStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical MaturationReportStatus value.
func (s MaturationReportStatus) IsValid() bool {
	switch s {
	case MaturationReportStatusApproved, MaturationReportStatusArchived,
		MaturationReportStatusConceptual, MaturationReportStatusError,
		MaturationReportStatusImplemented, MaturationReportStatusInProgress,
		MaturationReportStatusOriginated, MaturationReportStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical MaturationReportStatus values in deterministic order.
func (MaturationReportStatus) Values() []MaturationReportStatus {
	return AllMaturationReportStatuses()
}

// AllMaturationReportStatuses returns all canonical MaturationReportStatus values in deterministic order.
func AllMaturationReportStatuses() []MaturationReportStatus {
	return []MaturationReportStatus{
		MaturationReportStatusApproved,
		MaturationReportStatusArchived,
		MaturationReportStatusConceptual,
		MaturationReportStatusError,
		MaturationReportStatusImplemented,
		MaturationReportStatusInProgress,
		MaturationReportStatusOriginated,
		MaturationReportStatusProposed,
	}
}

// QuestionStatus represents lifecycle states for question objects.
type QuestionStatus string

const (
	QuestionStatusAnswered   QuestionStatus = "answered"
	QuestionStatusConceptual QuestionStatus = "conceptual"
	QuestionStatusDeferred   QuestionStatus = "deferred"
	QuestionStatusError      QuestionStatus = "error"
	QuestionStatusOpen       QuestionStatus = "open"
	QuestionStatusOriginated QuestionStatus = "originated"
	QuestionStatusResolved   QuestionStatus = "resolved"
)

// String returns the canonical string representation of the QuestionStatus.
func (s QuestionStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical QuestionStatus value.
func (s QuestionStatus) IsValid() bool {
	switch s {
	case QuestionStatusAnswered, QuestionStatusConceptual, QuestionStatusDeferred,
		QuestionStatusError, QuestionStatusOpen, QuestionStatusOriginated,
		QuestionStatusResolved:
		return true
	default:
		return false
	}
}

// Values returns all canonical QuestionStatus values in deterministic order.
func (QuestionStatus) Values() []QuestionStatus {
	return AllQuestionStatuses()
}

// AllQuestionStatuses returns all canonical QuestionStatus values in deterministic order.
func AllQuestionStatuses() []QuestionStatus {
	return []QuestionStatus{
		QuestionStatusAnswered,
		QuestionStatusConceptual,
		QuestionStatusDeferred,
		QuestionStatusError,
		QuestionStatusOpen,
		QuestionStatusOriginated,
		QuestionStatusResolved,
	}
}

// TestCommandRuleStatus represents lifecycle states for test command rule objects.
type TestCommandRuleStatus string

const (
	TestCommandRuleStatusApproved    TestCommandRuleStatus = "approved"
	TestCommandRuleStatusArchived    TestCommandRuleStatus = "archived"
	TestCommandRuleStatusConceptual  TestCommandRuleStatus = "conceptual"
	TestCommandRuleStatusError       TestCommandRuleStatus = "error"
	TestCommandRuleStatusImplemented TestCommandRuleStatus = "implemented"
	TestCommandRuleStatusInProgress  TestCommandRuleStatus = "in_progress"
	TestCommandRuleStatusOriginated  TestCommandRuleStatus = "originated"
	TestCommandRuleStatusProposed    TestCommandRuleStatus = "proposed"
)

// String returns the canonical string representation of the TestCommandRuleStatus.
func (s TestCommandRuleStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical TestCommandRuleStatus value.
func (s TestCommandRuleStatus) IsValid() bool {
	switch s {
	case TestCommandRuleStatusApproved, TestCommandRuleStatusArchived,
		TestCommandRuleStatusConceptual, TestCommandRuleStatusError,
		TestCommandRuleStatusImplemented, TestCommandRuleStatusInProgress,
		TestCommandRuleStatusOriginated, TestCommandRuleStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical TestCommandRuleStatus values in deterministic order.
func (TestCommandRuleStatus) Values() []TestCommandRuleStatus {
	return AllTestCommandRuleStatuses()
}

// AllTestCommandRuleStatuses returns all canonical TestCommandRuleStatus values in deterministic order.
func AllTestCommandRuleStatuses() []TestCommandRuleStatus {
	return []TestCommandRuleStatus{
		TestCommandRuleStatusApproved,
		TestCommandRuleStatusArchived,
		TestCommandRuleStatusConceptual,
		TestCommandRuleStatusError,
		TestCommandRuleStatusImplemented,
		TestCommandRuleStatusInProgress,
		TestCommandRuleStatusOriginated,
		TestCommandRuleStatusProposed,
	}
}

// VocabularySchemeStatus represents lifecycle states for vocabulary scheme objects.
type VocabularySchemeStatus string

const (
	VocabularySchemeStatusActive     VocabularySchemeStatus = "active"
	VocabularySchemeStatusArchived   VocabularySchemeStatus = "archived"
	VocabularySchemeStatusConceptual VocabularySchemeStatus = "conceptual"
	VocabularySchemeStatusError      VocabularySchemeStatus = "error"
	VocabularySchemeStatusOriginated VocabularySchemeStatus = "originated"
)

// String returns the canonical string representation of the VocabularySchemeStatus.
func (s VocabularySchemeStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical VocabularySchemeStatus value.
func (s VocabularySchemeStatus) IsValid() bool {
	switch s {
	case VocabularySchemeStatusActive, VocabularySchemeStatusArchived,
		VocabularySchemeStatusConceptual, VocabularySchemeStatusError,
		VocabularySchemeStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical VocabularySchemeStatus values in deterministic order.
func (VocabularySchemeStatus) Values() []VocabularySchemeStatus {
	return AllVocabularySchemeStatuses()
}

// AllVocabularySchemeStatuses returns all canonical VocabularySchemeStatus values in deterministic order.
func AllVocabularySchemeStatuses() []VocabularySchemeStatus {
	return []VocabularySchemeStatus{
		VocabularySchemeStatusActive,
		VocabularySchemeStatusArchived,
		VocabularySchemeStatusConceptual,
		VocabularySchemeStatusError,
		VocabularySchemeStatusOriginated,
	}
}
