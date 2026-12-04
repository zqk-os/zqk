# Architectural Decision Record: Continuous CAP Loop Lifecycle Governor & Zero-Idle Autonomous Progression

> **Document ID:** `ADR-0048-CAP-LOOP-LIFECYCLE-GOVERNOR`  
> **Status:** Accepted  
> **Scope:** Knowledge Kernel Swarm Engine & Agent Lifecycle (`pkg/community/cap_governor.go`, `cmd/zqk/agent/continuation_hook.go`)  
> **Domain:** Multi-Agent Autonomous Progression & Lifecycle Supervision  

---

## 1. Context and Problem Statement

Under the Continuous Autonomous Progression (CAP) loop, multi-agent swarms and technical program managers operate in continuous pipelining mode. However, agent runtime harnesses (e.g. Antigravity, Claude Code, Cursor Composer) naturally default to an interactive REPL model where finishing a tool turn with plain text or markdown output causes the harness to enter a `waiting_for_input` (idle) state.

Previous implementations relied exclusively on an ad-hoc `.zqk/state/cap_loop_active` marker file. When this marker was absent (such as following a cycle transition or branch hop), or when stale markers lingered indefinitely after manual interruption, the agent loop either stopped prematurely or was vulnerable to loop drift. Furthermore, synthetic polling loops (such as sleeping in bash loops or scheduling periodic cron pings) violated the strict anti-polling mandate, burning compute and tokens without advancing knowledge graph state.

A unified, fail-closed lifecycle governor is required to manage marker lifecycle, dynamically inspect execution-facing priority plans, auto-heal state markers upon plan advancement, and guarantee zero-idle execution across all supported agent harnesses.

---

## 2. Decision Drivers

1. **Zero Idleness Mandate:** An active priority plan in status `in_progress` or `active` MUST NEVER transition into an unmanaged idle state.
2. **Fail-Closed State Auto-Healing:** If an active priority plan is active in the Knowledge Kernel CAS, the governor must automatically heal missing `.zqk/state/cap_loop_active` markers.
3. **Stale Marker Quarantine:** Abandoned or orphaned markers older than the stale threshold without active plans must be quarantined and cleaned up to prevent zombie continuation loops.
4. **Three-Fold Proof Invariance:** Every lifecycle property must be verified via static invariant, operational dynamic proof, and negative adversarial boundary tests.

---

## 3. Architecture & Operational Topology

```mermaid
flowchart TD
    A[Agent Turn Completes] --> B[Harness Emits Stop Event]
    B --> C[zqk agent hook continuation / stop]
    C --> D[CAP Governor: Inspect]
    D --> E{Active Priority Plan in CAS?}
    E -- Yes --> F[Auto-Heal Marker if Missing]
    F --> G[Emit Decision: continue]
    G --> H[Harness Re-injects Preamble & Resumes Autonomous Execution]
    E -- No --> I{Marker Present on Disk?}
    I -- Yes --> J{Marker Age > 24 Hours?}
    J -- Yes --> K[Quarantine & Remove Stale Marker]
    K --> L[Emit Decision: allow]
    J -- No --> M[Emit Decision: continue / await work]
    I -- No --> N[Emit Decision: allow / idle permitted]
```

### Core Components
- **`pkg/community/cap_governor.go` (`CAPGovernor`)**:
  - `Activate()`: Atomic write of canonical state marker containing pid, agent ID, and UTC timestamp.
  - `Deactivate()`: Idempotent removal of marker.
  - `Inspect()`: Unified evaluator that queries kernel storage for active priority plans and reconciles disk markers with CAS reality.
- **`cmd/zqk/agent/continuation_hook.go`**:
  - Exposes the CLI entry point (`zqk agent hook continuation`, `zqk agent hook stop`).
  - Formats vendor-specific continuation responses (`antigravity`, `cursor`, `generic`).

---

## 4. Verification & Invariants Matrix

| Category | Invariant / Proof Type | Verification Suite | Status |
|:---|:---|:---|:---|
| Functional Acceptance | Static Floor Invariant | `TestCAPGovernor_StaticFloorInvariant` | Verified (Pass) |
| Operational Dynamic Proof | Dynamic Marker Lifecycle | `TestCAPGovernor_OperationalDynamicProof` | Verified (Pass) |
| Boundary & Error Recovery | Negative Adversarial Boundary | `TestCAPGovernor_NegativeBoundaryAndErrorRecovery` | Verified (Pass) |
| Architectural Compliance | Three-Fold Invariant & Spec Conformance | `pkg/community/cap_governor_test.go` | Verified (Pass) |

---

## 5. Consequences & Operational Guidelines

- **No Synthetic Polling:** Operators and agents must never invoke synthetic sleep timers or polling loops while waiting on CI or background builds.
- **Continuous Forward Pipelining:** While background jobs run, the agent must continuously shape upcoming priority plans, audit technical debt, or author architectural documentation.

---

## 6. Claude Code Scheduler-Owned CAP Loop (v0.10.0)

In `v0.10.0`, ZQK extends the CAP lifecycle governor for Claude Code with a **dual-path, kernel-governed architecture**: an onboard-wired gated `Stop` hook for active-turn continuation, paired with a ZQK scheduler-owned `cap_heartbeat` job for waking idle Claude Code seats. Both paths are governed by a single kernel-owned gate so that interactive Claude Code usage remains completely unintrusive while autonomous sessions stay continuously active and auditable.

### 6.1 Kernel-Owned CAP Gate (`zqk agent cap start|stop|status`)

Autonomous progression for Claude Code is explicitly controlled through the CLI lifecycle commands `zqk agent cap start`, `zqk agent cap stop`, and `zqk agent cap status`.

Gate state is persisted atomically in `.zqk/state/cap_gate.json` and kept synchronized with the legacy `.zqk/state/cap_loop_active` marker file:

| Field | Type | Description |
|:---|:---|:---|
| `enabled` | `bool` | Master switch indicating whether the CAP loop is armed (`true`) or disarmed (`false`). |
| `operator_engaged` | `bool` | Human-in-the-loop priority flag. When `true`, all autonomous continuation and wakeup paths yield immediately. |
| `started_by` | `string` | Identity of the operator or actor that armed the CAP gate. |
| `stopped_by` | `string` | Identity of the operator or actor that disarmed or yielded the CAP gate. |
| `vendor` | `string` | Target harness vendor identifier (e.g., `claude_code`). |
| `agent_id` | `string` | Kernel agent seat identifier bound to this CAP loop. |
| `session_id` | `string` | Claude Code session identifier used for targeted resumption when configured. |
| `dispatch_mode` | `string` | Heartbeat delivery mode (`agent_feed` safe default, or `headless` CLI dispatch). |
| `permission_mode` | `string` | Vendor-neutral permission mode for headless dispatch (defaults to `plan` in `claude_code`; refuses bypass tokens fail-closed). |
| `allowed_tools` | `[]string` | Optional vendor-neutral tool allowlist forwarded to headless dispatch (e.g., `--allowedTools Read,Edit`). |
| `updated_at` | `string` (RFC3339) | UTC timestamp of the most recent gate mutation. |

Running `zqk agent cap start` automatically seeds the `SCH-cap-heartbeat` (`*/5 * * * *`) scheduler job idempotently in kernel storage (preserving any operator-customized schedule expression and re-enabling it if previously disabled), and `zqk agent cap status` surfaces `heartbeat_job_id`, `heartbeat_job_enabled`, and `heartbeat_job_schedule` alongside the last heartbeat evidence.

**Human-in-the-Loop Priority (`operator_engaged`):**
When an operator intervenes or signals active interactive control (e.g., `zqk agent cap stop --operator-engaged`), the gate sets `operator_engaged=true`. Both the Claude Code `Stop` hook and the scheduler `cap_heartbeat` job evaluate `operator_engaged` before taking action and **yield immediately to the human operator**, even when an active priority plan exists in the Knowledge Kernel CAS.

### 6.2 Onboard-Wired Gated `Stop` Hook (`zqk system agent-onboard --vendors claude_code`)

Running `zqk system agent-onboard --vendors claude_code` configures `.claude/settings.json` with a `Stop` hook pinned to the project's local binary:

```text
${CLAUDE_PROJECT_DIR:-<absRoot>}/bin/zqk agent hook continuation --vendor claude_code --require-gate
```

- **Strictly Inert by Default:** Because `--require-gate` is passed, the hook requires `.zqk/state/cap_gate.json` to have `enabled=true` and `operator_engaged=false`. Until the operator explicitly runs `zqk agent cap start`, the hook returns `allow` with zero side effects—preventing any interference with normal interactive Claude Code sessions.
- **Active-Turn Zero-Idle Continuation:** Once armed, if Claude Code finishes a turn with plain output while work remains in the active priority plan, the hook evaluates continuation budgets and returns `continue` with the next `whats-next` directive.

---

## 7. Scheduler Heartbeat, Headless Permission Posture, Dispatch Budget & Anti-Host-Cron Policy

### 7.1 Scheduler-Owned Heartbeat (`cap_heartbeat` / `SCH-cap-heartbeat`)

To recover seats that have already entered an idle state (e.g., after an external interruption, CI wait, or session boundary), the ZQK scheduler owns a per-project-root timer job identified as `cap_heartbeat` (`SCH-cap-heartbeat`):

- **Automatic Seeding:** `zqk agent cap start` idempotently seeds `SCH-cap-heartbeat` (`*/5 * * * *`) in kernel storage when missing (without overwriting user schedule customizations) and re-enables it if disabled.
- **Scheduler Policy Compliance:** As a first-class ZQK scheduler job, `cap_heartbeat` strictly honors `zqk scheduler config jobs_paused`, configured UTC skip windows, and a per-root rolling hourly dispatch budget (`CAP_HEARTBEAT_MAX_DISPATCHES_PER_HOUR`, default `12`, persisted in `.zqk/state/cap_heartbeat_budget.json`).
- **Stronger Busy Detection:** Before dispatching a wake, `cap_heartbeat` checks `.zqk/agent-runtime/active_turn.lock`, `.zqk/state/operator_activity.json`, and `.zqk/state/continuation_budget.json` so any in-flight interactive turn or recent activity cleanly yields with `skipped_busy`.
- **Targeted Idle-Seat Wakeup:** On each tick, when the CAP gate is active (`enabled=true`), `operator_engaged=false`, the seat is idle, and hourly dispatch budget remains, `cap_heartbeat` resolves the next `whats-next` step and dispatches it through the `claude_code` vendor adapter:
  - **`agent_feed` (safe default):** Queues a wake event onto the kernel agent feed for delivery on the session's next turn or hook. **`agent_feed` mode does NOT wake an already-idle Claude Code session on its own**—it is designed for safe, non-spawning notification delivery.
  - **`headless` CLI resume (opt-in):** Actively wakes idle sessions via `claude -p --permission-mode <mode> [--allowedTools <csv>] --resume <session>` (when `session_id` is present) or `claude --continue -p --permission-mode <mode> [--allowedTools <csv>]`. When `--permission-mode` is unset, the adapter defaults to `plan` so headless invocations never stall ambiguously or run with unbounded permissions, and **refuses `bypassPermissions` / `--dangerously-skip-permissions` fail-closed**.
- **Auditable Kernel Evidence:** Every heartbeat evaluation records its attempt, `permission_posture`, and terminal outcome in `.zqk/state/cap_heartbeat_last.json`, surfaced directly in `zqk agent cap status`:
  - `dispatched` — Wakeup directive delivered to the idle Claude Code seat (with `permission_posture` recorded for headless dispatches).
  - `skipped_gate_off` — Gate is disabled (`enabled=false`).
  - `skipped_operator_engaged` — Human operator holds priority (`operator_engaged=true`).
  - `skipped_paused` — Scheduler is globally paused (`jobs_paused`).
  - `skipped_window` — Current UTC time is inside a configured skip window.
  - `skipped_busy` — Target Claude Code seat is currently active/busy (`active_turn.lock`, recent `operator_activity.json`, or recent `continuation_budget.json`).
  - `skipped_budget_exhausted` — Per-root hourly dispatch cap (`CAP_HEARTBEAT_MAX_DISPATCHES_PER_HOUR`) has been reached.
  - `error` — Adapter dispatch or kernel inspection encountered an error.

### 7.2 Dual-Path Operational Topology

```mermaid
flowchart TD
    subgraph Gate["Kernel-Owned CAP Gate (.zqk/state/cap_gate.json)"]
        GState["enabled, operator_engaged, started_by, stopped_by, vendor, agent_id, session_id, dispatch_mode, updated_at"]
    end

    subgraph ActivePath["Path 1: Active-Turn Gated Stop Hook"]
        A1["Claude Code Turn Ends"] --> A2[".claude/settings.json Stop Hook"]
        A2 --> A3["zqk agent hook continuation --vendor claude_code --require-gate"]
        A3 --> A4{"Gate enabled AND NOT operator_engaged?"}
        A4 -- "No (gate off or human engaged)" --> A5["Decision: allow (Strictly inert / yields to operator)"]
        A4 -- "Yes" --> A6["Inspect Active Plan & Continuation Budget"]
        A6 --> A7["Decision: continue (Resume Turn with whats-next)"]
    end

    subgraph IdlePath["Path 2: Idle-Session Scheduler Heartbeat (SCH-cap-heartbeat)"]
        B1["ZQK Scheduler Timer (cap_heartbeat)"] --> B2{"jobs_paused or Skip Window?"}
        B2 -- "Yes" --> E1["Evidence: skipped_paused"]
        B2 -- "No" --> B3{"Gate enabled?"}
        B3 -- "No" --> E2["Evidence: skipped_gate_off"]
        B3 -- "Yes" --> B4{"operator_engaged == true?"}
        B4 -- "Yes" --> E3["Evidence: skipped_operator_engaged"]
        B4 -- "No" --> B5{"Claude Code Seat Busy?"}
        B5 -- "Yes" --> E4["Evidence: skipped_busy"]
        B5 -- "No" --> B6["Dispatch whats-next via claude_code Adapter"]
        B6 -- "agent_feed or claude -p --resume / --continue" --> B7{"Dispatch Succeeded?"}
        B7 -- "Yes" --> E5["Evidence: dispatched"]
        B7 -- "No" --> E6["Evidence: error"]
    end

    GState -.-> A4
    GState -.-> B3
    E1 & E2 & E3 & E4 & E5 & E6 --> Status["Kernel Evidence (zqk agent cap status)"]
```

### 7.3 Anti-Host-Cron Policy

**Host-side crons are explicitly unsupported for running CAP loops.** This includes Claude Code session `CronCreate` timers, operating system `cron` / `crontab` entries, and `launchd` / `systemd` polling wrappers.

Host-side polling mechanisms are prohibited because they:
1. Place heartbeat scheduling and loop state outside the Knowledge Kernel.
2. Bypass `zqk scheduler config jobs_paused`, skip windows, and `operator_engaged` human-in-the-loop priority.
3. Break auditability by omitting structured kernel evidence from `zqk agent cap status`.

All autonomous Claude Code heartbeat and continuation behavior MUST run exclusively through the kernel-owned CAP gate, the onboard-wired gated `Stop` hook, and the ZQK scheduler-owned `cap_heartbeat` (`SCH-cap-heartbeat`) job.

---

## 8. Host-Driven Stage Progression & Status Telemetry (v0.10.2)

In host-driven deployments (such as Claude Code in `agent_feed` or `headless` mode), `zqk agent cap start` seeds `SCH-cap-heartbeat` without requiring `SCH-cap-orchestrator` or any LLM API keys (`ZQK_LLM_*` / `LLM_*`):

- **Zero-Key Stage-Gate Evaluation in `cap_heartbeat`:** On each armed heartbeat tick (when `enabled=true`, `operator_engaged=false`, `jobs_paused=false`, and outside skip windows), if `SCH-cap-orchestrator` is not enabled, `cap_heartbeat` evaluates the active CAP stage gate directly against local kernel CAS storage (`stageDeliveryComplete`). Because the host session performs the delivery work, stage evaluation is purely deterministic local inspection and requires no LLM credentials.
- **Fail-Closed Advancement & Journal Attribution:** `cap_heartbeat` tracks stage entry in `.zqk/state/cap_stage_pending.json`, honors quarantine and tamper detection (`cap_advance_journal.jsonl`), holds when delivery evidence is absent, and advances `.zqk/state/cap_cycle` when delivery criteria are satisfied—recording a journal entry in `.zqk/state/cap_advance_journal.jsonl` with `"source": "cap_heartbeat"`. Stage evaluation runs before `skipped_busy` / hourly wake-budget checks so active host sessions advance cleanly without waiting for idle gaps.
- **Optional `SCH-cap-orchestrator` Coexistence:** `SCH-cap-orchestrator` is optional for host-driven vendors. When `SCH-cap-orchestrator` is present and enabled, `cap_heartbeat` defers stage advancement to it so only one driver advances `cap_cycle`.
- **Stage Telemetry in `zqk agent cap status`:** Both human-readable text and structured JSON/YAML outputs report `stage` (from `.zqk/state/cap_cycle`), `stage_driver` (`cap_orchestrator`, `cap_heartbeat`, or `none`), `attempts` and `quarantined` (from `.zqk/state/cap_stage_pending.json` / `cap_quarantine.json`), and `last_advance` (latest entry from `.zqk/state/cap_advance_journal.jsonl`).

