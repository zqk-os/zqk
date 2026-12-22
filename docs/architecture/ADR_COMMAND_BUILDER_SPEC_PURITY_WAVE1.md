# ADR: Command Builder Spec Purity — Wave 1 (`F-ARCH-004`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Scope:** `pkg/cli/bldr_cli_cmd_v1`, `pkg/agentrules`, `cmd/zqk/app`, `cmd/zqk/system`, `pkg/README.md`
- **CEF Finding:** `F-ARCH-004` (Make command specifications the single source of truth and partition generated builders)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

---

## Context

Codebase Excellence Framework (CEF) finding `F-ARCH-004` flagged `pkg/cli/bldr_cli_cmd_v1` as mixing generated declarative command builders with hand-written builder stubs and hand-written execution logic inside a single monolithic package.

A Wave 1 static census of `pkg/cli/bldr_cli_cmd_v1` established the exact pre-remediation baseline across all 915 non-test Go files (plus 25 test files):

| Category | Pre-Wave 1 Files | Pre-Wave 1 Lines | Post-Wave 1 Files | Post-Wave 1 Lines | Notes |
| --- | ---: | ---: | ---: | ---: | --- |
| Generated builders (`// Code generated ... DO NOT EDIT.`) | 707 | 19,604 | 707 | 19,604 | Spec-generated from `.zqk/cli/specs/` |
| Legacy hand-written `*_command_builder.go` stubs | 205 | 4,779 | 205 | 4,779 | Max 71 lines (`object_update_command_builder.go`); capped at `<= 80` lines |
| Legacy `scheduler_builders.go` monolith | 1 | 756 | 1 | 756 | Frozen at `<= 756` lines; scheduled for Wave 2 decomposition |
| Legacy `scheduler_test_failures_aliases.go` shim | 1 | 28 | 1 | 28 | Pure builder constructor aliases |
| Hand-written execution logic (`rules_generate_logic.go`) | 1 | 291 | **0** | **0** | Relocated to `pkg/agentrules/generate.go` |
| Thin `builder_run_e` delegation wire (`rules_generate_wire.go`) | 0 | 0 | **1** | **11** | Single-statement `RunRulesGenerate` delegate for generated builder |
| **Total Non-Generated Non-Test Files** | **208** | **5,854** | **208** | **5,574** | **-280 lines; 0 `*_logic.go`, 0 I/O imports, 0 business-logic `RunE`** |

`rules_generate_logic.go` was the **only** non-generated file in `pkg/cli/bldr_cli_cmd_v1` that performed filesystem I/O (`pkg/utils/fileutil`), depended on domain packages (`pkg/objects`, `pkg/errfmt`), or implemented `cobra.Command.RunE` execution logic. Because `pkg/cli/bldr_cli_cmd_v1` is treated as a generated builder package by hygiene checks, hosting execution code there also masked 28 latent hardcoded-path and hardcoded-CLI-invocation hygiene violations.

---

## Decision

### 1. Relocate `rules generate` Execution Logic to `pkg/agentrules`

1. **Domain Relocation (`pkg/agentrules/generate.go`):**
   - Relocate `TargetHost` (`HostAll`, `HostCursor`, `HostClaude`, `HostWindsurf`, `HostAgents`), `DirectiveFile`, `RulesGenerateOptions`, `RulesGenerateResult`, `DirectiveContent`, `KnownDirectives`, `ResolveDirectives`, `GenerateRules`, and `RunRulesGenerate` out of `pkg/cli/bldr_cli_cmd_v1` into `pkg/agentrules`.
   - Extract the shared `persistentKernelRulesSection()` helper backed by `paths.ProcessDir` and `paths.RewriteCanonicalCLIInvocations(...)`, eliminating 4x duplicated directive prose and resolving all 28 latent `hygiene/hardcoded-path` and `cli_name_literal` findings.
   - Harden `RunRulesGenerate` with explicit nil-command fail-closed guarding and checked flag error propagation (zero swallowed errors, every function `<= 68` lines).
2. **Test Relocation (`pkg/agentrules/rules_generate_test.go`):**
   - Move the unit and end-to-end command tests alongside the relocated domain implementation with hermetic `t.TempDir()` isolation and an explicit nil-command fail-closed test (`TestRulesGenerate_NilCommandFailsClosed`).
3. **Caller Re-wiring & Minimal Generated-Hook Wire Adapter:**
   - Update `cmd/zqk/system/init.go` and `cmd/zqk/system/init_lite.go` to invoke `agentrules.GenerateRules` directly.
   - Update `cmd/zqk/app/root_commands.go` to compose `bldr_cli_cmd_v1.NewRulesCommandBuilder()` and `bldr_cli_cmd_v1.NewRulesGenerateCommandBuilder()` directly.
   - Because `.zqk/cli/specs/rules/generate_command.yaml` declares `builder_run_e: RunRulesGenerate` and generated `rules_generate_command_builder.go` binds `cmd.RunE = RunRulesGenerate`, retain only an 11-line `pkg/cli/bldr_cli_cmd_v1/rules_generate_wire.go` adapter whose sole function body is `return agentrules.RunRulesGenerate(cmd, args)`.
   - Refresh `pkg/README.md` (`pkg/agentrules`: `1+7` -> `2+8`).

```mermaid
flowchart LR
    Specs[".zqk/cli/specs/rules/*.yaml"] --> Codegen["pkg/cli/codegen.go"]
    Codegen --> GenBldr["pkg/cli/bldr_cli_cmd_v1/rules_generate_command_builder.go"]
    GenBldr -->|"cmd.RunE = RunRulesGenerate"| Wire["pkg/cli/bldr_cli_cmd_v1/rules_generate_wire.go (11 lines)"]
    Wire -->|"single-statement delegate"| Domain["pkg/agentrules/generate.go"]
    CmdApp["cmd/zqk/app/root_commands.go"] --> GenBldr
    CmdSys["cmd/zqk/system/init*.go"] --> Domain
```

### 2. Enforce an AST Spec-Purity Ratchet (`pkg/cli/bldr_cli_cmd_v1/builder_purity_test.go`)

Introduce an automated Go AST purity guard in `pkg/cli/bldr_cli_cmd_v1/builder_purity_test.go` that prevents any future regression of hand-written execution logic or builder sprawl into `pkg/cli/bldr_cli_cmd_v1`:

- **Zero `*_logic.go` files:** Any non-test file matching `*_logic.go` fails immediately.
- **Strict Non-Generated File Cap:** Total non-generated non-test files are capped at `<= 208` (the exact Wave 1 static floor).
- **Per-File Line Budgets:** Standard hand-written builder stubs `<= 80` lines; `rules_generate_wire.go` `<= 15` lines; `scheduler_builders.go` frozen at `<= 756` lines.
- **Strict Import Allowlist:** Non-generated builder files may only import `github.com/spf13/cobra`, `pkg/cli`, `pkg/cliapp`, and `pkg/paths` (and `rules_generate_wire.go` may only import `cobra` and `pkg/agentrules`). Filesystem I/O imports (`fileutil`, `os`, `io`, `path/filepath`) and domain packages (`pkg/objects`, `pkg/storage`, `pkg/errfmt`) are forbidden.
- **AST Body Purity:** Hand-written `Run*` functions, `cmd.RunE = ...` assignments, and `fileutil`/`os` filesystem I/O calls are forbidden, except the single-statement `return agentrules.RunRulesGenerate(...)` delegation in `rules_generate_wire.go`.

---

## Verification Evidence (Three-Fold Proof)

| Proof Layer | Test Coverage | Verified Invariant |
| --- | --- | --- |
| **Static Floor** | `pkg/cli/bldr_cli_cmd_v1/builder_purity_test.go:TestBuilderPurity_StaticFloor` | Scans all 915 non-test `.go` files in `pkg/cli/bldr_cli_cmd_v1`, proving `> 700` generated builders, `<= 208` non-generated files, `0` `*_logic.go` files, strict import allowlist compliance, line-budget compliance, and single-statement delegation purity in `rules_generate_wire.go`. |
| **Operational Dynamic** | `TestBuilderPurity_OperationalProof` + `pkg/agentrules/rules_generate_test.go` | Executes `NewRulesGenerateCommandBuilder()` end-to-end against `t.TempDir()` (`--dry-run` preview and real file writes) and verifies `zqk init --rules-only` plus directive resolution under `go test -race`. |
| **Negative Boundary** | `TestBuilderPurity_NegativeAdversarialBoundary` + `TestRulesGenerate_NilCommandFailsClosed` | Proves the AST purity validator fails closed with actionable diagnostics when a synthetic `foo_logic.go`, `fileutil.WriteFile` call, `RunE` assignment, or file-cap overflow is introduced, and proves `RunRulesGenerate(nil, nil)` fails closed cleanly. |

---

## Wave 2 Roadmap (Remaining `F-ARCH-004` Scope)

Because `F-ARCH-004` also encompasses eliminating legacy hand-written builder files and partitioning `pkg/cli/bldr_cli_cmd_v1`, `F-ARCH-004` remains `Intentionally deferred` in `docs/quality/cef-follow-up-v0.15.md` until Wave 2 completes:

1. **Decompose `scheduler_builders.go` (756 lines):** Author declarative YAML specs under `.zqk/cli/specs/scheduler/` for all scheduler subcommands currently built through `buildSchedulerCommand`, regenerate them via `zqk system generate-command-builders`, delete `scheduler_builders.go` and `scheduler_test_failures_aliases.go`, and ratchet `builderPurityMaxNonGeneratedFiles` down.
2. **Migrate Remaining 205 Legacy Hand-Written `*_command_builder.go` Stubs:** Backfill `.zqk/cli/specs/` YAML definitions for the remaining 205 non-generated command builders so `NonGeneratedCount` ratchets down to `<= 1` (or `0` once `builder_run_e` wiring is moved to `cmd/zqk/rules`).
3. **Domain Partitioning of Generated Builders:** Partition the 900+ builders in `pkg/cli/bldr_cli_cmd_v1` into domain-scoped generated subpackages (mirroring the consolidated domain model in [`SPECBUILDER_CODEGEN_CONSOLIDATION.md`](./SPECBUILDER_CODEGEN_CONSOLIDATION.md)) to reduce compile-time symbol table load per command package.

---

## Consequences

- **Clean Layering:** `pkg/cli/bldr_cli_cmd_v1` contains zero command execution business logic and zero filesystem I/O.
- **Hygiene Visibility:** Relocating `rules generate` into `pkg/agentrules` surfaced and eliminated 28 hardcoded path and CLI binary literals.
- **Automated Regression Prevention:** Any attempt to add `*_logic.go`, business-logic `RunE` handlers, filesystem I/O, or new non-generated builders to `pkg/cli/bldr_cli_cmd_v1` now fails `go test ./pkg/cli/bldr_cli_cmd_v1/...`.

---

## Related Documents

- [`CLI_COMMAND_TAXONOMY_STANDARDS.md`](./CLI_COMMAND_TAXONOMY_STANDARDS.md)
- [`SPECBUILDER_CODEGEN_CONSOLIDATION.md`](./SPECBUILDER_CODEGEN_CONSOLIDATION.md)
- [`PACKAGE_CONSOLIDATION_GOVERNANCE.md`](./PACKAGE_CONSOLIDATION_GOVERNANCE.md)
- [`CEF Follow-up Inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
