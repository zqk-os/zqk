# ADR: Actionable Truth-Sentinel AST Disparity Diagnostics and Directory-Aware Fail-Closed `zqk-vet -suite qa_ast`

- **Status:** Accepted
- **Date:** 2026-12-25
- **Scope:** `pkg/validation/qa/service.go`, `pkg/validation/qa/constants_internal.go`, `pkg/validation/qa/ast_disparity_format_test.go`, `pkg/vet/qa_ast.go`, `pkg/vet/qa_ast_test.go`, `cmd/zqk-vet/qa_ast_test.go`
- **Related ADRs:** [ADR_SHIFT_LEFT_QA_AST_PARITY.md](./ADR_SHIFT_LEFT_QA_AST_PARITY.md), [ADR_TOOLING_GATE0B_AND_QA_AST_AUDITOR.md](./ADR_TOOLING_GATE0B_AND_QA_AST_AUDITOR.md)

---

## Context

Two recurring diagnostic blind spots slowed down both human contributors and autonomous craftsmen during shift-left verification and post-merge quality attestation:

1. **Opaque `truth-sentinel` Withholding Verdicts (`pkg/validation/qa/service.go`):**
   - Although `docs/guides/QA_PACK_AND_QUALITY_ASSURANCE_RULES_GUIDE.md` promises that `zqk system truth-sentinel --once --ids <id>` surfaces the exact AST disparity when withholding `QASuccess`, `AuditorService.runStructuralASTAudit` passed only `Structural Integrity Violation: N AST violations detected.` into `emitDisparity`, discarding the file path, line number, rule type, and violation message.
   - In addition, `runStructuralASTAudit` filtered only `"high"` and `"medium"` severities, diverging from `pkg/vet/qa_ast.go` which also treats `"error"` severity (such as synthetic `ConstMagic*` rules) as blocking.
2. **Silent Directory Skips in `zqk-vet -suite qa_ast` (`pkg/vet/qa_ast.go`):**
   - `CheckQAAST` previously skipped every argument not ending in `.go`. Passing a directory path (`pkg/cli`) or recursive package pattern (`./pkg/vet/...`) silently audited zero files and exited `0` (`[PASS] Suite qa_ast (0s, 0 findings)`), creating a false-green trap.

---

## Decision

Codify two permanent diagnostic and shift-left verification contracts:

1. **Actionable, Bounded AST Disparity Formatting and Severity Parity (`pkg/validation/qa/service.go`):**
   - Align `isBlockingASTSeverity` in `pkg/validation/qa` with `pkg/vet` so `"high"`, `"medium"`, and `"error"` (case-insensitive, trimmed) are consistently treated as blocking while `"low"` advisories remain non-blocking.
   - Format AST disparity reasons via `formatASTViolationDisparityReason(projectRoot, violations)`:
     - Retain the `"Structural Integrity Violation: N AST violations detected"` prefix for backwards compatibility.
     - Append the primary violation's project-relative slash-normalized path, line number, bracketed violation type, and whitespace-normalized message truncated safely at `240` runes (`maxASTDisparityMessageRunes`, UTF-8 rune-safe with `"..."` suffix).
     - Append ` (+N more)` when multiple blocking violations exist so verdicts remain single-line and bounded.
2. **Directory-Aware, Fail-Closed Target Expansion (`pkg/vet/qa_ast.go`):**
   - Expand existing directory targets (e.g., `pkg/cli`) and Go recursive patterns (`...`, `./...`, `<dir>/...`) into deterministic, sorted `.go` file lists while skipping `vendor`, `testdata`, `.git`, and nested hidden dot-directories.
   - Fail closed with an explicit error whenever a `/...` base directory does not exist or points to a non-directory file, and preserve fail-closed errors on missing or unparseable `.go` files.
   - Continue skipping regular non-`.go` files (such as `.md` and `.yaml`) cleanly so mixed staged-file lists remain compatible.

```mermaid
flowchart TD
    Args["zqk-vet -suite qa_ast <targets>"] --> Kind{"Target Kind"}
    Kind -- "*.go file" --> AuditFile["Audit single Go file (fail-closed if missing/invalid)"]
    Kind -- "dir or ./... pattern" --> ValidateDir{"Base dir exists & is dir?"}
    ValidateDir -- "No (for /...)" --> FailClosed["Fail Closed (error, exit 2)"]
    ValidateDir -- "Yes" --> Walk["Walk sorted .go files (skip vendor, testdata, .git, .*)"]
    Walk --> AuditFile
    Kind -- "non-.go regular file" --> Skip["Skip cleanly"]
    AuditFile --> Severity{"Severity in high | medium | error?"}
    Severity -- "Yes" --> Report["Emit exact file:line [type]: message"]
    Severity -- "No (low)" --> Advisory["Non-blocking advisory"]
```

---

## Invariants & Fail-Closed Boundaries

1. **Single Severity Contract:** `pkg/validation/qa.isBlockingASTSeverity` and `pkg/vet.isBlockingQAASTSeverity` MUST agree on blocking severities (`high`, `medium`, `error`) and non-blocking advisories (`low`).
2. **Bounded Single-Line Verdicts:** `formatASTViolationDisparityReason` MUST never emit newlines or unbounded multi-kilobyte strings into policy interrupt logs or CLI verdicts.
3. **No False-Green Recursive Patterns:** Any `/...` pattern targeting a missing path or regular file MUST return a non-nil error rather than silently passing with `0` findings.
4. **Deterministic Audit Ordering:** Directory expansion MUST deduplicate and sort targets deterministically so output ordering is reproducible across operating systems and filesystems.

---

## Consequences

- **Positive:** Post-merge `truth-sentinel` withholdings immediately identify the exact offending file, line, rule type, and summary in one line, matching `docs/guides/QA_PACK_AND_QUALITY_ASSURANCE_RULES_GUIDE.md`.
- **Positive:** Contributors and agents can run `zqk-vet -suite qa_ast pkg/foo/...` or `zqk-vet -suite qa_ast pkg/foo` without silent false-green passes.
- **Trade-off:** Running `zqk-vet -suite qa_ast <dir>/...` includes `*_test.go` files inside that directory, surfacing legacy test-file AST findings when auditing entire package trees rather than changed files.

---

## Verification

- `go test -race -count=1 ./pkg/validation/qa/... ./pkg/vet/... ./cmd/zqk-vet/...`: **PASS** (Three-Fold Proof in `pkg/validation/qa/ast_disparity_format_test.go`, `pkg/vet/qa_ast_test.go`, and `cmd/zqk-vet/qa_ast_test.go`).
- `zqk-vet -suite qa_ast pkg/validation/qa/service.go pkg/validation/qa/ast_disparity_format_test.go pkg/vet/qa_ast.go pkg/vet/qa_ast_test.go`: **PASS (`0` findings)**.
- `zqk-vet -suite config_sync,docs,hygiene,tree_police`: **PASS (`0 errors, 0 warnings`)**.
