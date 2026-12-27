# ZQK Quickstart & MCP Configuration Guide

Your AI agents are coding blind. ZQK gives them project awareness, architecture decisions, and guardrails.

This guide explains how to connect your AI agent (Cursor, Claude Desktop, VS Code, etc.) to your ZQK project so it can verify policies, query the knowledge kernel, and stay aligned with your goals.

## 1. Install & Setup ZQK

Install the latest release (no `GITHUB_TOKEN` required):

```sh
# Canonical installer (global ~/.local/bin/zqk):
curl -sSL https://zqk.dev/install.sh | sh

# Enforce fail-closed Cosign signature verification during install:
ZQK_REQUIRE_COSIGN=1 curl -sSL https://zqk.dev/install.sh | sh
```
*(Direct GitHub mirror: `https://raw.githubusercontent.com/zqk-os/zqk/main/scripts/install.sh`.)*

If downloading release archives directly from [GitHub Releases](https://github.com/zqk-os/zqk/releases/latest), verify both the SHA256 checksum and the keyless Cosign signature:

```sh
shasum -a 256 -c zqk_<version>_checksums.txt --ignore-missing
cosign verify-blob \
  --certificate zqk_<version>_checksums.txt.pem \
  --signature zqk_<version>_checksums.txt.sig \
  --certificate-identity-regexp "^https://github.com/zqk-os/zqk/\.github/workflows/release\.yml@refs/tags/v" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  zqk_<version>_checksums.txt
```

Run the quickstart command in your project directory. This guides you through project initialization, kernel inspection, starter policies, and workflow discovery:

```sh
zqk quickstart
```

For automated agent workspace priming and seating:
```sh
zqk system agent-onboard
```
See [`COMMUNITY_FIRST_RUN.md`](./COMMUNITY_FIRST_RUN.md) for full agent host detection details.

For an **existing (brownfield) repository** that needs scoped seats and AST search caches without starter-spine noise — with fail-closed credential protection — use:
```sh
zqk system onboard-repo --dry-run --format json   # plan only
zqk system onboard-repo                          # apply
```
See [`BROWNFIELD_REPO_ONBOARD.md`](./BROWNFIELD_REPO_ONBOARD.md).

For a **zero-bloat `zgrep`-first adoption path** (trigram index, multi-host IDE rules, optional MCP & PreToolUse ROI hooks, and zero `.zqk/process` CAS objects):
```sh
zqk init --lite --with-mcp --with-hooks          # minimal .zqk/{cache,logs,state}
zqk grep --roi                                   # Day-1 token-savings scorecard
zqk init --merge                                 # expand in place to full Knowledge Kernel anytime
```
Kernel commands (`zqk new goal`, `zqk object list`, `zqk system check`) are rejected in a lite workspace with `ZQK Lite workspace has no Knowledge Kernel` and a pointer to `zqk init --merge`.
See [Polyglot `zgrep` AST Search, Agent Compliance & Pilot ROI Guide](../guides/ZGREP_POLYGLOT_AND_PILOT_ROI_GUIDE.md).

For greenfield initialization in a fresh directory:
```sh
mkdir my-project && cd my-project
zqk init
```
If `zqk init` is interrupted, rerun `zqk init`: it resumes from `.zqk/state/init_incomplete.json` instead of reporting `project already initialized`.

## 2. Connect Your AI Agent

ZQK uses the [Model Context Protocol (MCP)](https://modelcontextprotocol.io/) to securely expose your project context to AI agents.

### Automated Setup (Recommended)

Run the automated MCP installer from your project root:

```sh
zqk mcp install
```

This automatically writes project-scoped configuration files (`.mcp.json` for Claude Code, `.cursor/mcp.json` for Cursor, etc.) inside your project root without modifying user-global host configs. To also update user-global configs (such as `~/.claude.json` or Claude Desktop), pass `--global` or `--all`:

```sh
zqk mcp install --global
```

Restart your IDE/host after installation for changes to take effect.

### Manual Configuration

If you prefer manual configuration, use the snippets below for your AI tool:

#### Claude Code (Project-Scoped `.mcp.json`)

Add this to `.mcp.json` in your project root (or run `zqk mcp install`, which writes it automatically):

```json
{
  "mcpServers": {
    "zqk": {
      "type": "stdio",
      "command": "./bin/zqk",
      "args": ["mcp", "serve"],
      "env": {
        "ZQK_PROJECT_ROOT": "/absolute/path/to/your-project"
      }
    }
  }
}
```

> **Host Permission Hygiene:** By default ZQK exposes shell and file-mutation MCP tools (`zqk_execute_bash`, `zqk_write_file`, `zqk_write_code`, `zqk_server_shutdown`). In Claude Code, review `.claude/settings.json` and configure `permissions.ask` or `permissions.deny` for `mcp__zqk__zqk_execute_bash`, `mcp__zqk__zqk_write_file`, `mcp__zqk__zqk_write_code`, and `mcp__zqk__zqk_server_shutdown` (or restrict the exposed tool allowlist in `.zqk/mcp/config.yaml`) according to your trust level.

#### Cursor

Add this to `.cursor/mcp.json` in your project root:

```json
{
  "mcpServers": {
    "zqk": {
      "command": "zqk",
      "args": ["mcp", "cursor-adapter"]
    }
  }
}
```

#### Claude Desktop

Add this to your Claude Desktop configuration (`claude_desktop_config.json`):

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

#### VS Code (Continue / Roo Code)

Add this to your extension's MCP configuration:

```json
{
  "experimental": {
    "modelContextProtocolServers": [
      {
        "transport": {
          "type": "stdio",
          "command": "zqk",
          "args": ["mcp", "serve"]
        }
      }
    ]
  }
}
```

## 3. Verify Connection

Once connected, verify the MCP connection from the terminal:

```sh
zqk mcp list-tools
```

Then ask your AI agent a question in your IDE that requires project context, for example:

- *"Check if adding a function without tests complies with project policies."*
- *"What are the active goals for this project?"*
- *"Summarize our project context."*

The agent can invoke MCP tools such as `zqk_system_status`, `zqk_object_list`, and `zqk_workflow_whats_next` to read your policies, goals, and active plan accurately.

## 4. Discover, Execute & Mint Work

### Discover Active Tasks
Query the active priority plan and shovel-ready backlog items:
```sh
zqk workflow whats-next
```

### Autonomous Single-Command Execution (`zqk do`)
Claim and execute the next prioritized backlog item end-to-end with AST verification:
```sh
zqk do
```
Or target a specific backlog item (replace `<BLI-ID>` with the minted `<PREFIX>-<unix_ns>-<short_hash>` ID from `zqk object list backlog_item`):
```sh
zqk do <BLI-ID>
```

### Mint New Goals & Tasks (`zqk new <kind>`)
Mint new objects directly onto the safe Draft Plane:
```sh
zqk new goal --title "Build User Authentication"
zqk new plan --title "Sprint 1: OAuth & JWT"
zqk new req --title "Support GitHub OAuth login"
zqk new bli --title "Implement GitHub OAuth handler"
```

## 5. Run Swarms & Live Telemetry

Execute portable multi-agent swarms with fail-closed membrane isolation:

```sh
# Launch the visual Web Studio (DAG graph & Gantt timeline)
zqk ui -w

# Run a remote or local swarm package
zqk run https://github.com/zqk-os/swarm-starter-kit

# Launch interactive full-screen terminal mission control
zqk ui

# Stream real-time mutations with the visual ANSI seismograph
zqk state stream --dashboard

# Inspect the Knowledge Kernel hierarchy
zqk state tree
```
