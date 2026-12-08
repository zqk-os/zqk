# CLI Learn Subsystem Architectural & Operational Guide

## Overview

The **ZQK Learn Subsystem** (`cmd/zqk/learn`) provides an interactive, guided curriculum mode directly inside the terminal so operators and new contributors can learn the **Zen Quantum Kernel** ontology, 5-layer strategic cascade (`Vision/Mission -> Goals -> Priority Plans -> Requirements/Criteria -> Backlog Items`), and core CLI workflows hands-on.

```bash
zqk learn [flags]
```

---

## Command Flags & Options

| Flag | Short | Default | Description |
|---|---|---|---|
| `--context` | | `""` | Context profile (`ai-agent`, `human`, `debug`). |
| `--format` | `-f` | inferred | Output format (`json`, `yaml`, `table`, `json-rpc`, `stream`). |
| `--timeout` | | `0` | Execution timeout (`0` = auto-calculate). |

---

## Operational Workflows

### Launch Interactive Curriculum Mode

```bash
# Start interactive learning curriculum
zqk learn
```

---

## Learning Progression

```mermaid
flowchart LR
    Start["zqk learn"] --> Ontology["1. Kernel Ontology & CAS"]
    Ontology --> Cascade["2. 5-Layer Strategic Cascade"]
    Cascade --> Gates["3. Verification & Done-Gates"]
    Gates --> Swarm["4. Multi-Agent Orchestration"]
```

---

## Related Guides

- [CLI System Subsystem Guide](./CLI_SYSTEM_SUBSYSTEM_GUIDE.md)
- [CLI Workflow Subsystem Guide](./CLI_WORKFLOW_SUBSYSTEM_GUIDE.md)
- [CLI New Subsystem Guide](./CLI_NEW_SUBSYSTEM_GUIDE.md)
