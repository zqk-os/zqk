# ADR: Boundary Containment, Deterministic Ordering, and Numeric Safety Invariants

- **Status:** Accepted
- **Date:** 2026-12-06
- **Scope:** Core kernel storage sidecars, HTTP delivery clients, subprocess boundaries, in-memory registries, and numeric scoring/validation engines (`pkg/objectget`, `pkg/agentdelivery`, `pkg/localci`, `pkg/swarminit`, `pkg/wsobs`, `pkg/evolution`, `pkg/steer`, `pkg/interactive`, `pkg/systempeel`, `pkg/testdrive`).

## Context

Systematic security, concurrency, and correctness audits across ZQK kernel packages surfaced five recurring defect classes that can bypass validation, corrupt on-disk state, introduce non-determinism, or trigger runtime panics:

1. **Path-Segment & Subprocess Flag Injection:** Dynamic identifiers (`kind`, `id`, commit `SHA`, `conversationID`) interpolated into filesystem paths or subprocess argv without rejecting `/`, `\`, `..`, NUL bytes, or leading `-` flags.
2. **Unbounded HTTP Response Drains & CRLF Header Injection:** HTTP delivery clients draining unbounded response bodies into `io.Discard` (hanging indefinitely on slow/malicious streams) or setting bearer tokens without rejecting `\r`/`\n`.
3. **IEEE-754 `NaN` / `Inf` Validation Bypasses:** Numeric range checks (`val < min || val > max`) silently accepting `NaN` because IEEE-754 comparisons with `NaN` evaluate to `false`, and negative elapsed durations amplifying exponential decay curves.
4. **Live Pointer Aliasing & Unsynchronized Registry Reads:** Returning live pointers from mutex-protected maps (allowing callers to mutate fields while other goroutines read/sort them) or reading mutable fields after releasing `RLock`.
5. **Non-Deterministic Map Projections & Non-Cancellable Delays:** Emitting slices directly from Go map iteration order and blocking on `time.Sleep` instead of context-aware `time.NewTimer` selects.

## Decision

All ZQK packages MUST enforce the following invariants at package boundaries:

### 1. Path-Segment & Subprocess Argument Containment
- Every identifier joined into a filesystem path (such as sidecar `kind` and `id` in `pkg/objectget`) MUST be validated to reject blank/untrimmed strings, `.`, `..`, `/`, `\`, and NUL bytes (`\x00`), and persisted atomically with `fileutil.WriteFileAtomic` using `paths.FilePerm600` (or `paths.FilePerm644` for non-sensitive public metadata).
- Atomic symlink swaps (such as `pkg/localci` `workdir` promotion) MUST create a sibling temp symlink and call `fileutil.Rename` rather than `Remove` + `Symlink`.
- Positional arguments passed to external subprocesses (`git rev-parse`, `agentapi`, etc.) MUST reject values starting with `-` to prevent CLI flag injection.

### 2. Bounded HTTP I/O & Header Hygiene
- All HTTP response body reads and drains MUST be bounded with `io.LimitReader` (e.g. `1 MiB` cap for status-only drains in `pkg/agentdelivery`) and guard `resp == nil` and `resp.Body == nil`.
- Authorization tokens and custom header values MUST reject `\r` and `\n` before constructing `*http.Request`.

### 3. Finite Numeric Validation & Clamped Decay
- All floating-point heuristic validators (`pkg/wsobs`) and scoring/reputation engines (`pkg/evolution`) MUST explicitly check `!math.IsNaN(v) && !math.IsInf(v, 0)` before range comparisons or arithmetic.
- Exponential time-decay calculations MUST ignore invalid or future timestamps (`elapsedDays <= 0` -> `decay = 1.0`) so clock skew cannot amplify scores.
- Dynamic map field extraction MUST use type-safe conversion helpers rather than unchecked `.(float64)` assertions, and string prefix slicing (e.g. signature summaries) MUST bound by `min(len(s), N)`.

### 4. Defensive Snapshot Cloning & Race-Free Registries
- Mutex-protected session stores and component registries (`pkg/interactive`, `pkg/systempeel`, `pkg/swarminit`) MUST perform expiration checks and copy/clone returned structs and nested slices **while holding the lock**, lazily initialize nil maps on zero-value structs, and guard nil receivers/entries.

### 5. Deterministic Ordering & Context-Aware Delays
- Any exported slice projected from a Go map (`pkg/steer` `ParseIntent`) MUST be sorted deterministically via `slices.Sort` before returning.
- Interactive or staged delays (`pkg/testdrive`) MUST use `time.NewTimer` + `defer timer.Stop()` in a `select` with `ctx.Done()` instead of `time.Sleep`, and MUST check `bufio.Scanner.Err()`.

## Consequences

- **Positive:** Eliminates path-traversal, flag-injection, `NaN`-bypass, infinite-drain, and `-race` aliasing defects across the kernel with zero external dependencies and deterministic test suites.
- **Trade-off:** Callers mutating structs returned by `Get`/`List`/`GetSession` no longer mutate internal registry state in-place; state mutations must go through explicit `Update`/`Register` APIs.
