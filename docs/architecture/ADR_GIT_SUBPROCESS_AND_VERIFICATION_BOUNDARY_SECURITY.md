# ADR: Git Subprocess Option-Injection Prevention, Tar Mode Masking, Verification Runner Argv Isolation, and Circuit-Breaker Half-Open Reopen Invariants

- **Status:** Accepted
- **Date:** 2026-12-06
- **Scope:** `pkg/git`, `pkg/gitplumbing`, `pkg/verification`, `pkg/verification/matrix`, `pkg/idehooks`, `pkg/circuitbreaker`, `pkg/docman`, `pkg/storage`, `pkg/router`, `pkg/eval`

## Context

Autonomous agent and CI workflows invoke external binaries (`git`, `rsvg-convert`, verification linters) and manage concurrent hook dispatch, document sealing, and circuit-breaker recovery loops. A systematic security and reliability audit identified six recurring hazard classes across these boundaries:

1. **Git option-injection and environment wiping (`pkg/git`, `pkg/gitplumbing`):**
   - `git clone`, `git push`, `git fetch`, `git archive`, `git checkout`, `git update-ref`, `git rev-parse`, and `git merge-base` accepted caller-supplied URLs, remotes, refSpecs, refs, branches, and paths without rejecting leading `-` or inserting `--` option terminators. Values such as `--upload-pack=...`, `--receive-pack=...`, or `--exec=...` could be interpreted by `git` as executable options.
   - `Facade.combinedOutputWithVerify(true, ...)` appended `GIT_VERIFY_SIGNATURES=true` onto a nil `cmd.Env`, unintentionally clearing `PATH`, `HOME`, `SSH_AUTH_SOCK`, and `GNUPGHOME`.
2. **Tar extraction permission bit preservation (`pkg/gitplumbing`):**
   - `PlumbingEngine.Restore` passed `os.FileMode(header.Mode)` directly to `os.OpenFile`, allowing special mode bits (SUID/SGID/sticky) from tar headers to survive extraction.
3. **Verification runner double-execution and argv-splitting (`pkg/verification`, `pkg/verification/matrix`):**
   - `CommandExitCodeStrategy.Verify` ran failing commands a second time without `ZQK_TASK_ID` / `ZQK_TASK_ARTIFACTS` environment variables just to capture diagnostic output.
   - `CommandCheckRunner.Run` substituted `{{file}}` / `{{path}}` *before* `strings.Fields`, allowing filenames with whitespace and flag-like tokens to split into extra CLI arguments.
   - `QueryMetricStrategy` and `StateNegationStrategy` could panic on a nil `ObjectStorageProvider`, and `QueryMetricStrategy` silently coerced non-`float64` numeric thresholds (`int`, `int64`) to `0`.
4. **Document entry path and symlink escape (`pkg/storage`, `pkg/docman`):**
   - Document entry integrity checks, sealing (`AutoSeal`), and updaters needed a single canonical resolver enforcing both lexical and symlink-resolved containment inside `projectRoot` while preserving `prefix:` normalization and `DOC_TARGET_MISSING` behavior for missing in-root targets.
5. **Concurrent slice-aliasing race (`pkg/idehooks`):**
   - `Manager.Dispatch` read `m.interceptors[event.Type]` under `RLock` and iterated over the shared backing array after `RUnlock`, racing with concurrent `Register` appends and panicking on nil interceptors.
6. **Permanent half-open circuit-breaker livelock (`pkg/circuitbreaker`):**
   - When a circuit stayed open beyond the 30-second failure-decay window and a half-open probe failed, `RecordFailure` decayed `failureCount` to `0 -> 1 (< 3)` and left `state == "half-open"` with `halfOpenAllowed == false`, permanently blocking all future requests.
7. **Tool-router symlink scope bypass (`pkg/router`):**
   - `ToolScope.ValidatePath` checked only lexical `filepath.Clean` / `filepath.Rel`, allowing symlinks, symlinked directories, and dangling symlinks inside the workspace to escape `AllowedRoots` or bypass `BlockedPatterns` (`.env`, `.git/config`, `.git/hooks`, SSH keys).
8. **Unbuffered SSE stream deadlock on cancellation (`pkg/eval`):**
   - `BatchRunner` sent `StreamEvent` values onto `stream` without selecting on `ctx.Done()`, causing workers and `Run()` to deadlock if a consumer disconnected or stopped draining on timeout/cancellation.

## Decision

We enforce the following fail-closed invariants across all affected packages:

1. **Git Subprocess Positional Argument Validation:**
   - Every git wrapper accepting a URL, remote, ref, refSpec, branch, or destination directory MUST reject blank strings, NUL bytes, and leading `-` (`validateGitPositionalArg` / `validateGitArg`) and MUST pass `--` before positional operands where supported by `git`.
   - When augmenting `cmd.Env`, wrappers MUST append to `os.Environ()` rather than a nil slice.
2. **Tar Extraction Mode Masking:**
   - Tar extraction MUST mask regular file modes to `os.FileMode(header.Mode) & 0o777` (defaulting to `0644` when zero) so special permission bits cannot be set.
3. **Verification Runner Single Execution & Argv Isolation:**
   - `CommandExitCodeStrategy.Verify` MUST execute each command once via `CombinedOutput()` with full environment propagation.
   - `CommandCheckRunner.Run` MUST tokenize the command template with `strings.Fields` *before* substituting `{{file}}` and `{{path}}` inside each argv element so paths with spaces remain a single argument.
   - Verification strategies MUST guard nil `ObjectStorageProvider` and nil entries, parse all Go integer/float threshold types cleanly, and respect `ctx.Err()` during directory walks.
4. **Canonical Document Entry Containment:**
   - `storage.ResolveContainedDocEntryPath` is the single source of truth for resolving `doc_entry` paths across `ValidateDocEntryIntegrity`, `pkg/docman/updater.go`, and `pkg/docman/verifier.go`, rejecting lexical traversal and escaping symlinks with `ErrDocPathOutsideRoot`.
5. **Lock-Free Snapshot Dispatch & Nil Guards:**
   - `idehooks.Manager.Dispatch` MUST copy the registered interceptor slice under `RLock` before iterating unlocked, ignore nil interceptors on `Register`, and honor `ctx.Err()`.
6. **Immediate Half-Open Probe Reopen:**
   - `circuitbreaker.DefaultCircuitBreaker.RecordFailure` MUST immediately transition `half-open -> open` (clearing `halfOpenAllowed`) regardless of failure-window decay so recovery can resume after the cooldown period.
7. **ToolScope Symlink-Resolved Containment:**
   - `router.ToolScope.ValidatePath` MUST evaluate symlinks (including deepest existing ancestors and dangling leaf symlink targets with a bounded cycle depth limit) and enforce both `BlockedPatterns` and `AllowedRoots` containment against both lexical and resolved paths.
8. **Context-Cancellable Stream Delivery:**
   - `eval.BatchRunner` MUST deliver all `StreamEvent` messages via a `select` on `ctx.Done()` (`sendStreamEvent`) and guard nil contexts so disconnected consumers cannot deadlock worker pools.

## Verification

Every invariant is locked by deterministic unit and `-race` regression tests:

- `pkg/git/flag_injection_security_test.go`
- `pkg/gitplumbing/security_test.go`
- `pkg/verification/engine_safety_test.go` & `pkg/verification/matrix/command_runner_security_test.go`
- `pkg/docman/updater_verifier_containment_test.go`
- `pkg/idehooks/idehooks_race_test.go`
- `pkg/circuitbreaker/half_open_livelock_test.go`
- `pkg/router/tool_scope_symlink_security_test.go`
- `pkg/eval/batch_runner_cancel_deadlock_test.go`
