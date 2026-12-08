# CLI Domain Subsystem Architectural & Operational Guide

## Overview

The **ZQK Domain Subsystem** (`cmd/zqk/domain`) manages domain ontology discovery and registration inside the **Zen Quantum Kernel**. Domains partition specialized object kinds and namespaces (such as `domain:organizational:*` or `domain:financial:*`) cleanly on top of the core kernel ontology.

```bash
zqk domain <command> [flags]
```

---

## Subsystem Command Taxonomy

| Command | Description |
|---|---|
| `zqk domain discover` | List registered `domain_registry` objects from kernel storage so operators and agents can inspect active domain ontologies. |
| `zqk domain register` | Create or update a `domain_registry` object to register a new domain ontology namespace. |

### Command Flags & Options

#### `zqk domain register`

| Flag | Default | Description |
|---|---|---|
| `--domain-id` | `""` | Domain identifier to register (for example, `organizational` or `financial`). |
| `--dry-run` | `false` | Preview registration changes without mutating kernel storage. |

#### Global Flags

| Flag | Short | Default | Description |
|---|---|---|---|
| `--format` | `-f` | inferred | Structured output format (`json`, `yaml`, `table`, `json-rpc`, `stream`). |
| `--context` | | `""` | Context profile (`ai-agent`, `human`, `debug`). |
| `--timeout` | | `0` | Execution timeout (`0` = auto-calculate). |

---

## Operational Workflows

### 1. Discover Registered Domains

```bash
# Table view of registered domain ontologies
zqk domain discover

# Machine-readable YAML or JSON for automation
zqk domain discover -f yaml
zqk domain discover -f json
```

### 2. Preview and Register a Domain Ontology

```bash
# Dry-run before writing to CAS
zqk domain register --domain-id organizational --dry-run

# Commit domain registration
zqk domain register --domain-id organizational
```

---

## Architecture

```mermaid
flowchart LR
    CLI["zqk domain (cmd/zqk/domain)"] --> Discover["discover: list domain_registry"]
    CLI --> Register["register: upsert domain_registry"]
    Discover --> CAS["Knowledge Kernel CAS (.zqk/process)"]
    Register --> CAS
```

---

## Related Guides

- [CLI Spec Subsystem Guide](./CLI_SPEC_SUBSYSTEM_GUIDE.md)
- [CLI Object Subsystem Guide](./CLI_OBJECT_SUBSYSTEM_GUIDE.md)
- [CLI Organizational Subsystem Guide](./CLI_ORGANIZATIONAL_SUBSYSTEM_GUIDE.md)
