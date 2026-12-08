# ADR: Cryptographic Verification, Atomic Persistence, and Concurrency Safety Invariants

- **Status:** Accepted
- **Date:** 2026-12-06
- **Scope:** `pkg/crypto`, `pkg/integrity`, `pkg/gate`, `pkg/license`, `pkg/infrastructure/crypto`, `pkg/agent`, `pkg/packaging`, `internal/stamping`, `pkg/clihooks`, `pkg/vector`, `pkg/healthcheck`, `pkg/io`, `pkg/logging`, `pkg/shovelready`, `pkg/eval`, `pkg/bufferpool`, `pkg/quick`, `pkg/testdiscovery`

## Context

Systematic security and reliability audits across ZQK's cryptographic, persistence, and concurrency primitives uncovered recurring anti-patterns that degrade fail-closed guarantees under adversarial input, crash recovery, or high concurrency:

1. **Cryptographic verification hazards:**
   - Calling `ed25519.Sign` or `ed25519.Verify` without validating key length (`ed25519.PrivateKeySize` / `ed25519.PublicKeySize`) causes unrecovered runtime panics on truncated, zero-value, or malformed keys.
   - Verifying JWTs without `jwt.WithExpirationRequired()` (and issuer constraints where applicable) allows tokens omitting `exp` to bypass expiration enforcement.
   - Comparing SHA-256 or approval digests with `==` / `!=` / `strings.EqualFold` leaks timing side-channels.
   - Interpolating version or checksum strings directly into generated scripts or formulas (e.g., Homebrew Ruby formulas) without rejecting quotes, backslashes, `#`, and control characters permits template injection.

2. **Persistence & state divergence hazards:**
   - Direct `os.WriteFile` calls risk partial/corrupt JSON or cache files on crash or concurrent writes.
   - Mutating in-memory registries before persisting without rollback on save error leaves memory and disk out of sync.
   - Unmarshaling JSON maps without skipping `null` entries can store `nil` pointers that later panic on iteration.

3. **Concurrency, timer, and resource-lifecycle hazards:**
   - Using `time.After` inside `select` with context cancellation retains timers until expiration; `time.NewTimer` with `defer timer.Stop()` must be used instead.
   - Performing non-cancellable channel sends inside stream/batch loops deadlocks producers when consumers exit on cancellation.
   - Releasing a read lock between graph cycle validation and topological sorting creates TOCTOU races; returning internal pointers or backing slices without cloning exposes internal state to caller races.
   - Writing to closed file writers without nil-checking `currentFile`, or skipping underlying `io.Closer.Close()` when `Flush()` fails, causes nil panics and file-descriptor leaks.
   - Parsing arbitrary-length content lines with default `bufio.Scanner` (64 KiB token limit) silently truncates or drops trailing lines.

## Decision

All ZQK packages MUST enforce the following invariants:

1. **Fail-Closed Cryptographic Verification:**
   - Validate `len(priv) == ed25519.PrivateKeySize` before `ed25519.Sign` and `len(pub) == ed25519.PublicKeySize` before `ed25519.Verify`; return typed errors instead of panicking.
   - Require `jwt.WithExpirationRequired()` on every JWT verification path (and `jwt.WithIssuer(...)` wherever an issuer contract exists).
   - Compare all cryptographic digests and approval hashes using `crypto/subtle.ConstantTimeCompare` on normalized byte slices.
   - Defensively copy caller-supplied key slices at constructor boundaries and reject Ruby/shell/XML injection characters in generated artifact templates.

2. **Atomic & Transactional Persistence:**
   - Persist state, configuration, index, and cache files atomically via `fileutil.WriteFileAtomic` (or `fileutil.WriteDurableSecureFile` where `fsync` durability is required), with deterministic key ordering where serialized maps are diffed or hashed.
   - Roll back in-memory state mutations if persistence fails, and guard deserialized maps against `nil` entries.

3. **Race-Free, Leak-Free Concurrency & I/O Hygiene:**
   - Replace `time.After` in cancellable waits with `time.NewTimer` + `defer timer.Stop()`, and pre-check `ctx.Err()` before reserving rate-limiter or throttle slots.
   - Protect shared struct fields and registry snapshots under a single lock acquisition; snapshot value copies before invoking callbacks and deep-clone returned slices/structs.
   - Make all stream sends `select`-cancellable on `ctx.Done()`.
   - Guard write-after-close on all custom `io.Writer` implementations, always close underlying `io.Closer` handles on flush failure (joining errors with `errors.Join`), and unregister periodic flushers on destination removal.
   - Pool reusable I/O buffers (`*bufio.Reader`) via `sync.Pool` with `Reset(nil)` before `Put`, and avoid 64 KiB `bufio.Scanner` limits on unbounded line inputs.

## Consequences

- **Positive:** Eliminates entire classes of runtime panics, JWT expiration bypasses, timing side-channels, data races, timer/FD leaks, and crash-induced config corruption across core packages.
- **Verification:** Each invariant is backed by targeted `-race` unit and negative-boundary regression tests in its respective package, and enforced continuously by `zqk-vet` and CI.
