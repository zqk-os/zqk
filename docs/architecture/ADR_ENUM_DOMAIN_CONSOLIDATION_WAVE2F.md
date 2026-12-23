# ADR: Enum Domain Consolidation Wave 2F — Consolidate 25 Infrastructure/Platform `shared_*` Shims into `domain_infra` (`F-ARCH-005`)

- **Status:** Accepted
- **Date:** 2026-12-23
- **Scope:** `pkg/specbuilder/bldr_enum_v1/domain_infra/`, `pkg/specbuilder/bldr_enum_v1/`, `pkg/specbuilder/instance_builders/enum_codegen.go`, `pkg/scheduler/hourglass.go`, `packs/*/bldr_enum_v1/`
- **Finding:** CEF `F-ARCH-005` (`docs/quality/cef-follow-up-v0.15.md`)
- **Predecessors:** [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md), [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)

---

## Context

Following Wave 1 (`139 -> 130`, concrete ownership in `domain_kernel` and `domain_platform`) and Wave 2A (`130 -> 123`, retiring 7 compatibility shims), `pkg/specbuilder/bldr_enum_v1/` still contained 69 `shared_*` micro-packages. Of those, 25 belonged to core infrastructure, security, schema, runtime, MCP, telemetry, and scheduler coordination domains (`shared__internal_tde_envelopes`, `shared_audit_event_aggregations`, `shared_auth_strategies`, `shared_bucketing_strategies`, `shared_certificates`, `shared_change_journal_entries`, `shared_context_refresh_schedules`, `shared_displays`, `shared_extensible_objects`, `shared_integrity_manifests`, `shared_keystore_entries`, `shared_kind_synonyms`, `shared_mcp_built_in_tools`, `shared_mcp_specs`, `shared_metadata_packages`, `shared_metrics`, `shared_namespace_registries`, `shared_namespaces`, `shared_object_specs`, `shared_remote_kernels`, `shared_resolvers`, `shared_risk_blockers`, `shared_scheduler_handler_bindings`, `shared_templates`, and `shared_watchdog_registrations`).

Keeping these 25 micro-packages inflated the Go package graph, forced `pkg/scheduler/hourglass.go` and 33 generated per-kind enum files to import fragmented `shared_*` shims, and caused `pkg/specbuilder/instance_builders/enum_codegen.go` to re-emit standalone `shared_*` directories during regeneration.

---

## Decision

Wave 2F introduces the leaf concrete domain package `pkg/specbuilder/bldr_enum_v1/domain_infra`, migrates all 35 direct callers (33 generated per-kind `enums_generated.go` files across `pkg/` and `packs/` plus `pkg/scheduler/hourglass.go` and `pkg/scheduler/pid_file_hourglass_lifecycle_coverage_test.go`), routes `enum_codegen.go` directly to `domain_infra`, and deletes all 25 retired `shared_*` directories. Relative to the Wave 2A baseline, `pkg/specbuilder/bldr_enum_v1/` drops from **123** to **99** total directories (`-25` retired, `+1` `domain_infra`) and from **69** to **44** `shared_*` directories (41 retired `shared_*` packages tracked cumulatively on this branch, advancing `F-ARCH-005` alongside parallel Waves 2B–2E toward `0` remaining `shared_*` directories).

### 1. Direct `domain_infra` Routing Topology

```mermaid
flowchart TD
    PerKindCore["21 Core Per-Kind Enums\n(tde_envelope, certificate, keystore_entry,\nnamespace, object_spec, remote_kernel, ...)"] -->|"Go Type Aliases (=)"| Infra["domain_infra\n(25 Concrete Status Types, 0 Legacy Imports)"]
    PerKindPacks["12 Pack Per-Kind Enums\n(agent, display, metric, qa packs)"] -->|"Go Type Aliases (=)"| Infra
    Scheduler["pkg/scheduler/hourglass.go"] -->|"Direct RiskBlockerStatus Constants"| Infra
    Codegen["enum_codegen.go\n(Kernel Output Target)"] -.->|"Skips 25 Retired shared_* Dirs"| Infra
```

### 2. Retired Shims & Concrete `domain_infra` Ownership Map

| Retired Shim Package | Concrete `domain_infra` Type | Helper Constructor | Source File |
| :--- | :--- | :--- | :--- |
| `shared__internal_tde_envelopes` | `TDEEnvelopeStatus` | `AllTDEEnvelopeStatuses()` | `domain_infra_enums.go` |
| `shared_audit_event_aggregations` | `AuditEventAggregationStatus` | `AllAuditEventAggregationStatuses()` | `domain_infra_enums.go` |
| `shared_auth_strategies` | `AuthStrategyStatus` | `AllAuthStrategyStatuses()` | `domain_infra_enums.go` |
| `shared_bucketing_strategies` | `BucketingStrategyStatus` | `AllBucketingStrategyStatuses()` | `domain_infra_enums.go` |
| `shared_certificates` | `CertificateStatus` | `AllCertificateStatuses()` | `domain_infra_enums.go` |
| `shared_change_journal_entries` | `ChangeJournalEntryStatus` | `AllChangeJournalEntryStatuses()` | `domain_infra_enums.go` |
| `shared_extensible_objects` | `ExtensibleObjectStatus` | `AllExtensibleObjectStatuses()` | `domain_infra_enums.go` |
| `shared_integrity_manifests` | `IntegrityManifestStatus` | `AllIntegrityManifestStatuses()` | `domain_infra_enums.go` |
| `shared_keystore_entries` | `KeystoreEntryStatus` | `AllKeystoreEntryStatuses()` | `domain_infra_enums.go` |
| `shared_kind_synonyms` | `KindSynonymStatus` | `AllKindSynonymStatuses()` | `domain_infra_enums.go` |
| `shared_namespace_registries` | `NamespaceRegistryStatus` | `AllNamespaceRegistryStatuses()` | `domain_infra_enums.go` |
| `shared_namespaces` | `NamespaceStatus` | `AllNamespaceStatuses()` | `domain_infra_enums.go` |
| `shared_object_specs` | `ObjectSpecStatus` | `AllObjectSpecStatuses()` | `domain_infra_enums.go` |
| `shared_context_refresh_schedules` | `ContextRefreshScheduleStatus` | `AllContextRefreshScheduleStatuses()` | `domain_infra_runtime_enums.go` |
| `shared_displays` | `DisplayStatus` | `AllDisplayStatuses()` | `domain_infra_runtime_enums.go` |
| `shared_mcp_built_in_tools` | `MCPBuiltInToolStatus` | `AllMCPBuiltInToolStatuses()` | `domain_infra_runtime_enums.go` |
| `shared_mcp_specs` | `MCPSpecStatus` | `AllMCPSpecStatuses()` | `domain_infra_runtime_enums.go` |
| `shared_metadata_packages` | `MetadataPackageStatus` | `AllMetadataPackageStatuses()` | `domain_infra_runtime_enums.go` |
| `shared_metrics` | `MetricStatus` | `AllMetricStatuses()` | `domain_infra_runtime_enums.go` |
| `shared_remote_kernels` | `RemoteKernelStatus` | `AllRemoteKernelStatuses()` | `domain_infra_runtime_enums.go` |
| `shared_resolvers` | `ResolverStatus` | `AllResolverStatuses()` | `domain_infra_runtime_enums.go` |
| `shared_risk_blockers` | `RiskBlockerStatus` | `AllRiskBlockerStatuses()` | `domain_infra_runtime_enums.go` |
| `shared_scheduler_handler_bindings` | `SchedulerHandlerBindingStatus` | `AllSchedulerHandlerBindingStatuses()` | `domain_infra_runtime_enums.go` |
| `shared_templates` | `TemplateStatus` | `AllTemplateStatuses()` | `domain_infra_runtime_enums.go` |
| `shared_watchdog_registrations` | `WatchdogRegistrationStatus` | `AllWatchdogRegistrationStatuses()` | `domain_infra_runtime_enums.go` |

Every type in `domain_infra` is a concrete `string`-backed type with zero legacy imports, exposing `String() string`, fail-closed `IsValid() bool`, defensive-copy `Values() []T`, and `All<Type>es() []T`, verified to 100.0% statement coverage under `-race` in `domain_infra_enums_test.go`.

### 3. Codegen Non-Resurrection & External Pack Preservation

`pkg/specbuilder/instance_builders/enum_codegen.go` adds `consolidatedInfraSharedStatusOwner` behind `consolidatedSharedStatusOwner`:

- **Kernel target (`EnumImportBase(outputDir) == enumModuleBasePath`):** Routes all 25 `shared_*` segments directly to `domain_infra` (`domain_infraenum`) without creating retired `shared_*` directories.
- **External modular packs (`EnumImportBase(outputDir) != enumModuleBasePath`):** Preserved unchanged so pack-local generation never rewrites imports to kernel domain packages.

### 4. Three-Fold Proof Verification Matrix

| Proof Plane | Test Suite & Guard | Enforced Invariant |
| :--- | :--- | :--- |
| **Static Floor** | `TestDomainEnumConsolidation_StaticFloor`, `TestDomainEnumConsolidation_Wave2F_DomainInfra/StaticFloor`, `TestDomainEnumConsolidation_NoRetiredSharedImportsRepoWide` | `domain_infra` holds only concrete types with zero legacy imports; directory caps ratcheted (`<= 99` total, `<= 44` `shared_*` relative to Wave 2A base); all 41 retired `shared_*` directories absent; repo-wide AST scan across `pkg/`, `cmd/`, and `packs/` verifies zero retired imports. |
| **Operational Proof** | `TestDomainEnumConsolidation_Wave2F_DomainInfra/OperationalProof`, `domain_infra_enums_test.go`, `TestGenerateEnumsForSpec_ConsolidatedDomainsSkipRetiredSharedShims` | 100.0% statement coverage under `-race` for all 25 concrete `domain_infra` types; compile-time and runtime type identity verified across all 25 consolidated kind groups (26 per-kind enum packages); codegen skips retired `shared_*` dirs for `keystore_entry`, `namespace`, `certificate`, `watchdog_registration`, and `base_metric`. |
| **Negative Adversarial Boundary** | `TestDomainEnumConsolidation_Wave2F_DomainInfra/NegativeAdversarialBoundary`, `TestConsolidatedDomainOwners_Wave2FDomainInfra` | Fail-closed `IsValid() == false` across all 25 types on empty/uppercase/injection strings; AST guard rejects synthetic upward `shared_*` imports in `domain_infra` and retired Wave 2F caller imports; pack output directories rejected from kernel `domain_infra` rewriting. |

---

## Consequences

- **Major package graph reduction:** Eliminates 25 `shared_*` directories (49 generated Go/test files) in favor of one cohesive leaf package (`domain_infra`) with zero caller breakage.
- **Zero-regression AST & codegen ratchet:** Neither instance-builder regeneration nor accidental imports can resurrect any of the 25 retired `shared_*` packages.
- **Final wave alignment:** Combined sequentially with Waves 2B–2E (`domain_agent`, `domain_governance`, `domain_org`, `domain_delivery`), all remaining `shared_*` micro-packages in `pkg/specbuilder/bldr_enum_v1/` reach `0` for `F-ARCH-005` closure.

---

## Related Documents

- [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md)
- [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)
- [`SPECBUILDER_CODEGEN_CONSOLIDATION.md`](./SPECBUILDER_CODEGEN_CONSOLIDATION.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
