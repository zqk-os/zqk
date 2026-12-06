# ADR: Mutation Transaction Atomicity, CLI Output Path Containment, and Query/Router Validation Boundaries

- **Status:** Accepted
- **Date:** 2026-12-06
- **Scope:** `pkg/cliapp`, `cmd/zqk/object`, `cmd/zqk/graph`, `cmd/zqk/router`, `cmd/zqk/mutate`, `cmd/zqk/query`, `cmd/zqk/vector`, `pkg/traversal`
- **Related Issues:** `#1971`, `#1972`, `#1973`

## Context

Security and correctness audits of the CLI mutation, export, and query surfaces identified three boundary failures where untrusted or malformed inputs could bypass fail-closed invariants:

1. **Mutation Transaction & Reference Integrity (`#1971`):** Multi-statement `mutate` scripts could persist state without an explicit `COMMIT`, commit malformed reference fields that subsequently failed `zqk system check`, or report `--dry-run` validation success for rejected mutations.
2. **Unconfined CLI `-o`/`--output` Path Writes (`#1972`):** Shared CLI output writers (`pkg/cliapp.WriteOutput`, `WriteOutputStream`, and command-specific export flags in `cmd/zqk/object`, `cmd/zqk/graph`, and `cmd/zqk/router`) accepted arbitrary paths without project-root containment, allowing writes through symlinks or overwrites of protected surfaces (`.git/hooks`, `bin/zqk`, `.zqk/process`, `.claude`, `.agents`, `.agent`).
3. **Permissive Query, Vector, and Router Parsers (`#1973`):** The query layer accepted trailing unparsed tokens, silently ignored unsupported `-f` output formats, and accepted non-finite (`NaN`/`Inf`) vector weights; `router eval` exhibited quoting and help-text gaps.

## Decision

We enforce three fail-closed boundary invariants across all CLI and kernel surfaces:

1. **Explicit Transaction Commit & Pre-Commit Reference Validation (`#1971`):**
   - Multi-statement `mutate` transactions MUST NOT persist state unless explicitly terminated by `COMMIT`.
   - Reference fields MUST be structurally validated prior to commit and during `--dry-run`; dry-run MUST return a non-zero exit status and explicit diagnostic whenever an input would be rejected on apply.
2. **Canonical CLI Output Path Containment (`#1972`):**
   - Every CLI `-o`/`--output` write MUST pass through `pkg/cliapp.ValidateOutputPath` / `WriteSafeOutputFile`.
   - Leaf symlinks (including dangling symlinks) and symlinked ancestor directories escaping the canonical project root MUST be rejected fail-closed (`access denied`).
   - Writes into protected repository prefixes (`.git/`, `.zqk/process/`, `bin/`, `.claude/`, `.agents/`, `.agent/`, matched case-insensitively) MUST be unconditionally rejected even when `--force` is supplied.
   - Overwriting existing directories or non-regular files (FIFOs, sockets, devices) MUST be rejected; overwriting existing executable regular files MUST require explicit `--force`.
3. **Strict Query, Format, and Vector Weight Validation (`#1973`):**
   - Query parsers MUST reject trailing unparsed tokens with an explicit syntax error.
   - Unsupported `-f`/`--format` values MUST fail closed with the list of supported formats rather than silently falling back.
   - Vector weights MUST be validated as finite numbers (`!math.IsNaN(w) && !math.IsInf(w, 0)`) before evaluation or steering.

## Consequences

- **Positive:** Eliminates arbitrary file overwrite via CLI `-o`/`--output` flags, prevents partial/corrupt graph mutations from breaking `zqk system check`, and surfaces malformed queries/formats/weights immediately to operators and agents.
- **Compatibility:** Tests or scripts that previously wrote CLI `-o` output into an unrelated temp directory must set `ZQK_PROJECT_ROOT` to the target workspace root or write inside the active workspace.
- **Verification:** Each boundary is covered by adversarial `-race` unit and CLI tests asserting both valid in-bounds operations and fail-closed rejection of escape, symlink, missing-commit, and malformed-input cases.
