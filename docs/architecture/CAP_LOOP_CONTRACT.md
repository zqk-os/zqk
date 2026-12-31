# CAP Loop Contract (`CAP_LOOP_CONTRACT`)

**Status:** Canonical Community Architecture Contract  
**Scope:** Continuous Autonomous Protocol (CAP) 8-stage execution loop, Technical Program Manager (TPM) process-admin altitude, 3-plan runway discipline, and zero-trust verification gates.

---

## 1. Purpose

The Continuous Autonomous Protocol (CAP) is the ordered cybernetic loop that drives autonomous delivery in a ZQK Knowledge Kernel without human micro-management. Every CAP lap executes against persisted kernel objects (`goal`, `milestone`, `priority_plan`, `requirement`, `criteria`, `test_case`, `backlog_item`, `agent_task`, `convergence_session`, `policy`) rather than transient chat prose.

This contract defines:
1. The **8 ordered CAP loop stages** and their mandatory entry/exit artifacts.
2. The **3-Plan Runway Discipline** (`POL-AGENT-THREE-PLAN-RUNWAY-001`, `POL-AGENT-TPM-GROOM-AHEAD-001`).
3. **TPM Process-Admin Altitude vs. Peer Execution Altitude** (`POL-AGENT-TPM-PROCESS-ADMIN-001`).
4. **Zero-Trust Verification Gates**, **Hourglass Notification Discipline** (`POL-AGENT-ORCH-HOURGLASS-001`), and **Plan-Scoped Branch / PR Hygiene** (`POL-CODE-BRANCH-001`, `POL-WORKFLOW-002`).

---

## 2. The 8 CAP Loop Stages

Stages execute in strict canonical order (`pkg/workflow/whatsnext.CapStages`). Selection **peeks** the current stage; advancing `cap_cycle` is explicit and **forbidden** without verifiable delivery evidence (no forged advances).

| # | Stage Label | Template ID | Entry Condition | Required Exit Artifacts / Delivery Evidence |
|---|---|---|---|---|
| 1 | `cap_stage_planning` (`planning`) | `PROMPT-CAP-STAGE-PLANNING` | New lap or runway depth < 3 plans | Orient via `zqk workflow whats-next --format json --agent-id <seat>`; convene the **Council of Personas Strategic Planning Meeting** before minting/prioritizing the 3-plan runway (or when runway depth <= 1); runway depth >= 3 plans (`POL-AGENT-THREE-PLAN-RUNWAY-001`) persisted via `zqk new plan`. |
| 2 | `cap_stage_design` (`design`) | `PROMPT-CAP-STAGE-DESIGN` | Active or upcoming plan has unshaped features | Architecture/spec docs authored under `docs/architecture/` (or `docs/specs/`), registered as kernel `decision` / `requirement` objects with Three-Fold Proof `criteria` (Static Floor, Operational Proof, Negative Boundary) and 1:1 `test_case` bindings. |
| 3 | `cap_stage_grooming` (`grooming`) | `PROMPT-CAP-STAGE-GROOMING` | Requirements exist without atomic shovel-ready BLIs | 2–5 atomic `backlog_item` objects per `priority_plan` (each satisfying 1–3 criteria), dependencies ordered, statuses promoted to `planned` (shovel-ready), draft-plane items triaged. Stop grooming no-ops when `planned=0` on a wrapping column (`POL-AGENT-TPM-GROOM-AHEAD-001`). |
| 4 | `cap_stage_orchestrating` (`orchestrating`) | `PROMPT-CAP-STAGE-ORCHESTRATING` | Lead `priority_plan` has shovel-ready `planned` BLIs | Lead plan `in_progress` on a plan-scoped branch (`POL-CODE-BRANCH-001`); peer craftsmen assigned/claimed atomically (`agent_task` / `backlog_item`); directed peer notifications carry hourglass ack tracking (`POL-AGENT-ORCH-HOURGLASS-001`). |
| 5 | `cap_stage_review` (`review`) | `PROMPT-CAP-STAGE-REVIEW` | Peer deliverables submitted or PR ready | Zero-trust verification executed (`go test -race`, `zqk-vet`, `zqk system check`, `zqk test run`); every claimed criterion backed by fresh passing command output; one cohesive PR per `priority_plan` (`POL-WORKFLOW-002`). |
| 6 | `cap_stage_metrics` (`metrics`) | `PROMPT-CAP-STAGE-METRICS` | Review/PR milestone transitioned | Delivery telemetry, test pass/flake rates, runway depth, and open `technical_debt` counts audited and recorded against the convergence session (`CVS`). |
| 7 | `cap_stage_self_improvement` (`self_improvement`) | `PROMPT-CAP-STAGE-SELF-IMPROVEMENT` | Recurring friction or technical debt clusters observed | Recurring failure modes objectified as `technical_debt` or codified into durable `policy` / `prompt_template` / `agent_skill` updates so regressions do not recur. |
| 8 | `cap_stage_sentinel` (`sentinel`) | `PROMPT-CAP-STAGE-SENTINEL` | End of lap health verification | Full kernel integrity sweep (`zqk system check`), stale daemon/lock hygiene, orphan draft-plane audit, and clean lap handoff back to `cap_stage_planning`. |

### Stage Advance Invariants
- **No Forged `cap_cycle`:** Agents must never hand-edit `.zqk/state/cap_cycle` or advance a stage without persisting the stage's required kernel artifacts or verification evidence.
- **No Empty Pings:** Every CAP wake carries an actionable `ATTN` cue grounded in `zqk workflow whats-next --format json --agent-id <seat>` and the active `PROMPT-CAP-STAGE-*` contract.
- **Fail-Closed Tamper Recovery:** If `cap_cycle` diverges from `cap_advance_journal.jsonl`, the orchestrator restores the last verified journaled stage before proceeding.

---

## 3. Council of Personas Strategic Planning Meeting (Stage 1)

Before minting or prioritizing the 3-plan runway in `cap_stage_planning` (and whenever unlocked runway depth drops to `<= 1`), the TPM convenes the **Council of Personas Strategic Planning Meeting** across five canonical perspectives:
- `PER-COMMUNITY-TPM`: runway depth, milestone sequencing, and program prioritization.
- `PER-COMMUNITY-SYSTEM-ARCHITECT`: architectural coherence, package boundaries, and technical debt clustering.
- `PER-COMMUNITY-SOFTWARE-ENGINEER`: implementation feasibility, delivery slicing, and developer ergonomics.
- `PER-COMMUNITY-QA-AUDITOR`: Three-Fold Proof testability, verification gates, and regression risk.
- `PER-DEFAULT-OPERATOR`: marketplace viability, user-adoption gaps, onboarding friction, and operator experience.

The Council evaluates current state, surfaces marketplace viability and user-adoption gaps, and aligns on target state before minting `priority_plan` objects.

### Operational Introspection
- **Inbox-Aware Orientation:** Always pass `--agent-id <seat>` when running `zqk workflow whats-next --format json --agent-id <seat>`; `--agent-id` is required to surface directed inbox wakes and pending steers.
- **Glossary Introspection (schema-grouped):** Resolve canonical kernel terminology with `zqk explain <TERM>` or alias `zqk glossary`. Bare list groups by vocabulary schema; filter with `--scheme VOC-KERNEL-ACRONYMS|ARCHITECTURE|CLI|PROCESS` (for example, `zqk explain CAP_LOOP_CONTRACT`, `zqk explain CEF`).

---

## 4. Three-Plan Runway Discipline

Governed by `POL-AGENT-THREE-PLAN-RUNWAY-001` and `POL-AGENT-TPM-GROOM-AHEAD-001`:

1. **Active Lead Column (`in_progress`):** Scope-locked once execution starts to guarantee crisp delivery and a single cohesive PR (`POL-WORKFLOW-002`).
2. **Next Column (Shovel-Ready `planned`):** Fully groomed with requirements, Three-Fold Proof criteria, linked test cases, and 2–5 atomic BLIs so craftsmen can transition immediately upon lead plan merge.
3. **Horizon Column (Shaped `planned`/`draft`):** Strategic intent, milestones, and architectural decisions staged ahead of grooming so the runway never drops to zero.

When runway depth drops to `<= 1` unlocked plans, the TPM must proactively synthesize and stage the next `priority_plan` before the lead plan completes.

---

## 5. TPM Process-Admin Altitude vs. Peer Execution Altitude

Governed by `POL-AGENT-TPM-PROCESS-ADMIN-001`:

| Dimension | TPM Seat (`PER-COMMUNITY-TPM` / `process_admin`) | Peer Execution Seat (`software_engineer`, `code_craftsman`, `qa_auditor`) |
|---|---|---|
| **Primary Mandate** | Strategy, 3-plan runway, grooming, kernel object administration, swarm orchestration | Implementation, TDD, code review, QA verification, PR delivery |
| **Kernel Object Writes** | **Authorized & Required** via `zqk` CLI (`zqk new`, `zqk object update`, `zqk object promote`, `zqk feed`) | Scoped to claimed BLI/ATK status transitions and verification artifacts |
| **Source Code Edits** | **Prohibited** — never directly edits application source files or claims peer implementation BLIs | **Authorized** for coding personas on plan-scoped branches/worktrees; prohibited for read-only QA/review personas |
| **Chat Issue Intake** | Objectify immediately into `technical_debt` or `backlog_item`, triage priority, delegate P0s to isolated peers | Execute assigned fix in isolated branch/worktree with regression tests |

TPM delegations operate in **Process-Admin Mode** (`work_class: process_admin`), **not** generic Read-Only Verification Mode. Read-only verification mode prohibits modifying kernel objects, which directly contradicts the TPM's core responsibility of minting and promoting planning objects via the `zqk` CLI.

---

## 6. Zero-Trust Verification Gates & Branch Hygiene

1. **Zero-Trust Completions:** A BLI, criterion, or CAP stage is never marked complete on self-assertion alone. Completion requires verifiable artifacts (passing test output, `zqk-vet` clean pass, `zqk system check` zero blockers, or merged PR reference).
2. **Hourglass Notification Discipline (`POL-AGENT-ORCH-HOURGLASS-001`):** Directed peer steers and wakes must register `await_peer_ack` so the orchestrator tracks responsiveness and detects stalled seats fail-closed.
3. **Plan-Scoped Branches & Single-PR Packaging (`POL-CODE-BRANCH-001`, `POL-WORKFLOW-002`):**
   - Never commit directly to `main`.
   - Cut a fresh branch from `origin/main` per `priority_plan` (or scoped feature/fix).
   - Package completed plan deliverables into one cohesive, reviewable PR per `priority_plan`.
   - Fast-forward local `main` from `origin/main` after merge before cutting the next branch.

---

## 7. Multi-Seat Continuity & Wake Delivery Invariants (GH-3025)

1. **Per-Seat Continuation Budget Isolation:** When `--agent-id <seat>` is supplied to `zqk agent hook continuation`, continuation budget state is persisted to `.zqk/state/continuation_budget_<seat>.json` (with `agent_id` and `vendor` metadata) rather than a single global `.zqk/state/continuation_budget.json`. Concurrent hosts (`cursor`, `claude_code`, `antigravity`, `grok_build`) cannot clobber one another's `max_continuations`, turn counter, or cooldown timestamp. Grok Build continue replies use `{"decision":"block","reason":...}` and, while the CAP gate is armed, may continue when `stop_hook_active` is true. The projected Grok Build seat budget is `--max-continuations 500`, matching the Cursor CAP hook, so the zqk seat budget does not stop at the host follow-up cap of 8. Claude Code still allows stop in that state. A new turn is required after the Grok Build host follow-up cap.
2. **Non-Fatal Bounded Cooldown on Armed Cursor Stop Hooks:** On `vendor=cursor` with `--require-gate` and an armed CAP gate (`enabled=true`, `operator_engaged=false`), hitting `--cooldown` sleeps the bounded remaining cooldown interval (capped at `30s`, context-cancellable) and continues instead of emitting `{}` and permanently terminating Cursor's `stop`-hook loop.
3. **Seat-Scoped Heartbeat Idleness (`CapHeartbeatHandler`):** `SCH-cap-heartbeat` evaluates `isSeatRecentlyActive` against the bound `binding.AgentID`'s own continuation budget file (ignoring foreign seats' global budget timestamps) so peer hook activity never masks an idle orchestrator seat with false `skipped_busy`.
4. **Fast Multi-Client MCP `initialize` Probes:** In multi-client TCP/TLS daemon mode (`zqk mcp daemon`), `handleInitialize` preserves the already-initialized tool/resource registry across repeat client connections instead of re-scanning CAS resources on every probe, and `DefaultFeedSteerMCPProbeTimeout` is sized at `3s` for cold-start resilience.

---

## 8. Related Kernel Policies & Templates

- **Policies:** `POL-AGENT-THREE-PLAN-RUNWAY-001`, `POL-AGENT-TPM-GROOM-AHEAD-001`, `POL-AGENT-TPM-PROCESS-ADMIN-001`, `POL-AGENT-ORCH-HOURGLASS-001`, `POL-CODE-BRANCH-001`, `POL-WORKFLOW-002`
- **Prompt Templates:** `PROMPT-CAP-STAGE-PREAMBLE`, `PROMPT-CAP-STAGE-PLANNING`, `PROMPT-CAP-STAGE-DESIGN`, `PROMPT-CAP-STAGE-GROOMING`, `PROMPT-CAP-STAGE-ORCHESTRATING`, `PROMPT-CAP-STAGE-REVIEW`, `PROMPT-CAP-STAGE-METRICS`, `PROMPT-CAP-STAGE-SELF-IMPROVEMENT`, `PROMPT-CAP-STAGE-SENTINEL`
- **CLI Introspection:** `zqk explain CAP_LOOP_CONTRACT`, `zqk explain COUNCIL_OF_PERSONAS`, `zqk explain STRATEGIC_PLANNING`, `zqk explain CAP`, `zqk workflow whats-next --format json --agent-id <seat>`
