# CLI Spec Subsystem Architectural & Operational Guide

## Overview

The **ZQK Spec Subsystem** (`cmd/zqk/spec`) provides programmatic inspection of Knowledge Kernel **object specifications** (`object_spec`). Operators, code generators, and autonomous agents use `zqk spec` to discover all registered object kinds, inspect ontology traits and inheritance chains, and query exact field schemas and validation constraints.

```bash
zqk spec <command> [flags]
```

---

## Subsystem Command Taxonomy

| Command | Aliases | Description |
|---|---|---|
| `zqk spec list` | `ls` | List available `object_spec` definitions from kernel storage or bundled specifications. |
| `zqk spec get <kind>` | `show` | Display full specification details for an object kind, including ontology, traits, and field requirements. |
| `zqk spec fields <kind>` | | List all fields, types, permissions, validation rules, and purposes for an object kind. |

### Command Flags & Options

| Flag | Short | Default | Description |
|---|---|---|---|
| `--format` | `-f` | `table` | Output format (`table`, `json`, `jsonl`, `yaml`, `csv`, `json-rpc`, `stream`, `agent-prompt`, `semantic-link`, `raw`, `md`, `html`). |
| `--raw` | | `false` | (`get`, `fields`) Show the raw specification without resolving trait/parent inheritance. |
| `--required-only` | | `false` | (`fields`) Filter output to required fields only. |
| `--output` | `-o` | `""` | Write command output to a file path. |
| `--columns` | | `""` | Override column widths for table output (`field:width`). |
| `--ignore-scheduler-down` | | `false` | Proceed even when the scheduler daemon is not running. |
| `--quiet` | `-q` | `false` | Suppress non-essential output. |
| `--verbose` | `-v` | `false` | Emit detailed diagnostic output. |
| `--timeout` | | `0` | Execution timeout (`0` = auto-calculate). |

---

## Operational Workflows

### 1. List All Registered Object Kinds

```bash
# Human-readable table
zqk spec list

# Structured JSON or YAML for tooling
zqk spec list -f json
zqk spec list -f yaml
```

### 2. Inspect a Kind Specification and Required Fields

```bash
# Resolved specification with inherited traits
zqk spec get backlog_item -f yaml

# Raw specification without inheritance expansion
zqk spec get backlog_item --raw -f yaml

# Only required fields for creating a valid object
zqk spec fields backlog_item --required-only
```

---

## Architecture

```mermaid
flowchart LR
    CLI["zqk spec (cmd/zqk/spec)"] --> List["list / ls"]
    CLI --> Get["get / show <kind>"]
    CLI --> Fields["fields <kind>"]
    List --> Specs["Bundled & Stored object_spec Registry"]
    Get --> Specs
    Fields --> Specs
```

---

## Related Guides

- [CLI Domain Subsystem Guide](./CLI_DOMAIN_SUBSYSTEM_GUIDE.md)
- [CLI Object Subsystem Guide](./CLI_OBJECT_SUBSYSTEM_GUIDE.md)
- [CLI Validate Subsystem Guide](./CLI_VALIDATE_SUBSYSTEM_GUIDE.md)
