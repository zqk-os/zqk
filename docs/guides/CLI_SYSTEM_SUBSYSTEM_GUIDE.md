# CLI System Subsystem & Health Operations Guide

## Overview

The ZQK System Subsystem (`cmd/zqk/system`) serves as the operational spine and gatekeeper of the Zen Quantum Kernel. It provides mission-critical tooling for continuous validation, automated remediation, strategic alignment, process lifecycle supervision, resource hygiene, and identity resolution.

Unlike transient chat harnesses that rely on ephemeral prompt context, ZQK models goals, requirements, criteria, test cases, and priority plans as persistent, cryptographically versioned objects within Content Addressable Storage (CAS). The System Subsystem is responsible for ensuring that this multi-tiered knowledge graph remains structurally valid, chronologically consistent, and aligned with organizational objectives.

---

## Subsystem Command Taxonomy

The `zqk system` parent command (with persistent flag `--allow-degraded` to allow scheduler-dependent commands when the scheduler daemon is stopped) exposes curated everyday subcommands in `zqk system --help` while keeping additional diagnostic and maintenance subcommands directly callable:

| Command | Category | Purpose | Primary Flags |
|---|---|---|---|
| `zqk system check` | Verification & Remediation | Multi-layer kernel validation and automated graph healing | `--incremental`, `--auto-remedy`, `--auto-fix`, `--dry-run`, `-f json\|yaml` |
| `zqk system doctor` | Unified Pre-Flight | Nine-dimension diagnostics (daemons, MCP, skills, alignment, hygiene, disk, broker, feed, docs) | `--check <list>`, `--fix`, `--strict`, `-f json\|yaml\|jsonl` |
| `zqk system align` | Strategic Alignment | Quantifies goal-to-work coverage and identifies alignment gaps | `--dashboard`, `--gaps`, `--goal <ID>`, `--score` |
| `zqk system status` | Observability | Displays project status, health state, active priority plan, and storage stats | `--verbose`, `-f json\|yaml` |
| `zqk system holon-status` | Ambient Telemetry | Reports active middle-brain holons, convergence scores, and ambient engine telemetry (also `zqk system holon status`) | `--engine`, `--json`, `-f table\|json\|yaml` |
| `zqk system service` | Infrastructure Lifecycle | Manages external service backends (e.g., MemGraph) | `start`, `stop`, `status`, `list` |
| `zqk system dashboard` | Strategic Radar | Real-time kernel vitality, metrics, and active jobs dashboard | `--watch <duration>` |
| `zqk system health-digest` | Executive Summary | Workspace health summary of alignment, search ROI, and LLM spend | `-f json\|yaml` |
| `zqk system metrics` | Command Performance | Aggregates execution timing, frequency, error rates, and timeouts | `--command`, `--filter`, `--summary`, `--all-time` |
| `zqk system whoami` | Identity & Seating | Inspects authenticated account (ACC), lane, roles, and permissions | `--format json\|yaml` |
| `zqk system quickstart` | Onboarding | Guided first-run environment and kernel onboarding check (alias: `quick-start`) | `-f, --format text\|json\|yaml` |
| `zqk system start-here` | Onboarding | Interactive walkthrough of object-first operational philosophy | None |
| `zqk system resource-hygiene` | Storage & OS Hygiene | Reaps stale locks, orphaned temps/processes, scorecards, aged logs, and metric chunks | `--dry-run`, `--reap-locks`, `--reap-temp`, `--reap-processes`, `--reap-scorecards`, `--reap-metrics`, `--enforce-retention`, `-f text\|json\|yaml` |
| `zqk system vendor-purge` | Vendor Session Hygiene | Dry-run planner for Antigravity/Cursor/Claude disposable paths; lists preserved vs candidates; fail-closed on unknown vendor | `--dry-run`, `--vendor`, `--os`, `--home`, `-f json\|yaml` |
| `zqk system vet-config` | Configuration Vetting | Asserts project configuration, brand settings, and storage roots | None |
| `zqk system check-policy` | Policy Compliance | Verifies repository policy compliance against kernel policies | `-f json\|yaml` |
| `zqk system validate` | Schema Validation | Validates one or more kernel objects against their schemas | `<id...>` |
| `zqk system truth-sentinel` | Integrity Sentinel | Runs the Truth Sentinel daemon or a one-shot audit | `--once` |
| `zqk system self-test` | Post-Install Probe | Bounded fast offline self-test of workspace, search, skills, and MCP | `-f json\|yaml` |

## Lifecycle, Sync & Reporting Subcommands

| Command | Category | Purpose | Primary Flags |
|---|---|---|---|
| `zqk system init` | Bootstrap | Initializes a new ZQK project workspace (supports `--seed <csnap>`, `--no-starter`) | `--force`, `--seed`, `--no-starter`, `--experienced`, `--on-conflict` |
| `zqk system starter-remove` | Cleanup | Atomically unlinks and removes `*-STARTER-COMMUNITY-001` starter spine objects | `--dry-run`, `--reason-code` |
| `zqk system snapshot-scenario` | Selective Export | Captures targeted objects and transitive ref closure into `.csnap` archives | `--kinds`, `--object-ids`, `--include-refs`, `--compress`, `--compressed-output` |
| `zqk system state-restore` | Selective Import | Restores full or partial `.csnap` archives with dry-run & conflict policy | `--input`, `--dry-run`, `--on-conflict skip\|overwrite\|error`, `--prune` |
| `zqk system agent-onboard` | Onboarding | Detects agent hosts, seeds default seating, and syncs directives | `--host`, `--dry-run` |
| `zqk system upgrade` | Post-Upgrade Sync | Refreshes specs, jobs, policies, hooks, recycles daemons, verifies MCP | `--dry-run`, `--no-recycle`, `--no-onboard`, `--self-test` |
| `zqk system sync` | Backend Sync | Syncs objects between backends or environments | `--dry-run` |
| `zqk system sync-git-hooks` | Hook Sync | Syncs git hook templates to the repository git hooks directory | `--force` |
| `zqk system sync-specs` | Spec Sync | Syncs built-in kernel and CLI specs from the current binary | `--dry-run` |
| `zqk system pre-commit` | Pre-Commit Checks | Aggregates and writes background pre-commit verification results | `--category` |
| `zqk system git` | Git Integration | Git commit analysis and integration with kernel work items | `--since` |
| `zqk system reports` | AI Metrics | Generates AI metrics reports (PCS, EDD, D&B) | `-f json\|yaml` |
| `zqk system improvement-report` | Program Review | Comparative analysis and prioritized improvement work items | `-f json\|yaml` |
| `zqk system completion` | Shell UX | Generates shell completion scripts (`bash`, `zsh`, `fish`, `powershell`) | `<shell>` |

---

## Core Architecture: 5-Layer Validation Model

The ZQK validation engine executes across a strict 5-layer hierarchy to detect structural anomalies, dangling references, lifecycle deviations, and physical storage degradation.

```mermaid
flowchart TD
    L0["Layer 0: CAS & Content Integrity<br/>(Hash verification, WAL sync, tombstone validation)"]
    L1["Layer 1: Schema & Syntactic Validity<br/>(Field completeness, type conformance, enum rules)"]
    L2["Layer 2: Lifecycle & State Transitions<br/>(Execution locks, Done-gates, state progression)"]
    L3["Layer 3: Semantic Graph & Traceability<br/>(Goal ↔ Plan ↔ Requirement ↔ Criteria ↔ BLI ↔ Test)"]
    L4["Layer 4: I/O Hygiene & Storage Telemetry<br/>(File descriptors, stale locks, journal compaction, disk quotas)"]

    L0 --> L1 --> L2 --> L3 --> L4
```

### Layer 0: CAS & Storage Integrity
- Validates SHA-256 hash digests against serialized object content in `.zqk/process/` and `.zqk/cas/`.
- Verifies write-ahead log (WAL) integrity and transactional replay status.
- Reclaims unreferenced blobs and repairs corrupted CAS index pointers.

### Layer 1: Schema & Syntactic Conformance
- Enforces JSON/YAML schema definitions for all core kernel entities (`goal`, `requirement`, `criteria`, `test_case`, `priority_plan`, `backlog_item`, `epic`).
- Asserts mandatory schema fields (e.g., `id`, `kind`, `title`, `status`, `created_at`).
- Rejects undeclared or mutated immutable system fields.

### Layer 2: Lifecycle & State Transitions
- Guards state machine transitions (`draft` → `in_progress` → `complete` / `archived`).
- Enforces execution-lock semantics: once a Priority Plan transitions to `in_progress`, its scope is frozen to prevent creeping scope stacking.
- Verifies Verification Done-Gates (VDS) before backlog items or requirements transition to `complete`.

### Layer 3: Semantic Graph & Strategic Traceability
- Validates 5-layer cascade consistency:
  $$\text{Organization} \rightarrow \text{Mission} \rightarrow \text{Vision} \rightarrow \text{Goal} \rightarrow \text{Priority Plan} \rightarrow \text{Requirement} \rightarrow \text{Criteria} \rightarrow \text{Backlog Item}$$
- Identifies dangling foreign-key references (`goal_refs`, `criteria_refs`, `priority_plan_ref`).
- Asserts the Three-Fold Proof invariant on requirements:
  1. Static Floor Invariant
  2. Operational Dynamic Proof
  3. Negative Adversarial Boundary

### Layer 4: I/O Hygiene & Storage Telemetry
- Inspects open file descriptor counts and system descriptor ceilings.
- Detects orphaned process locks (`.zqk/locks/*.lock`) exceeding timeout thresholds (default: 15 minutes).
- Analyzes disk footprint across WAL, metrics, logs, and telemetry caches.

---

## Automated Remediation Engine (`--auto-remedy` & `--auto-fix`)

The system check engine includes an automated remediation subsystem that repairs safe, deterministic discrepancies without manual intervention:

```bash
# Preview auto-remedy repairs without applying mutations
zqk system check --auto-remedy --dry-run

# Execute safe system remediation
zqk system check --auto-remedy
```

### Remediation Capabilities:
1. **Stale Lock Pruning**: Safely removes abandoned process locks where the holding PID is no longer alive.
2. **Schema Default Injection**: Fills missing optional fields with canonical defaults (e.g., initial revision, zeroed counters).
3. **Orphaned Temp Cleanup**: Reaps abandoned staging files in `.zqk/tmp/` older than the grace period.
4. **CAS Index Resynchronization**: Rebuilds memory and disk index lookup maps from Content Addressable Storage.

---

## Strategic Alignment Scoring (`zqk system align`)

The alignment engine verifies that in-flight execution directly traces to declared strategic compasses:

$$\text{Alignment Score} = \left(\frac{\text{Work Items with Valid Goal References}}{\text{Total Active Work Items}}\right) \times 100$$

### Alignment Dashboard

```bash
zqk system align --dashboard
```

```
SYSTEM ALIGNMENT DASHBOARD
=============================================================================
METRIC                  VALUE           DETAILS
Overall Alignment       94.2 / 100      Aggregate system score
Goal Coverage           94.2%           65 of 69 items aligned
Goals Defined           8               Total active strategic goals
Alignment Gaps          4               Items missing goal alignment
```

### Scripting & Automated Gateways

```bash
# Extract numeric score only for CI gating (e.g. require >= 85.0)
SCORE=$(zqk system align --score)
```

---

## Service Management Subsystem (`zqk system service`)

The `zqk system service` command provides decoupled supervision for external dependencies required by graph analysis engines:

- **MemGraph Backend**: Controls the high-performance property graph database used for topological AST and ontology relationship traversing.
- **Pluggable Adapters**: Supports direct Docker-managed containers and host-native process supervisors via the decoupled `service.Manager` abstraction.

```bash
# Check service health
zqk system service status memgraph

# Start background service container
zqk system service start memgraph

# List registered service adapters
zqk system service list
```

---

## Observability & Command Metrics (`zqk system metrics`)

ZQK continuously tracks CLI command execution telemetry to prevent performance regression and detect transient failures:

- **Baseline Comparison**: Compares live execution against established baseline thresholds.
- **Failure & Timeout Accounting**: Highlights commands exhibiting non-zero exit codes or deadline timeouts.
- **Historical Analysis**: Aggregates trends across daily metric rolling windows.

```bash
# View command execution summary
zqk system metrics --summary

# Inspect slow commands taking > 10 seconds
zqk system metrics --filter slow
```

---

## Unified Pre-Flight Diagnostics (`zqk system doctor`)

`zqk system doctor` runs a fast, read-only pre-flight health check across nine workspace dimensions. Use `--check <list>` (comma-separated or repeatable) to scope checks, `--strict` to exit non-zero on warnings for CI gating, and `--fix` to apply safe project-local remediations and re-verify.

| Dimension | Scope | `--fix` Auto-Remediation | Manual Remediation |
|---|---|---|---|
| `daemons` | Overseer status, enabled daemons, stale binary detection | Yes (`daemon recycle`) | `zqk daemon recycle` |
| `mcp` | Project-local `.mcp.json` configuration and launcher health | No (never mutates IDE configs) | `zqk mcp doctor` |
| `skills` | Workspace skill pack cryptographic seal verification | No (preserves seal integrity) | `zqk skill verify --all` |
| `alignment` | Strategic alignment cache freshness (<= 30m) and score (>= 90%) | Yes (refreshes alignment cache) | `zqk system align` |
| `hygiene` | Stale locks, orphaned temps, and in-project `auditor.priv` exposure | Yes (reaps locks/temps; `--migrate-auditor-key` for key) | `zqk system resource-hygiene` |
| `disk` | Workspace filesystem capacity warn/fail thresholds | No | Free disk space / clean caches |
| `broker` | Local capability broker socket permissions, grant store, and audit hash chain | No | `zqk broker doctor` |
| `feed` | Agent feed JSONL integrity and bridge DLQ depth (`dlq_depth == 0`) | No | `zqk feed doctor` / `zqk feed bridge dlq-list` |
| `docs` | Shipped `doc_entry` cryptographic seal integrity and target existence | Yes (`docman verify --auto-seal`) | `zqk docman verify --auto-seal` |

---

## System Diagnostics & Structured Output Parity

Core health, ambient telemetry, and hygiene subcommands emit machine-readable JSON and YAML reports for CI pipelines and autonomous agent loops:

```bash
# Run the 9-point diagnostic suite (daemons, mcp, skills, alignment, hygiene, disk, broker, feed, docs)
zqk system doctor
zqk system doctor --check broker,feed,docs --strict -f yaml
zqk system doctor --fix -f json

# Fast sub-second incremental CAS membrane check in YAML
zqk system check --incremental -f yaml

# Middle-brain holon and ambient engine telemetry in structured YAML or JSON
zqk system holon-status -f yaml
zqk system holon-status --engine -f yaml
zqk system holon-status --json

# Dry-run resource hygiene audit (thresholds: --lock-threshold 15m, --temp-threshold 30m, --log-max-age 48h, --log-max-size 10MB, --metrics-max-age 14d)
zqk system resource-hygiene --dry-run -f yaml

# Onboarding quickstart in structured YAML or JSON
zqk system quickstart -f yaml
```

---

## Selective Object Transfer & Kernel Seeding

ZQK supports portable selective export and import of reusable kernel objects (such as house-standard `policy`, `agent_skill`, and `persona` objects) across projects without copying project-specific plans or backlog items:

```bash
# 1. Export selected kinds with transitive reference closure into a portable .csnap archive
zqk system snapshot-scenario \
  --kinds policy,agent_skill,persona \
  --include-refs \
  --compress \
  --compressed-output house-standards.csnap

# 2. Preview import impact against a target kernel without modifying storage
zqk system state-restore \
  --input house-standards.csnap \
  --dry-run \
  --on-conflict skip \
  --format json

# 3. Apply selective import with explicit conflict policy (skip | overwrite | error)
zqk system state-restore --input house-standards.csnap --on-conflict skip

# 4. Or seed a brand-new project in one step (applies archive + runs agent-onboard host projection)
zqk init --seed house-standards.csnap --on-conflict skip
```

### Conflict Policies & Target-Aware Reference Diagnostics
- **`skip`**: Preserves existing target objects and creates only missing IDs.
- **`overwrite`** (default): Updates existing target objects and creates missing IDs.
- **`error`**: Fails fast before mutating any object if any incoming ID already exists in the target kernel.
- **Target-Aware Reference Closure**: External references outside the partial snapshot are checked against the target kernel, separating `resolved_in_target_refs` from truly unresolved `missing_refs` (with per-source `missing_ref_diagnostics`).

---

## Starter Spine Opt-Out & Teardown

Experienced users and CI automation can initialize a clean kernel without seeding the `*-STARTER-COMMUNITY-001` onboarding spine, or cleanly remove an existing starter spine later:

```bash
# Initialize without starter objects (single invocation)
zqk init --no-starter        # or: zqk system init --experienced

# Opt out of starter seeding across all newly initialized projects
mkdir -p ~/.config/zqk
printf 'init:\n  no_starter: true\n' > ~/.config/zqk/config.yaml

# Preview or execute atomic starter spine removal (unlinks user refs first)
zqk system starter-remove --dry-run --format json
zqk system starter-remove
```

`zqk system starter-remove` unlinks references to `*-STARTER-COMMUNITY-001` from any non-starter user objects, breaks the internal starter test-case cycle, deletes all canonical starter objects (including `ORG-STARTER-COMMUNITY-001`), flushes listing indexes, and refreshes materialized views so `zqk system check` and `zqk workflow whats-next` stay warning-free.

---

## Init Durability, Resume, and Lite Workspaces

`zqk init` seeds about 1,400 files. While it seeds them, init holds back the per-write fsync on ID sequence files (on macOS `fsync` is a slow `F_FULLFSYNC`). Each sequence file is opened once, allocations stay `flock`-serialized, and init issues one durability barrier at the end. Writes outside init keep their per-write durability.

```bash
zqk init                     # greenfield; writes .zqk/state/init_incomplete.json until the final barrier succeeds
# interrupted (Ctrl-C, kill, crash, power loss)?
zqk init                     # resumes and rewrites init-owned files instead of "project already initialized"
```

- **Fail-closed barrier**: if the final barrier fails, init exits non-zero with `init durability barrier failed; re-run init to resume` and leaves the marker in place.
- **Watchdog-safe**: the barrier ignores cancellation from the CLI idle watchdog but is bounded by a 2-minute timeout.
- **Lite workspaces**: `zqk init --lite` seeds no Knowledge Kernel. Kernel commands such as `zqk new goal`, `zqk object list`, and `zqk system check` exit non-zero with `ZQK Lite workspace has no Knowledge Kernel` and point at `zqk init --merge`, which expands the workspace in place. `zqk grep` keeps working.

---

## Verification & Statement Coverage Invariant

The `cmd/zqk/system` package adheres to strict quality and testing invariants:
- **Statement Coverage Target**: Elevated and maintained toward $\ge 80.0\%$.
- **Zero Swallowed Errors**: Error returns are never discarded (`_ = ...` is forbidden); all errors must be checked via `if err != nil` or `require.NoError`.
- **Bounded Function Length**: Test and production helper functions must not exceed 100 lines.
- **Process Isolation**: All unit and integration tests execute against dedicated temporary workspaces created via `t.TempDir()`, preventing cross-test pollution or modification of host configurations.
