# ADR: Enum Domain Consolidation Wave 2A — Retire 7 Shared Compatibility Shims (`F-ARCH-005`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Scope:** `pkg/specbuilder/bldr_enum_v1/`, `pkg/specbuilder/instance_builders/enum_codegen.go`, `pkg/validation/qa/success_token.go`, `packs/qa/bldr_enum_v1/qa_success/`
- **Finding:** CEF `F-ARCH-005` (`docs/quality/cef-follow-up-v0.15.md`)
- **Predecessor:** [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md)

---

## Context

Wave 1 (`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`) moved concrete enum ownership into `domain_kernel` and `domain_platform`, pruned 9 zero-caller `shared_*` directories (`139 -> 130`), and flipped the remaining 7 consolidated `shared_*` status micro-packages (`shared_accounts`, `shared_qa_success`, `shared_zqk_sessions`, `shared_audit`, `shared_policies`, `shared_rules`, `shared_scheduler_jobs`) to thin downward type-alias shims.

While Wave 1 eliminated inverted dependencies, those 7 compatibility shims still added indirection to the Go import graph, kept 7 redundant micro-package directories alive under `pkg/specbuilder/bldr_enum_v1/`, and caused `pkg/specbuilder/instance_builders/enum_codegen.go` to keep emitting intermediate `shared_*` packages whenever kernel builders were regenerated.

---

## Decision

Wave 2A retires all 7 consolidated `shared_*` compatibility shims by migrating every direct caller and updating `enum_codegen.go` to target `domain_kernel` and `domain_platform` directly, reducing `pkg/specbuilder/bldr_enum_v1/` from **130** to **123** directories (`-7`, bringing cumulative pruning under `F-ARCH-005` to `-16` directories from the 139 baseline).

### 1. Direct Domain Routing Topology

```mermaid
flowchart TD
    PerKindKernel["Per-Kind Kernel & QA Enums\n(account, accounts, zqk_session, qa_success)"] -->|"Go Type Aliases (=)"| Kernel["domain_kernel\n(Concrete Types, 0 Legacy Imports)"]
    QAValidator["pkg/validation/qa/success_token.go"] -->|"Direct Constant Import"| Kernel
    PerKindPlatform["Per-Kind Platform Enums\n(audit, audit_event, policy, rule, scheduler_job)"] -->|"Go Type Aliases (=)"| Platform["domain_platform\n(Concrete Types, 0 Legacy Imports)"]
    BaseObj["base_object\n(Plane, PriorityTier, SourceType)"] -->|"Go Type Aliases (=)"| Kernel
    Codegen["enum_codegen.go\n(Kernel Output Target)"] -.->|"Skips 7 Retired shared_* Dirs"| Kernel
    Codegen -.->|"Skips 7 Retired shared_* Dirs"| Platform
```

### 2. Retired Shims & Caller Migration Map

| Retired Shim Package | Canonical Domain Owner | Concrete Type | Constant Prefix | Migrated Direct Callers |
| :--- | :--- | :--- | :--- | :--- |
| `shared_accounts` | `domain_kernel` | `AccountStatus` | `AccountStatus` | `bldr_enum_v1/account`, `bldr_enum_v1/accounts` |
| `shared_qa_success` | `domain_kernel` | `QASuccessStatus` | `QASuccessStatus` | `packs/qa/bldr_enum_v1/qa_success`, `pkg/validation/qa/success_token.go` |
| `shared_zqk_sessions` | `domain_kernel` | `ZqkSessionStatus` | `SessionStatus` | `bldr_enum_v1/zqk_session` |
| `shared_audit` | `domain_platform` | `AuditStatus` | `AuditStatus` | `bldr_enum_v1/audit`, `bldr_enum_v1/audit_event` |
| `shared_policies` | `domain_platform` | `PolicyStatus` | `PolicyStatus` | `bldr_enum_v1/policy` |
| `shared_rules` | `domain_platform` | `RuleStatus` | `RuleStatus` | `bldr_enum_v1/rule` |
| `shared_scheduler_jobs` | `domain_platform` | `SchedulerJobStatus` | `SchedulerJobStatus` | `bldr_enum_v1/scheduler_job` |

Because Go type aliases (`type Status = domain_kernel.AccountStatus`) confer exact compile-time type identity, all downstream consumers of `account.Status`, `accounts.Status`, `zqk_session.Status`, `qa_success.Status`, `audit.Status`, `audit_event.Status`, `policy.Status`, `rule.Status`, and `scheduler_job.Status` remain 100% source- and binary-compatible.

### 3. Codegen Update & External Pack Preservation

`pkg/specbuilder/instance_builders/enum_codegen.go` is updated with explicit `AliasConstPrefix` support (so `ZqkSessionStatus` resolves to `SessionStatus*` constants without special-case string hacks) and short-circuits `ensureDomainSharedStatusPackage` whenever `consolidatedSharedStatusOwner(outputDir, pkgSegment)` matches:

- **Kernel target (`EnumImportBase(outputDir) == enumModuleBasePath`):** Skips emitting the 7 retired `shared_*` directories and returns the `domain_kernel` / `domain_platform` owner metadata directly so per-kind `enums_generated.go` files alias straight into the domain package.
- **External modular packs (`EnumImportBase(outputDir) != enumModuleBasePath`):** Unchanged; pack output directories continue emitting pack-local `shared_*` status packages without rewriting imports to kernel domain packages.

### 4. Three-Fold Proof Verification Matrix

| Proof Plane | Test Suite & Guard | Enforced Invariant |
| :--- | :--- | :--- |
| **Static Floor** | `TestDomainEnumConsolidation_StaticFloor`, `TestDomainEnumConsolidation_NoRetiredSharedImportsRepoWide` | `domain_kernel` and `domain_platform` hold only concrete types with zero legacy imports; `bldr_enum_v1` directory ceiling tightened to `<= 123`; all 16 retired `shared_*` directories absent; repo-wide AST scan across `pkg/`, `cmd/`, and `packs/` confirms zero imports of any retired shim. |
| **Operational Proof** | `TestDomainEnumConsolidation_OperationalProof`, `TestGenerateEnumsForSpec_ConsolidatedDomainsSkipRetiredSharedShims`, `TestGenerateEnumsForSpec_ExternalPackPreservesSharedStatusPackage` | Compile-time and runtime type identity verified across all 9 migrated per-kind enum packages and `base_object`; codegen emits direct domain aliases without recreating retired `shared_*` directories while preserving external pack behavior. |
| **Negative Adversarial Boundary** | `TestDomainEnumConsolidation_NegativeAdversarialBoundary`, `TestConsolidatedDomainOwners_RouteKernelEnumsToDomainPackages` | Fail-closed `IsValid() == false` on crafted inputs; AST guards reject synthetic Go files importing any retired `shared_*` package (`shared_accounts`, `shared_qa_success`, `shared_policies`, `shared_zqk_sessions`) or upward `base_object` / alias declarations; pack output dirs rejected from kernel domain rewriting. |

---

## Consequences

- **Cleaner package graph (`139 -> 130 -> 123`):** Seven intermediate shim packages (14 generated Go/test files) are eliminated with zero caller breakage.
- **Zero-regression codegen & repo-wide AST ratchet:** Running instance-builder codegen will not resurrect retired `shared_*` directories, and any reintroduced import of the 16 retired shims across `pkg/`, `cmd/`, or `packs/` fails `go test` immediately.
- **Deferred scope preserved cleanly:** `F-ARCH-005` remains `Intentionally deferred` in `docs/quality/cef-follow-up-v0.15.md` pending Wave 2B (`domain_work`, `domain_agent`, `domain_governance` consolidation) and Wave 2C (final micro-package retirement and closure).

---

## Related Documents

- [`ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md`](./ADR_ENUM_DOMAIN_CONSOLIDATION_WAVE1.md)
- [`SPECBUILDER_CODEGEN_CONSOLIDATION.md`](./SPECBUILDER_CODEGEN_CONSOLIDATION.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
