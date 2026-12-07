# CLI Bundle Subsystem Guide (`zqk bundle`)

The `zqk bundle` command manages modular language bundles and process packs installed in a workspace. Bundles encapsulate declarative AST hygiene policies, static verification gates, anti-pattern rules, and agent directives for downstream consumer repositories.

## Command Synopsis

```bash
zqk bundle <subcommand> [args] [flags]
```

### Subcommands

| Subcommand | Description |
| --- | --- |
| `list` | List all language bundles installed in the active workspace. |
| `info <bundle-name>` | Inspect the full manifest and verification pack metadata for an installed language bundle. |
| `add --file <manifest>` | Validate and install a modular language bundle manifest (YAML or JSON) into the workspace registry. |
| `remove <bundle-name>` | Uninstall a language bundle from the workspace registry. |

## Subcommand Reference

### `zqk bundle list`

Lists all language bundles currently installed in the workspace.

```bash
# Human-readable table (default)
zqk bundle list

# Structured JSON output
zqk bundle list -f json

# Structured YAML output
zqk bundle list -f yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--format <fmt>` | `-f` | `"table"` | Output format: `table`, `json`, or `yaml`. |

### `zqk bundle info <bundle-name>`

Inspects the full manifest and verification pack metadata for a single installed bundle.

```bash
# JSON manifest (default)
zqk bundle info go

# YAML manifest
zqk bundle info go -f yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--format <fmt>` | `-f` | `"json"` | Output format: `json` or `yaml`. |

### `zqk bundle add`

Validates and installs a language bundle from a local YAML or JSON manifest file into the workspace registry.

```bash
zqk bundle add --file ./bundle.yaml
# Short flag
zqk bundle add -b ./bundle.yaml
```

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--file <path>` | `-b` | `""` | Path to the language bundle manifest (YAML or JSON). |

### `zqk bundle remove <bundle-name>`

Removes an installed language bundle by name from the workspace registry.

```bash
zqk bundle remove go
```

## See Also

- [CLI Pack Subsystem Guide](./CLI_PACK_SUBSYSTEM_GUIDE.md)
- [CLI Validate Subsystem Guide](./CLI_VALIDATE_SUBSYSTEM_GUIDE.md)
- [CLI Command Taxonomy and Operations Guide](./CLI_COMMAND_TAXONOMY_AND_OPERATIONS_GUIDE.md)
