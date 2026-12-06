# CLI Kernel Subsystem Architectural & Operational Guide

## Overview

The **ZQK Kernel Subsystem** (`cmd/zqk/kernel`) exposes Knowledge Kernel governance, hygiene stewardship, and continuous runway replenishment controls. Through `zqk kernel steward`, operators and supervisors can execute single-pass hygiene sweeps or run the continuous steward loop that clusters intake signals and keeps the execution runway healthy.

```bash
zqk kernel [command] [flags]
```

---

## Subsystem Command Taxonomy

| Command | Description |
|---|---|
| `zqk kernel steward` | Root command for the Kernel Health & Intake Clustering Steward. |
| `zqk kernel steward sweep` | Run a single one-shot Kernel Steward hygiene and runway sweep. |
| `zqk kernel steward daemon` | Run the continuous Kernel Steward loop for periodic hygiene sweeps and runway replenishment. |

### Command Flags & Options

| Flag | Short | Default | Description |
|---|---|---|---|
| `--format` | `-f` | `table` | Output format (`table`, `json`, `jsonl`, `yaml`, `csv`, `json-rpc`, `stream`, `agent-prompt`, `semantic-link`, `raw`, `md`, `html`). |
| `--output` | `-o` | `""` | Write command output to a file path. |
| `--columns` | | `""` | Override column widths for table output (`field:width`). |
| `--ignore-scheduler-down` | | `false` | Proceed even when the scheduler daemon is not running. |
| `--quiet` | `-q` | `false` | Suppress non-essential output. |
| `--verbose` | `-v` | `false` | Emit detailed diagnostic output. |
| `--timeout` | | `0` | Execution timeout (`0` = auto-calculate). |

---

## Operational Workflows

### 1. One-Shot Hygiene & Runway Sweep

```bash
# Run a single hygiene sweep and inspect structured YAML output
zqk kernel steward sweep -f yaml

# Emit JSON report to a file
zqk kernel steward sweep -f json -o steward-report.json
```

### 2. Supervised Continuous Steward Loop

In standard workspaces, the steward daemon is managed by the ZQK overseer (`zqk daemon status`). For foreground debugging or custom supervision:

```bash
zqk kernel steward daemon --verbose
```

---

## Architecture

```mermaid
flowchart TD
    CLI["zqk kernel steward (cmd/zqk/kernel)"] --> Sweep["sweep (one-shot)"]
    CLI --> Daemon["daemon (continuous loop)"]
    Sweep --> Hygiene["Hygiene & Intake Clustering"]
    Daemon --> Hygiene
    Hygiene --> Runway["Priority Plan & Backlog Runway"]
    Hygiene --> CAS["Knowledge Kernel CAS"]
```

---

## Related Guides

- [CLI Daemon Subsystem Guide](./CLI_DAEMON_SUBSYSTEM_GUIDE.md)
- [CLI System Subsystem Guide](./CLI_SYSTEM_SUBSYSTEM_GUIDE.md)
- [CLI Workflow Subsystem Guide](./CLI_WORKFLOW_SUBSYSTEM_GUIDE.md)
