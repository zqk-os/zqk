# ADR: Codebase Excellence Framework (CEF) Hardening Program

- **Status:** Accepted
- **Date:** 2026-12-17
- **Policy:** `POL-DOC-001`
- **Goal:** `GOAL-1797491095851547000-75283e05`
- **Audit Baseline:** `2026-12-16-HARDENING-AUDIT` (`CEF v0.1.0`, commit `63787a6d0488f5225bad448231b73f0bbb806520`)

## Context

The Council of Personas conducted a comprehensive CEF `v0.1.0` truth-map audit (`2026-12-16-HARDENING-AUDIT`) against commit `63787a6d0488f5225bad448231b73f0bbb806520`, surfacing **114** canonical E3 findings across security, observability, verification integrity, concurrency, and recovery boundaries.

Baseline Diamond Scale scorecard recorded at audit intake:

- `SEC=1` (Critical trust-boundary and fail-open gaps)
- `MNT=2` (Maintainability and structural hygiene)
- `TST=2` (Verification gate honesty and test coverage)
- `REL=2` (Reliability and fail-closed determinism)
- `OBS=2` (Telemetry, diagnostics, and structured CLI reporting)
- `RCV=2` (Recovery, persistence, and resource cleanup)
- `ROB=2` (Robustness under sandboxed/faulty inputs)
- `RDB=3` (Readability and code clarity)

## Decision

### 1. Three-Plan Hardening Runway (`GOAL-1797491095851547000-75283e05`)

Execution is structured into three sequential, scope-locked priority plans sequenced strictly ahead of net-new feature expansion (`PRI-1797479706730001000-95f6ec97`):

1. **`PRI-1797491292911644000-021bc57a` — P0 Security, Test & Telemetry Unblock (Cycle 1):**
   - Close P0 trust-boundary fixes (MCP auth/loopback/observer authz, CLI auth middleware, bash sandbox & secret containment, live test unblocking) alongside fail-open diagnostic verdicts, silent/unstructured health telemetry, and VDS verification false-greens (`F-OBS-001`, `F-OBS-002`, `F-TST-004`).
2. **`PRI-1797491293718124000-ff5f5287` — P1 Core Concurrency & Supervision:**
   - Remediate daemon supervision, goroutine lifecycle, lock contention, and cancellation safety across runtime subsystems.
3. **`PRI-1797491294547889000-fe3a7b61` — P1 Telemetry, Recovery & Boundary Hygiene:**
   - Harden crash/recovery paths, bounded I/O, structured observability sinks, and vendor/host boundary decoupling.

Net-new feature expansion under `PRI-1797479706730001000-95f6ec97` MUST NOT advance ahead of Phase 1 P0 closure and remains gated behind Phase 2 and Phase 3 hardening milestones.

### 2. Cycle 1 P0 Invariants

All runtime diagnostics, external health checks, and VDS done-gates MUST enforce the following Cycle 1 invariants:

1. **Fail-Closed Diagnostic Verdicts (`F-OBS-001`, `cmd/zqk/system/doctor.go`):**
   - Whenever `report.Unknown > 0 && report.Failed == 0` (for example under OS sandbox `EPERM`), `evaluateDoctorReport` MUST set `OverallStatus = DoctorStatusUnknown` (`"unknown"`), never false-green `DoctorStatusPass`.
   - `--fix` MUST NOT trigger daemon recycle on `DoctorStatusUnknown`, and `--strict` MUST fail closed whenever `Warned > 0 || Unknown > 0`.
   - `checkDoctorMCP` (`Probes: 0`) MUST explicitly qualify its pass detail as a static config-only check rather than claiming live stdio server health.

2. **Structured Scheduler Health-Check Output & Clean Exit (`F-OBS-002`, `cmd/zqk/scheduler/scheduler_health.go`):**
   - `zqk scheduler health-check` MUST honor `--format` (`json`, `yaml`, `jsonl`, `table`) via `cli.FormatOutput` / `cli.WriteOutput` so structured monitoring callers never receive silent 0-byte stdout under `ProfileSystem`.
   - `runHealthCheck` MUST flush `logging.CloseGlobalRouter()` via `defer` and return exit-coded errors (`ExitCode() int` for `1` unhealthy / `2` error) rather than calling raw `os.Exit` and bypassing deferred cleanup or CAS/storage flushes.

3. **Honest VDS Done-Gate Evaluation (`F-TST-004`, `pkg/vds/`, `cmd/zqk/workflow/vds.go`):**
   - `standard_checks_pass` MUST NOT return unconditional `OK: true`; it MUST fail closed on empty `evidence_refs`, unresolved project-root evidence, unexecuted command refs when `RunCommands=false`, or failing lint/test checks.
   - `tests_ok_per_customization` MUST verify log file existence via `pathExists` whenever `ProjectRoot` is set, actually execute referenced test commands when `RunCommands=true`, and NEVER emit an unqualified `PASS` when command-based checks were skipped (`RunCommands=false`); unexecuted command references downgrade to `PASS_EVIDENCE_ONLY` with an explicit warning and are excluded from `--apply-verify`.
   - `command_exit_code` MUST fail closed when `RunCommands=false`.

4. **Auth & Identity Isolation (`BLI-1797491324797095000-c8356bc5` / `atk-1`):**
   - Enforce per-connection `mcpConnectionState` in `MessageProcessor` / `Server` (`pkg/mcp/context.go`) so concurrent MCP clients never share mutable identity/config state.
   - Require fail-closed keystore authentication and loopback `daemon_token` validation; gate `observer_register` to admin authority (`pkg/mcp/tools_observer.go`).
   - Remove `.test` binary filename, bare `ACC-*`, and session fallback authorization bypasses in `cmd/zqk/app/auth_middleware.go`.

5. **Sandbox Execution & Credential Read Guards (`BLI-1797491332850338000-e43395cc` / `atk-2`):**
   - Replace shell-mediated execution in `execute_bash` with direct non-shell execution (`executeSandboxSegments` / `runSandboxPipeline` in `pkg/mcp/tools_sandbox.go`).
   - Enforce a stripped subprocess environment with a strict inline environment allowlist and block dangerous execution flags / `make` invocations (`pkg/mcp/tools_sandbox_allowlist.go`).
   - Deny credential, keystore, and agent seating reads via `mcpDeniedCredentialPaths` (`pkg/mcp/tools_sandbox_write_guard.go`).

6. **Test Integrity & CI Unmasking (`BLI-1797491342375044000-46f0ef27` / `atk-3`):**
   - Mint remediation criteria in `awaiting_verification` rather than pre-verified (`pkg/quality/remediation.go`) and synchronize congruence async workers with `sync.WaitGroup` (`pkg/systemcheck/congruence/runner.go`).
   - Remove CI `TestSmoke` downgrade and enforce 100% top-level `pkg/*` matrix coverage verification (`.github/workflows/ci.yml`, `pkg/testkit/test_determinism_test.go`).
   - Remove `testing.Short()` skips in `cmd/zqk/main_test.go`, `pkg/mcp/cli_bridge_privilege_test.go`, and `pkg/mcp/rbac_test.go`.

## Consequences

- Operators and CI pipelines receive truthful `unknown`, `PASS_EVIDENCE_ONLY`, and structured JSON/YAML diagnostics instead of false-green `PASS` or empty stdout.
- `--apply-verify` and `--strict` gates cannot certify work as verified unless actual command execution or verified artifacts succeeded.
- P1 plans (`PRI-1797491293718124000-ff5f5287` and `PRI-1797491294547889000-fe3a7b61`) inherit deterministic P0 security, telemetry, and verification baselines.
