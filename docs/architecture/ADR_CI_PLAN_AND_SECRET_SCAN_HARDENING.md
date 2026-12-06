# ADR: CI Scaffolding, Plan Branching, and Secret Scanner Boundary Hardening

- **Status:** Accepted
- **Scope:** `cmd/zqk/plan`, `pkg/ci`, `scripts/scan-secrets.sh`

## Context

Security audits of CLI git-branching helpers, CI scaffolding writers, and repository secret-scanning gates identified three recurring boundary failure modes:

1. **Git Flag Injection (`CWE-88`) in Branch & Worktree Helpers:** Passing user-supplied `--base` refs or `--worktree` paths directly to `git fetch`, `git rev-parse`, `git branch`, `git worktree add`, or `git checkout -b` without rejecting leading `-` arguments or `remote/-flag` ref shapes allows argument injection.
2. **Symlinked-Root Containment Drift & Non-Atomic CI Scaffolding:** Comparing `filepath.EvalSymlinks(target)` against an unresolved `cleanRoot` causes false containment mismatches on symlinked filesystems (for example `/var` -> `/private/var` on macOS), while `strings.HasPrefix(rel, "..")` falsely rejects legitimate `..`-prefixed filenames inside the repository root. Writing scaffolded workflow/formula files with non-atomic `WriteFile` risks partial writes under interruption.
3. **Fail-Open Secret Scanning & Option Injection:** Swallowing `grep` exit codes (`|| true`) in `scripts/scan-secrets.sh` without verifying `[ -e "$TARGET" ]` causes nonexistent targets to exit `0` and print `Zero secrets detected.`, and omitting `--` / `-e` allows dash-prefixed filenames to be interpreted as flags by `basename` or `grep`.

## Decision

1. **Strict Git Argument Validation (`cmd/zqk/plan/branch.go`):**
   - Reject empty `args`, leading `-`, `..` traversal, whitespace, control characters, and `remote/-flag` ref shapes in `validateBaseRef` and `validateWorktreePath`.
   - Terminate option parsing with `--` on `git fetch` invocations.
2. **Segment-Aware Containment, Resolved Symlink Roots, Atomic Writes & Cancellation (`pkg/ci/workflow_template.go`):**
   - Enforce segment-aware escape checks (`rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))`).
   - Resolve `cleanRoot` through `filepath.EvalSymlinks` in `verifyNoSymlinkEscapes` so internal symlinks evaluate accurately against the canonical root while external symlinks remain strictly rejected.
   - Persist scaffolded files exclusively via `fileutil.WriteFileAtomic` and check `ctx.Err()` before work in `InitCI` and `DispatchSwarmRunner`.
3. **Fail-Closed Secret Scanning (`scripts/scan-secrets.sh`):**
   - Fail closed (`exit 1`) when `$TARGET` does not exist (`[ ! -e "$TARGET" ]`).
   - Pass `--` to `basename` and `-e "$PATTERN" -- "$TARGET"` to `grep` across both directory and single-file scan modes.

## Verification

- `go test -race -cover ./cmd/zqk/plan` (verifies git flag-injection rejections).
- `go test -race -cover ./pkg/ci` (verifies `..`-prefixed filenames, internal/external symlinks on symlinked roots, atomic writes, and canceled contexts).
- `sh -n scripts/scan-secrets.sh` plus targeted execution tests for nonexistent targets, clean directories, and dash-prefixed files containing synthetic secret patterns.
