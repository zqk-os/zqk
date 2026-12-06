# CLI Router Subsystem Architectural Guide

Comprehensive operational and architectural reference for the **ZQK L7 Gradient Router subsystem** (`zqk router`), covering command interception, in-repo boundary enforcement, token-budget ceilings, AST-aware tool selection, telemetry statistics, and structured output parity (`-f table|json|yaml`).

---

## 1. Architectural Overview & Design Principles

The **ZQK Router Subsystem** (`cmd/zqk/router` backed by `pkg/router`) evaluates tool invocations, shell commands, and model requests through a deterministic L7 gradient pipeline. It prevents unbudgeted token explosions by routing raw shell searches (such as `grep -rn`) to in-process, trigram-indexed, AST-aware ZQK primitives while enforcing explicit token ceilings and graceful fallback rules.

```mermaid
flowchart TD
    Caller["Agent / Shell / Tool Call"] -->|zqk router eval| CLI["cmd/zqk/router/router.go"]
    CLI --> Funnel["Stage 1: Command Funnel"]
    Funnel --> Boundary["Stage 2: In-Repo Boundary Guard"]
    Boundary --> Budget["Stage 3: Token Budget Ceiling (--token-budget)"]
    Budget --> Selector["Stage 4: Specialized Tool Selector (e.g. zqk grep)"]
    Selector --> Fallback["Stage 5: Graceful Fallback"]
    Fallback --> Formatter["Table / JSON / YAML / Text Formatter"]
    CLI -->|zqk router stats| Telemetry["Ambient Router Telemetry & Counters"]
    Telemetry --> Formatter
```

### Core Design Principles

1. **Token Conservation First**: Default `--token-budget 2000` caps intercepted command output so LLM contexts stay lean and deterministic.
2. **In-Repo Boundary Safety**: Commands targeting paths outside the workspace root are evaluated explicitly against boundary rules before dispatch.
3. **Transparent Telemetry**: `zqk router stats` exposes point-in-time counters for model gradient dispatches, tool calls, chosen routes, and bypass reasons.
4. **Full Structured Output Parity**: Both `eval` and `stats` support `-f table`, `-f json`, `-f yaml`, and `-f text` (plus `-o <file>` output redirection).

---

## 2. Package & File Layout

```
cmd/zqk/router/
├── router.go           # 'zqk router', 'eval', and 'stats' Cobra commands
├── router_test.go      # End-to-end routing and telemetry tests
└── yaml_format_test.go # Structured -f yaml parity tests
```

---

## 3. Command Reference

### 3.1 `zqk router eval "<command>"`

Evaluates a command line against the L7 gradient pipeline stages (funnel, in-repo boundary, token budget guard, specialized tool selector, and fallback).

```bash
# Evaluate how a shell grep command is routed
zqk router eval "grep -rn 'foo' pkg/"

# Evaluate with a custom token ceiling
zqk router eval "grep 'foo' pkg/" --token-budget 1500

# Emit structured JSON or YAML output
zqk router eval "grep -rn 'foo' pkg/" -f json
zqk router eval "grep -rn 'foo' pkg/" -f yaml
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--token-budget` | `2000` | Token budget ceiling for intercepted commands. |
| `--cwd` | *(current dir)* | Working directory context for boundary evaluation. |
| `-f, --format` | `table` | Output format (`table`, `json`, `jsonl`, `yaml`, `csv`, `md`, etc.). |
| `-o, --output` | *(stdout)* | Write output to a file path. |
| `--ignore-scheduler-down` | `false` | Ignore scheduler-down warnings or lockdown checks. |

### 3.2 `zqk router stats`

Outputs point-in-time telemetry on model gradient dispatch, tool calls, selected routes, and bypass reasons.

```bash
# View router runtime statistics in table format
zqk router stats

# View statistics in structured JSON or YAML
zqk router stats -f json
zqk router stats -f yaml
```

---

## 4. Related Guides & Subsystems

- **Code Search (`zqk grep`)**: See [CLI_GREP_SUBSYSTEM_GUIDE.md](CLI_GREP_SUBSYSTEM_GUIDE.md) for trigram-indexed and polyglot AST search invoked by the router.
- **CLI Command Taxonomy**: See [CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md](CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md) for global `--context` profiles and output flags.
