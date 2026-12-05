---
name: community-qa-verification
description: REQ/CRIT/BLI traceability and VDS done-gates for community.
seal_hash: 194024c73758f716a6a5631f08e84b9ffb662736e3915559ad7ab4cf01e5e927
seal_version: 1.0.0
seal_issuer: system:cli
seal_date: 2026-12-04T17:04:14-08:00
---

# QA Audit and Done-Gate Verification

## Objective
Ensure that all claimed completions are backed by deterministic automated test evidence and clear invariant evaluations.

## Verification Protocol
1. **Traceability Verification**:
   - Confirm that every BacklogItem maps to at least one Requirement and one Acceptance Criterion.
   - Use `zqk test discover` and `zqk test bind` (plus `zqk test dashboard`) to verify deterministic `TST-* -> CRIT-* -> REQ-*` lineage.
2. **Automated Test Execution & Rubrics**:
   - Run targeted test suites via `zqk test run --all` and declarative rubrics via `zqk eval validate|run|matrix`.
   - Confirm 100% pass rate and verify that tests genuinely evaluate criteria conditions.
3. **Done-Gate Attestation & Kernel Health**:
   - Run `zqk system check --auto-remedy` (and refresh `.zqk/logs/system-check.json` and `.zqk/state/ambient/align-latest.json`) plus `zqk system validate-command-specs` when CLI surfaces change.
   - Verify supervised daemon health (`zqk daemon status` — `overseer_running: true`, `stalebinary: false`).
   - Use native `zqk gate stage|review|approve|reject` for SHA-256 human-in-the-loop sign-off and tamper-evident receipts.
   - Prevent premature state promotion; verify that `InvariantGate` assertions clear before transitioning from `PlaneDraft` to `PlanePromoted`.

