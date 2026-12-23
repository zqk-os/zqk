# ADR: Enum Domain Consolidation Wave 2D — Consolidate 10 Organization & Strategy `shared_*` Micro-Packages into `domain_org` (`F-ARCH-005`)

- **Status:** Accepted
- **Date:** 2026-12-23
- **Scope:** `pkg/specbuilder/bldr_enum_v1/domain_org/`, `pkg/specbuilder/bldr_enum_v1/domain_registry/`, `packs/org/bldr_enum_v1/`, `packs/work/bldr_enum_v1/`, `pkg/specbuilder/instance_builders/enum_codegen.go`
- **Finding:** CEF `F-ARCH-005` (`docs/quality/cef-follow-up-v0.15.md`)
- **Predecessor:** [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)

---

## Context

Wave 1 (`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`) established concrete enum ownership in `domain_kernel` and `domain_platform` and pruned 9 zero-caller micro-packages (`139 -> 130`). Wave 2A (`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`) retired all 7 compatibility shims (`130 -> 123`), routed `enum_codegen.go` directly to `domain_kernel` and `domain_platform`, and locked a repo-wide AST retired-import guard.

Across `pkg/specbuilder/bldr_enum_v1/`, 69 `shared_*` status micro-packages remained on trunk, including a cohesive cluster of 10 single-caller organization and strategy status packages (`shared_corporate_initiatives`, `shared_departments`, `shared_divisions`, `shared_domain_registries`, `shared_important_dates`, `shared_organizational_changes`, `shared_organizations`, `shared_partnerships`, `shared_stakeholder_profiles`, `shared_workstream_transitions`). Each of those 10 directories held a two-file micro-package (`status_enums_generated.go` + `enums_generated_test.go`) imported by exactly one per-kind enum package.

---

## Decision

Wave 2D introduces `pkg/specbuilder/bldr_enum_v1/domain_org` as a zero-dependency concrete domain enum owner for all 10 organization and strategy status lifecycles, updates `enum_codegen.go` and all 10 per-kind callers to alias directly into `domain_org`, and deletes all 10 retired `shared_*` directories. Relative to Wave 2A trunk, this reduces `pkg/specbuilder/bldr_enum_v1/` from **123** to **114** directories (`+1 - 10 = -9` net directories) and `shared_*` micro-packages from **69** to **59** (`-10`).

### 1. Direct Domain Routing Topology

```mermaid
flowchart TD
    OrgPack["packs/org/bldr_enum_v1\n(corporate_initiative, department, division, organization,\norganizational_change, partnership, stakeholder_profile)"] -->|"Go Type Aliases (=)"| DomainOrg["domain_org\n(10 Concrete Types, 0 Legacy Imports)"]
    KernelReg["pkg/specbuilder/bldr_enum_v1/domain_registry"] -->|"Go Type Aliases (=)"| DomainOrg
    WorkPack["packs/work/bldr_enum_v1\n(important_date, workstream_transition)"] -->|"Go Type Aliases (=)"| DomainOrg
    Codegen["enum_codegen.go\n(Kernel Output Target)"] -.->|"Skips 10 Retired shared_* Dirs"| DomainOrg
    ExtPacks["External Modular Packs\n(Non-Kernel Output Dirs)"] -.->|"Pack-Local Generation Unchanged"| PackLocal["Pack-Local shared_* Status Enums"]
```

### 2. Consolidated `domain_org` Ownership & 10-Package Migration Table

| Retired `shared_*` Package | Canonical Domain Owner | Concrete Type | Constant Prefix | Migrated Direct Caller |
| :--- | :--- | :--- | :--- | :--- |
| `shared_corporate_initiatives` | `domain_org` | `CorporateInitiativeStatus` | `CorporateInitiativeStatus` | `packs/org/bldr_enum_v1/corporate_initiative` |
| `shared_departments` | `domain_org` | `DepartmentStatus` | `DepartmentStatus` | `packs/org/bldr_enum_v1/department` |
| `shared_divisions` | `domain_org` | `DivisionStatus` | `DivisionStatus` | `packs/org/bldr_enum_v1/division` |
| `shared_domain_registries` | `domain_org` | `DomainRegistryStatus` | `DomainRegistryStatus` | `pkg/specbuilder/bldr_enum_v1/domain_registry` |
| `shared_important_dates` | `domain_org` | `ImportantDateStatus` | `ImportantDateStatus` | `packs/work/bldr_enum_v1/important_date` |
| `shared_organizational_changes` | `domain_org` | `OrganizationalChangeStatus` | `OrganizationalChangeStatus` | `packs/org/bldr_enum_v1/organizational_change` |
| `shared_organizations` | `domain_org` | `OrganizationStatus` | `OrganizationStatus` | `packs/org/bldr_enum_v1/organization` |
| `shared_partnerships` | `domain_org` | `PartnershipStatus` | `PartnershipStatus` | `packs/org/bldr_enum_v1/partnership` |
| `shared_stakeholder_profiles` | `domain_org` | `StakeholderProfileStatus` | `StakeholderProfileStatus` | `packs/org/bldr_enum_v1/stakeholder_profile` |
| `shared_workstream_transitions` | `domain_org` | `WorkstreamTransitionStatus` | `WorkstreamTransitionStatus` | `packs/work/bldr_enum_v1/workstream_transition` |

Every concrete type in `domain_org` provides:
- `String() string` returning the canonical string value
- `IsValid() bool` enforcing fail-closed membership against the canonical lifecycle status set
- `Values() []<Type>` and `All<Type>s() []<Type>` returning freshly allocated defensive-copy slices in deterministic sorted order

Because each per-kind caller declares `type Status = domain_org.<Type>`, Go type alias identity guarantees 100% source and binary compatibility for all downstream consumers.

### 3. Codegen Routing & External Pack Preservation

`consolidatedSharedStatusOwner` in `pkg/specbuilder/instance_builders/enum_codegen.go` now registers all 10 `domain_org` status mappings with explicit type-scoped `ConstPrefix` values:

- **Kernel target (`EnumImportBase(outputDir) == enumModuleBasePath`):** Skips emitting the 10 retired organization/strategy `shared_*` directories and generates direct `domain_orgenum` aliases in per-kind `enums_generated.go` files.
- **External modular packs (`EnumImportBase(outputDir) != enumModuleBasePath`):** Preserved unchanged so out-of-tree or pack-scoped codegen runs continue emitting pack-local `shared_*` packages without rewriting imports into kernel domain packages.

### 4. Three-Fold Proof Verification Matrix

| Proof Plane | Test Suite & Guard | Enforced Invariant |
| :--- | :--- | :--- |
| **Static Floor** | `TestDomainEnumConsolidation_StaticFloor`, `TestDomainEnumConsolidation_NoRetiredSharedImportsRepoWide` | `domain_kernel`, `domain_platform`, and `domain_org` contain only concrete definitions (`0` type aliases, `0` legacy `bldr_enum_v1/*` imports); `bldr_enum_v1` directory ceilings tightened (`<= 114` total, `<= 59` `shared_*`); `Wave2D_DomainOrg` subtest verifies all 10 retired org `shared_*` directories are absent and `domain_org` owns all 10 concrete types; repo-wide AST scan across `pkg/`, `cmd/`, and `packs/` confirms zero retired imports. |
| **Operational Proof** | `TestDomainOrgEnums_AllValuesAndDefensiveCopy`, `TestDomainEnumConsolidation_OperationalProof`, `TestGenerateEnumsForSpec_ConsolidatedDomainsSkipRetiredSharedShims` | Canonical lifecycle value parity, defensive-copy `Values()`/`All*()` slices (`100%` statement coverage in `domain_org`), exact Go type identity across all 10 migrated per-kind callers, and direct `domain_org` codegen routing without resurrecting `shared_domain_registries`, `shared_organizations`, or `shared_workstream_transitions`. |
| **Negative Adversarial Boundary** | `TestDomainOrgEnums_RejectInvalidValues`, `TestDomainEnumConsolidation_NegativeAdversarialBoundary`, `TestConsolidatedDomainOwners_RouteKernelEnumsToDomainPackages` | Fail-closed `IsValid() == false` across all 10 concrete `domain_org` types on crafted/case-mismatched/empty strings; AST guards reject synthetic upward `shared_*` imports inside `domain_org` and synthetic caller imports of retired org shims; pack output directories rejected from kernel domain rewriting. |

---

## Consequences

- **Reduced package graph (`123 -> 114` total dirs, `69 -> 59` `shared_*` dirs on trunk):** Eliminates 10 redundant organization/strategy `shared_*` micro-packages (20 generated files) and consolidates concrete validation logic into a single leaf package `domain_org`.
- **Zero-regression AST and codegen ratchet:** `domain_consolidation_test.go` and `enum_codegen_release_coverage_test.go` fail closed on directory growth above ceiling, any legacy import inside `domain_org`, or any reintroduced import of retired `shared_*` packages.
- **100% caller compatibility:** Go type aliases preserve exact compile-time and runtime type identity across `packs/org`, `packs/work`, and `pkg/specbuilder/bldr_enum_v1/domain_registry`.
- **Deferred scope preserved cleanly:** `F-ARCH-005` remains `Intentionally deferred` in `docs/quality/cef-follow-up-v0.15.md` until remaining Wave 2 domain clusters consolidate and single-caller `shared_*` shims are retired.

---

## Related Documents

- [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md)
- [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE2A.md)
- [`SPECBUILDER_CODEGEN_CONSOLIDATION.md`](./SPECBUILDER_CODEGEN_CONSOLIDATION.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
