# Architectural Decision Record: CAP Stage 5–8 Receipt Verification, Hold Diagnostics & Stage-Specific Wake Guidance

> **Document ID:** `ADR-CAP-STAGE-RECEIPT-VERIFICATION-AND-DIAGNOSTICS`  
> **Status:** Accepted  
> **Scope:** CAP Loop Scheduler & Agent CLI (`pkg/scheduler/handlers_cap_stage_gates.go`, `pkg/scheduler/handlers_cap_heartbeat.go`, `cmd/zqk/agent/cap.go`)  
> **Domain:** Continuous Autonomous Progression (CAP) 8-Stage Delivery Pipeline & Operator Observability  

---

## 1. Context and Problem Statement

The Continuous Autonomous Progression (CAP) loop advances through an 8-stage delivery cycle:

1. `cap_stage_groom` (Stage 1/8)
2. `cap_stage_plan` (Stage 2/8)
3. `cap_stage_implement` (Stage 3/8)
4. `cap_stage_verify` (Stage 4/8)
5. `cap_stage_review` (Stage 5/8)
6. `cap_stage_metrics` (Stage 6/8)
7. `cap_stage_self_improvement` (Stage 7/8)
8. `cap_stage_sentinel` (Stage 8/8)

During live host-driven autonomous execution, three operational defects prevented full 8-stage cycle traversal and obscured stall root causes:

1. **Unreachable Stages 5–8 Under Host-Driven Execution:** Stage 5 (`cap_stage_review`) through Stage 8 (`cap_stage_sentinel`) only accepted specialized legacy state artifacts that host-driven agent sessions did not always emit, causing the cycle to stall permanently at `cap_stage_review` (stage 5/8).
2. **Opaque Hold Diagnostics & Generic Wake Guidance:** When a delivery gate held a stage, `evaluateHostDrivenCAPStage` did not propagate an actionable `stage_hold_reason` into `CAPHeartbeatEvidence` or `zqk agent cap status`. Furthermore, wake messages for stages 5–8 repeated generic stage-1/2 guidance (`"claim/orchestrate plan..."`) instead of telling the woken agent exactly what stage 5–8 artifact or receipt was required to advance.
3. **Restrictive Hourly Dispatch Budget:** The default hourly CAP heartbeat dispatch cap (`12` dispatches/hour) was too low to traverse an 8-stage cycle plus retries under active multi-stage work, causing unnecessary budget throttling mid-cycle.

---

## 2. Decision Drivers

1. **Verifiable Receipt Parity for Stages 5–8:** Stages 5–8 MUST accept a verified `.zqk/state/cap_stage_receipt.json` matching the active stage and cycle alongside primary state artifacts, preserving fail-closed verification while making full 8-stage cycles deterministically reachable.
2. **First-Class Hold Diagnostics:** Every stage hold MUST emit a structured, actionable `stage_hold_reason` into `CAPHeartbeatEvidence`, structured scheduler logs, wake payloads, and `zqk agent cap status` (text, JSON, and YAML outputs).
3. **Stage-Specific Wake Guidance:** Wake messages MUST tailor their next-step instructions to the active CAP stage (`computeNextStepForStage`, `buildCAPHeartbeatWakeMessageForStage`) so agents immediately know how to satisfy `review`, `metrics`, `self_improvement`, or `sentinel` gates.
4. **Adequate Cycle Dispatch Headroom:** Raise `defaultCAPHeartbeatMaxDispatchesPerHour` from `12` to `30` so an 8-stage cycle with verification holds can complete and wrap smoothly within a single hour.

---

## 3. Architecture & Stage Progression Flow

```mermaid
flowchart TD
    A["CAP Heartbeat Tick"] --> B["evaluateHostDrivenCAPStage(stage)"]
    B --> C{"Stage 5-8 Gate Satisfied? (Primary State Artifact OR Verified .zqk/state/cap_stage_receipt.json)"}
    C -- Yes --> D["Advance CAP Stage (5 -> 6 -> 7 -> 8 -> Wrap to 1)"]
    C -- No --> E["Record Actionable stage_hold_reason"]
    E --> F["Persist in CAPHeartbeatEvidence & Surface in zqk agent cap status"]
    E --> G["buildCAPHeartbeatWakeMessageForStage(stage, holdReason)"]
    G --> H["Dispatch Stage-Specific Wake (Budget: 30/hr default)"]
```

### Core Components
- **`pkg/scheduler/handlers_cap_stage_gates.go`**:
  - Evaluates stages 5–8 against both primary state artifacts and verified `.zqk/state/cap_stage_receipt.json` receipts.
  - Returns explicit, human- and agent-actionable hold diagnostics when neither condition is satisfied.
- **`pkg/scheduler/handlers_cap_heartbeat.go`**:
  - Propagates `stage_hold_reason` into `CAPHeartbeatEvidence` (`stage_hold_reason` + `reason`), structured logs, and wake payloads.
  - Implements `computeNextStepForStage` and `buildCAPHeartbeatWakeMessageForStage` for stage-specific wake guidance across stages 5–8.
  - Sets `defaultCAPHeartbeatMaxDispatchesPerHour = 30`.
- **`cmd/zqk/agent/cap.go`**:
  - Surfaces `stage_hold_reason` in `zqk agent cap status` across text, `-f json`, and `-f yaml` formats.

---

## 4. Consequences

### Positive
- Eliminates permanent stalls at `cap_stage_review` (stage 5/8) and enables deterministic end-to-end traversal of all 8 CAP stages plus cycle wrap.
- Operators and autonomous agents can immediately diagnose any stage hold via `zqk agent cap status` without digging into raw daemon logs.
- Woken agents receive precise stage-aware instructions instead of misleading early-stage prompts.

### Trade-offs & Operational Notes
- Receipts in `.zqk/state/cap_stage_receipt.json` MUST still match the active stage name and pass schema/freshness checks; forged, stale, or mismatched receipts remain rejected fail-closed.

---

## 5. Verification & Three-Fold Proof Matrix

| Proof Layer | Verification Mechanism | Expected Invariant |
| :--- | :--- | :--- |
| **Static Floor Invariant** | `zqk-vet` hygiene and structured output schema parity | `stage_hold_reason` is consistently exposed across heartbeat evidence and `zqk agent cap status` (text/JSON/YAML). |
| **Operational Dynamic Proof** | `go test -race ./pkg/scheduler -run TestCapHeartbeat_Issue1861` | Full 8-stage CAP cycle (`groom` through `sentinel` + wrap to stage 1) succeeds with receipts under the default 30/hr dispatch budget. |
| **Negative Adversarial Boundary** | `TestCapHeartbeat_Issue1861_ReviewStageHoldDiagnosticAndStageSpecificWake` & `TestCAPStatus_Issue1861_SurfacesStageHoldReason` | Missing or mismatched stage receipts hold fail-closed, populate `stage_hold_reason`, surface it in `zqk agent cap status`, and emit stage-specific wake guidance. |
