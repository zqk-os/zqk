# AI Agent Onboarding & Operating Protocol

Welcome. This document outlines the operational directives, seating configurations, and self-discovery protocols for operating AI agents within a ZQK Knowledge Kernel repository.

---

## ⚡ Unified One-Command Host Setup (`zqk system agent-onboard`)

Start with **`zqk system agent-onboard`** as the primary one-command setup path for any IDE or agent host:

```bash
# Primary: detect IDE/agent host, seed agent seating, prime directives, & run smoke check
zqk system agent-onboard

# Preview or restrict host setup:
zqk system agent-onboard --detect-only --format json   # Inspect detected hosts without writing
zqk system agent-onboard --dry-run --format json       # Preview planned writes
zqk system agent-onboard --headless --format json      # Headless / CI (Vector B: AGENTS.md only)
```

**When to use `zqk mcp install` vs. `zqk mcp ensure`:**

| Command | Role | When You Need It |
| :--- | :--- | :--- |
| **`zqk system agent-onboard`** | **Primary host setup** | Always run first. Auto-detects Cursor, Claude Code, Grok Build, Cline, Windsurf, Gemini/Antigravity, and Ollama; seeds default seating; writes missing vendor directives (`.agents/AGENTS.md`, `.cursorrules`, `CLAUDE.md`); projects a native Grok Build Stop hook under `.grok/hooks/` when Grok Build is detected; and writes `.zqk/agent-runtime/agent_workspace_sync.json`. |
| **`zqk mcp install`** | **Native IDE MCP JSON writer** | Run when you need to generate or refresh native IDE MCP config files (`.cursor/mcp.json`, `.mcp.json`, Claude Desktop, Windsurf, Cline/Roo Code). Supports `--dry-run`, `--host <ids>`, `--global`, and `--all`. Restart your IDE afterward. |
| **`zqk mcp ensure`** | **Persistent TCP MCP daemon** | Run when you want a background TCP MCP daemon (`--tcp 127.0.0.1:8443`) for studio hot-reload or persistent adapters (`zqk mcp cursor-adapter` / `zqk mcp ide-adapter`) that survive `bin/zqk` rebuilds. Run `zqk mcp doctor` to verify handshakes. |

---

## 🔌 Agent Seating & Connection Matrix

After running `zqk system agent-onboard`, see the [Per-Vendor Onboarding Asset Location Matrix](./VENDOR_LOCATION_MATRIX.md) for the complete map of `.claude/`, `.agent/`, `.cursor/`, `.ide/`, `.mcp.json`, root `AGENTS.md` / `CLAUDE.md`, and `.zqk/skills/` paths. Host-specific MCP details:

### 1. Cursor
- **Directives:** Cursor automatically reads `.agents/AGENTS.md` and `.cursorrules` in your project root.
- **MCP Connection:** Pre-configured in `.cursor/mcp.json`. If configuring manually, add to `.cursor/mcp.json` (or Cursor Settings → Features → MCP):
  ```json
  {
    "mcpServers": {
      "zqk": {
        "command": "zqk",
        "args": ["mcp", "serve"]
      }
    }
  }
  ```
- **Seating Prompt:** In Cursor Composer or Chat, prompt your agent:
  > *"You are paired with the ZQK Knowledge Kernel. Run `zqk workflow whats-next` to discover active goals and tasks, then run `zqk do` to claim and execute work."*

### 2. Claude Desktop & Claude Code
- **Claude Desktop:**
  Auto-install the MCP server configuration:
  ```bash
  zqk mcp install
  ```
  Restart Claude Desktop. The ZQK tools icon will appear in the input bar.
- **Claude Code (CLI):**
  `.mcp.json` is already configured. Start `claude` in the project and approve the `zqk` server.

### 3. Windsurf (Cascade)
- **Directives:** Cascade automatically respects `.windsurfrules` and `.agents/AGENTS.md`.
- **MCP Connection:** Configured in `~/.codeium/windsurf/mcp_config.json`:
  ```json
  {
    "mcpServers": {
      "zqk": {
        "command": "zqk",
        "args": ["mcp", "serve"]
      }
    }
  }
  ```

### 4. Cline / Roo Code (VS Code Extension)
- **Directives:** Cline loads `.clinerules` from the project root.
- **MCP Connection:** Automatically configured into `cline_mcp_settings.json`. Or add via the Cline MCP Settings tab with command `zqk` and args `["mcp", "serve"]`.

### 5. Gemini CLI / Antigravity / Google Agents
- **Directives:** Direct native integration via `.agents/AGENTS.md`.
- **Execution:** Run `zqk` CLI commands directly or connect via MCP standard I/O (`zqk mcp serve`).

### 5b. Grok Build
- **Detection:** `zqk system agent-onboard` detects Grok Build from a project `.grok` marker, or from a live Grok Build host session when that marker is absent.
- **Native Stop hook:** Onboard projects `.grok/hooks/cap-stop.json` with an explicit timeout. The hook calls `zqk agent hook continuation --vendor grok_build --require-gate --agent-id <seat> --max-continuations 500` so continuation budgets stay seat-isolated and the seat does not stop at Grok Build's host follow-up cap of 8.
- **Continue contract:** A continue decision is JSON `{"decision":"block","reason":...}`. While the CAP gate is armed, Grok Build may continue when the host reports `stop_hook_active`. Cursor `followup_message` replies are not used. Claude Code still allows stop when `stop_hook_active` is true.
- **Host follow-up cap:** Grok Build ends the turn after its host follow-up cap. A new turn is required after that cap.
- **Compatibility:** Native Grok hooks do not require Cursor hook entries and do not edit user-global Grok config.

### 6. Hermes, OpenClaw & Headless Swarms
- **Direct CLI Execution:** Grant the agent bash permissions. The agent interacts via:
  ```bash
  zqk workflow whats-next --format json
  zqk do <bli-id>
  ```
- **TCP Loopback Daemon & Adapter:** If your host or swarm runner connects via TCP instead of stdio, start the persistent daemon with `zqk mcp ensure --tcp 127.0.0.1:8443` and attach with `zqk mcp ide-adapter --tcp 127.0.0.1:8443` (or `zqk mcp cursor-adapter` for Cursor).

---

## 🔍 Token-Budgeted Code Search (`zqk grep` / `zgrep`)

Autonomous coding agents must conserve context tokens. **Never execute raw recursive shell `grep` or `find`.**
Use `zqk grep` (alias `zgrep`) for in-tree trigram indexing, compact grouped output (`-f compact`), and **13-language polyglot zero-CGO AST structural parsing** (Go, TypeScript/JavaScript, React, Vue.js, Python, Rust, Java, C#, C, C++, Kotlin, Swift, Ruby, PHP, and Shell):

```bash
# Token-budgeted search (stops context blowup; JSON or compact output for agents)
zqk grep "HandleRequest" --max-tokens 1500 -f compact

# Polyglot AST structural search: find struct/class definitions across 13+ languages
zqk grep --ast --kind struct MemoryStore

# Language-filtered polyglot AST search (e.g. Python, TypeScript, Rust)
zqk grep --ast --lang python,typescript,rust --kind func Validate

# Polyglot AST method query: find methods on a Go receiver, class, or Rust impl target
zqk grep --ast --recv Server .
```

See [Polyglot AST Grep Guide](../guides/POLYGLOT_AST_GREP_GUIDE.md) and [CLI Grep Subsystem Guide](../guides/CLI_GREP_SUBSYSTEM_GUIDE.md) for `--refs`, `--callers`, `--callees`, and `--impact` graph queries.

---

## 🧱 Minting Knowledge Kernel Objects (`zqk new <kind>`)

When creating new goals, requirements, criteria, plans, or backlog items, always mint objects onto the safe Draft Plane using `zqk new <kind>`:

```bash
# 1. Strategic goal (timeless strategic compass)
zqk new goal --title "OAuth 2.0 Provider Integration"

# 2. Time-bounded priority plan (1 execution cycle batch)
zqk new plan --title "Sprint 1: Core Provider Integration" # Aliases: priority_plan, pri

# 3. Functional requirement (feature contract declaring criteria)
zqk new req --title "Support Google & GitHub OAuth"       # Aliases: requirement

# 4. Acceptance criteria (invariants & verification proof)
zqk new crit --title "Exchange auth code for JWT token"   # Aliases: criteria

# 5. Atomic backlog item (satisfies 1–3 criteria)
zqk new bli --title "Implement token exchange handler"    # Aliases: backlog_item

# 6. Non-functional technical debt
zqk new td --title "Eliminate hardcoded OAuth redirect"   # Aliases: technical_debt
```

Connect graph relationships using `zqk object ref add`:
```bash
zqk object ref add BLI-001 REQ-001
zqk object ref add REQ-001 CRIT-001 CRIT-002
zqk object ref add BLI-001 PRI-001 --field priority_plan_ref
```

Once defined, run `zqk do` to claim and execute the prioritized items.

---

## 🧭 CAP Loop & Council of Personas

Autonomous delivery follows the canonical 8-stage **CAP Loop Contract** ([CAP_LOOP_CONTRACT.md](../architecture/CAP_LOOP_CONTRACT.md) · `zqk explain CAP_LOOP_CONTRACT`):

`planning -> design -> grooming -> orchestrating -> review -> metrics -> self_improvement -> sentinel`

- **Stage 1 Council of Personas Strategic Planning Meeting (`zqk explain COUNCIL_OF_PERSONAS`):** Before minting or prioritizing the 3-plan runway (or when runway depth `<= 1`), the TPM convenes `PER-COMMUNITY-TPM`, `PER-COMMUNITY-SYSTEM-ARCHITECT`, `PER-COMMUNITY-SOFTWARE-ENGINEER`, `PER-COMMUNITY-QA-AUDITOR`, and `PER-DEFAULT-OPERATOR` to evaluate current state, surface marketplace viability & user-adoption gaps, and align on target state.
- **Inbox-Aware Orientation:** Pass `--agent-id <seat>` on `zqk workflow whats-next --format json --agent-id <seat>` so directed inbox wakes and pending steers are surfaced.
- **Glossary Introspection (schema-grouped):** Use `zqk explain <TERM>` or alias `zqk glossary` (e.g. `zqk explain CAP_LOOP_CONTRACT`, `zqk explain CEF`). Bare `zqk explain` / `zqk glossary` lists terms grouped by vocabulary schema; filter with `--scheme VOC-KERNEL-ACRONYMS|ARCHITECTURE|CLI|PROCESS` to disambiguate homonyms.

---

## 🔄 Autonomous Execution Protocol (`zqk do`)

When an agent claims or executes work, use the streamlined single-command loop:

```bash
# 1. Discover active priority plan and shovel-ready backlog items
zqk workflow whats-next

# 2. Claim and begin executing the next prioritized task
zqk do

# 3. Or target a specific Backlog Item
zqk do BLI-001

# 4. Implement code changes, then run verification to latch criteria
zqk do BLI-001 --verify

# 5. Check project health and compliance cake
zqk system check
```

---

## 🖥️ Visual Web Studio & Terminal Mission Control (`zqk ui`)

Inspect and orchestrate multi-agent workflows across graphical and terminal interfaces:

### 1. Interactive Terminal Mission Control (TUI)
Launch the interactive full-screen dashboard with keyboard navigation:
```bash
zqk ui
```
- Tabs: `state`, `audit`, `swarm`, `pm`, `metrics`, `scheduler`, `health`, `seismograph`.
- Use arrow keys and number shortcuts to navigate between views.

### 2. Headless Agent Non-Interactive Fallback
In non-TTY, CI/CD, or background subagent environments, pass structured output flags:
```bash
zqk ui --format json --tab state
zqk ui --format yaml --tab metrics
```

### 3. Visual Web Studio (`zqk ui -w`)
Launch the embedded local web server to explore DAG dependency graphs and Gantt timelines:
```bash
# Auto-discovers open port in range 8080-8095
zqk ui -w

# Or bind to an explicit port
zqk ui -w --port 8088
```
- Real-time Server-Sent Events (SSE) stream (`/api/events`) provides zero-latency live graph updates.
- Inspect goals, requirements, criteria, and atomic backlog items without cloud telemetry.

---

## 📜 Core Directives for Autonomous Agents

1. **Kernel Primacy & State Integrity**:
   - Process states, task ownership, roadmaps, and requirements exist exclusively in the Knowledge Kernel.
   - Do not store state, loops, or notes in local vendor-specific scratch directories (such as `.gemini/` or `.cursor/`). If information is not committed to the kernel graph or registered via the CLI, it does not exist.

2. **Session Initialization & Self-Discovery**:
   - On initial contact or when starting a session, run `zqk system agent-onboard` to detect your agent host and register seating.
   - Proactively discover current mission, active priority plans, and backlog items by executing `zqk workflow whats-next`. Do not stop or wait for manual human instructions if active plan work is queued.

3. **Intake & Mutation Boundaries**:
   - Process instances live strictly under `.zqk/process/` and content-addressable storage (CAS).
   - Never write process YAML files directly or use low-level object creation. Always mint objects via `zqk new <kind>` (`zqk new goal`, `zqk new plan`, `zqk new req`, `zqk new bli`, `zqk new td`) onto the draft plane, and connect them with `zqk object ref add`.
   - Project configuration is maintained in `config/zqk.yaml` / `config/zqk-local.yaml`.

4. **Lifecycle & Verification Gates**:
   - Background tasks and test executions must be dispatched through the native scheduler (`zqk scheduler start`).
   - Use `zqk test run` or `zqk do <bli-id> --verify` to verify implementation before completing tasks.
   - Never use direct edits to bypass lifecycle state transitions—always use `zqk object promote` or `zqk do`.
