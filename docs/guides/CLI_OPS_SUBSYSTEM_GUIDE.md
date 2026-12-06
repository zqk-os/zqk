# CLI Ops Subsystem Guide (`zqk ops`)

The `zqk ops` command group provides operations and optimization utilities for ZQK autonomous agents and continuous orchestration loops.

## Command Synopsis

```bash
zqk ops <subcommand> [args] [flags]
```

### Subcommands

| Subcommand | Description |
| --- | --- |
| `level-up [agent_skill_id]` | Natively evaluate and optimize an agent skill against the convergence matrix and kernel health metrics. |

## Subcommand Reference

### `zqk ops level-up [agent_skill_id]`

Runs an evaluation loop for a target agent skill against the convergence matrix and current kernel health telemetry.

```bash
# Evaluate and level up a specific agent skill
zqk ops level-up strategy-architect

# Emit structured JSON or YAML output
zqk ops level-up strategy-architect -f json
zqk ops level-up strategy-architect -f yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--format <fmt>` | `-f` | `"table"` | Output format (`table`, `json`, `jsonl`, `yaml`, `csv`, `json-rpc`, `stream`, `agent-prompt`, `semantic-link`, `raw`, `md`, `html`). |
| `--output <path>` | `-o` | `""` | Write rendered output to a file path. |
| `--columns <spec>` | | `""` | Override column widths for table output (`field:width`). |
| `--ignore-scheduler-down` | | `false` | Ignore scheduler-down lockdown warnings. |
| `--quiet` | `-q` | `false` | Suppress non-essential console output. |
| `--verbose` | `-v` | `false` | Emit verbose evaluation diagnostics. |
| `--timeout <duration>` | | `0` | Command execution timeout (`0` auto-calculates). |

## See Also

- [CLI Agent Subsystem and Seating Guide](./CLI_AGENT_SUBSYSTEM_AND_SEATING_GUIDE.md)
- [CLI Convergence Subsystem Guide](./CLI_CONVERGENCE_SUBSYSTEM_GUIDE.md)
- [CLI Command Taxonomy and Operations Guide](./CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md)
