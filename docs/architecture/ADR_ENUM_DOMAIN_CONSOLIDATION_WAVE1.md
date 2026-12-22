# ADR: Enum Domain Consolidation Wave 1 (`F-ARCH-005`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Scope:** `pkg/specbuilder/bldr_enum_v1/domain_kernel`, `pkg/specbuilder/bldr_enum_v1/domain_platform`, `pkg/specbuilder/bldr_enum_v1/` legacy micro-packages, `pkg/specbuilder/instance_builders/enum_codegen.go`
- **Finding:** CEF `F-ARCH-005` (`docs/quality/cef-follow-up-v0.15.md`)

---

## Context

`pkg/specbuilder/bldr_enum_v1/` previously held 139 micro-package directories generated from object and lifecycle YAML specifications. Although two consolidated domain packages (`domain_kernel` and `domain_platform`) had been introduced, their implementations inverted the dependency graph: both packages imported legacy `base_object` and `shared_*` micro-packages and merely re-exported type aliases (`type Plane = base_objectenum.Plane`, `type AccountStatus = shared_accountsenum.Status`).

This arrangement created three architectural problems flagged under CEF `F-ARCH-005`:

1. **Inverted ownership:** Domain packages could not compile without legacy micro-packages, blocking any staged retirement of `shared_*` directories.
2. **Missing value-level validation contracts:** Neither `domain_kernel` nor `domain_platform` exposed fail-closed `IsValid()`, `String()`, or `Values()` helpers on concrete domain enum types.
3. **Dead micro-package sprawl:** Nine generated `shared_*` directories had zero callers anywhere in the repository, inflating compilation graphs and package discovery noise.

---

## Decision

Wave 1 establishes concrete enum ownership inside `domain_kernel` and `domain_platform`, flips compatibility aliases to point downward into the domain packages, prunes all verified zero-caller micro-packages, and enforces an AST-backed regression floor.

### 1. Concrete Enum Ownership in Domain Packages

`domain_kernel` and `domain_platform` now declare concrete `type <Name> string` definitions with zero imports of any legacy `bldr_enum_v1/*` micro-package:

| Domain Package | Owned Concrete Enum Types | Methods Provided |
| :--- | :--- | :--- |
| `domain_kernel` | `Plane`, `PriorityTier`, `SourceType`, `AccountStatus`, `QASuccessStatus`, `ZqkSessionStatus` | `String() string`, `IsValid() bool`, `Values() []T` |
| `domain_platform` | `AuditStatus`, `PolicyStatus`, `RuleStatus`, `SchedulerJobStatus` | `String() string`, `IsValid() bool`, `Values() []T` |

All constants match the canonical strings in `pkg/objects` and `.zqk/specs/` lifecycles. `QASuccessStatus` and `PolicyStatus` now expose their complete lifecycle sets so domain validation aligns 1:1 with canonical schemas. `Values()` returns a freshly allocated slice on each call so callers cannot mutate package state.

### 2. Ownership Direction Flip for Zero-Break Compatibility

Instead of breaking hundreds of generated and hand-written callers in a single commit, the 8 legacy micro-packages previously imported by `domain_kernel` and `domain_platform` now depend downward on the domain packages using Go type aliases (`type T = domain_pkg.T`):

```mermaid
flowchart TD
    LegacyCallers["Generated & Hand-Written Callers"] --> Compat["Legacy Compatibility Shims\n(base_object, shared_accounts, shared_qa_success,\nshared_zqk_sessions, shared_audit, shared_policies,\nshared_rules, shared_scheduler_jobs)"]
    NewCallers["Domain-Aware Callers"] --> Kernel["domain_kernel\n(Concrete Types, 0 Imports)"]
    NewCallers --> Platform["domain_platform\n(Concrete Types, 0 Imports)"]
    Compat -->|"Go Type Aliases (=)"| Kernel
    Compat -->|"Go Type Aliases (=)"| Platform
```

Because Go type aliases confer exact compile-time type identity, every existing caller of `base_object.Plane`, `shared_accounts.Status`, `shared_policies.Status`, and transitive per-kind enum packages (`account.Status`, `policy.Status`, `zqk_session.Status`) remains 100% source- and type-compatible with `domain_kernel` and `domain_platform`.

`pkg/specbuilder/instance_builders/enum_codegen.go` has been updated (`consolidatedSharedStatusOwner` and `consolidatedBaseObjectFieldOwner`) so running `zqk system generate-instance-builders --overwrite` against the kernel output tree preserves this ownership direction while leaving external modular packs untouched.

### 3. Zero-Caller Micro-Package Pruning (139 -> 130)

Repository-wide import and symbol audits confirmed zero callers for 9 micro-packages under `pkg/specbuilder/bldr_enum_v1/`, all of which have been removed:

- `shared_api_specs`
- `shared_brands`
- `shared_change_journal`
- `shared_convergence_sessions`
- `shared_keystore`
- `shared_libraries`
- `shared_shockwave_routers`
- `shared_tests`
- `shared_validation_rules`

Subdirectory count under `pkg/specbuilder/bldr_enum_v1/` drops from **139** to **130** (`-9` directories).

### 4. Three-Fold Proof Guardrail

`pkg/specbuilder/bldr_enum_v1/domain_consolidation_test.go` enforces three verification boundaries:

1. **Static Floor (`TestDomainEnumConsolidation_StaticFloor`):** Parses every production `.go` file in `domain_kernel/` and `domain_platform/` via `go/ast`, failing on any import under `pkg/specbuilder/bldr_enum_v1/` (including `shared_*` and `base_object`) or any non-concrete type alias declaration, and enforcing `dirCount <= 130` alongside non-existence of all 9 pruned directories.
2. **Operational Proof (`TestDomainEnumConsolidation_OperationalProof`):** Verifies all 10 concrete domain enum types against canonical `pkg/objects` strings, validates `IsValid()`/`String()`/`Values()` defensive-copy invariants, and confirms compile-time and runtime type identity across all 8 flipped compatibility alias packages.
3. **Negative Adversarial Boundary (`TestDomainEnumConsolidation_NegativeAdversarialBoundary`):** Verifies fail-closed `IsValid() == false` behavior on empty, case-mismatched, unknown, and crafted injection strings across all 10 types, and confirms the AST checker helper rejects synthetic Go files containing upward `shared_*`/`base_object` imports or alias declarations.

---

## Wave 2 Migration Roadmap

CEF `F-ARCH-005` remains `Intentionally deferred` in `docs/quality/cef-follow-up-v0.15.md` until Wave 2 completes full caller migration and micro-package retirement:

1. **Wave 2A — Retire Compatibility Shims:** Migrate direct callers of `shared_accounts`, `shared_qa_success`, `shared_zqk_sessions`, `shared_audit`, `shared_policies`, `shared_rules`, and `shared_scheduler_jobs` (starting with `pkg/validation/qa/success_token.go` and generated per-kind enum packages) to import `domain_kernel` / `domain_platform` directly, then delete the zero-caller shims.
2. **Wave 2B — Additional Domain Packages:** Consolidate remaining object domains into cohesive domain packages (`domain_work`, `domain_agent`, `domain_governance`) and update `enum_codegen.go` to emit directly into domain packages rather than per-kind `shared_*` micro-packages.
3. **Wave 2C — Final Closure:** Tighten `maxEnumMicroPackageDirCount` in `domain_consolidation_test.go` after each wave and transition `F-ARCH-005` from `Intentionally deferred` to `Applied` once legacy micro-packages are retired.

---

## Consequences

- **Zero circular dependencies:** `domain_kernel` and `domain_platform` are leaf packages with zero internal or external imports.
- **Incremental, zero-break rollout:** Wave 1 eliminates inverted dependencies and 9 dead packages without churning hundreds of generated files or pack boundaries.
- **Automated drift prevention:** `domain_consolidation_test.go` and `enum_codegen.go` prevent regressions back to upward `shared_*` imports or directory count growth above 130.

---

## Related Documents

- [`SPECBUILDER_CODEGEN_CONSOLIDATION.md`](./SPECBUILDER_CODEGEN_CONSOLIDATION.md)
- [`PACKAGE_CONSOLIDATION_GOVERNANCE.md`](./PACKAGE_CONSOLIDATION_GOVERNANCE.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
