# ADR: Oversized `pkg/` File Decomposition and 1,500-Line Maintainability Ceiling (`F-CQ-011`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `pkg/traversal/`, `pkg/scheduler/`, `pkg/validation/`
- **CEF Finding:** `F-CQ-011` (Split large files and functions)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

## Context

Codebase Excellence Framework (CEF) finding `F-CQ-011` and [Package Consolidation Governance](./PACKAGE_CONSOLIDATION_GOVERNANCE.md) establish a **1,500-line single-file maintainability budget** for non-generated Go source files.

Prior to this decomposition, five non-generated `pkg/` Go files exceeded 1,500 lines:

- `pkg/tui/model.go` (2,468 lines) and `pkg/tui/views.go` (1,959 lines) — separately scoped under `F-ARCH-001` due to UI package boundary refactoring.
- `pkg/validation/go_validator.go` (1,797 lines) — combined validator orchestration, SHACL property-shape constraints, checksum/unknown-field/duplicate-reference checks, and lifecycle state-machine preconditions in one file.
- `pkg/scheduler/lifecycle_coordination.go` (1,584 lines) — mixed filesystem watchers/config reload loops and keep-alive heartbeats with missed-job recovery, health metrics, and lifecycle trigger dispatch.
- `pkg/traversal/parser.go` (1,545 lines) — combined lexical tokenization (`TokenType`, `Token`, `Lexer`, scanning helpers) with recursive-descent ZPARQL AST parsing.

## Decision

Decompose all three remaining non-TUI oversized `pkg/` files into cohesive, single-responsibility companion files within their exact same packages, with 100% exported and unexported API preservation and zero behavioral changes:

| Original File | Before (LOC) | After (LOC) | Extracted Companion File | Companion (LOC) | Responsibility Boundary |
| --- | ---: | ---: | --- | ---: | --- |
| `pkg/traversal/parser.go` | 1,545 | 1,132 | `pkg/traversal/lexer.go` | 427 | ZPARQL `TokenType`, `Token`, `Lexer`, `NewLexer`, `NextToken`, operator/delimiter scanners, string/number/identifier tokenization. |
| `pkg/scheduler/lifecycle_coordination.go` | 1,584 | 1,273 | `pkg/scheduler/lifecycle_watchers.go` | 324 | Job-tree fingerprint polling, CAS index reconcile throttle, `fsnotify` config watcher & reload ticks, and daemon keep-alive heartbeat loop. |
| `pkg/validation/go_validator.go` | 1,797 | 1,042 | `pkg/validation/go_validator_constraints.go` | 767 | SHACL property-shape validation (`required`, `datatype`, `pattern`, `enum`, `minLength`/`maxLength`, `display_length`, `semantic_type`, references), SHA-256 checksum, strict unknown-field, and duplicate-reference constraint validators. |

### Maintainability Ceiling Regression Guard

Add a fast, deterministic regression guard in `pkg/validation/file_line_budget_test.go` (`TestDecomposedPkgFileLineBudget`):

1. **Positive Invariant:** Asserts all six files (`pkg/validation/go_validator.go`, `pkg/validation/go_validator_constraints.go`, `pkg/scheduler/lifecycle_coordination.go`, `pkg/scheduler/lifecycle_watchers.go`, `pkg/traversal/parser.go`, `pkg/traversal/lexer.go`) remain strictly `<= 1,500` lines and non-empty.
2. **Negative Adversarial Boundaries:** Proves `checkFileLineBudget` passes an exact 1,500-line fixture, fails closed on a synthetic 1,501-line fixture with an explicit budget violation error, and fails closed on a missing file path.
3. **Function Size Hygiene:** All functions in the newly extracted companion files remain under 100 lines (maximum 89 lines), including splitting `Lexer.NextToken` operator and delimiter dispatch into `scanOperatorToken` and `scanDelimiterToken`.

## Scope Boundaries and Remaining Follow-Up

- **Non-TUI `pkg/` Complete:** Zero non-generated Go files outside `pkg/tui/` now exceed 1,500 lines.
- **`pkg/tui/` Tracked Separately:** `pkg/tui/model.go` and `pkg/tui/views.go` are governed under `F-ARCH-001` so UI package boundary extraction and file decomposition remain coordinated.
- **Remaining `cmd/zqk/` Follow-Up (`F-CQ-011`):** Six non-generated command files still exceed 1,500 lines (`cmd/zqk/test/dashboard.go`, `cmd/zqk/object/inspect_tui.go`, `cmd/zqk/new/new.go`, `cmd/zqk/system/init_impl.go`, `cmd/zqk/workflow/whats_next.go`, and `cmd/zqk/agent/orchestrate_run.go`). Because those command-surface files remain to be partitioned in follow-up work, `F-CQ-011` remains recorded as `Intentionally deferred` in the v0.15 CEF follow-up inventory with this `pkg/` milestone documented.

## Invariants & Fail-Closed Guarantees

1. **Zero Package Boundary or Import-Graph Churn:** Every companion file stays in its original package, introducing no new cross-package dependencies or circular import risks.
2. **Behavioral & Race-Free Parity:** All existing exported and unexported symbols retain identical signatures and semantics, verified under `go test -race`.
3. **Package Catalog Synchronization:** `pkg/README.md` is regenerated via `scripts/open-core/generate_code_readme_index.py pkg` so the three new companion files and guard test remain reflected in `zqk-vet --suite docs`.

## Consequences

- Eliminates all non-TUI monolithic `pkg/` source files over 1,500 lines while keeping diffs strictly behavior-preserving and reviewable.
- Locks the 1,500-line ceiling against silent regression across the six decomposed files via `TestDecomposedPkgFileLineBudget`.
- Establishes a repeatable same-package decomposition template for the remaining `cmd/zqk/` files under `F-CQ-011`.

## Verification

- `go test -race -short ./pkg/traversal/... ./pkg/validation/...` — PASS (including `TestDecomposedPkgFileLineBudget`).
- `go test -race -short -run "TestWatch|TestLifecycle|TestReload|TestMissed|TestHeartbeat|TestRecover" ./pkg/scheduler/...` — PASS.
- `go vet ./pkg/traversal/... ./pkg/validation/... ./pkg/scheduler/...` — PASS.
- `golangci-lint run --config=.golangci.yml ./pkg/traversal/... ./pkg/validation/... ./pkg/scheduler/...` — 0 issues.
- `zqk-vet --suite hygiene` and `zqk-vet --suite docs` — 0 errors, 0 warnings.

## Related Documents

- [`PACKAGE_CONSOLIDATION_GOVERNANCE.md`](./PACKAGE_CONSOLIDATION_GOVERNANCE.md)
- [`ADR_CEF_HARDENING_PROGRAM.md`](./ADR_CEF_HARDENING_PROGRAM.md)
- [`ADR_VET_SHARED_AST_SCAN_CACHE.md`](./ADR_VET_SHARED_AST_SCAN_CACHE.md)
- [`cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)
