# CLI Agent Subsystem Architectural & Operational Guide

## Overview

The ZQK Agent Subsystem (`cmd/zqk/agent`) provides the mission-critical multi-agent orchestration, contextual prompt synthesis, atomic work claiming, and distributed execution engine for the **Zen Quantum Kernel**.

Unlike ephemeral LLM wrappers or prompt-promiscuous chat harnesses that suffer from context loss, phantom work attribution, and unverified code changes, ZQK anchors all agent workflows in a persistent, content-addressed Knowledge Kernel. 

The subsystem coordinates autonomous and human-paired agents across four pillars:
1. **Context-Bound Prompt Generation**: AST-informed, token-budgeted prompt synthesis preventing context pollution.
2. **Atomic Work Claim Gates**: Single-claimant work leases with git worktree isolation and anti-collision locks.
3. **AST & Test-Driven Verification**: Automated done-gates requiring deterministic test proof and criteria latching before task completion.
4. **Multi-Agent Coordination Mesh**: Peer-to-peer agent feeds, heartbeat health monitoring, proof-of-life leases, and asynchronous mailbox messaging.

```bash
zqk agent [subcommand] [flags]
```

---

## Subsystem Command Taxonomy

The `zqk agent` command hierarchy spans orchestration, task lifecycle management, runtime introspection, and execution hooks:

| Command | Invocation | Operational Role & Lifecycle Behavior |
|---|---|---|
| `orchestrate` | `zqk agent orchestrate --plan-id <plan_id>` | High-level swarm orchestrator dispatching parallel subagent workers against a Priority Plan. |
| `claim` | `zqk agent claim <task_id> --for <backlog-id>` | Acquires an exclusive atomic lease on a backlog item or agent task, transitioning state to `in_progress`. Concurrent claims of one task admit exactly one winner; losers fail with `already claimed by`. |
| `prepare-context` | `zqk agent prepare-context --task <task_id>` | Synthesizes a lean, token-budgeted instruction envelope with relevant AST symbols, schema contracts, and DoD criteria. |
| `validate` | `zqk agent validate` | Validates codebase changes and optionally verifies cryptographic provenance stamps before completion. |
| `release` | `zqk agent release <task_id>` | Relinquishes an active `agent_task` execution claim gracefully so another worker can resume. |
| `status` | `zqk agent status` | Inspects agent seating topology, active leases, heartbeat liveness, and swarm throughput metrics. |
| `hook` | `zqk agent hook pre-subagent` | Intercepts subagent invocations to enforce context bounds, safety policies, and lease invariants. `list`, `show`, `add`, `remove`, `enable`, `disable` and `doctor` inspect and edit Claude Code, Cursor and Grok Build hook settings ([guide section 7](./ONE_SIGNAL_BOOT_AND_HOOK_PARITY.md)). |
| `recover` | `zqk agent recover <plan-id>` | Scans for orphaned leases, stale locks, or dead workers, reclaiming abandoned tasks for the swarm. |
| `seat-worker` | `zqk agent seat-worker --agent-id <seat_id>` | Launches a long-running seat worker loop that listens for claimed tasks, binds worktrees, and executes steps. |
| `evaluate-run` | `zqk agent evaluate-run` | Evaluates a completed prompt run for token efficiency, latency, and step compliance. |
| `synthesize-skill` | `zqk agent synthesize-skill` | Extracts reusable procedural skills from successful execution traces into executable runbooks. |
| `sync-loop` | `zqk agent sync-loop` | Reactive state synchronization loop maintaining convergence between git working trees and kernel state. |
| `scoreboard` | `zqk agent scoreboard` | Aggregates swarm velocity, task completion rates, and agent SLA compliance. |

## Additional Agent Subcommands

| Command | Description |
|---|---|
| `zqk agent cap` | Control the kernel-owned CAP autonomous loop gate. |
| `zqk agent claim-gate` | Fail-closed check that this seat holds a live occupiable claim. |
| `zqk agent execute` | Execute an `agent_task`. |
| `zqk agent feed` | Agent correspondence feed (`steer` / `status` onto `agent_feed` JSONL). |
| `zqk agent guiding-step` | Emit the kernel pong (guiding step) for an activity event. Persona-bound `interaction_policy_refs` are preferred when they match a catalog event class, and unmatched events fall back to catalog defaults so binding custom `agent_guidance` policies never silences default guidance. |
| `zqk agent install-seat-workers` | Install root-scoped LaunchAgent/systemd units for mesh seat-workers. |
| `zqk agent learn` | Interactive curriculum mode. |
| `zqk agent new` | Create a persona and `agent_skill` placeholder. Both stay `proposed` until real skill instructions are written and the objects are promoted. Roster export and `zqk system check` warn when a skill still has only the TODO scaffold. |
| `zqk agent next` | Push an `agent_task` to its next lifecycle state. |
| `zqk agent roster` | Manage and export the kernel persona roster for agent hosts. |
| `zqk agent swarm` / `swarm-init` | Multi-agent swarm observability and mesh swarm-init pipeline recipes. |
| `zqk agent usage` | Analyze LLM token consumption, cost, and error metrics. |

---

## Core Architecture & Execution Topology

```mermaid
flowchart TD
    subgraph Planning["1. Strategic & Plan Layer"]
        PP["Priority Plan (PRI)"]
        BLI["Backlog Items (BLI)"]
        PP --> BLI
    end

    subgraph Orchestrator["2. Swarm Orchestration (zqk agent orchestrate)"]
        Mesh["Coordination Mesh"]
        Scheduler["Token & Concurrency Scheduler"]
        Mesh --> Scheduler
    end

    subgraph Worker["3. Seat Worker Loop (zqk agent seat-worker)"]
        Claim["Atomic Claim Gate<br/>(zqk agent claim)"]
        Context["Context Builder<br/>(zqk agent prepare-context)"]
        Exec["Step Execution & TDD"]
        Verify["AST & Test Verification<br/>(zqk agent validate / next)"]
        
        Claim --> Context
        Context --> Exec
        Exec --> Verify
    end

    subgraph Storage["4. Knowledge Kernel CAS Storage"]
        CAS[".zqk/process/ Objects"]
        Feed["Agent Feed Mailbox"]
    end

    BLI --> Mesh
    Scheduler --> Claim
    Verify --> CAS
    Worker <--> Feed
```

---

## Autonomous Execution Sequence

The interaction between the swarm orchestrator, worker agents, and the Knowledge Kernel follows a strict fail-closed sequence:

```mermaid
sequenceDiagram
    autonumber
    actor Operator as Human / Coordinator
    participant Orchestrator as zqk agent orchestrate
    participant Worker as zqk agent seat-worker
    participant Kernel as Knowledge Kernel CAS
    participant Feed as Agent Feed Mesh

    Operator->>Orchestrator: zqk agent orchestrate --plan-id PRI-CORE-001
    Orchestrator->>Kernel: Query planned BLIs & personas
    Kernel-->>Orchestrator: Available BLIs & Criteria
    Orchestrator->>Feed: Announce task readiness & assign seats
    
    Worker->>Kernel: zqk agent claim BLI-CORE-001
    Kernel-->>Worker: Lease granted (claimed_by: worker-01)
    
    Worker->>Kernel: zqk agent prepare-context BLI-CORE-001
    Kernel-->>Worker: Token-budgeted prompt & AST references
    
    Worker->>Worker: Execute code changes & TDD unit tests
    
    Worker->>Kernel: zqk agent validate && zqk agent next --task ATK-CORE-001
    Note over Worker,Kernel: Runs test verification gates
    Kernel-->>Worker: Criteria latched & BLI completed
    
    Worker->>Feed: Emit status event (BLI completed)
    Orchestrator->>Operator: Plan progress updated
```

---

## Key Subsystems & Protocols

### 1. Atomic Work Claim Gates (`claim` & `claim_gate.go`)
- Prevents multi-agent edit collisions by enforcing single-claimant leases.
- Concurrent `zqk agent claim` calls on one released task admit exactly one winner. The other callers exit non-zero with `already claimed by`. The holder may reclaim the same task.
- When an agent claims work, `enforcePreClaimGates()` checks:
  - Is the backlog item already claimed by another live worker?
  - Does the active agent hold another uncompleted task in the same worktree?
  - Are prerequisite criteria and dependency contracts satisfied?
- Supports isolated git worktrees via `--worktree`, allowing concurrent agents to develop independently without dirty tree conflicts.

### 2. Context-Bound Prompt Generation (`prepare-context` & `prepared_context.go`)
- Assembles a lean, hyper-focused context bundle containing:
  - Exact acceptance criteria and schema contracts.
  - Trimmed AST symbol declarations relevant to the task (interfaces, types, function signatures).
  - Explicit test execution command recipes.
- Strict token budgeting prevents unbounded context inflation, keeping agent prompts under designated model limits.

### 3. Execution Verification & Done-Gates (`validate` & `next`)
- In ZQK, claiming completion requires verifiable evidence.
- Done-gates enforce the Three-Fold Proof:
  1. **Static Floor Invariant**: Code compiles and passes all static analysis rules (`zqk-vet`).
  2. **Operational Dynamic Proof**: All unit and integration tests execute cleanly with zero exit codes.
  3. **Negative Adversarial Boundary**: Boundary edge cases, error branches, and invalid inputs are tested and handled.
- Once verified via `zqk agent validate`, `zqk agent next` advances the task lifecycle state and `zqk agent release` frees the claim lease.

### 4. Orchestrated Task Validation Step (`orchestrate_validation.go`)
`zqk agent orchestrate` (including `--no-execute`) attaches a `Validation Phase` step with `verification_strategy: command_exit_code` to each technical task. The step command comes from the backlog item, in this order:

1. **Bound test cases:** `test_case` objects in the item's `test_case_refs`, its criteria's `test_case_refs`, or bound with `zqk test bind <TST-id> --bli <BLI-id>`. One counts only when `zqk test run` can execute it here: promoted off the draft plane, not archived or `scope: manual`, with linked criteria and a `path_or_id` that resolves in this repository. The command is `zqk test run <TST-id...>`, so any `path_or_id` runner (pytest, scripts, Go targets) works. Skipped test cases are listed with a reason, such as `TST-1 (missing test file for CRIT-1)`.
2. **Project setting:** `agent.validation_command` in `config/zqk.yaml` or `config/zqk-local.yaml`, for example `python3 -m pytest tests`. It is split on whitespace and run without a shell, so shell syntax (`&&`, `|`, `;`, quotes, `$`) fails orchestrate closed with `invalid agent.validation_command`; put pipelines in a script.
3. **Go module default:** `zqk agent validate`, only when the project root has a `go.mod`.

With none of these, orchestrate prints `No validation configured for '<title>' (<BLI-id>)` and adds no Validation Phase step, instead of a check that cannot pass in a non-Go repository (GH #3509). With `--format json` or `yaml` the notice is not printed; the result carries it as `validation_not_configured` entries (`id`, `title`, and `skipped_test_cases` when any were skipped). Tasks minted before this change keep their steps; fix them with `zqk object update <ATK> --file` and `zqk agent recover <plan-id>`.

### 5. Self-Healing & Stall Recovery (`recover.go`)
- Dead workers or abruptly terminated processes are detected via heartbeat timeouts.
- `zqk agent recover` performs automated triage:
  - Inspects active claims for expired proof-of-life leases.
  - Reverts stale `in_progress` tasks to `planned` so other agents can claim them.
  - Cleans up orphaned git worktrees and temporary storage locks.

---

## Usage Telemetry, CAP Gate, Roster & Claim-Gate Operators

Four additional operational subcommands support cost governance, autonomous loop control, host persona export, and fail-closed write gating:

- **`zqk agent usage`**: Queries the workspace LLM usage ledger (`.zqk/state/llm_usage.jsonl`) for token counts, USD spend, per-provider/model rollups, and plan burn-rate projections. Supports `--since`, `--provider`, `--model`, `--status`, `--task-id`, `--by-plan`, `--budget-warn`, `--max-cost-usd`, `--export-csv <path|->`, `--limit`, and `-f table|json|yaml`.
- **`zqk agent cap <start|stop|status|wait>`**: Controls the persistent kernel CAP gate (`.zqk/state/cap_gate.json`) to activate autonomous progression, yield cleanly to an engaged human operator (`stop --operator-engaged`), inspect gate posture, or block reactively until the next CAP heartbeat dispatch (`wait`).
- **`zqk agent roster export`**: Exports approved kernel personas into host-native subagent definitions (for example `.claude/agents/*.md` via `--vendor claude_code`). Every `Pack:` line it renders resolves: for each approved skill bound to an exported persona, a missing `.zqk/skills/<slug>/SKILL.md` pack is written with the same sealed materializer `zqk system agent-onboard` uses (existing packs are never overwritten; JSON field `skill_packs_written`). Bound skills that are not approved (for example still `originated` after `zqk object create agent_skill --promote`) get no pack and are listed under `unexported_skills` with the `zqk object promote <id> --to approved` command to run. If a pack cannot be written, its `Pack:` line is omitted and a warning points at `zqk system agent-onboard --apply`.
- **`zqk agent claim-gate`**: Fail-closed occupancy check enforcing that the calling seat holds a live `zqk agent claim` before mutating workspace state. Supports `--assignment`, `--auto-assign`, `--require-assignment`, `--by`, and `--wake`.

---

## Stream Observer Advisor & Struggle-to-Policy Loop

When opt-in stream observation is enabled (`system.stream_observer: false` by default), host hook telemetry is secret-scrubbed and appended to `.zqk/streams/observer/events.jsonl` (`0600` permissions, bounded retention). The read-only advisory persona `PER-SYSTEM-STREAM-INTERPRETER` (`zqk-stream-interpreter`, exported with read-only tools `Read, Grep, Glob, Bash`) analyzes newly appended events via `zqk observer interpret`:

- **Incremental Cursor & Cost Cap:** Tracks `last_seq` and byte offset in `.zqk/state/stream_interpreter_cursor.json` and scans at most `max_events_per_run` (`100` default) new events per pass—never re-scanning history.
- **Advisory Boundary in `zqk workflow whats-next`:** Active uncovered `StreamRecommendation` items (`bare_promote_loop`, `repeated_timeout_retry`, `lifecycle_guard_blind_retry`, `repeated_command_failure`) are written to `.zqk/state/stream_recommendations.json` (`0600`) and surfaced as `stream_advisories` in `zqk workflow whats-next`.
- **Policy Promotion & Workload Suppression:** Accepting (`--accept`) or promoting (`--promote`) recurring advisories records `promoted_policies` coverage so future interpreter scans suppress already-covered patterns and shrink advisor workload over time. See [CLI Observer Subsystem Guide](./CLI_OBSERVER_SUBSYSTEM_GUIDE.md) and [ADR: Non-Blocking Stream Observer, Interpreter Persona & Struggle-to-Policy Loop](../architecture/ADR_STREAM_OBSERVER_AND_INTERPRETER.md).

---

## Verification & Statement Coverage Invariant

To maintain microkernel stability, the `cmd/zqk/agent` package enforces a strict statement coverage floor:

$$\text{Statement Coverage} \ge 85.0\%$$

All CLI commands, option parsers, gate validators, error recovery branches, and coordination loops within `cmd/zqk/agent` are continuously verified by hermetic, deterministic unit test suites.

### Running Package Verification

```bash
ZQK_ALLOW_FOREGROUND_GO_TEST=1 go test -v -short -timeout 60s ./cmd/zqk/agent -run 'TestCycle137'
```

For full package coverage inspection:

```bash
ZQK_ALLOW_FOREGROUND_GO_TEST=1 go test -short -timeout 120s -cover ./cmd/zqk/agent
```

---

## Related Documentation

- **[Multi-Agent Swarm Orchestration & Mesh Collaboration](./AGENT_ORCHESTRATION_AND_SWARM_COLLABORATION_GUIDE.md)**: Agent seating, feeds, and coordination rubrics.
- **[CLI Agent Feed Subsystem Guide](./CLI_FEED_SUBSYSTEM_GUIDE.md)**: Heartbeats, proof-of-life leases, and agent messaging.
- **[Single-Command Execution Loop Guide (`zqk do`)](./SINGLE_COMMAND_EXECUTION_LOOP_GUIDE.md)**: 5-stage autonomous execution pipeline.
- **[Knowledge Kernel Object Model Guide](./KERNEL_OBJECT_USAGE_GUIDE.md)**: Canonical schema taxonomy and CAS storage rules.
