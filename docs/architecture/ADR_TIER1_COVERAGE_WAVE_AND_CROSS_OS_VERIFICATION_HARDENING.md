# ADR: Tier-1 Coverage Hardening Wave and Cross-OS Verification Gate Discipline

**Status:** Accepted  
**Date:** 2026-12-25  
**Target Release:** `v0.15.5`  
**Related PRs:** `#3412` (`bf281470a`), `#3414` (`7f67c5d54`), `#3413` (`ce60c4a73`), `#3415` (`8b7b39207`)

---

## Context

Following the `v0.15.5` Day-1 onboarding stabilization and observability/schema coverage wave, twelve high-leverage Tier-1 packages across release governance, code generation, daemon supervision, privileged brokerage, agent delivery, kernel CAS, convergence, quality matrices, skills, message relay, and reference processing sat between `86.9%` and `91.9%` race-enabled statement coverage. Uncovered paths concentrated around fail-closed storage boundaries, error propagation, context cancellation, IPC fault recovery, and OS-specific socket credential checks.

Additionally, two cross-cutting verification hazards emerged during full-matrix Linux CI execution:

1. **Static Release-Payload Scrubber Collisions in Negative-Boundary Tests:** `scripts/open-core/check-public-release-payload.sh` scans `cmd/`, `scripts/`, and `pkg/` for forbidden internal tracking comment markers. A test asserting that `pkg/releasegate` detects forbidden markers triggered the static scrubber when the forbidden token appeared verbatim in Go test source.
2. **Linux `SO_PEERCRED` vs. Darwin `LOCAL_PEERCRED` Divergence on Unconnected Unix Sockets:** On Darwin (`pkg/broker/peercred_darwin.go`), `unix.GetsockoptXucred` on an unconnected `unixgram` socket fails with `EINVAL`/`ENOTCONN`. On Linux (`pkg/broker/peercred_linux.go`), `unix.GetsockoptUcred` succeeds (`err == nil`) and returns the kernel unconnected-peer sentinel (`Uid: ^uint32(0)`). Any test asserting that `peerUIDFromConn` returns a non-nil error on an unconnected datagram socket passes on macOS and fails on Linux CI runners, even though `DefaultPeerUIDVerifier` rejects both fail-closed.

---

## Decision

### 1. Elevate 12 Tier-1 Packages to `95.6%–100.0%` Race-Enabled Statement Coverage

All twelve packages are hardened via isolated `coverage_elevation_boundary_test.go` suites with **zero production code mutations**, **zero `time.Sleep` calls**, **zero `t.Skip` calls**, **zero direct `os.*` file calls** (using `pkg/utils/fileutil` exclusively), and **zero `zqk-vet -suite qa_ast` findings**:

| Wave / PR | Package | Baseline | Elevated (`-race`) | Delta | Primary Hardened Boundaries |
|---|---|---:|---:|---:|---|
| PR `#3412` | `pkg/gate` | `91.9%` | **`98.5%`** | `+6.6pp` | Storage error fail-closed paths, empty stored digests, fallback field mapping |
| PR `#3412` | `pkg/specbuilder` | `91.2%` | **`98.9%`** | `+7.7pp` | Spec codegen validation, template rendering, and write failure boundaries |
| PR `#3412` | `pkg/releasegate` | `90.0%` | **`97.6%`** | `+7.6pp` | Release-notes checker negative boundaries, stub/marker detection, directory errors |
| PR `#3414` | `pkg/quality` | `89.4%` | **`97.2%`** | `+7.8pp` | CEF pack conversion, matrix CSV atomic updates, registry resolution, verifier stages |
| PR `#3414` | `pkg/convergence` | `90.0%` | **`100.0%`** | `+10.0pp` | Default evaluator fallback, defensive receipt copies, backoff clamps, cancelled contexts |
| PR `#3414` | `pkg/kernelcas` | `91.4%` | **`99.3%`** | `+7.9pp` | Pre-commit context cancellation/deadline checks, stage type/error propagation, erase defaults |
| PR `#3413` | `pkg/daemon/overseer` | `88.3%` | **`96.0%`** | `+7.7pp` | Supervisor cancellation/detach, IPC server fault paths, lockfile/inspector/LaunchAgent boundaries |
| PR `#3413` | `pkg/broker` | `91.0%` | **`96.6%`** | `+5.6pp` | Audit persistence failures, journal cross-checks, cross-OS peer credential rejection, socket client/server errors |
| PR `#3413` | `pkg/agentdelivery` | `91.7%` | **`96.3%`** | `+4.6pp` | Nil-receiver adapter defaults, delivery audit JSONL lock boundaries, nil-context fail-closed HTTP delivery |
| PR `#3415` | `pkg/skill` | `86.9%` | **`95.6%`** | `+8.7pp` | Companion sealing/verification errors, sharded CAS index lookups, fixture loading, drift auditing |
| PR `#3415` | `pkg/relay` | `87.2%` | **`96.2%`** | `+9.0pp` | Partial token-bucket refill math, deterministic readiness polling, `Close()` and `SIGTERM` shutdown |
| PR `#3415` | `pkg/processing` | `87.1%` | **`97.3%`** | `+10.2pp` | Nil-context fallback, CRUD storage failures, partial `BulkOperationError`, template expansion deep copies |

### 2. Mandatory Dynamic Assembly for Negative-Boundary Payload-Scrub Fixtures

Any test that verifies detection of forbidden tracking comments or internal studio identifiers MUST assemble the negative-boundary input string dynamically at runtime (via string concatenation or `strings.Join`) rather than embedding the literal forbidden pattern in source files. Local pre-PR verification MUST run `scripts/open-core/check-public-release-payload.sh` before push.

### 3. Cross-OS Peer-Credential Test Contract (`SO_PEERCRED` / `LOCAL_PEERCRED`)

Peer-credential boundary tests in `pkg/broker` MUST assert deterministic fail-closed behavior across both Darwin and Linux kernels:

- Non-Unix `net.Conn`, uninitialized `&net.UnixConn{}`, and closed `*net.UnixConn` sockets MUST fail closed directly at `peerUIDFromConn` (`SyscallConn()` / `rawConn.Control`).
- Unconnected Unix datagram sockets MUST be asserted through `DefaultPeerUIDVerifier` (expecting `*PeerIdentityError`), which rejects both Darwin `LOCAL_PEERCRED` syscall errors and Linux `SO_PEERCRED` sentinel UID mismatches uniformly.
- Pre-PR verification MUST include both `GOOS=linux go vet` and `GOOS=linux go test -c -o /dev/null` for modified packages.

---

## Consequences

- **Positive:** Twelve core Tier-1 packages now enforce `95.6%–100.0%` race-enabled statement coverage with zero flaky sleeps, zero assertion-masking skips, and zero production churn.
- **Positive:** Adding `scripts/open-core/check-public-release-payload.sh` and `GOOS=linux go test -c` to standard craftsman pre-push gates eliminates wasted full-matrix CI cycles on Linux-only compilation or payload-scrub regressions.
- **Trade-off:** Test files add ~3,740 lines of boundary tests across 12 packages; each file is isolated as `coverage_elevation_boundary_test.go`, indexed in `pkg/README.md`, and verified clean by `golangci-lint`, `zqk-vet`, and `docman`.
