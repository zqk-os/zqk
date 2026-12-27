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
| `--file` | | `""` | Path to a `.zql` file containing the mutation script. |
| `--dry-run` | | `false` | Validate preflight schemas and topological ordering without persisting changes. |
| `--format` | `-f` | `table` | Output format (`table`, `json`, `yaml`). |
| `--break-glass` | | `false` | Arm elevated break-glass execution for emergency policy overrides. |
| `--break-glass-reason` | | `""` | Mandatory justification string (minimum 10 characters) when `--break-glass` is armed. |
| `--context` | | `""` | Context profile (`ai-agent`, `human`, `debug`). |
| `--timeout` | | `0` | Execution timeout (`0` = auto-calculate). |

---

## Operational Workflows

### 1. Atomic Multi-Object Transaction

```bash
zqk mutate "BEGIN; \
  LET \$g = UPSERT goal { title: 'Harden the release', description: 'Ship the release with boundary coverage.' }; \
  LET \$p = UPSERT priority_plan { title: 'Release Hardening', description: 'Close boundary gaps before the release.', goal_refs: [\$g.id], priority_tier: 'P1' }; \
  UPSERT backlog_item { title: 'Add boundary tests', description: 'Cover parser and persistence boundaries.', priority_plan_ref: \$p.id, goal_refs: [\$g.id], priority_tier: 'P1' }; \
  COMMIT;"
```

### Commit Visibility and Draft Staging

- Every `create_node` runs the `zqk new` mint validation in preflight, also under `--dry-run`: title of at least 5 characters, description of at least 10, and `requirement_refs` or `goal_refs` on a backlog item crossing CAS. Kinds whose promote pipeline refuses unknown fields (backlog items and workflows) also reject any field missing from the resolved spec, for example `technical_debt_refs` on a backlog item, with an `unknown_field` error naming the field and kind. A failure rejects the whole transaction before any write.
- A create without `status` crosses the CAS membrane like `zqk new --cas`, so `zqk object list`, `count` and `query` see it, and the receipt reads `[COMMITTED]`.
- A create with a preliminary status (for example `status: 'conceptual'`) stays on the draft plane. The receipt reads `[STAGED AS DRAFTS]` (or `[PARTIALLY STAGED AS DRAFTS]`), the row reads `staged_draft`, and the output prints `zqk object promote <id>`. JSON receipts list these under `staged_drafts`.
- Objects are persisted one at a time. If storage rejects a later write, the error names the objects already persisted; they are not rolled back.

### 2. Preflight Dry-Run Validation from File

```bash
# Validate syntax, schema compliance, and topological variable resolution without persisting
zqk mutate --file migration.zql --dry-run

# Emit structured JSON receipt
zqk mutate --file migration.zql --format json
```

### 3. Audited Break-Glass Override

```bash
zqk mutate --file emergency_fix.zql --break-glass --break-glass-reason "Production incident remediation per on-call approval"
```

---

## Execution Pipeline

```mermaid
flowchart TD
    Input["ZQL Script (CLI arg or -f file)"] --> Parse["ZQL Parser & AST"]
    Parse --> Topo["Kahn Topological Variable Resolution"]
    Topo --> Preflight["In-Memory Schema & Lifecycle Preflight"]
    Preflight -->|"--dry-run"| Receipt["Diagnostic Receipt (table / json / yaml)"]
    Preflight -->|"commit"| CAS["CAS Write per object (draft plane for preliminary status)"]
    CAS --> Receipt
```

---

## Related Guides

- [CLI Query Subsystem Guide](./CLI_QUERY_SUBSYSTEM_GUIDE.md)
- [CLI Object Subsystem Guide](./CLI_OBJECT_SUBSYSTEM_GUIDE.md)
- [CLI New Subsystem Guide](./CLI_NEW_SUBSYSTEM_GUIDE.md)
