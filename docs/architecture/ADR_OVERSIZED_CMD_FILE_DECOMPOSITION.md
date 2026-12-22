# ADR: Modular Decomposition of Oversized `cmd/zqk/` Source Files and 1,500-Line Budget Guard (`F-CQ-011`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `cmd/zqk/test/`, `cmd/zqk/object/`, `cmd/zqk/new/`, `cmd/zqk/system/`, `cmd/zqk/workflow/`, `cmd/zqk/agent/`, `cmd/zqk/file_line_budget_test.go`
- **CEF Finding:** `F-CQ-011` (Split large files and functions)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

## Context

Codebase Excellence Framework (CEF) finding `F-CQ-011` flagged oversized non-generated Go source files exceeding the 1,500-line maintainability budget across the repository. Alongside the companion `pkg/` file decomposition effort, six non-test, non-generated command source files under `cmd/zqk/` exceeded 1,500 lines:

1. `cmd/zqk/test/dashboard.go` (1,958 lines)
2. `cmd/zqk/object/inspect_tui.go` (1,723 lines)
3. `cmd/zqk/new/new.go` (1,719 lines)
4. `cmd/zqk/system/init_impl.go` (1,606 lines)
5. `cmd/zqk/workflow/whats_next.go` (1,588 lines)
6. `cmd/zqk/agent/orchestrate_run.go` (1,528 lines)

Concentrating command wiring, storage/state management, interactive prompts, and terminal rendering in monolithic source files inflated review surface area, increased merge-conflict contention across concurrent changes, and blurred responsibility boundaries within CLI packages.

## Decision

Decompose all six remaining oversized `cmd/zqk/` source files into cohesive, single-responsibility companion files within their exact same Go packages — preserving 100% behavioral, CLI flag, structured-output, and help-golden parity with zero exported API or package-boundary churn — and lock the 1,500-line budget with a fast regression test.

### 1. Package-Local Modularization Boundaries

| Original File | Before | After | Companion File | Companion Lines | Extracted Responsibility |
| :--- | ---: | ---: | :--- | ---: | :--- |
| `cmd/zqk/test/dashboard.go` | 1,958 | 1,233 | `cmd/zqk/test/dashboard_views.go` | 725 | Terminal matrix rendering, lineage strip formatting, progress bars, pager runner, structured rendering, and TPM Definition of Done reporting |
| `cmd/zqk/object/inspect_tui.go` | 1,723 | 1,194 | `cmd/zqk/object/inspect_tui_views.go` | 558 | ANSI TUI frame layout, header banners, master table rendering, property cards, detail modals, action palette, and Policy Studio overlays |
| `cmd/zqk/new/new.go` | 1,719 | 894 | `cmd/zqk/new/new_helpers.go` | 856 | Kind-specific mint defaults, post-mint promotion/JIT tips, relational flag validation, priority-plan inheritance, and inverse link persistence |
| `cmd/zqk/system/init_impl.go` | 1,606 | 834 | `cmd/zqk/system/init_helpers.go` | 819 | Project-root resolution, init failure collectors, discovery wizard prompts/persistence, base ontology/guide scaffolding, and seed archive import |
| `cmd/zqk/workflow/whats_next.go` | 1,588 | 1,004 | `cmd/zqk/workflow/whats_next_render.go` | 640 | Output projection, table/LLM spend formatting, ambience/telemetry signal enrichment, interaction-policy drive compilation, and seat correspondence |
| `cmd/zqk/agent/orchestrate_run.go` | 1,528 | 1,122 | `cmd/zqk/agent/orchestrate_run_helpers.go` | 444 | TDD readiness checks, upstream deliverable resolution, preflight context checks, and orchestrated task envelope minting/finalization |

```mermaid
flowchart LR
    subgraph CLI["cmd/zqk/ Package-Local Split (<= 1,500 lines/file)"]
        T1["test/dashboard.go (1,233)"] --> T2["test/dashboard_views.go (725)"]
        O1["object/inspect_tui.go (1,194)"] --> O2["object/inspect_tui_views.go (558)"]
        N1["new/new.go (894)"] --> N2["new/new_helpers.go (856)"]
        S1["system/init_impl.go (834)"] --> S2["system/init_helpers.go (819)"]
        W1["workflow/whats_next.go (1,004)"] --> W2["workflow/whats_next_render.go (640)"]
        A1["agent/orchestrate_run.go (1,122)"] --> A2["agent/orchestrate_run_helpers.go (444)"]
    end
    Guard["cmd/zqk/file_line_budget_test.go (TestCmdFileLineBudget)"] -.->|"Enforces <= 1,500 lines"| CLI
```

### 2. Repository-Wide `cmd/zqk/` Line-Budget Regression Guard

`cmd/zqk/file_line_budget_test.go` introduces `TestCmdFileLineBudget` with two deterministic subtests:

- **`RepositoryBudget`:** Walks the entire `cmd/zqk/` directory tree, skips `*_test.go`, `testdata/`, and files carrying the canonical `// Code generated ... DO NOT EDIT.` header, and fails if any non-test, non-generated Go source file exceeds `maxCmdGoSourceLines = 1500`.
- **`NegativeBoundaryFixture`:** Exercises `checkGoTreeLineBudget` against an isolated `t.TempDir()` fixture containing an exact 1,500-line source file (must pass), generated and `*_test.go` files above 1,500 lines (must be ignored), and a synthetic 1,501-line source file (must fail with an exact violation report).

## Invariants & Constraints

1. **Zero Behavioral or Help-Golden Drift:** Every command's flags, defaults, error messages, structured JSON/YAML schemas, and Cobra help text remain byte-for-byte identical, enforced by `TestHelpMenuParity`.
2. **Same-Package Locality:** Each companion file lives in the exact same Go package as its parent file, introducing zero new packages, zero exported symbol churn, and zero import cycles.
3. **Function Cohesion and Error Hygiene:** Newly extracted rendering, relational-flag, wizard, and task-envelope helpers are decomposed into focused functions (`<= 100` lines each) with explicit error handling and zero swallowed errors.

## Consequences

- Every non-test, non-generated Go source file under `cmd/zqk/` now sits strictly below 1,500 lines (largest remaining file: `cmd/zqk/callback/work_stealing.go` at 1,378 lines; all six split targets are `<= 1,233` lines).
- Future regressions that grow any `cmd/zqk/` production source file past 1,500 lines fail fast in `go test ./cmd/zqk`.
- Together with the companion `pkg/` decomposition, CEF finding `F-CQ-011` is resolved across both the library and CLI layers.

## Verification

- `go test -v -run "TestHelpMenuParity|TestCmdFileLineBudget" ./cmd/zqk` — PASS (all help-golden baselines, repository line budget, and 1,500/1,501 boundary fixtures).
- `go test -race -short ./cmd/zqk/test/... ./cmd/zqk/object/... ./cmd/zqk/new/... ./cmd/zqk/workflow/... ./cmd/zqk/agent/...` — PASS.
- `go test -race -short -run "TestInit|TestSystemInit" ./cmd/zqk/system/...` — PASS.
- `go vet ./cmd/zqk/...` — PASS.
- `golangci-lint run --allow-parallel-runners --config=.golangci.yml ./cmd/zqk/test/... ./cmd/zqk/object/... ./cmd/zqk/new/... ./cmd/zqk/system/... ./cmd/zqk/workflow/... ./cmd/zqk/agent/... ./cmd/zqk` — 0 issues.
- `zqk-vet --suite hygiene` and `zqk-vet --suite docs` — 0 errors.

## Related Documents

- [`ADR_CEF_HARDENING_PROGRAM.md`](./ADR_CEF_HARDENING_PROGRAM.md)
- [`ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md`](./ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md)
- [`cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)
