# ADR: Command Builder Spec Purity — Wave 3B (`F-ARCH-004`)

- **Status:** Accepted
- **Date:** 2026-12-23
- **Scope:** `pkg/cli/bldr_cli_cmd_v1`, `cmd/zqk/system`, `.zqk/cli/specs/system`
- **CEF Finding:** `F-ARCH-004` (Make command specifications the single source of truth and partition generated builders)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

---

## Context

Following Wave 1 ([`ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md`](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md)), `pkg/cli/bldr_cli_cmd_v1` still contained 208 non-generated non-test Go files, of which **69** were legacy hand-written `system_*_command_builder.go` files lacking `// Code generated` headers.

A Wave 3B census of those 69 hand-written `system_*` builders revealed three distinct categories:

1. **Duplicate Flat Subcommand Stubs (9 builders, 10 live call sites):** Legacy flat stubs (`system_ack`, `system_emit`, `system_pending`, `system_analyze`, `system_query`, `system_file_lock`, `system_view`, `system_scheduler_health`, `system_test`, plus shared `system_flush`) duplicated nested spec-generated builders that already existed under `.zqk/cli/specs/system/` (e.g., `policy_interrupts/*`, `git/*`, `metrics/file_lock/*`, `metrics/scheduler_health/*`).
2. **Zero-Caller Legacy Builders (15 builders):** Thirteen `system_generate_*_command_builder.go` stubs superseded by `pkg/zqkdev` plus two unreferenced maintenance builders (`system_compact_maintenance_wal`, `system_maintenance_request_cycle`) with zero production callers anywhere in the repository.
3. **Admin-Only Codegen & Unregistered Legacy Commands (45 builders):** Four admin-only developer commands gated behind `ZQK_DEV_CODEGEN=1` (`hydrate-graph`, `repair-yaml`, `sync-glossary-from-specs`, `sync-id-prefixes-from-specs`) and 41 legacy commands not registered on the live public `zqk system` tree. Minting `.zqk/cli/specs/system/*.yaml` files for unregistered or admin-gated commands would introduce orphaned specifications and fail `TestCommandSpecParity` and `zqk-vet -suite hygiene`.

| Category in `pkg/cli/bldr_cli_cmd_v1` | Pre-Wave 3B Files | Post-Wave 3B Files | Delta | Notes |
| --- | ---: | ---: | ---: | --- |
| Generated files (`// Code generated ... DO NOT EDIT.`) | 707 | 707 | 0 | 160 generated `system_*` files preserved |
| Non-generated `system_*` files | 69 | **0** | **-69** | 100% eliminated; enforced fail-closed |
| Other non-generated files (`object_*`, `scheduler_*`, misc) | 139 | 139 | 0 | Owned by companion waves |
| **Total Non-Generated Non-Test Files** | **208** | **139** | **-69** | **5,574 -> 4,476 non-generated lines (-1,098)** |
| **Total Non-Test Go Files** | **915** | **846** | **-69** | Zero help parity or spec parity regressions |

---

## Decision

### 1. Eliminate All 69 Non-Generated `system_*` Builders While Preserving Zero-Drift Spec Parity

1. **Rewire Live Subcommand Callers to Existing Spec-Generated Nested Builders:**
   - Rewire 10 live command call sites across `cmd/zqk/system/policy_interrupts.go`, `cmd/zqk/system/git.go`, `cmd/zqk/system/file_lock_metrics.go`, and `cmd/zqk/system/scheduler_health_metrics.go` to invoke their existing spec-generated nested constructors (`NewSystemPolicyInterrupts*`, `NewSystemGit*`, `NewSystemMetricsFileLock*`, `NewSystemMetricsSchedulerHealth*`).
   - Retire the 9 superseded flat subcommand stub builders (`system_ack`, `system_emit`, `system_pending`, `system_analyze`, `system_query`, `system_file_lock`, `system_view`, `system_scheduler_health`, `system_test`) and migrate `cmd/zqk/system/audit_buffer.go` off the ambiguous flat `system_flush` stub.
2. **Retire All 15 Zero-Caller Legacy Builders:**
   - Remove the 13 `system_generate_*` stubs and 2 zero-caller maintenance builders (`system_compact_maintenance_wal`, `system_maintenance_request_cycle`) with zero production references.
3. **Inline `clipkg.NewCommandBuilder` for Admin-Only & Unregistered Legacy Commands:**
   - For the 4 admin-only codegen commands and 41 unregistered legacy commands in `cmd/zqk/system/`, inline their lightweight `clipkg.NewCommandBuilder(...)` wiring directly beside their command constructors in `cmd/zqk/system/` instead of maintaining fake stub builders in `pkg/cli/bldr_cli_cmd_v1/` or adding orphaned YAML files under `.zqk/cli/specs/system/`.
   - Prune the 69 retired constructor entries from `pkg/cli/bldr_cli_cmd_v1/all_command_builders_generated_test.go` and remove the retired admin-only entry from `pkg/cli/bldr_cli_cmd_v1/taxonomy_descriptions_test.go`.

```mermaid
flowchart LR
    Specs[".zqk/cli/specs/system/**/*.yaml"] --> Codegen["pkg/cli/codegen.go"]
    Codegen --> GenSys["pkg/cli/bldr_cli_cmd_v1/system_* (160 generated, 0 raw)"]
    GenSys --> LiveCmds["cmd/zqk/system/* (live subcommands)"]
    Inline["clipkg.NewCommandBuilder (inlined)"] --> AdminLegacy["cmd/zqk/system/* (admin-only & unregistered)"]
    Guard["builder_purity_test.go"] -->|"cap <= 139 & 0 raw system_*"| GenSys
```

### 2. Ratchet the AST Spec-Purity Guard (`pkg/cli/bldr_cli_cmd_v1/builder_purity_test.go`)

Update `pkg/cli/bldr_cli_cmd_v1/builder_purity_test.go` to lock in the Wave 3B floor fail-closed:

- **Ratchet Non-Generated File Cap:** Lower `builderPurityMaxNonGeneratedFiles` from `208` to `139`.
- **Dedicated Zero-Raw-`system_*` Floor:** Track `NonGeneratedSystemCount` in `builderPurityReport`, emit an explicit violation whenever any non-generated non-test file matches `system_*.go`, and assert `report.NonGeneratedSystemCount == 0` in `TestBuilderPurity_StaticFloor`.
- **Negative Adversarial Boundary:** Add `"rejects hand-written non-generated system_* builder"` in `TestBuilderPurity_NegativeAdversarialBoundary`, verifying that introducing a synthetic hand-written `system_rogue_command_builder.go` triggers `NonGeneratedSystemCount == 1` and fails closed with an actionable diagnostic.

---

## Verification Evidence (Three-Fold Proof)

| Proof Layer | Test / Gate | Verified Invariant |
| --- | --- | --- |
| **Static Floor** | `pkg/cli/bldr_cli_cmd_v1/builder_purity_test.go:TestBuilderPurity_StaticFloor` | Scans all 846 non-test `.go` files in `pkg/cli/bldr_cli_cmd_v1`, proving `> 700` generated builders, `<= 139` non-generated files, `0` non-generated `system_*` files, and `0` purity violations. |
| **Operational Dynamic** | `TestHelpMenuParity`, `TestCommandSpecParity`, `go test -race ./pkg/cli/bldr_cli_cmd_v1/...`, `go test -short ./cmd/zqk/system/...` | Confirms 100% help-menu golden parity, 100% command-spec parity (zero orphaned specs), race-free builder execution, and full `cmd/zqk/system` suite pass. |
| **Negative Boundary** | `TestBuilderPurity_NegativeAdversarialBoundary` | Proves any synthetic hand-written `system_*` file, `*_logic.go` file, forbidden I/O call, `RunE` assignment, or file-cap overflow fails closed cleanly. |

---

## Consequences

- **Pure Generated `system_*` Surface:** Every `system_*.go` non-test file remaining in `pkg/cli/bldr_cli_cmd_v1/` (160 files) is 100% spec-generated from `.zqk/cli/specs/system/`.
- **Zero Orphaned Command Specs:** Inlining non-live and admin-gated builders in `cmd/zqk/system/` preserves strict 1:1 fidelity between `.zqk/cli/specs/` and the registered CLI command tree.
- **Automated Regression Prevention:** Reintroducing any hand-written `system_*` file into `pkg/cli/bldr_cli_cmd_v1/` or exceeding the `139`-file non-generated ceiling fails `go test ./pkg/cli/bldr_cli_cmd_v1/...`.

---

## Related Documents

- [`ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md`](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md)
- [`CLI_COMMAND_TAXONOMY_STANDARDS.md`](./CLI_COMMAND_TAXONOMY_STANDARDS.md)
- [`SPECBUILDER_CODEGEN_CONSOLIDATION.md`](./SPECBUILDER_CODEGEN_CONSOLIDATION.md)
- [`PACKAGE_CONSOLIDATION_GOVERNANCE.md`](./PACKAGE_CONSOLIDATION_GOVERNANCE.md)
- [`CEF Follow-up Inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
