# ADR: Inline Metrics Profile `Extends` Nil-Map Panic Prevention and Tier-0/Tier-1 Observability & Core Schema Coverage Floor

- **Status:** Accepted
- **Date:** 2026-12-25
- **Scope:** `pkg/metrics/config_loader.go`, `pkg/metrics/coverage_elevation_boundary_test.go`, `pkg/logging/coverage_elevation_boundary_test.go`, `pkg/agentfeed/coverage_elevation_boundary_test.go`, `pkg/objects/coverage_elevation_boundary_test.go`, `pkg/systemcheck/coverage_elevation_boundary_test.go`, `pkg/agent/coverage_elevation_boundary_test.go`
- **Related ADRs:** [ADR_CROSS_PLANE_REF_DIAGNOSTICS_AND_TIER1_COVERAGE_HARDENING.md](./ADR_CROSS_PLANE_REF_DIAGNOSTICS_AND_TIER1_COVERAGE_HARDENING.md), [ADR_REPO_WIDE_ZERO_QA_AST_DEBT_AND_TIMEOUT_MUTEX_BUDGET_GOVERNANCE.md](./ADR_REPO_WIDE_ZERO_QA_AST_DEBT_AND_TIMEOUT_MUTEX_BUDGET_GOVERNANCE.md)

---

## Context

Boundary-driven testing of the Tier-0/Tier-1 observability, agent-correspondence, and core-schema packages during `v0.15.5` hardening uncovered one latent production runtime panic and six under-exercised kernel boundaries:

1. **Latent Nil-Map Write Panic on Inline Sampler Profiles Using `Extends` (`pkg/metrics/config_loader.go`):**
   - In `applyInlineProfileEntry`, `samplerProfile.ResolvedSpec` was only assigned inside the `else` branch (`samplerProfile.Extends == ""`).
   - Whenever an inline metrics profile specified `Extends` and the parent profile contained any `ResolvedSpec` key, writing `samplerProfile.ResolvedSpec[k] = v` panicked with `assignment to entry in nil map`, and child `Spec` keys were never seeded before parent fallback inheritance.
2. **Tier-0/Tier-1 Observability, Feed, and Core Schema Coverage Gaps:**
   - Six foundational packages (`pkg/logging`, `pkg/metrics`, `pkg/agentfeed`, `pkg/objects`, `pkg/systemcheck`, `pkg/agent`) sat between `86.5%` and `91.7%` statement coverage, with `pkg/objects/field_discovery.go:GetFieldsForKind` at `12.9%` and `pkg/agentfeed` follow/seat-worker/auth error boundaries under-tested under `-race`.

---

## Decision

Codify two permanent runtime-safety and verification contracts:

1. **Initialize `ResolvedSpec` Before Parent Inheritance (`pkg/metrics/config_loader.go`):**
   - In `applyInlineProfileEntry`, always allocate a fresh `samplerProfile.ResolvedSpec = make(map[string]any, len(samplerProfile.Spec))` and copy all child `samplerProfile.Spec` entries first.
   - When `samplerProfile.Extends != ""`, load the parent profile and copy each key from `parentProfile.ResolvedSpec` only if that key is not already present in `samplerProfile.ResolvedSpec`, preserving strict child-overrides-parent precedence without mutating the source `Spec` map or panicking on nil maps.
2. **Tier-0/Tier-1 Observability, Feed, and Core Schema Coverage Floor (`>= 92.0%`):**
   - Lock deterministic, zero-sleep, `fileutil`-compliant, zero-`qa_ast` boundary suites under `go test -race -cover -count=1`:
     - `pkg/logging`: `90.7% -> 96.2%`
     - `pkg/metrics`: `89.5% -> 93.1%` (including inline `Extends` inheritance & child-override regression proof)
     - `pkg/agentfeed`: `86.5% -> 92.2%`
     - `pkg/objects`: `86.8% -> 92.5%`
     - `pkg/systemcheck`: `91.4% -> 98.1%`
     - `pkg/agent`: `91.7% -> 95.8%`

```mermaid
flowchart TD
    Inline["applyInlineProfileEntry(inline YAML)"] --> Alloc["Allocate fresh ResolvedSpec + copy child Spec"]
    Alloc --> Ext{"Extends != ''?"}
    Ext -- "No" --> Apply["applySamplerProfile(ResolvedSpec)"]
    Ext -- "Yes" --> LoadParent["profileLoader.LoadProfile(Extends)"]
    LoadParent --> Merge["Copy parent ResolvedSpec keys where child key absent (child wins, 0 nil-map panic)"]
    Merge --> Apply
```

---

## Invariants & Fail-Closed Boundaries

1. **Non-Nil Child-First Resolution:** `applyInlineProfileEntry` MUST always initialize `samplerProfile.ResolvedSpec` before merging inherited parent keys; child keys MUST override parent keys and the raw `Spec` map MUST NOT be aliased or mutated.
2. **Zero-Sleep Deterministic Coverage:** Every boundary test across `pkg/logging`, `pkg/metrics`, `pkg/agentfeed`, `pkg/objects`, `pkg/systemcheck`, and `pkg/agent` MUST pass under `go test -race -count=1` without `time.Sleep`, `t.Skip`, or direct stdlib `os.*` filesystem mutations.
3. **Zero `qa_ast` and Hygiene Debt:** All modified and added files MUST pass `zqk-vet -suite qa_ast,config_sync,docs,hygiene,tree_police` (`0 errors, 0 warnings`).

---

## Consequences

- **Positive:** Eliminates a real runtime crash when configuring inline metrics sampler profiles that inherit from base profiles via `Extends`.
- **Positive:** Lifts six high-traffic Tier-0/Tier-1 packages (`pkg/logging`, `pkg/metrics`, `pkg/agentfeed`, `pkg/objects`, `pkg/systemcheck`, `pkg/agent`) to `92.2%–98.1%` `-race` statement coverage, including Ed25519 stamp verification, CAS membrane dirty-file scanning, field discovery, and agent feed follow/seat-worker boundaries.
- **Trade-off:** Allocating a fresh `ResolvedSpec` map per inline profile adds one tiny map allocation at startup/config-load time, which is negligible relative to profile YAML unmarshaling.

---

## Verification

- `go test -race -cover -count=1 ./pkg/logging ./pkg/metrics ./pkg/agentfeed`: **PASS** (`96.2%`, `93.1%`, `92.2%`).
- `go test -race -cover -count=1 ./pkg/objects ./pkg/systemcheck ./pkg/agent`: **PASS** (`92.5%`, `98.1%`, `95.8%`).
- `zqk-vet -suite qa_ast,config_sync,docs,hygiene,tree_police`: **PASS (`0 errors, 0 warnings`)**.
