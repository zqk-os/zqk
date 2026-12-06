# ADR: Path Containment, Bounded Concurrency, and Constant-Time Signed Input Invariants

- **Status:** Accepted
- **Date:** 2026-12-06
- **Scope:** Core runtime, storage, session paging, swarm orchestration, supply-chain verification, and kernel pipelines (`pkg/sessionpaging`, `pkg/swarm/remote`, `pkg/swarm/metabolism`, `pkg/packrecord`, `pkg/storage/signedurl`, `pkg/supply`, `pkg/batchaf`, `pkg/runtime`, `pkg/tpm`, `pkg/kernelcas/compose`, `pkg/kernel/steward`, `pkg/kernel/verification`, `pkg/kernel/intake`, `pkg/systemcheck/integrity`, `pkg/objects/koi`, `pkg/utils/chunking`)

## Context

Systematic security and concurrency audits across ZQK's open-core packages surfaced recurring failure modes in four categories:

1. **Path Traversal & Out-of-Root Destructive Operations:**
   - Sanitizers that permit `.` without rejecting `"."` / `".."` allow session or repository identifiers to escape their designated state or cache root (e.g., `sessionpaging.sanitizeSegment("..")` escaping `.zqk/state/session_pages/` and `session_cold/`; `swarm/remote.Resolve` allowing `..` segments in remote slugs prior to `RemoveAll` on `--force`; `swarm/metabolism.RouteTrace` relying on `filepath.Base` alone).
   - Non-ASCII lowercase letters accepted by `unicode.IsLower` can be byte-sliced (`name[:1]`) into invalid UTF-8 bucket directories in pack registries (`pkg/packrecord`).
   - Supply-chain checksum manifests (`pkg/supply`) can reference absolute or traversal filenames if not validated before invoking `readFile`.

2. **Concurrency, Deadlocks, and Resource Leaks:**
   - Checking an `atomic.Bool` before sending on a channel closed by `Stop()` creates a TOCTOU send-on-closed-channel panic (`pkg/batchaf.WorkerPool`).
   - Blocking channel operations in `Flush()` / `Add()` that do not select on shutdown channels deadlock when `Close()` runs concurrently (`pkg/batchaf.BatchAggregator`).
   - Creating `time.NewTicker` before a fallible `Start(...)` leaks the ticker on error (`pkg/runtime.StartPeriodicTask`).
   - Unbounded in-memory history slices (`pkg/kernel/steward.Daemon.sweepHistory`) grow without limit in long-running daemons.
   - Returning live internal slices from locked views (`pkg/tpm.StrategicReadinessView.CheckRunwayReplenishment`) or reassigning global `sync.Once` registries (`pkg/kernelcas/compose`) introduces data races under concurrent readers.

3. **Cryptographic & Signed-Input Verification:**
   - Comparing SHA-256 digests with `!=` instead of `crypto/subtle.ConstantTimeCompare` (`pkg/supply`, `pkg/utils/chunking`).
   - Allowing empty HMAC signing keys or duplicate query parameters (HTTP Parameter Pollution) in signed URL verification (`pkg/storage/signedurl`).
   - Prefix-only URI checks (`strings.HasPrefix(ctx, "https://openvex.dev/ns")`) that accept spoofed domains (`https://openvex.dev/ns.evil.example`).

4. **Numeric Safety, Determinism, and Nil Resilience:**
   - Coercing `float64`/`float32` `NaN`, `Inf`, or `>= float64(math.MaxInt64)` into integers silently produces `math.MinInt64` (`pkg/objects/koi`).
   - Unbounded bit-shifts (`1 << attempt`) overflow to zero/negative backoff (`pkg/batchaf`).
   - Negative tail counts passed to `make(..., 0, n)` panic with `makeslice: cap out of range` (`pkg/systemcheck/integrity`).
   - Map-order iteration in diagnostics, clusters, DAG ready queues, and registries causes non-deterministic output and flaky truncation.

## Decision

All ZQK packages MUST enforce the following invariants:

1. **Strict Path Containment Before I/O or Destructive Operations:**
   - Every user- or remote-derived path segment MUST reject empty values, `"."`, `".."`, path separators (`/` and `\`), and NUL/control bytes.
   - Before any `RemoveAll`, `WriteFileAtomic`, or clone into a cache/state subdirectory, resolve absolute paths and assert via `filepath.Rel(absRoot, absTarget)` that the target lies strictly within `absRoot`.
   - Pack and bucket identifiers MUST be restricted to ASCII lowercase letters, digits, and hyphens.
   - State and exhaust files MUST be written via `fileutil.WriteFileAtomic` (or `WriteDurableSecureFile`) and avoid raw `os.*` bypasses.

2. **Deadlock-Free, Race-Free, Bounded Concurrency:**
   - Channel senders racing with `Stop()`/`Close()` MUST synchronize with an `RWMutex` + shutdown channel (`doneCh` / `closeCh` / `drainDoneCh`) so sends never panic on a closed channel and callers never block indefinitely after shutdown.
   - Every `time.Ticker` or `time.Timer` allocated before a fallible call MUST be stopped on the error path.
   - Exported snapshot and query methods MUST return defensive deep-copies of slices and structs rather than aliasing mutable internal state.
   - Long-running daemon history buffers MUST enforce a hard upper bound with fresh-slice trimming so evicted entries do not pin backing arrays.

3. **Fail-Closed Cryptographic & Signed-Input Verification:**
   - All digest and MAC comparisons MUST use `crypto/subtle.ConstantTimeCompare` or `crypto/hmac.Equal`.
   - HMAC signers and verifiers MUST fail closed when the secret key is empty and MUST reject duplicate query parameters (HPP).
   - Namespace/origin checks MUST match exact boundaries (`== ns || strings.HasPrefix(val, ns+"/")`), never bare prefixes.

4. **Numeric Safety, Deterministic Ordering, and Nil Guards:**
   - Float-to-integer coercions MUST reject `math.IsNaN`, `math.IsInf`, and out-of-range bounds (`< float64(math.MinInt)` or `>= float64(math.MaxInt)`).
   - Bit-shift backoff multipliers MUST clamp the shift exponent before shifting.
   - Slice-capacity arguments derived from callers MUST be checked for `<= 0` before `make`.
   - Map-backed collections returned to callers or truncated by limits MUST be sorted deterministically.
   - Public entry points MUST guard nil receivers, nil callbacks, and nil `context.Context` (defaulting to `context.Background()`).

## Consequences

- **Positive:** Eliminates entire classes of path traversal, out-of-root deletion, send-on-closed-channel panics, shutdown deadlocks, timer/memory leaks, and silent `NaN`/overflow corruptions across open-core packages, all backed by `-race` regression suites.
- **Trade-offs:** Slightly more upfront validation on malformed inputs (empty HMAC secrets, non-ASCII pack names, traversal slugs, negative tail counts), which fails closed early with explicit errors instead of corrupting state or panicking.
