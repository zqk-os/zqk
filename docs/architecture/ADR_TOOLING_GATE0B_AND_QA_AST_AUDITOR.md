# ADR: Merge-Aware Gate 0b (`POL-WORKFLOW-003`) and Signature-Aware QA AST Auditor

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policies:** `POL-WORKFLOW-003`, `POL-DOC-001`
- **Scope:** `tools/git-hooks/pre-commit`, `scripts/git-hooks/pre-commit`, `cmd/zqk/system/sync_git_hooks.go`, `pkg/validation/qa/ast_audit.go`, `pkg/vet/scan_cache.go`, `pkg/vet/runner.go`

## Context

Two developer-tooling reliability friction points surfaced during autonomous integration workflows and static QA verification:

1. **False Rejections During `git merge origin/main` in Gate 0b (`POL-WORKFLOW-003`):**
   - Pre-commit Gate 0b enforces upstream base synchronization by rejecting commits on non-trunk branches whenever `git rev-list --count HEAD..origin/main` is greater than zero (unless `ZQK_ALLOW_STALE_BASE=1`).
   - During an active `git merge origin/main`, `HEAD` has not yet advanced to the merge commit until `pre-commit` succeeds. As a result, `HEAD..origin/main` is still non-empty even though `MERGE_HEAD` already incorporates `origin/main` and the commit being created is the exact operation synchronizing the branch with trunk.
   - Operators and agents were forced to resort to `ZQK_ALLOW_STALE_BASE=1` overrides or manual rebases when merging trunk into an active branch or linked git worktree.

2. **False Positives in `ASTAuditor.auditSwallowedErrors` (`pkg/validation/qa/ast_audit.go`):**
   - `auditSwallowedErrors` flagged any assignment statement whose final left-hand identifier was `_` and whose right-hand side was a function call (`*ast.CallExpr`), regardless of the callee's return type.
   - Same-file helper functions whose final return value is provably non-error (for example, test helpers returning `(string, []string)` such as `buildHygieneFixtureRepo(t)` in `pkg/vet/scan_cache_test.go`) triggered false `error_handling_debt` violations.
   - Separately, `RepoScanCache.resolvePath` in `pkg/vet/scan_cache.go` returned three positional strings `(cacheKey, displayRel, absPath string)`, causing call sites in `evictPaths`, `ReadFile`, and `pkg/vet/runner.go` (`runHygieneWithCache`, `evictChunkFromCache`) to discard trailing positional strings with blank identifiers (`key, _, _ := c.resolvePath(...)`), which legitimately looks indistinguishable from error swallowing to a method-call AST heuristic.

## Decision

### 1. Merge-Aware Gate 0b (`POL-WORKFLOW-003`)

Update Gate 0b across all three canonical hook copies (`tools/git-hooks/pre-commit`, `scripts/git-hooks/pre-commit`, and `defaultPreCommitHookScript` in `cmd/zqk/system/sync_git_hooks.go`) to remain strictly fail-closed while recognizing synchronizing merges:

- When `BEHIND_COUNT > 0`, resolve the active merge state via `MERGE_HEAD_FILE="$(git rev-parse --git-path MERGE_HEAD 2>/dev/null || true)"`. Using `git rev-parse --git-path` guarantees accurate resolution in both standard repositories (`.git/MERGE_HEAD`) and linked git worktrees (`.git/worktrees/<name>/MERGE_HEAD`).
- If `$MERGE_HEAD_FILE` exists, inspect each parent commit listed in it and check `git merge-base --is-ancestor origin/main "$MERGE_PARENT"`.
- **Allowed path:** If any `MERGE_HEAD` parent has `origin/main` as an ancestor (including direct `git merge origin/main` or merging a branch already rooted on `origin/main`), emit an informational note and allow the merge commit without requiring `ZQK_ALLOW_STALE_BASE=1`.
- **Fail-closed paths (unchanged):**
  - Normal commits on a branch behind `origin/main` (no `MERGE_HEAD`) MUST fail closed with exit code `1` and `POL-WORKFLOW-003`.
  - Active merges whose `MERGE_HEAD` does **not** incorporate `origin/main` (for example, merging an unrelated stale topic branch while behind `origin/main`) MUST still fail closed with exit code `1`.

### 2. Signature-Aware `ASTAuditor.auditSwallowedErrors`

Refine `pkg/validation/qa/ast_audit.go` to eliminate false positives on provably non-error same-file helpers without weakening fail-closed error detection:

- Before inspecting statements in `collectNodeViolations`, build `nonErrorFuncs := collectNonErrorFuncs(node)` over top-level non-method `*ast.FuncDecl` declarations (`fn.Recv == nil`) in the same `*ast.File`.
- Record a function in `nonErrorFuncs` **only** when the final type in `fn.Type.Results.List` is provably unable to carry a Go `error`:
  - **Builtin non-error primitives:** `bool`, `string`, `int`, `int8`, `int16`, `int32`, `int64`, `uint`, `uint8`, `uint16`, `uint32`, `uint64`, `uintptr`, `byte`, `rune`, `float32`, `float64`, `complex64`, `complex128`.
  - **Composite non-error syntax types:** `*ast.ArrayType` (slices and arrays), `*ast.MapType`, `*ast.ChanType`, `*ast.FuncType`, `*ast.StructType` (anonymous struct literals without methods).
- **Fail-closed boundary:** If the final return type is `error`, an interface (`*ast.InterfaceType` or `any`), a pointer (`*ast.StarExpr`), a custom named type (`*ast.Ident` outside the builtin set, which could implement `Error() string`), a selector type, or if the call is a method call or cross-package selector call (`*ast.SelectorExpr`) whose signature is not provably non-error in the current file, `auditSwallowedErrors` MUST continue to flag `error_handling_debt`.
- Skip emitting `error_handling_debt` in `auditSwallowedErrors` **only** when `call.Fun` is an `*ast.Ident` present in `nonErrorFuncs`.

### 3. Typed Return Struct for `RepoScanCache.resolvePath`

Refactor `RepoScanCache.resolvePath` in `pkg/vet/scan_cache.go` from returning three positional strings `(cacheKey, displayRel, absPath string)` to returning a typed `resolvedScanPath` struct (`key`, `displayRel`, `absPath`):

- `RepoScanCache.evictPaths` accesses `c.resolvePath(raw).key` directly without discarding trailing positional returns into blank identifiers.
- `RepoScanCache.ReadFile`, `RepoScanCache.ParseGoFile`, and `pkg/vet/runner.go` (`runHygieneWithCache` and `evictChunkFromCache`) consume the explicit struct fields (`resolved.key`, `resolved.displayRel`, `resolved.absPath`).
- This keeps `ASTAuditor` strictly fail-closed on method calls (`*ast.SelectorExpr`) while eliminating all trailing blank-identifier discards in `pkg/vet/scan_cache.go` and `pkg/vet/runner.go`.

## Invariants & Fail-Closed Boundaries

1. **Hook Template Parity:** `tools/git-hooks/pre-commit`, `scripts/git-hooks/pre-commit`, and `defaultPreCommitHookScript` in `cmd/zqk/system/sync_git_hooks.go` MUST remain byte-synchronized and verified by automated unit tests.
2. **Worktree-Safe Merge Introspection:** Gate 0b MUST resolve `MERGE_HEAD` via `git rev-parse --git-path MERGE_HEAD` rather than assuming `.git/MERGE_HEAD` directly, ensuring identical semantics in linked git worktrees.
3. **Zero Weakening of Stale-Branch Enforcement:** Only a merge commit whose `MERGE_HEAD` contains `origin/main` as an ancestor is exempted from the `BEHIND_COUNT > 0` check; stale normal commits and stale unrelated merges remain fail-closed.
4. **Fail-Closed Swallowed Error Auditing:** `ASTAuditor.auditSwallowedErrors` never guesses across package boundaries, method receivers, interfaces, pointers, or custom named types; any return type that could plausibly satisfy `error` continues to produce `error_handling_debt`.

## Consequences

- Merging `origin/main` into a behind integration branch or linked worktree succeeds cleanly through Gate 0b with zero `ZQK_ALLOW_STALE_BASE=1` overrides.
- Same-file helper functions returning provably non-error primitives or composites (including `pkg/vet/scan_cache_test.go`) audit cleanly with zero `error_handling_debt` false positives.
- `pkg/vet/scan_cache.go` and `pkg/vet/runner.go` replace positional string-tuple discards with named `resolvedScanPath` field access, improving readability and eliminating ambiguous blank assignments.

## Verification

- `go test -race ./cmd/zqk/system/...` — verifies `TestPreCommitHooks_Gate0bMergeAware` (positive main-repo merge, positive linked-worktree merge, negative stale normal commit, negative unrelated-branch merge across all three hook templates) and `TestPreCommitGate0bTest_ASTAuditorClean`.
- `go test -race ./pkg/validation/qa/...` — verifies `TestASTAuditor_SignatureAwareSwallowedErrors` (positive primitive/composite same-file helpers; negative error, custom type, pointer, method, and external selector calls) and `TestASTAuditor_VetScanCacheFilesHaveZeroErrorHandlingDebt`.
- `go test -race ./pkg/vet/...` — verifies `RepoScanCache` and `Runner` parity under `-race`.
- `zqk-vet --suite hygiene,tree_police` and `zqk-vet --suite docs` — 0 errors, 0 warnings.
- `scripts/open-core/check-public-release-payload.sh` — PASS.

## Related Documents

- [`FAIL_CLOSED_UPSTREAM_SYNC_AND_VENDOR_ANTI_IDLE_HOOKS.md`](./FAIL_CLOSED_UPSTREAM_SYNC_AND_VENDOR_ANTI_IDLE_HOOKS.md)
- [`ADR_VET_SHARED_AST_SCAN_CACHE.md`](./ADR_VET_SHARED_AST_SCAN_CACHE.md)
- [`FAIL_CLOSED_ERROR_PROPAGATION.md`](./FAIL_CLOSED_ERROR_PROPAGATION.md)
