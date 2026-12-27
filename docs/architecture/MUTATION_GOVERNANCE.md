# Membrane Mutation Governance & Integrity Specification

## Overview
This document defines the membrane mutation governance architecture, provenance safeguards, value-restricted spec field constraints, and lifecycle transition enforcement within the ZQK Knowledge Operating System (KOS).

## 1. System Provenance Restriction
System provenance fields are strictly computed and maintained by the storage layer and cannot be manually overridden through ZQL mutations or CLI update commands:
- `created_at`: Set upon object creation.
- `created_by`: Identity of the initial author/account.
- `updated_at`: Automatically refreshed upon every mutation.
- `updated_by`: Identity of the mutating actor.
- `cas_address`: Content-addressable storage locator.
- `hash`: Cryptographic checksum of object contents.

Attempts to manually specify or mutate these fields fail closed unless authorized via an authenticated break-glass context.

## 2. Value-Restricted Spec Fields
Objects admitted through the membrane are validated against their respective schemas:
- **Enums & Categories**: Fields with defined discrete values (such as `category`, `status`, `tier`) reject non-conforming strings.
- **Regex Patterns**: Formatted identifiers and identifiers matching formal naming standards are verified.
- **Numeric Ranges**: Boundary constraints on numeric fields (e.g., effort estimates, metrics) are verified for upper and lower limits.

## 3. Directed Lifecycle Transitions
State transitions across object lifecycles are strictly directed:
- Objects can only transition along edges defined in the lifecycle graph.
- Out-of-order, unearned, or skipped states are rejected at preflight and admission.
- Preconditions (such as criterion validation or test verification) must be satisfied prior to forward promotion.

## 4. Emergency Governance Bypass & Override Friction (`--override`)

In emergency break-glass scenarios where manual state repair or lifecycle precondition bypass is required, the CLI provides strictly audited friction controls via `--override` and `--reason-code`:

### A. Lifecycle Precondition & Gate Bypass (`zqk object update`)
- `--override`: Activates emergency bypass mode, allowing transitions across lifecycle stages even when automated gates (e.g. test verification or criteria validation) are unfulfilled.
- `--reason-code "<justification>"`: Mandatory audited justification explaining why the bypass is necessary.
  - **Friction Gate**: Must be at least 30 characters and at least 5 words.
  - **Non-TTY Block with a debt record**: Non-interactive shells, background scripts, and autonomous agents cannot bypass guards; applying an override requires a human in an authenticated interactive TTY. A non-TTY `--override` with a valid `--reason-code` on `object update` is refused and the change is not applied, but a `technical_debt` object naming the object, field(s), guard (manual status update, reference field, or system provenance field guard), and reason is recorded for review. Its ID is printed and the command exits non-zero. The refusal mentions the lifecycle state machine only when the guarded field is `status`. The debt starts at status `identified` on the draft plane, which `zqk object list` omits; read it with `zqk object get <id>` or list it with `zqk object draft promote --kind technical_debt --dry-run`.
  - **Interactive Confirmation**: The operator must type the exact confirmation phrase: `"I acknowledge this bypass introduces process debt"`.
  - **CI Block**: Completely blocked in CI environments (`CI=true`).
- **Dry-run parity**: `zqk object update --dry-run` (single ID, multiple IDs, and `--all`) runs the same manual status, reference-field, and provenance guards as the real update, and fails with the same error and fix hint. With `--override`, dry-run checks the tray, CI, reason-code, and non-TTY gates but never prompts and never records technical debt; a non-TTY dry-run reports the refusal and states that nothing was recorded.

### B. Core Object Deletions (`zqk object delete`)
- Hard deletion of core kernel objects is guarded fail-closed and requires `--reason-code "<justification>"` (minimum 30 characters, 5 words).
- Core entities (e.g. `requirement`, `criteria`, `test_case`, `priority_plan`) must be archived (`status: archived`) rather than permanently deleted whenever possible to maintain audit lineage.

### C. Process Debt Minting & Audit Trails
Whenever an `--override` is executed:
1. A durable `technical_debt` object (`debt_type: process`, status `identified`) is recorded with the bypass reason and target ID; `created_by` carries the actor. This happens both for a confirmed TTY override and for a refused non-TTY override on `object update`.
2. A structured `audit_event` is appended to `.zqk/streams/` with the security context and timestamp.
3. System check (`zqk system check`) flags active process debt until resolved or validated.


