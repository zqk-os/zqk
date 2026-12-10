# CLI External Sync & Observer Agent Guide

Comprehensive guide to Knowledge Kernel workspace & external tracker synchronization (`zqk sync`) and Observer agent AST extraction, relationship mapping, and semantic graph projection (`zqk observer`) within the **ZQK Knowledge Kernel**.

---

## 1. System Overview & Architecture

The **Sync** and **Observer** CLI subsystems represent two vital sensory and convergence surfaces of the Knowledge Kernel:
- **`zqk sync`**: Synchronizes external project trackers (**GitHub Issues** and **Linear Tickets**) with Knowledge Kernel `backlog_item` objects (`zqk sync github|linear|status`), and refreshes built-in workspace specs, hooks, scheduler jobs, policies, prompts, and skills (`zqk sync all|specs|hooks`).
- **`zqk observer`**: Performs continuous AST parsing, semantic symbol extraction, structural graph reasoning, and codebase topology observation to feed active agent contexts.

```mermaid
flowchart TD
    subgraph SyncSubsystem["Sync Subsystem (cmd/zqk/sync)"]
        SyncGH["zqk sync github --repo <owner/repo>"]
        SyncLin["zqk sync linear --team <key>"]
        SyncStatus["zqk sync status"]
        SyncWorkspace["zqk sync all | specs | hooks"]
    end

    subgraph ObserverSubsystem["Observer Agent Subsystem (cmd/zqk/observer)"]
        ObsStatus["zqk observer status"]
        ObsScan["zqk observer scan"]
        ObsWatch["zqk observer watch"]
        ObsQuery["zqk observer query"]
        ObsExtract["AST & Symbol Extractor"]
    end

    subgraph KnowledgeKernel["Knowledge Kernel Storage Layer"]
        ProcessGraph["Kernel Graph & Backlog Items (.zqk/process/)"]
        GraphDB["Semantic Graph Database (Neo4j / Memgraph / Mock)"]
        EventsWAL["Audit & Event Log (.zqk/events/)"]
    end

    SyncGH -->|Ingest / Push / Both| ProcessGraph
    SyncLin -->|Ingest / Push / Both| ProcessGraph
    SyncStatus -->|Reads Synced Counts| ProcessGraph
    SyncWorkspace -->|Refreshes Built-ins| ProcessGraph
    ObsExtract -->|Emits Triples & Nodes| GraphDB
    ObsWatch -->|Subscribes to FS Events| ObsExtract
    ObsScan -->|Synchronous Repository Parse| ProcessGraph
    ObsQuery -->|Queries Semantic Topology| GraphDB
```

---

## 2. External Tracker & Workspace Synchronization (`zqk sync`)

### 2.1 Available Subcommands & Operational Modes

`zqk sync` exposes dedicated subcommands for each supported external tracker and workspace sync surface (`all`, `specs`, `hooks`, `github`, `linear`, `status`):

```bash
# Synchronize GitHub Issues (direction: ingest [default], push, or both)
zqk sync github --repo owner/repo
zqk sync github --repo owner/repo --direction push --dry-run
zqk sync github --repo owner/repo --direction both --token "$GITHUB_TOKEN"

# Synchronize Linear Tickets (direction: ingest [default], push, or both)
zqk sync linear --team ENG
zqk sync linear --team ENG --direction ingest --dry-run
zqk sync linear --team ENG --direction both --api-key "$LINEAR_API_KEY"

# Inspect synchronized GitHub/Linear counts and refresh the ambient issues snapshot
zqk sync status

# Refresh built-in workspace specs, git hooks, scheduler jobs, policies, prompts, and skills
zqk sync all
zqk sync all --dry-run
```

> **Note on Jira and other trackers:** There is currently no built-in Jira adapter. Only `github` and `linear` external tracker subcommands are implemented.

### 2.2 External Issue Key Tracking & Schema Invariants

- **How `zqk sync` tracks external keys:** The `backlog_item` schema does not declare a standalone `external_id` field. Instead, `KernelSyncStore` records the provider in `origin_system` (`github` or `linear`) and matches deterministic object IDs (`BLI-GH-<number>` for GitHub, `BLI-LIN-<key>` for Linear).
- **Tracking keys from other external trackers (e.g., Jira):** Until a dedicated adapter exists, teams tracking external issue keys on `backlog_item` or other work-pack objects should record them in `tags` (e.g., `jira:PROJ-123`), `related_features`, or the object `title`/`description`.
- **Fail-Closed Credential Gate:** `zqk sync github` requires `--token` or `GITHUB_TOKEN`, and `zqk sync linear` requires `--api-key` or `LINEAR_API_KEY` (unless `--dry-run` is passed). Missing credentials fail closed without mutating kernel storage.

---

## 3. Observer Agent Subsystem (`zqk observer`)

### 3.1 Codebase Scanning & Symbol Extraction

The observer inspects the repository AST, extracting packages, interfaces, structs, methods, and functions into structured nodes and edges:

```bash
# Check observer agent status, index health, and connection to graph backend
zqk observer status

# Perform a full AST extraction and graph update
zqk observer scan

# Filter scan to specific package paths or subdirectories
zqk observer scan --path ./pkg/agentfeed

# Inspect semantic query results for a symbol or relationship
zqk observer query --symbol RePrimeAgentContext
```

### 3.2 Continuous File Watcher Mode

In development and swarm orchestration environments, the observer runs as a background watcher:

```bash
# Start the observer daemon to monitor repository filesystem changes
zqk observer watch

# Run watcher with custom debouncing interval
zqk observer watch --debounce 500ms
```

### 3.3 Graph Backend Decoupling & Mock Provider

The observer supports both enterprise graph backends (Neo4j, Memgraph) and an in-memory mock provider for hermetic testing and air-gapped CI environments:

```bash
# Enable mock graph mode for automated test suites
export ZQK_GRAPH_ENABLED=true
export ZQK_MOCK_GRAPH=true
zqk observer status --format json
```

---

## 4. Verification & Testing Discipline

Both `cmd/zqk/sync` and `cmd/zqk/observer` meet strict continuous verification standards ($\ge 80\%$ statement coverage):
1. **Sync Test Suite (`sync_test.go`, `sync_extended_test.go`, `unified_sync_test.go`)**: Validates `github`, `linear`, `status`, `all`, `specs`, and `hooks` subcommands, `--direction` and `--dry-run` behavior, credential fail-closed checks, and structured output.
2. **Observer Test Suite (`observer_extended_test.go`)**: Validates root and subcommands (`status`, `scan`, `watch`, `query`), argument edge cases, mock graph activation, and missing repository safety invariants.
