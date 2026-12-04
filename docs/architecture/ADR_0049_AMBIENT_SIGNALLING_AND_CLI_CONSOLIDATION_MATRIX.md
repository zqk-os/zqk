# ADR-0049: Ambient Signalling, Issue-Driven CAP Grooming, and CLI/MCP Surface Consolidation Matrix

- **Status:** Proposed (Active Execution Blueprint for `v0.10.2` / `v0.11.0`)
- **Date:** 2026-12-03
- **Related Issues:** `#1442`, `#1443`, `#1444`, `#1445`, `#1446`, `#1447`, `#1448`, `#1449`
- **Architectural Constraint:** All core signalling, grooming, and consolidation logic MUST remain 100% vendor-neutral (`hygiene/vendor_neutral_core`), with thin host adapters (`pkg/primaryorch/`, `pkg/agentonboard/`, `pkg/agentdelivery/`) providing vendor specializations.

---

## 1. Problem Statement & Empirical Baseline

An audit of the live `zqk` binary (`406c7852f`) reveals a sharp structural imbalance between **feature breadth** and **agentic discoverability**:

1. **CLI Surface Sprawl vs. MCP Starvation:**
   - **500 CLI command specs** across **67 top-level command groups** (`system`: 123, `scheduler`: 52, `agent`: 50, `daemon`: 15, `service`: 15, `job`: 10, `ambient`: 9, `convergence`: 9, `swarm`: 7).
   - **Only 11 MCP tools** (`zqk_system_status`, `zqk_report_blockers`, `zqk_object_list`, `zqk_object_get`, `zqk_report_vitality`, `zqk_report_pcs`, `zqk_object_count`, `zqk_system_check`, `zqk_observer_search`, `zqk_create_object_interactive`, `zqk_request_guidance`) — omitting `whats-next`, `grep`, `prepare-context`, `feed`, `test run`, `daemon`, and `sync`.
2. **Issue-Blind CAP Grooming:**
   - Open GitHub issues and external tracker items are NOT automatically surfaced in `zqk workflow whats-next` or the CAP `grooming` stage (`handlers_cap_stages.go`), causing community/agent bug reports to linger until manually polled.
3. **Underutilized High-Leverage Kernel Features:**
   - Agents repeatedly fall back to raw shell `grep`/`find`, manual `git worktree`, ad-hoc subagent prompts, and single-daemon restarts because ambient signals (`whats-next`, `prepare-context`, `PreToolUse` hooks) do not emit concise, context-triggered cues pointing to ZQK's native capabilities.
4. **Fragmented / Clumsy Redundant Commands:**
   - Multiple overlapping command trees exist for the same operator intent (5 daemon/service trees, 8 onboarding entrypoints, 6 sync commands, 7 autonomous-loop commands), creating ambiguity without adding power.

---

## 2. Underutilized High-Leverage ZQK Feature Matrix

The following kernel capabilities already exist (or are partially wired) and deliver major throughput, token-efficiency, or quality gains, but are currently ignored by agents due to missing ambient cues:

| Feature / Surface | Current Status & Root Cause of Neglect | Target Ambient Signal / Automatic Trigger | Expected Impact |
|---|---|---|---|
| **External Issue Intake (`zqk sync` + `pkg/community/repo_resolver`)** | Not queried during CAP `grooming` or `whats-next`; issues linger unless manually polled via `gh issue list`. | CAP `grooming` stage + `whats-next` emit `open_external_issues: N` (cached with 10m TTL) and auto-suggest `zqk intake` / `zqk new bli` / `zqk new technical_debt`. | Zero lingering issues; automatic triage into CAP runway. |
| **In-Process AST/Trigram Search (`zqk grep --ast`)** | Agents default to raw `grep`/`find`, dumping unbudgeted files into context. | Inject `zqk grep --ast -f compact --max-tokens 2000` into `prepare-context` base layer + `PreToolUse` hint when raw `grep` is invoked on `.go` files. | 60–80% reduction in search token burn. |
| **Unified Process Overseer (`zqk daemon run\|status\|restart`)** | `install`/`onboard`/`upgrade` start unsupervised daemons; `daemon status` shows running processes as `stopped` (`#1444`). | `onboard` & `upgrade` default to overseer; `whats-next` emits `stale_daemons: [ambient, scheduler]` whenever `bin/zqk` mtime > daemon start time. | Eliminates stale-binary drift after releases. |
| **Context Preparation & Breadth Profiles (`zqk agent prepare-context`)** | Bypassed by built-in host subagent types (`general-purpose`, `Explore`, `Plan`); lacks coding-standards base layer (`#1449`). | `pre-subagent` hook enriches or gates ALL subagent spawns with `--scope narrow\|standard\|broad`, compact coding/arch base layer, and context fingerprint. | Consistent quality across 100% of swarm workers. |
| **Adaptive Model Routing (`pkg/router` + `SubagentInvocation.Model`)** | Exists in `pkg/router` (`Fast/Standard/Heavy/Local`), but never reaches host subagent manifests or `prepare-context` (`#1446`). | `prepare-context` emits `recommended_tier` (`fast\|standard\|heavy\|local`); thin host adapters map tier → host model (e.g. `haiku\|sonnet\|opus\|inherit` or Ollama). | Major cost/latency reduction on routine tasks. |
| **Test Discovery & Verification (`zqk test discover\|run\|identify-parallel`)** | Agents run raw `go test ./...` sequentially, hitting timeouts and missing `test_case` linkage. | `prepare-context` and `whats-next` emit `zqk test run <TST-ID>` and `zqk test identify-parallel` for active BLI criteria. | Faster, traceable VDS verification. |
| **Declarative Graph Queries (`zqk query` / ZPARQL & `zqk state`)** | Unused by agents; agents loop over `zqk object list` + `grep`. | Expose `zqk_query` in MCP and emit ZPARQL one-liners in `whats-next` for dependency/blocker inspection. | Single-call graph traversal vs. N+1 CLI calls. |
| **CAP Stage Driver (`SCH-cap-heartbeat` / `SCH-cap-orchestrator`)** | `cap_cycle` stays pinned at `grooming` in `agent_feed` mode; `cap status` hides stage state (`#1442`). | `cap_heartbeat` evaluates stage gates in host-driven mode; `whats-next` & `cap status` surface `stage`, `driver`, `last_advance`. | Self-advancing staged CAP loop without LLM keys. |
| **Native Plan-Branch & Worktree DAG (`zqk agent orchestrate`)** | No parallel batch DAG or `plan branch` primitive; Claude Code worktrees unrecognised (`#1447`). | `orchestrate` emits a conflict-partitioned parallel batch DAG (worktree + tier per task); `whats-next` surfaces ready parallel batches. | Safe concurrent multi-agent execution. |
| **Verification Done-Gates (`zqk workflow vds` & `zqk system truth-sentinel`)** | Run only manually; `manual_check` criteria can reach `validated` with empty `evidence` (`#1448`). | Enforce evidence at validation layer; surface VDS checklist automatically on BLI `testing -> complete` transitions. | Prevents unverified "done" claims. |

---

## 3. Clumsy, Redundant & Inadequate Command Audit (Consolidation Matrix)

To balance a **lean, intuitive CLI/MCP** with robust capabilities, overlapping command trees MUST be consolidated into crisp, unambiguous verbs (retaining hidden deprecation aliases for one minor release before removal):

| Fragmented Current Surface | Why It Is Clumsy / Confusing | Proposed Consolidated Surface | Surface Reduction |
|---|---|---|---|
| `daemon` (15), `service` (15), `ambient` (9), `scheduler` (52), `system start/stop/restart/shutdown` | 5 separate lifecycle trees; operators/agents don't know which controls which process; `daemon status` misses unsupervised processes (`#1444`). | **`zqk daemon <start\|stop\|restart\|status\|logs> [target]`** as the single lifecycle entrypoint; `scheduler` retains only job CRUD (`list/run/pause/resume`); demote `service` & `system start/stop/restart`. | ~35 commands consolidated into 1 predictable verb group. |
| `init`, `onboard`, `quickstart`, `prime`, `test-drive`, `demo`, `system start-here`, `system agent-onboard` | 8 overlapping getting-started commands with inconsistent flags and behavior. | **`zqk init`** (project creation), **`zqk onboard [--vendor ...]`** (host + spec + hook + overseer setup), **`zqk demo`** (interactive showcase). Fold `prime`/`quickstart`/`start-here`/`system agent-onboard` as thin aliases. | 8 → 3 canonical commands. |
| `sync`, `system sync`, `system sync-specs`, `system sync-git-hooks`, `system sync-cas-index`, `system update-specs` | 6 separate sync commands; operators forget which ones to run after upgrading (`#1431`, `#1421`). | **`zqk sync [all\|specs\|hooks\|issues\|index] [--dry-run]`** — single idempotent upgrade & tracker synchronization command. | 6 → 1 unified command with clear targets. |
| `autopilot`, `do`, `run`, `workflow`, `agent orchestrate`, `swarm`, `convergence` | 7 overlapping autonomous-execution verbs; agents and humans cannot tell when to use `do` vs `autopilot` vs `swarm` vs `agent orchestrate`. | **`zqk do <task\|BLI\|PRI>`** (turnkey execution), **`zqk agent orchestrate <PRI>`** (TPM batch DAG), **`zqk workflow whats-next\|vds`** (orientation & gates). Demote redundant wrappers to aliases. | 7 → 3 clearly scoped verbs. |
| `system` (123 subcommands!) | Dumping ground for unrelated admin, report, repair, validate, and debug commands (`system check` buried among 122 peers). | Keep **`zqk system <check\|align\|status\|doctor\|repair>`** as top-tier everyday ops; move internal/admin/one-off migration subcommands under **`zqk internal`** (hidden from default `--help`). | 123 → ~12 visible everyday `system` commands. |
| `object update --file x.yaml` requiring redundant `<ID>` (`#1448`) | Fails with `object ID is required` even when `id:` is inside the YAML file. | Auto-extract `id` from `--file` when positional `<ID>` is omitted; error clearly only if both are missing. | Eliminates recurring CLI friction. |
| **MCP Tool Surface (only 11 tools)** | Agents over-rely on brittle shell-outs because core read/plan/search ops aren't exposed over MCP. | Expand to a **lean, high-signal 18-tool MCP core**: add `zqk_whats_next`, `zqk_grep`, `zqk_prepare_context`, `zqk_feed_read`, `zqk_feed_wake`, `zqk_test_run`, `zqk_query`. | Eliminates ~70% of ad-hoc shell-outs in MCP hosts. |

---

## 4. Issue-Driven CAP Grooming Protocol

To ensure community and agent-filed issues NEVER linger outside the CAP loop:

1. **Ambient Issue Sensor (Vendor-Neutral):**
   - A lightweight cached sensor (`.zqk/state/ambient/issues-latest.json`, 10-minute TTL) populated by a seeded `SCH-issue-sync` job (or on-demand `zqk sync issues`) records open external issue counts, labels (`bug`/`security`/`enhancement`), and IDs.
2. **Grooming Stage Gate Integration:**
   - `zqk workflow whats-next` surfaces `open_issues: N (bugs: B, security: S)` in the `Kernel steward (ambience)` block whenever `N > 0`.
   - When `priority_plan == nil` and `open_issues > 0`, the CAP `grooming` directive explicitly instructs the TPM to triage open issues (`bug`/`security` → P0/P1 BLIs or `technical_debt`; `enhancement` → next `priority_plan`) BEFORE declaring runway starvation or idling.
3. **Stale-Daemon & Stale-Spec Ambient Cues:**
   - `whats-next` checks (a) `bin/zqk` mtime vs. running overseer/daemon start time (`daemon_restart_needed: true`) and (b) `.zqk/specs` freshness (`sync_specs_needed: true`), so agents automatically cycle daemons and sync specs on upgrade without human prompting.

---

## 5. Phased Execution Roadmap

1. **Wave 1 — `v0.10.2` (In Flight Now — Bugs):**
   - `#1442` (CAP stage progression + `cap status` stage telemetry).
   - `#1443` (Gated Stop hook `allow` on empty runway + `whats-next` null-plan cues & stale health cache TTL).
   - `#1448` (`SCH-improvement-report` fix + `ZQK_BIN` pinning + `manual_check` evidence gate + `object update --file` ID extraction).
2. **Wave 2 — `v0.11.0` (Ambient Signalling, Overseer & Swarm Interop):**
   - Issue-driven CAP grooming sensor (`open_issues` + `stale_daemons` ambient cues in `whats-next`).
   - `#1444` (Overseer-by-default & automatic binary-upgrade daemon recycling).
   - `#1445` (Community CAP/TPM process contract & prompt templates).
   - `#1446` (Vendor-neutral model routing tiers → thin host adapters).
   - `#1447` (Plan-branch primitive + parallel batch DAG + worktree bridging).
   - `#1449` (Universal `prepare-context` enforcement + coding-standards base layer + breadth profiles).
3. **Wave 3 — `v0.12.0` (CLI/MCP Surface Consolidation):**
   - Implement `zqk sync [all|specs|hooks|issues|index]` and `zqk daemon` unification with deprecation aliases.
   - Move ~100 internal `system` subcommands under hidden `zqk internal`.
   - Expand MCP to the lean 18-tool core.
