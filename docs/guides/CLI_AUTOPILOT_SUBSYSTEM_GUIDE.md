# CLI Autopilot Subsystem Guide (`zqk autopilot`)

The `zqk autopilot` command (aliases: `pilot`, `auto-converge`) autonomously federates local zero-egress models, discovers ready priority plans, orchestrates multi-agent swarms, executes AST-verified TDD implementations, and certifies Definition-of-Done (DoD) verification gates.

## Command Synopsis

```bash
zqk autopilot [flags]
```

**Aliases:** `autopilot`, `pilot`, `auto-converge`

## Flags

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--plan-id <id>` | | `""` | Target priority plan identifier (defaults to `whats-next` active or grooming plan). |
| `--intent <text>` | | `""` | Natural-language intent or task brief for autonomous objectification and execution. |
| `--model <target>` | | `""` | Explicit model target or local engine override (for example `local:llama-3-8b`, `ollama:qwen`). |
| `--budget-tokens <n>` | | `50000` | Maximum token expenditure allowance for the convergence session. |
| `--dry-run` | | `false` | Simulate task federation, engine binding, and prompt execution without storage mutations. |
| `--verify` | | `true` | Enforce fail-closed DoD criteria verification and cryptographic QA certification. |
| `--ignore-scheduler-down` | | `false` | Bypass the scheduler-down lockdown warning when running without a live scheduler daemon. |
| `--format <fmt>` | `-f` | `"table"` | Output format (`table`, `json`, `jsonl`, `yaml`, `csv`, `json-rpc`, `stream`, `agent-prompt`, `semantic-link`, `raw`, `md`, `html`). |
| `--output <path>` | `-o` | `""` | Write rendered output to a file path. |
| `--columns <spec>` | | `""` | Override column widths for table output (`field:width`). |
| `--quiet` | `-q` | `false` | Suppress non-essential console output. |
| `--verbose` | `-v` | `false` | Emit verbose execution diagnostics. |
| `--timeout <duration>` | | `0` | Command execution timeout (`0` auto-calculates from command telemetry). |

## Common Workflows

### 1. Run Turnkey Autopilot on the Active `whats-next` Plan

```bash
zqk autopilot
```

### 2. Run Autopilot From a Natural-Language Intent

```bash
zqk autopilot --intent "Add automated webhook push notifications for CI stages"
```

### 3. Dry-Run With Explicit Token Budget and Plan Scope

```bash
zqk autopilot --plan-id PRI-105 --budget-tokens 25000 --dry-run -f yaml
```

Simulates task federation, model binding, and prompt generation without mutating Knowledge Kernel storage.

## See Also

- [CLI Do Subsystem Guide](./CLI_DO_SUBSYSTEM_GUIDE.md)
- [CLI Convergence Subsystem Guide](./CLI_CONVERGENCE_SUBSYSTEM_GUIDE.md)
- [CLI Workflow Subsystem Guide](./CLI_WORKFLOW_SUBSYSTEM_GUIDE.md)
