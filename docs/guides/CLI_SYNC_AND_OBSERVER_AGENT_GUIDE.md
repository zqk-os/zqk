# CLI External Sync & Observer Agent Guide

Comprehensive guide to Knowledge Kernel external tracker synchronization (`zqk sync`) and Observer agent AST extraction, relationship mapping, and semantic graph projection (`zqk observer`) within the **ZQK Knowledge Kernel**.

---

## 1. System Overview & Architecture

The **Sync** and **Observer** CLI subsystems are two distinct integration surfaces:
- **`zqk sync github|linear`**: Synchronizes GitHub Issues or Linear tickets with kernel backlog items. There is no Jira adapter.
- **`zqk observer extract|populate`**: Extracts Go code entities and optionally writes them to the configured graph backend.

```mermaid
flowchart TD
    subgraph SyncSubsystem["External Sync Subsystem (cmd/zqk/sync)"]
        SyncGitHub["zqk sync github"]
        SyncLinear["zqk sync linear"]
        SyncStatus["zqk sync status"]
    end

    subgraph ObserverSubsystem["Observer Agent Subsystem (cmd/zqk/observer)"]
        ObsExtract["zqk observer extract"]
        ObsPopulate["zqk observer populate"]
    end

    subgraph KnowledgeKernel["Knowledge Kernel Storage Layer"]
        BacklogItems["Kernel backlog items"]
        GraphDB["Configured graph backend"]
    end

    SyncGitHub --> BacklogItems
    SyncLinear --> BacklogItems
    SyncStatus --> BacklogItems
    ObsExtract -->|Structured output| ObsPopulate
    ObsPopulate --> GraphDB
```

---

## 2. External Tracker Synchronization (`zqk sync`)

### 2.1 Supported Trackers and Modes

`zqk sync` is a command group; running it without a subcommand only prints help. External tracker synchronization is available through the `github` and `linear` subcommands:

```bash
# GitHub: defaults to ingest; GITHUB_TOKEN may supply the token
zqk sync github --repo owner/repo
zqk sync github --repo owner/repo --direction push --dry-run
zqk sync github --repo owner/repo --direction both

# Linear: defaults to ingest; LINEAR_API_KEY may supply the API key
zqk sync linear --team ENG
zqk sync linear --team ENG --direction both --dry-run

# Report stored GitHub/Linear synchronization statistics
zqk sync status
```

Each tracker subcommand accepts `--direction ingest|push|both` and `--dry-run`. The root command does **not** accept `--adapter`, `--pull-only`, `--push-only`, or `--dry-run`.

### 2.2 External References and Jira

The GitHub and Linear adapters generate deterministic backlog-item IDs and set `origin_system`. `external_id`, `external_url`, and adapter metadata are internal synchronization data; they are not general schema fields that users can set on arbitrary `backlog_item` objects.

ZQK currently has no Jira adapter and no dedicated Jira-key field. Keep a Jira key in your team's existing descriptive/reference convention if needed, but do not expect `zqk sync` to read or update Jira. Do not use the GitHub or Linear commands as a Jira bridge.

All commands support the global `--format` option. Use `--format json` or `--format yaml` for automation.

---

## 3. Observer Agent Subsystem (`zqk observer`)

### 3.1 Go Code Extraction

The observer walks Go source and extracts functions, methods, types, and interfaces:

```bash
# Print structured extraction output
zqk observer extract --dir ./pkg/agentfeed
```

### 3.2 Graph Population

```bash
# Extract and create graph nodes and edges
zqk observer populate --dir .

# Add semantic intents and embeddings
zqk observer populate --dir . --semantic
```

`populate` requires a configured graph backend. The observer command group does not currently expose `status`, `scan`, `watch`, or `query` subcommands.

---

## 4. Verification & Testing Discipline

Before scripting either subsystem, verify the installed binary because command surfaces can change:

```bash
zqk sync --help
zqk sync github --help
zqk sync linear --help
zqk observer --help
```
