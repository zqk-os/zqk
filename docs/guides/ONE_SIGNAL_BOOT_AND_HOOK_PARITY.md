# One-Signal Operator Boot & Three-Host Hook Parity Guide

> **Release:** v0.14.0 (priority plan / requirement anchors: `PRI-001` / `REQ-001`)  
> **Audience:** Human Operators, TPM Orchestrators (`PER-COMMUNITY-TPM`), and Autonomous Subagent Craftsmen  
> **Primary Surface:** `zqk go`, `zqk agent boot`, `zqk agent prepare-context`, `zqk system agent-onboard`, MCP `prompts/list` & `prompts/get`

---

## Overview

The **One-Signal Operator Boot** workflow combines live Knowledge Kernel graph hydration (`workflow whats-next`, open `backlog_item` discovery, and `feed pending` correspondence), `agent prepare-context` composition, canonical CAS `prompt_template` objects, and three-host `PreToolUse` hook parity so an operator can issue a single low-ceremony signal (`zqk go`) that boots a TPM orchestrator with optimal model-tier routing and fans out isolated worker subagents without losing context or burning tokens.

---

## 1. Quickstart ("go, do the things")

`zqk go` is the top-level zero-flag alias for `zqk agent boot`. In a single call it:

1. Resolves `PROMPT-BOOT-TPM-ORCHESTRATOR` (and `PROMPT-FANOUT-SUBAGENT-WORKER` for worker dispatch) from CAS, falling back gracefully with an explicit warning if CAS is unseeded.
2. Hydrates live kernel state via `zqk workflow whats-next`, lists non-terminal `backlog_item` objects for the active `priority_plan` (up to 10 fan-out workers), and loads pending inbox/outbox correspondence via `zqk feed pending`.
3. Composes prepared orchestration context (`agent prepare-context`) bound to `PER-COMMUNITY-TPM` (default) with host-aware model routing.
4. Emits a structured `SubagentFanOutManifest` (`schema: zqk_agent_boot_v1`) with `pre_subagent_hook_required: true` and `bypass_prohibited: true`.

### Core Invocations

```bash
# Zero-flag one-signal TPM boot (table/default summary)
zqk go

# Ready-to-paste composite TPM boot directive for any agent host
zqk go --format agent-prompt

# Structured JSON manifest including feed pending inbox/outbox for a specific seat
zqk go --agent-id claude-code --format json

# Explicit prompt_template override (fails closed if missing, wrong kind, or empty prompt_body)
zqk agent boot --template PROMPT-BOOT-TPM-ORCHESTRATOR --format yaml
```

### Key Flags (`zqk go` / `zqk agent boot`)

| Flag | Default | Purpose |
| :--- | :--- | :--- |
| `--template` | `PROMPT-BOOT-TPM-ORCHESTRATOR` | Override `prompt_template` ID. When explicitly supplied, resolution **fails closed** if missing or invalid. |
| `--persona-ref` | `PER-COMMUNITY-TPM` | Persona ID (`PER-*`) bound into the boot directive and `prepare-context`. |
| `--agent-id` | `$ZQK_AGENT_ID` | Swarm seat or agent ID used to query `feed pending` inbox/outbox counts. |
| `--plan-id` | Active lead plan | Override the `priority_plan` resolved from `workflow whats-next`. |
| `--host` | Auto-detected | Target agent host (`claude_code`, `antigravity`, `generic`). |
| `--scope` | `standard` | Context breadth profile (`narrow`, `standard`, `broad`). |
| `--tier` | `heavy` (TPM default) | Optional routing tier override (`fast`, `standard`, `heavy`, `local`, `inherit`). |
| `--model` | Host alias for tier | Optional explicit model alias or identifier override. |
| `--limit` | `20` | Maximum pending inbox/outbox items included in the feed summary. |

---

## 2. Canonical Prompt Templates & MCP Prompts

Two canonical `prompt_template` objects anchor the hierarchical boot-and-fan-out contract:

| Template ID | Canonical Seed File | Role & Contract |
| :--- | :--- | :--- |
| `PROMPT-BOOT-TPM-ORCHESTRATOR` | `scripts/default_prompt_templates/prompt_boot_tpm_orchestrator.yaml` | Boots the TPM at process-admin altitude (`POL-AGENT-TPM-PROCESS-ADMIN-001`), mandates `whats-next` self-discovery, enforces `pre-subagent` non-bypass, and sets token/tier discipline. |
| `PROMPT-FANOUT-SUBAGENT-WORKER` | `scripts/default_prompt_templates/prompt_fanout_subagent_worker.yaml` | Governs isolated worker subagents: strict worktree/branch isolation (`POL-CODE-BRANCH-001`), `pre-subagent` non-bypass on nested spawns, `zqk grep --max-tokens 2000`, TDD (`go test -race`), and `zqk-vet ./...`. |

### CAS Precedence & Fail-Closed Resolution

- **CAS Always Wins Over Seeds:** When listing or resolving templates, active `prompt_template` objects stored in CAS overlay the canonical seed files in `scripts/default_prompt_templates/`. Objects with inactive statuses (`archived`, `deprecated`, `retired`) are excluded from MCP discovery.
- **Unseeded Fallback vs. Explicit Fail-Closed:**
  - `zqk go` / `zqk agent boot` without `--template` falls back to built-in contracts with an explicit warning recommending `zqk system upgrade` to seed CAS.
  - `zqk agent boot --template <PROMPT-*>`, `zqk agent prepare-context --template <PROMPT-*>`, and `zqk agent hook pre-subagent --template <PROMPT-*>` **fail closed** (`LoadActivePromptTemplate`) if the ID is malformed, missing from CAS, not `kind: prompt_template`, not `status: active`, or has an empty `prompt_body`.

### One-Click MCP Prompts (`prompts/list` & `prompts/get`)

The ZQK MCP server (`pkg/mcp/prompt_templates.go`) automatically exposes `PROMPT-BOOT-TPM-ORCHESTRATOR`, `PROMPT-FANOUT-SUBAGENT-WORKER`, and any custom active CAS `prompt_template` objects over MCP:

- **`prompts/list`** returns all active CAS templates merged over canonical seeds (sorted by ID).
- **`prompts/get`** resolves the template body (CAS first, then canonical seed fallback) and supports `{{.key}}` and `{{key}}` argument substitution.

This makes canonical boot and fan-out templates invocable in one click across **Antigravity**, **Cursor**, and **Claude Code** MCP clients without copy-pasting prompt text.

---

## 3. Three-Host `PreToolUse` Hook Parity (Never Bypass `pre-subagent`)

All three supported agent hosts wire `PreToolUse` interception so subagent launches, file edits, and shell commands pass through the same Knowledge Kernel guardrails. `zqk system agent-onboard` merges these JSON hook configs non-destructively while preserving user-defined entries.

### Host Hook Matrix

| Capability | Antigravity | Claude Code | Cursor | Grok Build |
| :--- | :--- | :--- | :--- | :--- |
| **Config File** | `.agents/hooks.json` (and `.agent/hooks.json` when `.agent/` exists) | `.claude/settings.json` | `.cursor/hooks.json` (`version: 1`) | `.grok/hooks/cap-stop.json` |
| **Provisioning Command** | `zqk system agent-onboard` | `zqk system agent-onboard --vendors claude_code` | `zqk system agent-onboard --vendors cursor` | `zqk system agent-onboard --vendors grok_build` |
| **Binary Resolution** | `./bin/zqk`, `../bin/zqk`, `~/.gemini/antigravity-cli/bin/zqk`, or `PATH` | `${CLAUDE_PROJECT_DIR:-<absRoot>}/bin/zqk` + git worktree `--git-common-dir` fallback | `${CURSOR_PROJECT_DIR:-<absRoot>}/bin/zqk` + git worktree `--git-common-dir` fallback | `${GROK_WORKSPACE_ROOT:-${CLAUDE_PROJECT_DIR:-<absRoot>}}/bin/zqk` + git worktree `--git-common-dir` fallback |
| **`pre-subagent` (`PreToolUse`)** | Matcher: `invoke_subagent`<br>`agent hook pre-subagent --vendor antigravity` (45s) | Matcher: `Agent`<br>`agent hook pre-subagent --vendor claude_code` (30s)<br>`SubagentStart` (no matcher): same command (30s, fail-open) | Matcher: `Task\|Subagent\|Agent`<br>`agent hook pre-subagent --vendor cursor` (30s) | — |
| **`pre-edit` (`PreToolUse`)** | — (kernel CLI-only CAS mandate) | Matcher: `Edit\|Write\|MultiEdit\|NotebookEdit`<br>`agent hook pre-edit --vendor claude_code` (**fail-closed exit 2**, 10s) | Matcher: `Write\|Edit\|MultiEdit\|StrReplace\|NotebookEdit`<br>`agent hook pre-edit --vendor cursor` (**fail-closed exit 2**, 10s) | — |
| **`pre-command` (`PreToolUse`)** | — | Matcher: `Bash`<br>`agent hook pre-command --vendor claude_code` (10s) | Matcher: `Shell\|Bash`<br>`agent hook pre-command --vendor cursor` (10s) | — |
| **`SessionStart` / `Stop`** | `Stop`: `agent hook stop --vendor antigravity` (15s) | `SessionStart`: `session-start` (10s)<br>`Stop`: `continuation --require-gate` (15s, inert until `zqk agent cap start`) | — | `Stop`: `continuation --vendor grok_build --require-gate --agent-id <seat> --max-continuations 500` (45s). Continue replies use `{"decision":"block","reason":...}`. A new turn is required after the host follow-up cap. |

## What Each Hook Preserves

- **`pre-subagent` (NEVER Bypass):**
  - Intercepts every subagent invocation, extracts any referenced kernel object ID (`ATK-*`, `BLI-*`, `PRI-*`, `REQ-*`, `TD-*`/`TDE-*`, `TST-*`, `GOAL-*`, `EPC-*`, `MS-*`, `CRIT-*`), and hydrates lean orchestration context via `prepare-context` (supporting `--template`, `--max-tokens`, and `--explain`).
  - Injects the composed context in each host's native response envelope (`overwrite` for Antigravity, `additional_context` / `updated_input` for Cursor).
  - Claude Code uses `SubagentStart` `additionalContext` and `PreToolUse` `updatedInput` (section 4).
  - Appends a `SubagentAttributionRecord` (`pkg/swarm/usage_ingest.go`) capturing vendor, session/conversation ID, `context_hash`, persona, kernel object ID, and subagent type so token usage and cost telemetry attribute accurately to the originating kernel work item.
  - **Non-Bypass Invariant:** `bypass_prohibited: true`. Never disable, strip, or pass bypass flags (`--no-pre-subagent`, `BYPASS_PRE_SUBAGENT`, `skip_pre_subagent`) to suppress `pre-subagent`.
- **`pre-edit` (Fail-Closed Guard):** Exits with code `2` if the project binary is missing/unexecutable or if an edit violates protected kernel paths (such as hand-editing `.zqk/process` YAML) or worktree boundaries.
- **`pre-command` (Search & Command Guard):** Inspects shell commands and enforces token-budgeted search discipline (e.g., rewriting unbudgeted searches to `zqk grep --max-tokens <N>`).
- **`stop` / `continuation` (CAP Anti-Idle Preservation):** Prevents autonomous TPM loops from stalling at summary milestones (`agent hook stop` on Antigravity; gated `agent hook continuation --require-gate` on Claude Code, which stays inert until `zqk agent cap start` is active). Grok Build uses a native project Stop hook that emits a block decision and, while the CAP gate is armed, may continue across `stop_hook_active` within the seat continuation budget. Claude Code still allows stop when `stop_hook_active` is true. A new turn is required after the Grok Build host follow-up cap.

---

## 4. Claude Code Subagent Context Delivery (#3502)

Claude Code adds `PreToolUse` `additionalContext` to the session that called the tool, which is the parent, not the subagent. The Claude Code `pre-subagent` hook therefore delivers context on the two channels that reach the subagent:

| Event | Payload | What the subagent receives |
| :--- | :--- | :--- |
| `SubagentStart` (no matcher) | `agent_id`, `agent_type`; no prompt | Standing context as `hookSpecificOutput.additionalContext`, added to the subagent's own conversation before its first prompt: project intent (active vision and mission), context precedence, base standards for the work class, policies, and skills. Task steps are left out because the brief is not visible. Clipped below Claude Code's 10,000-character cap. |
| `PreToolUse` (`Agent`) | full `tool_input` | Only when the prompt names a kernel task (or a per-call template), or for every launch with `--updated-input`: kernel context prepended to `tool_input.prompt` through `hookSpecificOutput.updatedInput`, with every other field carried over. |

- `permissionDecision` is never set, so launches keep the operator's normal permission flow and are never auto-approved.
- Ad-hoc launches keep `tool_input` byte-identical unless the handler passes `--updated-input` (#3571), the opt-in for setups without a `SubagentStart` hook.
- In auto mode Claude Code may deny a rewritten call once and re-send it. The re-sent prompt already carries the exact context, so the hook emits nothing the second time.
- Read-only utility subagents (`claude-code-guide`, `web-fetch`, `statusline-setup`) receive nothing.
- With `--template` or `--max-tokens`, composition failures deny the `PreToolUse` launch and make `SubagentStart` exit non-zero.
- Preview the standing context: `echo '{"hook_event_name":"SubagentStart","agent_type":"Explore"}' | zqk agent hook pre-subagent --vendor claude_code`.

---

## 5. Model & Token Efficiency Routing

`zqk go` / `zqk agent boot` emits an explicit three-tier model routing policy (`ModelRoutingPolicy`) and classifies each open BLI into the lowest sufficient tier.

### Tier Routing Policy

| Policy Lane | Tier | Role Scope | Default Persona | Recommended Tooling |
| :--- | :--- | :--- | :--- | :--- |
| `tpm_arch` | `heavy` | TPM orchestration, architecture, security, and cross-cutting design | Project architect persona (`PER-COMMUNITY-SYSTEM-ARCHITECT` in a fresh `zqk init`) | `zqk go`, `zqk agent prepare-context` |
| `implementation` | `standard` | Implementation craftsmen, TDD coding, and CLI/package feature delivery | Project engineer persona (`PER-COMMUNITY-SOFTWARE-ENGINEER`) | `zqk agent prepare-context <BLI-ID> --tier standard` |
| `search_triage` | `fast` | Codebase search, read-only scouts, QA verification, and issue triage | Project QA persona (`PER-COMMUNITY-QA-AUDITOR`) | `zqk grep --ast -f compact --max-tokens 2000` |

**BLI Worker Classification Precedence:** explicit BLI `model_tier` → explicit BLI `complexity` → persona/text heuristic (`router.ResolveTier`). Each worker entry in `fan_out_manifest.workers` includes its resolved `recommended_model` (mapped per host), ready-to-run `prepare_context_cmd`, `prompt_template_ref` (`PROMPT-FANOUT-SUBAGENT-WORKER`), and `pre_subagent_hook`.

### `--max-tokens` Fail-Closed Context Guard

Both `zqk agent prepare-context` and `zqk agent hook pre-subagent` accept `--max-tokens <N>`. Whenever `--max-tokens > 0`, `StrictTokenBudget` is enabled and context composition **fails closed** if the assembled prompt exceeds the token ceiling:

```bash
# Fail-closed context composition capped at 4000 tokens
zqk agent prepare-context BLI-123 --template PROMPT-FANOUT-SUBAGENT-WORKER --tier standard --max-tokens 4000

# Token-budgeted structural code search for fast-tier scouts and craftsmen
zqk grep --ast -f compact --max-tokens 2000 "AssembleBootDirective"
```

### Continuous Hygiene Verification (`EVAL-PROMPT-BOOT-HYGIENE-V1`)

Run the deterministic prompt-boot hygiene evaluation template to verify that canonical templates and hook configurations remain compliant:

```bash
zqk eval run --template .zqk/eval/templates/prompt-boot-hygiene.yaml
```

`EVAL-PROMPT-BOOT-HYGIENE-V1` deterministically checks:
- Canonical schema IDs (`PROMPT-BOOT-TPM-ORCHESTRATOR`, `PROMPT-FANOUT-SUBAGENT-WORKER`).
- Mandatory presence of `agent hook pre-subagent`, `--max-tokens`, and `tier` routing guidance.
- Strict absence of pre-subagent bypass tokens (`--no-pre-subagent`, `BYPASS_PRE_SUBAGENT`, `skip_pre_subagent`).
- Concise prompt budgets (<=500 words per canonical template, <=200 lines / <=1200 words fast-path ceiling) scored across `HCODE`, `EFFPERF`, and `DOCSIG`.

---

## 6. Fan-Out Personas, Persona Refs, and the Boot Idle Window (#3575)

**Project-derived personas:** boot reads the project's non-archived personas and picks one per lane, so every `--persona-ref` in the manifest exists in the project. A lane uses its standard community persona when present, else the first persona (by ID) whose role or ID matches the lane (`architect`; `software_engineer`, `craftsman`, `developer`; `qa`, `audit`, `scout`, `triage`). A lane with no match borrows the implementation persona. If a BLI names a persona the project lacks, boot routes the worker to the lane persona and adds a warning. If no persona fits at all, boot warns and the worker's `prepare_context_cmd` omits `--persona-ref`.

**Persona refs fail closed:** `zqk agent prepare-context --persona-ref` and an explicit `zqk agent boot --persona-ref` exit non-zero with a persona-not-found error when the `PER-*` ID does not exist or is not a persona.

**Boot idle window:** `zqk agent boot`, its alias `zqk go`, and `zqk agent prepare-context` have built-in command-timeout rules with a longer idle window (5 minutes for boot, 2 minutes for prepare-context) than the 10-second default. The child idle watchdog therefore no longer cancels skill-seal verification during a quiet boot. If verification is still cancelled, the error names the cancellation cause (`skill seal verification interrupted`) instead of reporting a seal mismatch. A rule in `config/command_timeouts.yaml` overrides the built-in rule.

---

## 7. Inspect & Edit Agent-Host Hook Settings (#3571)

`zqk agent hook` (alias `hooks`) also manages the hook settings of Claude Code, Cursor and Grok Build. Git hooks stay under `zqk sync hooks`.

| Command | What it does |
| :--- | :--- |
| `agent hook list [--vendor V]` | Named zqk handlers each host can install, with event and matcher, plus the events each host fires. |
| `agent hook show [--vendor V] [--scope S]` | Every handler the hosts load, per file and scope, with catalogue name, timeout and state. Env blocks show key names only; literal values in commands are redacted. |
| `agent hook add <name> --vendor V --scope S` | Installs one catalogue handler; `--event`, `--matcher` and `--command` add a custom one. |
| `agent hook remove\|disable\|enable ...` | Same targeting. A name matches every handler running that zqk hook on its event; a custom target matches event, matcher and exact command. |
| `agent hook doctor [--vendor V]` | Reports problems and exits 1 when it finds any. |

| Host | `user` | `project` | `local` |
| :--- | :--- | :--- | :--- |
| `claude_code` | `~/.claude/settings.json` | `.claude/settings.json` | `.claude/settings.local.json` |
| `cursor` | `~/.cursor/hooks.json` | `.cursor/hooks.json` | — |
| `grok_build` | `~/.grok/hooks/*.json` | `.grok/hooks/*.json` (new handlers go to `zqk.json`) | — |

Grok Build also loads the Claude Code and Cursor files, so `show` and `doctor` list them as compatibility sources. Its catalogue holds `subagent-start` (`SubagentStart`, Claude Code envelope, 30s) and `continuation` (`Stop`, `--vendor grok_build --require-gate`, 45s), resolving the binary through `GROK_WORKSPACE_ROOT`, then `CLAUDE_PROJECT_DIR`.

- Edits need an explicit `--vendor` and `--scope` and are idempotent: a repeat run reports no change.
- Only the edited containers are re-rendered; unrelated entries, key order and indentation are kept.
- `--dry-run` prints a redacted unified diff and writes nothing.
- `disable` moves the handler verbatim to `.zqk/agent-runtime/host_hooks_disabled.json` (`~/.zqk/agent-runtime/` for user scope), because host formats have no per-handler switch; `enable` puts it back.
- From an agent process, writes to protected paths (`.claude/*`, `.cursor/hooks*`) need the signed grant `pre-edit` requires.

Doctor findings: `invalid_config`, `unknown_event`, `missing_executable` (zqk handlers resolve `bin/zqk` in the project or a worktree's main checkout, then `PATH`), `duplicate_handler` (one zqk hook wired twice on an event, including Grok Build native plus compatibility files), `stacked_handlers` (several commands on one event and matcher), `no_timeout`, `absolute_path` (a `${VAR:-/path}` fallback is fine) and `misrouted_output` (a `--vendor` envelope the host does not read, Claude Code `PreToolUse` `pre-subagent` without `SubagentStart` or `--updated-input`, or Grok Build `PreToolUse` `pre-subagent`, which its `spawn_subagent` tool never matches).

---

## Related Guides & Source References

- [Agent Prompt Engineering & Dynamic Context Assembly](./AGENT_PROMPT_SUBSYSTEM_GUIDE.md)
- [Agent Onboarding & Environment Seeding](./AGENT_ONBOARD_SUBSYSTEM_GUIDE.md)
- [Multi-Agent Swarm Orchestration & Mesh Collaboration](./AGENT_ORCHESTRATION_AND_SWARM_COLLABORATION_GUIDE.md)
- Source: `cmd/zqk/agent/boot.go`, `pkg/agentprompt/boot.go`, `pkg/agentprompt/template.go`, `pkg/mcp/prompt_templates.go`, `pkg/agentonboard/prime.go`, `pkg/agentonboard/hosthooks_*.go`, `cmd/zqk/agent/host_hooks.go`, `.zqk/eval/templates/prompt-boot-hygiene.yaml`
