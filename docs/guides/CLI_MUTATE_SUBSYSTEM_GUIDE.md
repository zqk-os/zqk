# CLI Mutate Subsystem Architectural & Operational Guide

## Overview

The **ZQK Mutate Subsystem** (`cmd/zqk/mutate`, alias `zqk zql`) executes declarative **ACID mutations** across the Knowledge Kernel using the **ZQL** mutation engine. Transactions support `LET $var = UPSERT ...` bindings, Kahn topological variable resolution, in-memory preflight schema validation, and atomic rollback on any failure.

```bash
zqk mutate [script] [flags]
zqk zql [script] [flags]
```

---

## Command Flags & Options

| Flag | Short | Default | Description |
|---|---|---|---|
| `--file` | `-f` | `""` | Path to a `.zql` file containing the mutation script. |
| `--dry-run` | | `false` | Validate preflight schemas and topological ordering without persisting changes. |
| `--format` | | `table` | Output format (`table`, `json`, `yaml`). |
| `--break-glass` | | `false` | Arm elevated break-glass execution for emergency policy overrides. |
| `--break-glass-reason` | | `""` | Mandatory justification string (minimum 10 characters) when `--break-glass` is armed. |
| `--context` | | `""` | Context profile (`ai-agent`, `human`, `debug`). |
| `--timeout` | | `0` | Execution timeout (`0` = auto-calculate). |

---

## Operational Workflows

### 1. Atomic Multi-Object Transaction

```bash
zqk mutate "BEGIN; \
  LET \$p = UPSERT priority_plan { title: 'Release Hardening', priority_tier: 'P1', status: 'in_progress' }; \
  UPSERT backlog_item { title: 'Add boundary tests', priority_plan_ref: \$p.id, priority_tier: 'P1', status: 'planned' }; \
  COMMIT;"
```

### 2. Preflight Dry-Run Validation from File

```bash
# Validate syntax, schema compliance, and topological variable resolution without persisting
zqk mutate -f migration.zql --dry-run

# Emit structured JSON receipt
zqk mutate -f migration.zql --format json
```

### 3. Audited Break-Glass Override

```bash
zqk mutate -f emergency_fix.zql --break-glass --break-glass-reason "Production incident remediation per on-call approval"
```

---

## Execution Pipeline

```mermaid
flowchart TD
    Input["ZQL Script (CLI arg or -f file)"] --> Parse["ZQL Parser & AST"]
    Parse --> Topo["Kahn Topological Variable Resolution"]
    Topo --> Preflight["In-Memory Schema & Lifecycle Preflight"]
    Preflight -->|"--dry-run"| Receipt["Diagnostic Receipt (table / json / yaml)"]
    Preflight -->|"commit"| CAS["Atomic CAS Write (rollback on error)"]
    CAS --> Receipt
```

---

## Related Guides

- [CLI Query Subsystem Guide](./CLI_QUERY_SUBSYSTEM_GUIDE.md)
- [CLI Object Subsystem Guide](./CLI_OBJECT_SUBSYSTEM_GUIDE.md)
- [CLI New Subsystem Guide](./CLI_NEW_SUBSYSTEM_GUIDE.md)
