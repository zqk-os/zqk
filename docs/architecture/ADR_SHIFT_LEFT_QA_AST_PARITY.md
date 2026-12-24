# ADR: Shift-Left `qa.ASTAuditor` Parity Suite (`zqk-vet -suite qa_ast`)

- **Status:** Accepted
- **Date:** 2026-12-23
- **Policies:** `POL-DOC-001`, `POL-DEFAULT-f746cccc03ce5694`
- **Scope:** `pkg/vet/qa_ast.go`, `pkg/vet/qa_ast_test.go`, `pkg/vet/runner.go`, `cmd/zqk-vet/main.go`, `cmd/zqk-vet/qa_ast_test.go`

## Context

The post-merge verification daemon (`truth-sentinel` in `pkg/validation/qa/service.go`) runs `qa.ASTAuditor.AuditFile` against Go artifacts attached to completed kernel objects and withholds `QASuccess` attestation when blocking structural AST violations are detected.

Previously, developers and autonomous craftsmen could run `zqk-vet` locally across `hygiene`, `tree_police`, `payload`, `docs`, and `config_sync`, yet had no first-class `zqk-vet` suite invoking `qa.ASTAuditor` directly. As a result, violations enforced by `truth-sentinel`—such as functions exceeding 100 lines, context-less goroutines, 3+ branch `if/else if/else` chains, swallowed error blank assignments, and synthetic `ConstMagic*` declarations—were frequently discovered only after merge, causing avoidable post-merge `QASuccess` withholdings and remediation churn.

## Decision

Introduce a dedicated, opt-in `qa_ast` verification suite in `pkg/vet` exposed through `Runner.Run` and `cmd/zqk-vet`:

1. **Direct Reuse of `qa.ASTAuditor` (`pkg/vet/qa_ast.go`):**
   - Implement `CheckQAAST(projectRoot string, files []string) ([]Finding, error)` invoking `qa.NewASTAuditor().AuditFile(absPath)` directly so rule semantics never drift from `pkg/validation/qa`.
   - Wire `case "qa_ast":` in `Runner.Run` (`pkg/vet/runner.go`) and document `qa_ast` in the `-suite` flag usage of `cmd/zqk-vet/main.go`.
2. **Exact Truth-Sentinel Severity Parity:**
   - Map `qa.Violation` severities `"high"`, `"medium"`, and `"error"` to blocking `vet.SeverityError` findings with `Suite: "qa_ast"`, `CheckID: "qa_ast/" + v.Type`, normalized repository-relative `File`, exact `Line: v.Pos.Line`, and `Message: v.Message`.
   - Ignore `"low"` severity advisories (such as magic string suggestions) to match `truth-sentinel` blocking parity without generating noisy false failures.
3. **Opt-In File-Scoped Execution:**
   - Keep `qa_ast` opt-in (`-suite qa_ast <file.go ...>`) rather than adding it to default `-suite all` so full-repository runs on legacy packages are not disrupted.
   - Skip non-`.go` paths and deduplicate resolved paths within a run.
   - Return empty findings when `opts.Files` is empty.
4. **Fail-Closed Error Handling:**
   - Return a non-nil error whenever `qa.ASTAuditor.AuditFile` encounters a missing, unreadable, or syntactically invalid `.go` target so `Runner.Run` fails closed (and `zqk-vet` exits with status code `2`).
   - Preserve the existing fail-closed `nil` receiver guard on `(*Runner).Run`.

## Invariants & Fail-Closed Boundaries

1. **Single Source of Truth:** `pkg/vet/qa_ast.go` delegates exclusively to `pkg/validation/qa.ASTAuditor` rather than duplicating AST traversal rules.
2. **No Import Cycles:** `pkg/vet` imports `pkg/validation/qa`; `pkg/validation/qa` MUST NOT import `pkg/vet`.
3. **Deterministic Blocking Parity:** Any `"high"`, `"medium"`, or `"error"` violation emitted by `qa.ASTAuditor` MUST fail the `qa_ast` suite with exact file and line coordinates; `"low"` advisories MUST remain non-blocking.
4. **Zero Silent Parse Failures:** Unparseable or unreadable `.go` arguments MUST fail closed with a descriptive error rather than silently passing.

## Consequences

- Contributors and CI gates can run `zqk-vet -suite qa_ast <changed-files.go>` before commit to catch every `truth-sentinel` AST violation locally.
- Post-merge `QASuccess` withholdings caused by structural AST violations are eliminated via shift-left feedback.
- Existing `-suite all` workflows retain unchanged pass/fail behavior and runtime characteristics.

## Verification

- `go test -race -count=3 -cover ./pkg/vet ./cmd/zqk-vet` — verifies Three-Fold Proof (static floor self-audit parity, operational dynamic file/line reporting, and negative adversarial fail-closed boundaries).
- `GOOS=linux go test -c ./pkg/vet -o /dev/null && GOOS=linux go test -c ./cmd/zqk-vet -o /dev/null` — verifies cross-platform compilation.
- `golangci-lint run ./pkg/vet/... ./cmd/zqk-vet/...` — 0 lint issues.
- `zqk-vet -suite hygiene,docs,tree_police --root .` — 0 errors, 0 warnings.

## Related Documents

- [`ADR_TOOLING_GATE0B_AND_QA_AST_AUDITOR.md`](./ADR_TOOLING_GATE0B_AND_QA_AST_AUDITOR.md)
- [`ADR_VET_SHARED_AST_SCAN_CACHE.md`](./ADR_VET_SHARED_AST_SCAN_CACHE.md)
