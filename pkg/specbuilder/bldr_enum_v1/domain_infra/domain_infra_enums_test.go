package domain_infra_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/specbuilder/bldr_enum_v1/domain_infra"
)

type infraEnum interface {
	~string
	String() string
	IsValid() bool
}

func assertInfraEnumContract[T infraEnum](
	t *testing.T,
	label string,
	all []T,
	fromMethod []T,
	expected []string,
	makeValue func(string) T,
) {
	t.Helper()
	require.Equal(t, all, fromMethod, "%s All*Statuses() must match Values()", label)
	require.Len(t, all, len(expected), "%s canonical count mismatch", label)

	got := make([]string, 0, len(all))
	for _, v := range all {
		assert.True(t, v.IsValid(), "%s value %q must be valid", label, v.String())
		got = append(got, v.String())
	}
	assert.Equal(t, expected, got, "%s canonical values mismatch", label)

	// Verify defensive copy on Values() slice.
	originalFirst := fromMethod[0]
	fromMethod[0] = makeValue("mutated")
	assert.Equal(t, originalFirst, all[0], "%s Values() must return a fresh slice", label)

	for _, bad := range []string{"", " ", "ACTIVE", "unknown_status", "open; DROP TABLE objects;"} {
		assert.False(t, makeValue(bad).IsValid(), "%s(%q) must fail closed", label, bad)
	}
}

func TestDomainInfraCoreEnums_Contracts(t *testing.T) {
	t.Parallel()

	assertInfraEnumContract(t, "TDEEnvelopeStatus",
		domain_infra.AllTDEEnvelopeStatuses(),
		domain_infra.TDEEnvelopeStatus("").Values(),
		[]string{"approved", "conceptual", "error", "originated", "pending", "rejected"},
		func(s string) domain_infra.TDEEnvelopeStatus { return domain_infra.TDEEnvelopeStatus(s) },
	)
	assertInfraEnumContract(t, "AuditEventAggregationStatus",
		domain_infra.AllAuditEventAggregationStatuses(),
		domain_infra.AuditEventAggregationStatus("").Values(),
		[]string{"aggregated", "aggregating", "archived", "conceptual", "deleted", "originated", "pending"},
		func(s string) domain_infra.AuditEventAggregationStatus {
			return domain_infra.AuditEventAggregationStatus(s)
		},
	)
	assertInfraEnumContract(t, "AuthStrategyStatus",
		domain_infra.AllAuthStrategyStatuses(),
		domain_infra.AuthStrategyStatus("").Values(),
		[]string{"active", "archived", "conceptual", "disabled", "error", "originated"},
		func(s string) domain_infra.AuthStrategyStatus { return domain_infra.AuthStrategyStatus(s) },
	)
	assertInfraEnumContract(t, "BucketingStrategyStatus",
		domain_infra.AllBucketingStrategyStatuses(),
		domain_infra.BucketingStrategyStatus("").Values(),
		[]string{"active", "archived", "conceptual", "error", "originated"},
		func(s string) domain_infra.BucketingStrategyStatus { return domain_infra.BucketingStrategyStatus(s) },
	)
	assertInfraEnumContract(t, "CertificateStatus",
		domain_infra.AllCertificateStatuses(),
		domain_infra.CertificateStatus("").Values(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"},
		func(s string) domain_infra.CertificateStatus { return domain_infra.CertificateStatus(s) },
	)
	assertInfraEnumContract(t, "ChangeJournalEntryStatus",
		domain_infra.AllChangeJournalEntryStatuses(),
		domain_infra.ChangeJournalEntryStatus("").Values(),
		[]string{"aggregated", "archived", "completed", "conceptual", "error", "failed", "originated", "pending", "reverted"},
		func(s string) domain_infra.ChangeJournalEntryStatus { return domain_infra.ChangeJournalEntryStatus(s) },
	)
	assertInfraEnumContract(t, "ExtensibleObjectStatus",
		domain_infra.AllExtensibleObjectStatuses(),
		domain_infra.ExtensibleObjectStatus("").Values(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"},
		func(s string) domain_infra.ExtensibleObjectStatus { return domain_infra.ExtensibleObjectStatus(s) },
	)
}

func TestDomainInfraSchemaAndRegistryEnums_Contracts(t *testing.T) {
	t.Parallel()

	assertInfraEnumContract(t, "IntegrityManifestStatus",
		domain_infra.AllIntegrityManifestStatuses(),
		domain_infra.IntegrityManifestStatus("").Values(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"},
		func(s string) domain_infra.IntegrityManifestStatus { return domain_infra.IntegrityManifestStatus(s) },
	)
	assertInfraEnumContract(t, "KeystoreEntryStatus",
		domain_infra.AllKeystoreEntryStatuses(),
		domain_infra.KeystoreEntryStatus("").Values(),
		[]string{"active", "archived", "conceptual", "error", "originated", "revoked"},
		func(s string) domain_infra.KeystoreEntryStatus { return domain_infra.KeystoreEntryStatus(s) },
	)
	assertInfraEnumContract(t, "KindSynonymStatus",
		domain_infra.AllKindSynonymStatuses(),
		domain_infra.KindSynonymStatus("").Values(),
		[]string{"active", "archived", "conceptual", "error", "originated"},
		func(s string) domain_infra.KindSynonymStatus { return domain_infra.KindSynonymStatus(s) },
	)
	assertInfraEnumContract(t, "NamespaceRegistryStatus",
		domain_infra.AllNamespaceRegistryStatuses(),
		domain_infra.NamespaceRegistryStatus("").Values(),
		[]string{"active", "archived", "conceptual", "deprecated", "originated"},
		func(s string) domain_infra.NamespaceRegistryStatus { return domain_infra.NamespaceRegistryStatus(s) },
	)
	assertInfraEnumContract(t, "NamespaceStatus",
		domain_infra.AllNamespaceStatuses(),
		domain_infra.NamespaceStatus("").Values(),
		[]string{"active", "archived", "conceptual", "deprecated", "originated"},
		func(s string) domain_infra.NamespaceStatus { return domain_infra.NamespaceStatus(s) },
	)
	assertInfraEnumContract(t, "ObjectSpecStatus",
		domain_infra.AllObjectSpecStatuses(),
		domain_infra.ObjectSpecStatus("").Values(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"},
		func(s string) domain_infra.ObjectSpecStatus { return domain_infra.ObjectSpecStatus(s) },
	)
}

func TestDomainInfraRuntimeAndMCPEnums_Contracts(t *testing.T) {
	t.Parallel()

	assertInfraEnumContract(t, "ContextRefreshScheduleStatus",
		domain_infra.AllContextRefreshScheduleStatuses(),
		domain_infra.ContextRefreshScheduleStatus("").Values(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"},
		func(s string) domain_infra.ContextRefreshScheduleStatus {
			return domain_infra.ContextRefreshScheduleStatus(s)
		},
	)
	assertInfraEnumContract(t, "DisplayStatus",
		domain_infra.AllDisplayStatuses(),
		domain_infra.DisplayStatus("").Values(),
		[]string{"archived", "conceptual", "configured", "created", "error", "originated", "rendered", "validated"},
		func(s string) domain_infra.DisplayStatus { return domain_infra.DisplayStatus(s) },
	)
	assertInfraEnumContract(t, "MCPBuiltInToolStatus",
		domain_infra.AllMCPBuiltInToolStatuses(),
		domain_infra.MCPBuiltInToolStatus("").Values(),
		[]string{"active", "archived", "conceptual", "deprecated", "draft", "originated", "proposed", "under_review"},
		func(s string) domain_infra.MCPBuiltInToolStatus { return domain_infra.MCPBuiltInToolStatus(s) },
	)
	assertInfraEnumContract(t, "MCPSpecStatus",
		domain_infra.AllMCPSpecStatuses(),
		domain_infra.MCPSpecStatus("").Values(),
		[]string{"active", "archived", "conceptual", "deprecated", "draft", "error", "originated"},
		func(s string) domain_infra.MCPSpecStatus { return domain_infra.MCPSpecStatus(s) },
	)
	assertInfraEnumContract(t, "MetadataPackageStatus",
		domain_infra.AllMetadataPackageStatuses(),
		domain_infra.MetadataPackageStatus("").Values(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"},
		func(s string) domain_infra.MetadataPackageStatus { return domain_infra.MetadataPackageStatus(s) },
	)
	assertInfraEnumContract(t, "MetricStatus",
		domain_infra.AllMetricStatuses(),
		domain_infra.MetricStatus("").Values(),
		[]string{"active", "analyzed", "approved", "archived", "collected", "completed", "conceptual", "error", "implemented", "in_progress", "originated", "proposed", "reported"},
		func(s string) domain_infra.MetricStatus { return domain_infra.MetricStatus(s) },
	)
}

func TestDomainInfraCoordinationAndTelemetryEnums_Contracts(t *testing.T) {
	t.Parallel()

	assertInfraEnumContract(t, "RemoteKernelStatus",
		domain_infra.AllRemoteKernelStatuses(),
		domain_infra.RemoteKernelStatus("").Values(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"},
		func(s string) domain_infra.RemoteKernelStatus { return domain_infra.RemoteKernelStatus(s) },
	)
	assertInfraEnumContract(t, "ResolverStatus",
		domain_infra.AllResolverStatuses(),
		domain_infra.ResolverStatus("").Values(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"},
		func(s string) domain_infra.ResolverStatus { return domain_infra.ResolverStatus(s) },
	)
	assertInfraEnumContract(t, "RiskBlockerStatus",
		domain_infra.AllRiskBlockerStatuses(),
		domain_infra.RiskBlockerStatus("").Values(),
		[]string{"archived", "conceptual", "error", "implemented", "in_progress", "open", "originated", "proposed"},
		func(s string) domain_infra.RiskBlockerStatus { return domain_infra.RiskBlockerStatus(s) },
	)
	assertInfraEnumContract(t, "SchedulerHandlerBindingStatus",
		domain_infra.AllSchedulerHandlerBindingStatuses(),
		domain_infra.SchedulerHandlerBindingStatus("").Values(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"},
		func(s string) domain_infra.SchedulerHandlerBindingStatus {
			return domain_infra.SchedulerHandlerBindingStatus(s)
		},
	)
	assertInfraEnumContract(t, "TemplateStatus",
		domain_infra.AllTemplateStatuses(),
		domain_infra.TemplateStatus("").Values(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"},
		func(s string) domain_infra.TemplateStatus { return domain_infra.TemplateStatus(s) },
	)
	assertInfraEnumContract(t, "WatchdogRegistrationStatus",
		domain_infra.AllWatchdogRegistrationStatuses(),
		domain_infra.WatchdogRegistrationStatus("").Values(),
		[]string{"approved", "archived", "conceptual", "error", "implemented", "in_progress", "originated", "proposed"},
		func(s string) domain_infra.WatchdogRegistrationStatus {
			return domain_infra.WatchdogRegistrationStatus(s)
		},
	)
}
