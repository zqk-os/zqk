# ADR: Repository-Wide Zero `qa_ast` Debt and `TimeoutMutex` Budget Governance

- **Status:** Accepted
- **Date:** 2026-12-25
- **Scope:** `pkg/...`, `internal/...`, `cmd/...`, `pkg/concurrency/timeout_mutex.go`, `pkg/validation/qa/`, `pkg/vet/`
- **Related ADRs:** [ADR_SHIFT_LEFT_QA_AST_PARITY.md](./ADR_SHIFT_LEFT_QA_AST_PARITY.md), [ADR_REVERSE_REFERENCE_LOCK_CONTENTION_OFFLOCK_MERGE.md](./ADR_REVERSE_REFERENCE_LOCK_CONTENTION_OFFLOCK_MERGE.md)

---

## Context

Following the introduction of `zqk-vet -suite qa_ast` shift-left parity with `truth-sentinel` (`pkg/validation/qa.ASTAuditor`), a systematic repository-wide structural audit surfaced two recurring systemic anti-pattern clusters across production Go packages and concurrent CI `-race` runs:

1. **Legacy Structural AST Debt Across Core & CLI Packages:**
   - Oversized functions exceeding 100 lines, 3+ branch `if/else if/else` chains, verbose map type assertions (`if v, ok := m[k].(string); ok`), blank-discarded error returns (`_ = ...`), direct `NewStorageContext()` / `NewStorageFactory()` dependency-injection violations, and duplicated boilerplate across `pkg/` (243 packages) and `cmd/` (57 packages).
   - Several legacy functions relied on `//nolint` directives rather than structural refactoring, obscuring latent bugs—including security ordering defects (such as checking admin roles prior to fail-closed inactive-user checks in `SpecAccessControl`) and swallowed I/O or flag-parse errors.
2. **Default 61ms `TimeoutMutex` Contention Flakes Under 2-vCPU CI `-race`:**
   - Even after off-lock `ReverseReferenceIndex` merging eliminated O(E) critical sections on `r.mu`, all 11 `reverse_reference_index_*` lock operations still inherited the 61ms default `TimeoutMutex` acquisition budget.
   - Under 2-vCPU GitHub Actions `-race` scheduling and GC pauses, legitimate sub-millisecond critical sections occasionally waited >61ms for OS thread scheduling, causing intermittent CI failures in unrelated PRs.

---

## Decision

Codify three permanent governance invariants across the Knowledge Kernel codebase and CI pipeline:

1. **100% Zero Blocking `qa_ast` & Zero `hygiene/duplication` Floor With Three-Fold Proof Regression Guards:**
   - Every production package across `pkg/` (all 243 packages), `internal/`, and `cmd/` (all 57 directories; **4,945 production Go files total**, all verified at `0` blocking findings on `main`) MUST maintain `0` blocking `qa_ast` findings with **zero added `//nolint` suppressions**.
   - Every remediated package or disjoint wave locks a Three-Fold Proof regression test in `pkg/validation/qa/*_zero_qa_ast_regression_test.go` covering:
     - **Static Floor Invariant:** scans all target non-test `.go` files (and the guard itself) via `assertZeroBlockingASTFindingsForRelPaths`.
     - **Operational Dynamic Proof:** verifies `qa.NewASTAuditor().AuditFile` reports zero blocking violations across live remediated targets.
     - **Negative Adversarial Boundary:** feeds synthetic Go anti-patterns (swallowed errors, oversized functions, conditional chains, DI violations, verbose map assertions) into `NewASTAuditor().AuditSource` and proves fail-closed rejection.
   - Repository-wide `zqk-vet -suite hygiene` duplication warnings MUST remain at `0 errors, 0 warnings`, locked by the Three-Fold Proof guard in `pkg/vet/hygiene_zero_duplication_regression_test.go`.
   - Guard tests in `pkg/validation/qa` MUST NOT import `pkg/mcp` or `cmd/...` packages so the validation tier remains cycle-free.
2. **Explicit `TimeoutMutex` Budgets for High-Contention Daemon & Index Locks:**
   - High-contention daemon, callback, and reverse-reference index lock operations (`reverse_reference_index_*`, `callback_queue_*`) MUST register an explicit, bounded acquisition timeout (2s for `reverse_reference_index_*`) in `pkg/concurrency/timeout_mutex.go` rather than inheriting the 61ms default.
   - Caller `context.Context` cancellation and explicit shorter deadlines MUST always fail closed immediately without waiting for the 2s budget.
3. **Disjoint Wave Partitioning & Verification Discipline:**
   - Large root packages (`pkg/storage`, `pkg/scheduler`, `pkg/mcp`, `cmd/zqk/utility`, `cmd/zqk/scheduler`, `cmd/zqk/agent`, `cmd/zqk/object`, `cmd/zqk/system`) MUST be partitioned into strictly disjoint file sets per wave so parallel branches remain conflict-free and every wave ships under single-responsibility PRs.
   - All `cmd/zqk/...` test runs MUST execute with `ZQK_PROJECT_ROOT` unset (`env -u ZQK_PROJECT_ROOT`) so repo-write guards remain hermetic.

```mermaid
flowchart TD
    Audit["Shift-Left Audit: zqk-vet -suite qa_ast (explicit file list)"] --> Partition["Disjoint Wave Partition (zero file overlap across waves)"]
    Partition --> Refactor["Structural Refactor (FlagBag, objects.GetString, DI providers, zero //nolint)"]
    Refactor --> Guard["Three-Fold Proof Guard in pkg/validation/qa (no import cycles)"]
    Guard --> Gates["Local Gates: qa_ast=0, hygiene=0, GOOS=linux vet, -race, golangci-lint=0"]
    Gates --> CI["CI Sharded -race + 2s TimeoutMutex Budget (fail-closed ctx)"]
    CI --> Close["Post-Merge Verification & Permanent Zero-Debt Floor"]
```

---

## Invariants & Fail-Closed Boundaries

1. **Explicit File Lists for `zqk-vet -suite qa_ast`:** Callers MUST pass explicit `.go` file paths (e.g., `find pkg internal cmd -name '*.go' ! -name '*_test.go'`); ellipsis package wildcards (`./cmd/...`) are not expanded by file-scoped `qa_ast`.
2. **Zero Suppression Creep:** Remediation PRs MUST NOT introduce `//nolint` directives to silence `qa_ast`, `golangci-lint`, or `hygiene` checks; pre-existing suppressions in touched functions should be removed whenever safe.
3. **Security Ordering Preservation:** Extracting shared access-control helpers MUST preserve fail-closed precondition ordering (for example, `nil` context and inactive-user denial strictly before role-based allow checks).
4. **Cross-Wave Symbol Hygiene:** Shared helpers introduced in Wave N (such as `runStorageLock` / `runStorageRLock`) MUST be reused by subsequent waves rather than redeclared in separate files.

---

## Consequences

- **Positive:** Achieved `0` blocking production `qa_ast` findings across **100.0% of all 4,945 production Go files across `pkg/` (243 packages), `internal/`, and `cmd/` (all 57 directories)** (verified via `zqk-vet -suite qa_ast` in `2.94s`), plus **`0 errors, 0 warnings`** across `zqk-vet -suite hygiene,docs,config_sync,tree_police`.
- **Positive:** Eliminated the intermittent 61ms `reverse_reference_index_*` CI `-race` flake across all PR shards while preserving sub-millisecond off-lock merges and fail-closed context cancellation.
- **Positive:** Surfaced and fixed real behavioral edge cases during refactoring (including inactive-admin fail-closed ordering in `SpecAccessControl` and `idUpdated` merge preservation in file storage).
- **Trade-off:** Multi-wave decomposition across large packages requires strict disjoint file manifests and post-rebase helper deduplication checks before pushing.

---

## Verification

- `zqk-vet -suite qa_ast $(find pkg internal cmd -name '*.go' ! -name '*_test.go')`: **PASS (`0` findings across all `4,945` production Go files in `pkg/`, `internal/`, and all 57 `cmd/` directories)**.
- `go test -race -count=1 ./pkg/validation/qa`: **PASS** across all Three-Fold Proof zero-debt regression guards.
- `go test -race -count=5 ./pkg/storage -run '^(TestReverseReferenceIndexLockContention|TestReverseReferenceIndexLockBudget)'`: **PASS (5/5)**.
- `zqk system doctor`: **0 failed** (all 9 enabled daemons + overseer healthy on current binary, `100.0%` goal alignment, `308/308` shipped doc seals verified).
- `zqk-vet -suite config_sync,docs,hygiene,tree_police`: **PASS (`0` errors, `0` warnings)**.
