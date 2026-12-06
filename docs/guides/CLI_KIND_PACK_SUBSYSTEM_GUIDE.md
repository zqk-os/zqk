# CLI Kind-Pack Subsystem Guide (`zqk kind-pack`)

The `zqk kind-pack` command verifies declarative spec packs and records their formal object specifications into the Knowledge Kernel so that pack-defined kinds load as first-class typed objects.

## Command Synopsis

```bash
zqk kind-pack <subcommand> [args] [flags]
```

### Subcommands

| Subcommand | Description |
| --- | --- |
| `install <pack-path>` | Verify a spec pack and record its formal specs into the kernel. |

## Subcommand Reference

### `zqk kind-pack install`

Validates a spec pack directory or manifest and registers its typed object kinds into the active Knowledge Kernel.

```bash
# Install a verified spec pack
zqk kind-pack install packs/work

# Emit structured JSON or YAML summary
zqk kind-pack install packs/work -f json
zqk kind-pack install packs/work -f yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--format <fmt>` | `-f` | `"table"` | Output format (`table`, `json`, `jsonl`, `yaml`, `csv`, `json-rpc`, `stream`, `agent-prompt`, `semantic-link`, `raw`, `md`, `html`). |
| `--output <path>` | `-o` | `""` | Write output to a file path. |
| `--columns <spec>` | | `""` | Override column widths for table output (`field:width`). |
| `--ignore-scheduler-down` | | `false` | Ignore scheduler-down lockdown warnings. |
| `--quiet` | `-q` | `false` | Suppress non-essential console output. |
| `--verbose` | `-v` | `false` | Emit verbose verification diagnostics. |
| `--timeout <duration>` | | `0` | Command execution timeout (`0` auto-calculates). |

## See Also

- [CLI Pack Subsystem Guide](./CLI_PACK_SUBSYSTEM_GUIDE.md)
- [CLI Spec Subsystem and Schema Registry Guide](./CLI_SPEC_SUBSYSTEM_AND_SCHEMA_REGISTRY_GUIDE.md)
- [CLI Command Taxonomy and Operations Guide](./CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md)
