package domain_infra

// Consolidated Domain Infrastructure Runtime, MCP & Telemetry Enums.
// Owns concrete, typed status enums for context refresh schedules, displays,
// MCP tools/specs, metadata packages, metrics, remote kernels, resolvers,
// risk blockers, scheduler handler bindings, templates, and watchdog
// registrations with zero dependencies on legacy bldr_enum_v1 micro-packages.

// ContextRefreshScheduleStatus represents lifecycle states for context refresh schedules.
type ContextRefreshScheduleStatus string

const (
	ContextRefreshScheduleStatusApproved    ContextRefreshScheduleStatus = "approved"
	ContextRefreshScheduleStatusArchived    ContextRefreshScheduleStatus = "archived"
	ContextRefreshScheduleStatusConceptual  ContextRefreshScheduleStatus = "conceptual"
	ContextRefreshScheduleStatusError       ContextRefreshScheduleStatus = "error"
	ContextRefreshScheduleStatusImplemented ContextRefreshScheduleStatus = "implemented"
	ContextRefreshScheduleStatusInProgress  ContextRefreshScheduleStatus = "in_progress"
	ContextRefreshScheduleStatusOriginated  ContextRefreshScheduleStatus = "originated"
	ContextRefreshScheduleStatusProposed    ContextRefreshScheduleStatus = "proposed"
)

// String returns the canonical string representation of the ContextRefreshScheduleStatus.
func (s ContextRefreshScheduleStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical ContextRefreshScheduleStatus value.
func (s ContextRefreshScheduleStatus) IsValid() bool {
	switch s {
	case ContextRefreshScheduleStatusApproved, ContextRefreshScheduleStatusArchived,
		ContextRefreshScheduleStatusConceptual, ContextRefreshScheduleStatusError,
		ContextRefreshScheduleStatusImplemented, ContextRefreshScheduleStatusInProgress,
		ContextRefreshScheduleStatusOriginated, ContextRefreshScheduleStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical ContextRefreshScheduleStatus values in deterministic order.
func (ContextRefreshScheduleStatus) Values() []ContextRefreshScheduleStatus {
	return []ContextRefreshScheduleStatus{
		ContextRefreshScheduleStatusApproved,
		ContextRefreshScheduleStatusArchived,
		ContextRefreshScheduleStatusConceptual,
		ContextRefreshScheduleStatusError,
		ContextRefreshScheduleStatusImplemented,
		ContextRefreshScheduleStatusInProgress,
		ContextRefreshScheduleStatusOriginated,
		ContextRefreshScheduleStatusProposed,
	}
}

// AllContextRefreshScheduleStatuses returns all canonical ContextRefreshScheduleStatus values in deterministic order.
func AllContextRefreshScheduleStatuses() []ContextRefreshScheduleStatus {
	return ContextRefreshScheduleStatus("").Values()
}

// DisplayStatus represents lifecycle states for display objects.
type DisplayStatus string

const (
	DisplayStatusArchived   DisplayStatus = "archived"
	DisplayStatusConceptual DisplayStatus = "conceptual"
	DisplayStatusConfigured DisplayStatus = "configured"
	DisplayStatusCreated    DisplayStatus = "created"
	DisplayStatusError      DisplayStatus = "error"
	DisplayStatusOriginated DisplayStatus = "originated"
	DisplayStatusRendered   DisplayStatus = "rendered"
	DisplayStatusValidated  DisplayStatus = "validated"
)

// String returns the canonical string representation of the DisplayStatus.
func (s DisplayStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical DisplayStatus value.
func (s DisplayStatus) IsValid() bool {
	switch s {
	case DisplayStatusArchived, DisplayStatusConceptual, DisplayStatusConfigured,
		DisplayStatusCreated, DisplayStatusError, DisplayStatusOriginated,
		DisplayStatusRendered, DisplayStatusValidated:
		return true
	default:
		return false
	}
}

// Values returns all canonical DisplayStatus values in deterministic order.
func (DisplayStatus) Values() []DisplayStatus {
	return []DisplayStatus{
		DisplayStatusArchived,
		DisplayStatusConceptual,
		DisplayStatusConfigured,
		DisplayStatusCreated,
		DisplayStatusError,
		DisplayStatusOriginated,
		DisplayStatusRendered,
		DisplayStatusValidated,
	}
}

// AllDisplayStatuses returns all canonical DisplayStatus values in deterministic order.
func AllDisplayStatuses() []DisplayStatus {
	return DisplayStatus("").Values()
}

// MCPBuiltInToolStatus represents lifecycle states for built-in MCP tools.
type MCPBuiltInToolStatus string

const (
	MCPBuiltInToolStatusActive      MCPBuiltInToolStatus = "active"
	MCPBuiltInToolStatusArchived    MCPBuiltInToolStatus = "archived"
	MCPBuiltInToolStatusConceptual  MCPBuiltInToolStatus = "conceptual"
	MCPBuiltInToolStatusDeprecated  MCPBuiltInToolStatus = "deprecated"
	MCPBuiltInToolStatusDraft       MCPBuiltInToolStatus = "draft"
	MCPBuiltInToolStatusOriginated  MCPBuiltInToolStatus = "originated"
	MCPBuiltInToolStatusProposed    MCPBuiltInToolStatus = "proposed"
	MCPBuiltInToolStatusUnderReview MCPBuiltInToolStatus = "under_review"
)

// String returns the canonical string representation of the MCPBuiltInToolStatus.
func (s MCPBuiltInToolStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical MCPBuiltInToolStatus value.
func (s MCPBuiltInToolStatus) IsValid() bool {
	switch s {
	case MCPBuiltInToolStatusActive, MCPBuiltInToolStatusArchived, MCPBuiltInToolStatusConceptual,
		MCPBuiltInToolStatusDeprecated, MCPBuiltInToolStatusDraft, MCPBuiltInToolStatusOriginated,
		MCPBuiltInToolStatusProposed, MCPBuiltInToolStatusUnderReview:
		return true
	default:
		return false
	}
}

// Values returns all canonical MCPBuiltInToolStatus values in deterministic order.
func (MCPBuiltInToolStatus) Values() []MCPBuiltInToolStatus {
	return []MCPBuiltInToolStatus{
		MCPBuiltInToolStatusActive,
		MCPBuiltInToolStatusArchived,
		MCPBuiltInToolStatusConceptual,
		MCPBuiltInToolStatusDeprecated,
		MCPBuiltInToolStatusDraft,
		MCPBuiltInToolStatusOriginated,
		MCPBuiltInToolStatusProposed,
		MCPBuiltInToolStatusUnderReview,
	}
}

// AllMCPBuiltInToolStatuses returns all canonical MCPBuiltInToolStatus values in deterministic order.
func AllMCPBuiltInToolStatuses() []MCPBuiltInToolStatus {
	return MCPBuiltInToolStatus("").Values()
}

// MCPSpecStatus represents lifecycle states for MCP specifications.
type MCPSpecStatus string

const (
	MCPSpecStatusActive     MCPSpecStatus = "active"
	MCPSpecStatusArchived   MCPSpecStatus = "archived"
	MCPSpecStatusConceptual MCPSpecStatus = "conceptual"
	MCPSpecStatusDeprecated MCPSpecStatus = "deprecated"
	MCPSpecStatusDraft      MCPSpecStatus = "draft"
	MCPSpecStatusError      MCPSpecStatus = "error"
	MCPSpecStatusOriginated MCPSpecStatus = "originated"
)

// String returns the canonical string representation of the MCPSpecStatus.
func (s MCPSpecStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical MCPSpecStatus value.
func (s MCPSpecStatus) IsValid() bool {
	switch s {
	case MCPSpecStatusActive, MCPSpecStatusArchived, MCPSpecStatusConceptual,
		MCPSpecStatusDeprecated, MCPSpecStatusDraft, MCPSpecStatusError,
		MCPSpecStatusOriginated:
		return true
	default:
		return false
	}
}

// Values returns all canonical MCPSpecStatus values in deterministic order.
func (MCPSpecStatus) Values() []MCPSpecStatus {
	return []MCPSpecStatus{
		MCPSpecStatusActive,
		MCPSpecStatusArchived,
		MCPSpecStatusConceptual,
		MCPSpecStatusDeprecated,
		MCPSpecStatusDraft,
		MCPSpecStatusError,
		MCPSpecStatusOriginated,
	}
}

// AllMCPSpecStatuses returns all canonical MCPSpecStatus values in deterministic order.
func AllMCPSpecStatuses() []MCPSpecStatus {
	return MCPSpecStatus("").Values()
}

// MetadataPackageStatus represents lifecycle states for metadata packages.
type MetadataPackageStatus string

const (
	MetadataPackageStatusApproved    MetadataPackageStatus = "approved"
	MetadataPackageStatusArchived    MetadataPackageStatus = "archived"
	MetadataPackageStatusConceptual  MetadataPackageStatus = "conceptual"
	MetadataPackageStatusError       MetadataPackageStatus = "error"
	MetadataPackageStatusImplemented MetadataPackageStatus = "implemented"
	MetadataPackageStatusInProgress  MetadataPackageStatus = "in_progress"
	MetadataPackageStatusOriginated  MetadataPackageStatus = "originated"
	MetadataPackageStatusProposed    MetadataPackageStatus = "proposed"
)

// String returns the canonical string representation of the MetadataPackageStatus.
func (s MetadataPackageStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical MetadataPackageStatus value.
func (s MetadataPackageStatus) IsValid() bool {
	switch s {
	case MetadataPackageStatusApproved, MetadataPackageStatusArchived,
		MetadataPackageStatusConceptual, MetadataPackageStatusError,
		MetadataPackageStatusImplemented, MetadataPackageStatusInProgress,
		MetadataPackageStatusOriginated, MetadataPackageStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical MetadataPackageStatus values in deterministic order.
func (MetadataPackageStatus) Values() []MetadataPackageStatus {
	return []MetadataPackageStatus{
		MetadataPackageStatusApproved,
		MetadataPackageStatusArchived,
		MetadataPackageStatusConceptual,
		MetadataPackageStatusError,
		MetadataPackageStatusImplemented,
		MetadataPackageStatusInProgress,
		MetadataPackageStatusOriginated,
		MetadataPackageStatusProposed,
	}
}

// AllMetadataPackageStatuses returns all canonical MetadataPackageStatus values in deterministic order.
func AllMetadataPackageStatuses() []MetadataPackageStatus {
	return MetadataPackageStatus("").Values()
}

// MetricStatus represents lifecycle states for metric objects.
type MetricStatus string

const (
	MetricStatusActive      MetricStatus = "active"
	MetricStatusAnalyzed    MetricStatus = "analyzed"
	MetricStatusApproved    MetricStatus = "approved"
	MetricStatusArchived    MetricStatus = "archived"
	MetricStatusCollected   MetricStatus = "collected"
	MetricStatusCompleted   MetricStatus = "completed"
	MetricStatusConceptual  MetricStatus = "conceptual"
	MetricStatusError       MetricStatus = "error"
	MetricStatusImplemented MetricStatus = "implemented"
	MetricStatusInProgress  MetricStatus = "in_progress"
	MetricStatusOriginated  MetricStatus = "originated"
	MetricStatusProposed    MetricStatus = "proposed"
	MetricStatusReported    MetricStatus = "reported"
)

// String returns the canonical string representation of the MetricStatus.
func (s MetricStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical MetricStatus value.
func (s MetricStatus) IsValid() bool {
	switch s {
	case MetricStatusActive, MetricStatusAnalyzed, MetricStatusApproved,
		MetricStatusArchived, MetricStatusCollected, MetricStatusCompleted,
		MetricStatusConceptual, MetricStatusError, MetricStatusImplemented,
		MetricStatusInProgress, MetricStatusOriginated, MetricStatusProposed,
		MetricStatusReported:
		return true
	default:
		return false
	}
}

// Values returns all canonical MetricStatus values in deterministic order.
func (MetricStatus) Values() []MetricStatus {
	return []MetricStatus{
		MetricStatusActive,
		MetricStatusAnalyzed,
		MetricStatusApproved,
		MetricStatusArchived,
		MetricStatusCollected,
		MetricStatusCompleted,
		MetricStatusConceptual,
		MetricStatusError,
		MetricStatusImplemented,
		MetricStatusInProgress,
		MetricStatusOriginated,
		MetricStatusProposed,
		MetricStatusReported,
	}
}

// AllMetricStatuses returns all canonical MetricStatus values in deterministic order.
func AllMetricStatuses() []MetricStatus {
	return MetricStatus("").Values()
}

// RemoteKernelStatus represents lifecycle states for federated remote kernels.
type RemoteKernelStatus string

const (
	RemoteKernelStatusApproved    RemoteKernelStatus = "approved"
	RemoteKernelStatusArchived    RemoteKernelStatus = "archived"
	RemoteKernelStatusConceptual  RemoteKernelStatus = "conceptual"
	RemoteKernelStatusError       RemoteKernelStatus = "error"
	RemoteKernelStatusImplemented RemoteKernelStatus = "implemented"
	RemoteKernelStatusInProgress  RemoteKernelStatus = "in_progress"
	RemoteKernelStatusOriginated  RemoteKernelStatus = "originated"
	RemoteKernelStatusProposed    RemoteKernelStatus = "proposed"
)

// String returns the canonical string representation of the RemoteKernelStatus.
func (s RemoteKernelStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical RemoteKernelStatus value.
func (s RemoteKernelStatus) IsValid() bool {
	switch s {
	case RemoteKernelStatusApproved, RemoteKernelStatusArchived, RemoteKernelStatusConceptual,
		RemoteKernelStatusError, RemoteKernelStatusImplemented, RemoteKernelStatusInProgress,
		RemoteKernelStatusOriginated, RemoteKernelStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical RemoteKernelStatus values in deterministic order.
func (RemoteKernelStatus) Values() []RemoteKernelStatus {
	return []RemoteKernelStatus{
		RemoteKernelStatusApproved,
		RemoteKernelStatusArchived,
		RemoteKernelStatusConceptual,
		RemoteKernelStatusError,
		RemoteKernelStatusImplemented,
		RemoteKernelStatusInProgress,
		RemoteKernelStatusOriginated,
		RemoteKernelStatusProposed,
	}
}

// AllRemoteKernelStatuses returns all canonical RemoteKernelStatus values in deterministic order.
func AllRemoteKernelStatuses() []RemoteKernelStatus {
	return RemoteKernelStatus("").Values()
}

// ResolverStatus represents lifecycle states for resolver registrations.
type ResolverStatus string

const (
	ResolverStatusApproved    ResolverStatus = "approved"
	ResolverStatusArchived    ResolverStatus = "archived"
	ResolverStatusConceptual  ResolverStatus = "conceptual"
	ResolverStatusError       ResolverStatus = "error"
	ResolverStatusImplemented ResolverStatus = "implemented"
	ResolverStatusInProgress  ResolverStatus = "in_progress"
	ResolverStatusOriginated  ResolverStatus = "originated"
	ResolverStatusProposed    ResolverStatus = "proposed"
)

// String returns the canonical string representation of the ResolverStatus.
func (s ResolverStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical ResolverStatus value.
func (s ResolverStatus) IsValid() bool {
	switch s {
	case ResolverStatusApproved, ResolverStatusArchived, ResolverStatusConceptual,
		ResolverStatusError, ResolverStatusImplemented, ResolverStatusInProgress,
		ResolverStatusOriginated, ResolverStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical ResolverStatus values in deterministic order.
func (ResolverStatus) Values() []ResolverStatus {
	return []ResolverStatus{
		ResolverStatusApproved,
		ResolverStatusArchived,
		ResolverStatusConceptual,
		ResolverStatusError,
		ResolverStatusImplemented,
		ResolverStatusInProgress,
		ResolverStatusOriginated,
		ResolverStatusProposed,
	}
}

// AllResolverStatuses returns all canonical ResolverStatus values in deterministic order.
func AllResolverStatuses() []ResolverStatus {
	return ResolverStatus("").Values()
}

// RiskBlockerStatus represents lifecycle states for risk and blocker objects.
type RiskBlockerStatus string

const (
	RiskBlockerStatusArchived    RiskBlockerStatus = "archived"
	RiskBlockerStatusConceptual  RiskBlockerStatus = "conceptual"
	RiskBlockerStatusError       RiskBlockerStatus = "error"
	RiskBlockerStatusImplemented RiskBlockerStatus = "implemented"
	RiskBlockerStatusInProgress  RiskBlockerStatus = "in_progress"
	RiskBlockerStatusOpen        RiskBlockerStatus = "open"
	RiskBlockerStatusOriginated  RiskBlockerStatus = "originated"
	RiskBlockerStatusProposed    RiskBlockerStatus = "proposed"
)

// String returns the canonical string representation of the RiskBlockerStatus.
func (s RiskBlockerStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical RiskBlockerStatus value.
func (s RiskBlockerStatus) IsValid() bool {
	switch s {
	case RiskBlockerStatusArchived, RiskBlockerStatusConceptual, RiskBlockerStatusError,
		RiskBlockerStatusImplemented, RiskBlockerStatusInProgress, RiskBlockerStatusOpen,
		RiskBlockerStatusOriginated, RiskBlockerStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical RiskBlockerStatus values in deterministic order.
func (RiskBlockerStatus) Values() []RiskBlockerStatus {
	return []RiskBlockerStatus{
		RiskBlockerStatusArchived,
		RiskBlockerStatusConceptual,
		RiskBlockerStatusError,
		RiskBlockerStatusImplemented,
		RiskBlockerStatusInProgress,
		RiskBlockerStatusOpen,
		RiskBlockerStatusOriginated,
		RiskBlockerStatusProposed,
	}
}

// AllRiskBlockerStatuses returns all canonical RiskBlockerStatus values in deterministic order.
func AllRiskBlockerStatuses() []RiskBlockerStatus {
	return RiskBlockerStatus("").Values()
}

// SchedulerHandlerBindingStatus represents lifecycle states for scheduler handler bindings.
type SchedulerHandlerBindingStatus string

const (
	SchedulerHandlerBindingStatusApproved    SchedulerHandlerBindingStatus = "approved"
	SchedulerHandlerBindingStatusArchived    SchedulerHandlerBindingStatus = "archived"
	SchedulerHandlerBindingStatusConceptual  SchedulerHandlerBindingStatus = "conceptual"
	SchedulerHandlerBindingStatusError       SchedulerHandlerBindingStatus = "error"
	SchedulerHandlerBindingStatusImplemented SchedulerHandlerBindingStatus = "implemented"
	SchedulerHandlerBindingStatusInProgress  SchedulerHandlerBindingStatus = "in_progress"
	SchedulerHandlerBindingStatusOriginated  SchedulerHandlerBindingStatus = "originated"
	SchedulerHandlerBindingStatusProposed    SchedulerHandlerBindingStatus = "proposed"
)

// String returns the canonical string representation of the SchedulerHandlerBindingStatus.
func (s SchedulerHandlerBindingStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical SchedulerHandlerBindingStatus value.
func (s SchedulerHandlerBindingStatus) IsValid() bool {
	switch s {
	case SchedulerHandlerBindingStatusApproved, SchedulerHandlerBindingStatusArchived,
		SchedulerHandlerBindingStatusConceptual, SchedulerHandlerBindingStatusError,
		SchedulerHandlerBindingStatusImplemented, SchedulerHandlerBindingStatusInProgress,
		SchedulerHandlerBindingStatusOriginated, SchedulerHandlerBindingStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical SchedulerHandlerBindingStatus values in deterministic order.
func (SchedulerHandlerBindingStatus) Values() []SchedulerHandlerBindingStatus {
	return []SchedulerHandlerBindingStatus{
		SchedulerHandlerBindingStatusApproved,
		SchedulerHandlerBindingStatusArchived,
		SchedulerHandlerBindingStatusConceptual,
		SchedulerHandlerBindingStatusError,
		SchedulerHandlerBindingStatusImplemented,
		SchedulerHandlerBindingStatusInProgress,
		SchedulerHandlerBindingStatusOriginated,
		SchedulerHandlerBindingStatusProposed,
	}
}

// AllSchedulerHandlerBindingStatuses returns all canonical SchedulerHandlerBindingStatus values in deterministic order.
func AllSchedulerHandlerBindingStatuses() []SchedulerHandlerBindingStatus {
	return SchedulerHandlerBindingStatus("").Values()
}

// TemplateStatus represents lifecycle states for template objects.
type TemplateStatus string

const (
	TemplateStatusApproved    TemplateStatus = "approved"
	TemplateStatusArchived    TemplateStatus = "archived"
	TemplateStatusConceptual  TemplateStatus = "conceptual"
	TemplateStatusError       TemplateStatus = "error"
	TemplateStatusImplemented TemplateStatus = "implemented"
	TemplateStatusInProgress  TemplateStatus = "in_progress"
	TemplateStatusOriginated  TemplateStatus = "originated"
	TemplateStatusProposed    TemplateStatus = "proposed"
)

// String returns the canonical string representation of the TemplateStatus.
func (s TemplateStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical TemplateStatus value.
func (s TemplateStatus) IsValid() bool {
	switch s {
	case TemplateStatusApproved, TemplateStatusArchived, TemplateStatusConceptual,
		TemplateStatusError, TemplateStatusImplemented, TemplateStatusInProgress,
		TemplateStatusOriginated, TemplateStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical TemplateStatus values in deterministic order.
func (TemplateStatus) Values() []TemplateStatus {
	return []TemplateStatus{
		TemplateStatusApproved,
		TemplateStatusArchived,
		TemplateStatusConceptual,
		TemplateStatusError,
		TemplateStatusImplemented,
		TemplateStatusInProgress,
		TemplateStatusOriginated,
		TemplateStatusProposed,
	}
}

// AllTemplateStatuses returns all canonical TemplateStatus values in deterministic order.
func AllTemplateStatuses() []TemplateStatus {
	return TemplateStatus("").Values()
}

// WatchdogRegistrationStatus represents lifecycle states for watchdog registrations.
type WatchdogRegistrationStatus string

const (
	WatchdogRegistrationStatusApproved    WatchdogRegistrationStatus = "approved"
	WatchdogRegistrationStatusArchived    WatchdogRegistrationStatus = "archived"
	WatchdogRegistrationStatusConceptual  WatchdogRegistrationStatus = "conceptual"
	WatchdogRegistrationStatusError       WatchdogRegistrationStatus = "error"
	WatchdogRegistrationStatusImplemented WatchdogRegistrationStatus = "implemented"
	WatchdogRegistrationStatusInProgress  WatchdogRegistrationStatus = "in_progress"
	WatchdogRegistrationStatusOriginated  WatchdogRegistrationStatus = "originated"
	WatchdogRegistrationStatusProposed    WatchdogRegistrationStatus = "proposed"
)

// String returns the canonical string representation of the WatchdogRegistrationStatus.
func (s WatchdogRegistrationStatus) String() string {
	return string(s)
}

// IsValid reports whether s is a canonical WatchdogRegistrationStatus value.
func (s WatchdogRegistrationStatus) IsValid() bool {
	switch s {
	case WatchdogRegistrationStatusApproved, WatchdogRegistrationStatusArchived,
		WatchdogRegistrationStatusConceptual, WatchdogRegistrationStatusError,
		WatchdogRegistrationStatusImplemented, WatchdogRegistrationStatusInProgress,
		WatchdogRegistrationStatusOriginated, WatchdogRegistrationStatusProposed:
		return true
	default:
		return false
	}
}

// Values returns all canonical WatchdogRegistrationStatus values in deterministic order.
func (WatchdogRegistrationStatus) Values() []WatchdogRegistrationStatus {
	return []WatchdogRegistrationStatus{
		WatchdogRegistrationStatusApproved,
		WatchdogRegistrationStatusArchived,
		WatchdogRegistrationStatusConceptual,
		WatchdogRegistrationStatusError,
		WatchdogRegistrationStatusImplemented,
		WatchdogRegistrationStatusInProgress,
		WatchdogRegistrationStatusOriginated,
		WatchdogRegistrationStatusProposed,
	}
}

// AllWatchdogRegistrationStatuses returns all canonical WatchdogRegistrationStatus values in deterministic order.
func AllWatchdogRegistrationStatuses() []WatchdogRegistrationStatus {
	return WatchdogRegistrationStatus("").Values()
}
