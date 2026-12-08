# CLI Demo Subsystem Guide (`zqk demo`)

The `zqk demo` command runs an interactive (or automated non-interactive) terminal showcase highlighting trigram-indexed `zgrep` polyglot AST search, Verifiable Delivery Standard (VDS) verification gates, and multi-agent coordination.

## Command Synopsis

```bash
zqk demo [flags]
```

## Flags

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--step <name>` | `-s` | `"all"` | Run a specific demonstration step: `all`, `ast`, `vds`, `swarm`, or `star`. |
| `--non-interactive` | | `false` | Run the automated showcase without pausing for keyboard prompts. |
| `--speed <rate>` | | `"normal"` | Showcase animation speed: `normal`, `fast`, or `instant`. |

Global flags (`--context`, `--format`, `--timeout`) are inherited from the root `zqk` CLI.

## Common Workflows

### 1. Run the Full Interactive Terminal Showcase

```bash
zqk demo
```

### 2. Run Non-Interactive CI / Headless Demo

```bash
zqk demo --non-interactive --speed instant
```

### 3. Run a Single Demonstration Step

```bash
# Polyglot AST search showcase
zqk demo --step ast

# Verifiable Delivery Standard (VDS) gate showcase
zqk demo --step vds

# Multi-agent swarm coordination showcase
zqk demo --step swarm
```

## See Also

- [CLI Grep Subsystem Guide](./CLI_GREP_SUBSYSTEM_GUIDE.md)
- [CLI Swarm Subsystem Guide](./CLI_SWARM_SUBSYSTEM_GUIDE.md)
- [CLI Command Taxonomy and Operations Guide](./CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md)
