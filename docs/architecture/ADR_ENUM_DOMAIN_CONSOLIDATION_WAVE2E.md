# ADR: Enum Domain Consolidation Wave 2E — Consolidate 12 Delivery & Pipeline `shared_*` Micro-Packages into `domain_delivery` (`F-ARCH-005`)

- **Status:** Accepted
- **Date:** 2026-12-23
- **Scope:** `pkg/specbuilder/bldr_enum_v1/domain_delivery/`, `pkg/specbuilder/bldr_enum_v1/pipeline_definitions/`, `pkg/specbuilder/bldr_enum_v1/rollback_report/`, `packs/{display,library,pipeline,qa,release,vocabulary,work,workflow}/bldr_enum_v1/`, `pkg/specbuilder/instance_builders/enum_codegen.go`
- **Finding:** CEF `F-ARCH-005` (`docs/quality/cef-follow-up-v0.15.md`)
- **Predecessor:** [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)

---

## Context

Wave 1 (`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`) established concrete enum ownership in `domain_kernel` and `domain_platform` and pruned 9 zero-caller micro-packages (`139 -> 130`). Wave 2A (`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`) retired all 7 compatibility shims (`130 -> 123`), routed `enum_codegen.go` directly to `domain_kernel` and `domain_platform`, and locked a repo-wide AST retired-import guard.

Across `pkg/specbuilder/bldr_enum_v1/`, 69 `shared_*` status micro-packages remained on trunk, including a cohesive cluster of 12 delivery and pipeline status packages (`shared_code_references`, `shared_components`, `shared_import_trackings`, `shared_pipeline_definitions`, `shared_pipeline_executions`, `shared_pipelines`, `shared_releases`, `shared_rollback_reports`, `shared_scenarios`, `shared_technical_debts`, `shared_technical_specs`, `shared_workflows`). Each of those 12 directories held a two-file micro-package (`status_enums_generated.go` + `enums_generated_test.go`) serving 13 per-kind enum callers across `packs/` and `pkg/specbuilder/bldr_enum_v1/`.

---

## Decision

Wave 2E introduces the zero-dependency leaf domain package `pkg/specbuilder/bldr_enum_v1/domain_delivery`, migrates `enum_codegen.go` and all 13 per-kind callers directly to `domain_delivery`, deletes all 12 redundant `shared_*` directories (24 generated files), and ratchets the AST directory ceilings in `domain_consolidation_test.go` (`123 -> 112` total directories, `69 -> 57` `shared_*` directories, `28` cumulative retired `shared_*` packages tracked).

### 1. Direct Domain Routing Topology

```mermaid
flowchart TD
    PackCallers["Pack Delivery & Pipeline Enums\n(code_reference, component, import_tracking,\npipeline, pipeline_definition, pipeline_execution,\nrelease, scenario, technical_debt,\ntechnical_spec, workflow)"] -->|"Go Type Aliases (=)"| Delivery["domain_delivery\n(12 Concrete Types, 0 Legacy Imports)"]
    KernelCallers["Kernel Delivery Enums\n(pipeline_definitions, rollback_report)"] -->|"Go Type Aliases (=)"| Delivery
    Codegen["enum_codegen.go\n(Kernel Output Target)"] -.->|"Skips 12 Retired shared_* Dirs"| Delivery
```

### 2. Retired Micro-Packages & Caller Migration Map

| Retired Micro-Package | Canonical Domain Owner | Concrete Type | Constant Prefix | Migrated Direct Caller(s) |
| :--- | :--- | :--- | :--- | :--- |
| `shared_code_references` | `domain_delivery` | `CodeReferenceStatus` | `CodeReferenceStatus` | `packs/qa/bldr_enum_v1/code_reference` |
| `shared_components` | `domain_delivery` | `ComponentStatus` | `ComponentStatus` | `packs/display/bldr_enum_v1/component` |
| `shared_import_trackings` | `domain_delivery` | `ImportTrackingStatus` | `ImportTrackingStatus` | `packs/vocabulary/bldr_enum_v1/import_tracking` |
| `shared_pipeline_definitions` | `domain_delivery` | `PipelineDefinitionStatus` | `PipelineDefinitionStatus` | `packs/pipeline/bldr_enum_v1/pipeline_definition`, `pkg/specbuilder/bldr_enum_v1/pipeline_definitions` |
| `shared_pipeline_executions` | `domain_delivery` | `PipelineExecutionStatus` | `PipelineExecutionStatus` | `packs/pipeline/bldr_enum_v1/pipeline_execution` |
| `shared_pipelines` | `domain_delivery` | `PipelineStatus` | `PipelineStatus` | `packs/pipeline/bldr_enum_v1/pipeline` |
| `shared_releases` | `domain_delivery` | `ReleaseStatus` | `ReleaseStatus` | `packs/release/bldr_enum_v1/release` |
| `shared_rollback_reports` | `domain_delivery` | `RollbackReportStatus` | `RollbackReportStatus` | `pkg/specbuilder/bldr_enum_v1/rollback_report` |
| `shared_scenarios` | `domain_delivery` | `ScenarioStatus` | `ScenarioStatus` | `packs/qa/bldr_enum_v1/scenario` |
| `shared_technical_debts` | `domain_delivery` | `TechnicalDebtStatus` | `TechnicalDebtStatus` | `packs/work/bldr_enum_v1/technical_debt` |
| `shared_technical_specs` | `domain_delivery` | `TechnicalSpecStatus` | `TechnicalSpecStatus` | `packs/library/bldr_enum_v1/technical_spec` |
| `shared_workflows` | `domain_delivery` | `WorkflowStatus` | `WorkflowStatus` | `packs/workflow/bldr_enum_v1/workflow` |

Every concrete type in `domain_delivery` provides:
- `String() string` returning the canonical string value
- `IsValid() bool` enforcing fail-closed membership against the canonical lifecycle status set
- `Values() []<Type>` and `All<Type>es() []<Type>` returning freshly allocated defensive-copy slices in deterministic sorted order

Because each per-kind caller declares `type Status = domain_delivery.<Type>`, Go type alias identity guarantees 100% source and binary compatibility for all downstream consumers.

### 3. Codegen Routing & External Pack Preservation

`consolidatedSharedStatusOwner` in `pkg/specbuilder/instance_builders/enum_codegen.go` now registers all 12 `domain_delivery` status mappings with explicit type-scoped `ConstPrefix` values:

- **Kernel target (`EnumImportBase(outputDir) == enumModuleBasePath`):** Skips emitting the 12 retired delivery/pipeline `shared_*` directories and generates direct `domain_deliveryenum` aliases in per-kind `enums_generated.go` files.
- **External modular packs (`EnumImportBase(outputDir) != enumModuleBasePath`):** Preserved unchanged so out-of-tree or pack-scoped codegen runs continue emitting pack-local `shared_*` packages without rewriting imports into kernel domain packages.

### 4. Three-Fold Proof Verification Matrix

| Proof Plane | Test Suite & Guard | Enforced Invariant |
| :--- | :--- | :--- |
| **Static Floor** | `TestDomainEnumConsolidation_StaticFloor`, `TestDomainEnumConsolidation_NoRetiredSharedImportsRepoWide` | `domain_kernel`, `domain_platform`, and `domain_delivery` contain only concrete definitions (`0` type aliases, `0` legacy `bldr_enum_v1/*` imports); `bldr_enum_v1` directory ceilings tightened (`<= 112` total, `<= 57` `shared_*`); `Wave2E_DomainDelivery` subtest verifies all 12 retired delivery `shared_*` directories are absent and `domain_delivery` owns all 12 concrete types; repo-wide AST scan across `pkg/`, `cmd/`, and `packs/` confirms zero retired imports. |
| **Operational Proof** | `TestDomainDeliveryEnums_AllValuesAndDefensiveCopy`, `TestDomainEnumConsolidation_OperationalProof`, `TestGenerateEnumsForSpec_ConsolidatedDomainsSkipRetiredSharedShims` | Canonical lifecycle value parity, defensive-copy `Values()`/`All*()` slices (`100%` statement coverage in `domain_delivery`), exact Go type identity across all 13 migrated per-kind callers, and direct `domain_delivery` codegen routing without resurrecting `shared_rollback_reports`, `shared_releases`, `shared_pipelines`, or `shared_workflows`. |
| **Negative Adversarial Boundary** | `TestDomainDeliveryEnums_RejectInvalidValues`, `TestDomainEnumConsolidation_NegativeAdversarialBoundary`, `TestConsolidatedDomainOwners_RouteKernelEnumsToDomainPackages` | Fail-closed `IsValid() == false` across all 12 concrete `domain_delivery` types on crafted/case-mismatched/empty strings; AST guards reject synthetic upward `shared_*` imports inside `domain_delivery` and synthetic caller imports of retired delivery shims; pack output directories rejected from kernel domain rewriting. |

---

## Consequences

- **Reduced package graph (`123 -> 112` total dirs, `69 -> 57` `shared_*` dirs on trunk):** Eliminates 12 redundant delivery/pipeline `shared_*` micro-packages (24 generated files) and consolidates concrete validation logic into a single leaf package `domain_delivery`.
- **Zero-regression AST and codegen ratchet:** `domain_consolidation_test.go` and `enum_codegen_release_coverage_test.go` fail closed on directory growth above ceiling, any legacy import inside `domain_delivery`, or any reintroduced import of retired `shared_*` packages.
- **100% caller compatibility:** Go type aliases preserve exact compile-time and runtime type identity across `packs/{display,library,pipeline,qa,release,vocabulary,work,workflow}` and `pkg/specbuilder/bldr_enum_v1/{pipeline_definitions,rollback_report}`.
- **Deferred scope preserved cleanly:** `F-ARCH-005` remains `Intentionally deferred` in `docs/quality/cef-follow-up-v0.15.md` until remaining Wave 2 domain clusters consolidate and single-caller `shared_*` shims are retired.

---

## Related Documents

- [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md)
- [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)
- [`SPECBUILDER_CODEGEN_CONSOLIDATION.md`](./SPECBUILDER_CODEGEN_CONSOLIDATION.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
