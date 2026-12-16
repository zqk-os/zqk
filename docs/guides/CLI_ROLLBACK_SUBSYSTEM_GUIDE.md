# CLI Rollback Subsystem Architectural Guide

Comprehensive architectural documentation for the **CLI Rollback Subsystem**, snapshot point storage model, quick-path point restoration, deep-path change journal reconstruction, scope reference resolution, and retention pruning mechanics within the **ZQK Knowledge Kernel**.

---

## 1. Architectural Overview & Design Principles

The **ZQK Rollback Subsystem** (`cmd/zqk/rollback` and `pkg/rollback`) provides a dual-tiered, state-recovery and point-in-time restoration framework for the Knowledge Kernel. Complex multi-agent workflows, autonomous sprint transitions, and batch lifecycle operations inevitably face edge failures, network disruptions, or abortive operations. The rollback subsystem ensures repository state integrity by guaranteeing that any mutating lifecycle transition can be reverted safely and deterministically.

```mermaid
flowchart TD
    subgraph MutationTrigger["Lifecycle / Operational Trigger"]
        TransitionReq["Lifecycle Transition Request\n(e.g., status flip: complete)"]
        PreSnapshot["Pre-Transition Graph Snapshot\n(rollback.Capture)"]
    end

    subgraph StoragePlane["Storage & WAL Plane"]
        RollbackWAL["Rollback Store (Append-Only JSONL)\n.zqk/wal/rollback_points"]
        ObjectStore["Object Storage Provider\n(.zqk/process)"]
        ChangeJournal["Change Journal Entries\n(kind: change_journal_entry)"]
    end

    subgraph RollbackCLI["CLI Rollback Subsystem (cmd/zqk/rollback)"]
        CmdList["zqk rollback list\n(Filter by --last, --within)"]
        CmdInspect["zqk rollback inspect <point-id>\n(Inventory, Metadata & SHA-256)"]
        CmdVerify["zqk rollback verify [point-id]\n(Integrity & Corruption Audit)"]
        CmdApply["zqk rollback apply <point-id>\n(Quick-Path Restoration)"]
        CmdReconstruct["zqk rollback reconstruct\n(Deep-Path Reconstruction)"]
        CmdRetain["zqk rollback retain\n(WAL Pruning & Compaction)"]
    end

    TransitionReq -->|captures status-relevant graph| PreSnapshot
    PreSnapshot -->|appends point| RollbackWAL
    TransitionReq -->|executes mutation| ObjectStore
    ObjectStore -->|records delta entry| ChangeJournal

    CmdList -->|reads point metadata| RollbackWAL
    CmdInspect -->|reads inventory & computes SHA-256| RollbackWAL
    CmdVerify -->|audits JSON, schema & digests| RollbackWAL
    CmdApply -->|1. reads point states| RollbackWAL
    CmdApply -->|2. writes original state| ObjectStore

    CmdReconstruct -->|1. resolves scope graph| ObjectStore
    CmdReconstruct -->|2. reads inverse deltas| ChangeJournal
    CmdReconstruct -->|3. reconstructs & updates| ObjectStore

    CmdRetain -->|trims old points by age/count| RollbackWAL
```

### Core Design Principles

1. **Dual-Tiered Recovery (Quick-Path vs. Deep-Path)**:
   - **Quick-Path (`apply`)**: High-speed, $O(1)$ snapshot application. Prior to executing risky lifecycle status transitions, the orchestrator serializes the status-relevant subgraph into an append-only WAL. Restoring an in-retention point is a direct write back into object storage.
   - **Deep-Path (`reconstruct`)**: Beyond-threshold historical reconstruction. If a point has been pruned by retention policies or if arbitrary point-in-time recovery is required, the kernel queries individual `change_journal_entry` deltas and rolls back mutations in reverse chronological order.
2. **Atomic Graph Scoping**: Rollback snapshots never capture arbitrary disjoint subsets; they capture the complete **status-relevant graph** (e.g. a `priority_plan` alongside all child `backlog_item` nodes tied to that plan). Reversion restores relational consistency across the entire execution boundary.
3. **Fail-Safe Observability & Guidance**: If an operator or automated agent attempts to `apply` a point that was pruned from the WAL, the subsystem intercepts the `not found` condition and automatically outputs a canonical CLI suggestion rewriting the request into a deep-path `reconstruct` invocation.
4. **Append-Only WAL & Atomic Compaction**: The rollback store operates as a strict, sync-guaranteed append-only log under `.zqk/wal/rollback_points`. Pruning (`retain`) writes to a temporary file (`.tmp`) before performing an atomic file rename, preventing corrupt states during unexpected power or process termination.

---

## 2. Command Taxonomy & Architecture

The CLI rollback subsystem resides in `cmd/zqk/rollback` and conforms to standard ZQK command builder patterns.

```
cmd/zqk/rollback/
├── rollback.go                      # Root & list/apply/reconstruct/retain command wiring
├── inspect_verify.go                # Snapshot inspection (inspect) & integrity auditing (verify) CLI
├── inspect_verify_test.go           # Unit & adversarial tests for inspect/verify (table|json|yaml)
├── rollback_test.go                 # Base command hierarchy verification
├── rollback_extended_test.go        # Project initialization and baseline integration tests
├── rollback_safety_test.go          # Input validation and traversal guard tests
└── rollback_command_paths_test.go   # Comprehensive command path verification suite
```

### 2.1 Subcommand Matrix

| Command | Arguments | Flags | Description |
| :--- | :--- | :--- | :--- |
| `zqk rollback` | None | `-f, --format <json\|yaml\|table>` | Root command group and help dispatcher. |
| `zqk rollback list` | None | `--last <int>`, `--within <duration>`, `-f, --format <fmt>` | Lists stored snapshot points with timestamp and scope metadata. |
| `zqk rollback inspect` | `<point-id>` | `-f, --format <fmt>` | Inspects a stored snapshot point and reports timestamp, scope, reason, object inventory (IDs/kinds), metadata, and deterministic SHA-256 digest. |
| `zqk rollback verify` | `[point-id]` | `-f, --format <fmt>` | Audits a single rollback point or all stored snapshots for readability, valid JSON, required schema fields, and SHA-256 digest integrity. |
| `zqk rollback apply` | `<point-id>` | `-f, --format <fmt>` | Reapplies captured object states from a stored snapshot point (quick path). |
| `zqk rollback reconstruct` | None | `--scope-id <kind:id:toStatus>`, `--timestamp <RFC3339>`, `[--scope-type <type>]`, `-f, --format <fmt>` | Reconstructs state at target timestamp using change journal inverse deltas (deep path). |
| `zqk rollback retain` | None | `-f, --format <fmt>` | Trims the rollback WAL based on configured retention count and duration limits. |

### 2.2 Command Construction & Context Binding

Each command is constructed using builder primitives from `pkg/cli/bldr_cli_cmd_v1` (generated from `.zqk/cli/specs/rollback_command.yaml` and `.zqk/cli/specs/rollback/*_command.yaml`) with explicit flag validation:

```go
func NewRollbackCmd() *cobra.Command {
    cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewRollbackCommandBuilder(), &cobra.Command{
        Use:   "rollback",
        Short: "List, inspect, verify, and apply rollback points (lifecycle/maintenance snapshots)",
        Long:  "List rollback points, inspect snapshot inventory/digests, verify snapshot integrity, apply a stored point (quick path), reconstruct state at a timestamp (beyond-threshold path), or trim the store (retain).",
    })
    cmd.PersistentFlags().StringP("format", "f", "", "Output format (json, yaml, table)")
    cmd.AddCommand(newListCmd())
    cmd.AddCommand(newInspectCmd())
    cmd.AddCommand(newVerifyCmd())
    cmd.AddCommand(newApplyCmd())
    cmd.AddCommand(newReconstructCmd())
    cmd.AddCommand(newRetainCmd())
    return cmd
}
```

---

## 3. Snapshot Point Storage Model

Rollback points are stored on disk in the project data directory under `.zqk/wal/rollback_points`.

```
<project_root>/
└── .zqk/
    ├── wal/
    │   └── rollback_points          # Append-only JSONL format
    └── process/                     # Primary CAS object storage
```

### 3.1 Point Structure & Schema

Each entry in `rollback_points` is a single serialized JSON object separated by a newline (`\n`):

```json
{
  "id": "rb-20261020-051103.123456789",
  "timestamp": "2026-10-20T05:11:03.123456789Z",
  "scope_type": "lifecycle",
  "scope_id": "priority_plan:PRI-COMMUNITY-001:complete",
  "object_states": [
    {
      "id": "PRI-COMMUNITY-001",
      "kind": "priority_plan",
      "state": {
        "id": "PRI-COMMUNITY-001",
        "kind": "priority_plan",
        "title": "Subsystem Execution Batch",
        "status": "in_progress",
        "created_at": "2026-10-20T04:00:00Z",
        "updated_at": "2026-10-20T05:00:00Z"
      }
    },
    {
      "id": "BLI-COMMUNITY-001",
      "kind": "backlog_item",
      "state": {
        "id": "BLI-COMMUNITY-001",
        "kind": "backlog_item",
        "title": "Elevate rollback test coverage",
        "status": "in_progress",
        "priority_plan_ref": "PRI-COMMUNITY-001"
      }
    }
  ]
}
```

### 3.2 Storage Invariants & Concurrency

- **Line Boundary Limit**: The store enforces `maxRollbackLineSize = 2 MiB` per point to guard against unbounded memory consumption during WAL line scanning.
- **Thread Safety**: Concurrent access to the WAL is mediated by an exclusive read-write lock (`sync.RWMutex`). Append and Retain operations acquire write locks; List and Get acquire read locks. All lock operations record structured trace logging via `logging.GetLockLoggerFromProfile`.
- **Durability (`fsync`)**: Every append operation explicitly invokes `file.Sync()` prior to releasing the lock, ensuring snapshots reach non-volatile media before lifecycle mutations commence.

---

## 4. Recovery Mechanics: Quick-Path vs. Deep-Path

```mermaid
sequenceDiagram
    autonumber
    actor Operator as Operator / Agent
    participant CLI as zqk rollback
    participant WAL as Rollback WAL (.zqk/wal)
    participant Storage as Object Storage Provider
    participant Journal as Change Journal

    alt Quick-Path (Point in WAL)
        Operator->>CLI: zqk rollback apply RBK-DEMO-001
        CLI->>WAL: Get(RBK-DEMO-001)
        WAL-->>CLI: Return RollbackPoint (object_states)
        loop For Each Object State
            CLI->>Storage: Update(ctx, obj.ID, obj.State)
        end
        CLI-->>Operator: {"applied": "RBK-DEMO-001"}
    else Deep-Path (Pruned Point / Historical Reconstruction)
        Operator->>CLI: zqk rollback reconstruct --scope-id priority_plan:PRI-COMMUNITY-001:complete --timestamp 2026-10-20T05:00:00Z
        CLI->>Storage: lifecycle.RecomputeRefsFromScope(ctx, scopeType, scopeID)
        Storage-->>CLI: refs = [PRI-COMMUNITY-001, BLI-COMMUNITY-001]
        loop For Each Ref
            CLI->>Storage: Read(ctx, ref.ID)
            Storage-->>CLI: currentObj
            CLI->>Journal: ReconstructStateAtTimestamp(currentObj, targetTimestamp)
            Journal-->>CLI: reconstructedState
            CLI->>Storage: Update(ctx, ref.ID, reconstructedState)
        end
        CLI-->>Operator: {"reconstructed": true, "object_count": 2}
    end
```

### 4.1 Quick-Path Restoration (`zqk rollback apply`)

When a rollback point exists in the WAL:
1. `resolveRollbackStorageAndContext` validates the current ZQK project root and retrieves the configured `ObjectStorageProvider`.
2. `rollback.Get(projectRoot, pointID)` deserializes the point from the WAL.
3. For each object in `p.ObjectStates`, `provider.Update(ctx, secCtx, obj.ID, obj.State)` replaces the live storage record with the captured state.
4. Returns output indicating success (`{"applied": "<point_id>"}`).

### 4.2 Deep-Path Reconstruction (`zqk rollback reconstruct`)

When a point has been trimmed by retention or when recovering to an explicit historical timestamp:
1. **Scope Parsing & Graph Discovery**: `lifecycle.RecomputeRefsFromScope` parses `--scope-id` (`kind:id:toStatus`). If `kind` is `priority_plan`, it queries all child `backlog_item` objects having `priority_plan_ref == id`.
2. **Current State Retrieval**: For each reference, the provider reads the current state from disk.
3. **Change Journal Inversion**: `storage.ReconstructStateAtTimestamp` queries all `change_journal_entry` records for `kind:id` created *after* the target timestamp, sorted descending by `created_at`. It rolls back each recorded delta in reverse chronological order.
4. **State Persistence**: The reconstructed state is applied to storage via `provider.Update`.
5. **Output**: Renders confirmation with scope details, target timestamp, and count of restored objects (`{"reconstructed": true, "object_count": N}`).

---

## 5. Scope Reference Resolution

Scope strings identify the boundary of state captured during lifecycle operations.

### Scope Format: `kind:id:toStatus`

Examples:
- `backlog_item:BLI-COMMUNITY-001:complete`: Resolves to a single reference (`[backlog_item:BLI-COMMUNITY-001]`).
- `priority_plan:PRI-COMMUNITY-001:complete`: Resolves to a graph containing the priority plan itself plus all child backlog items linked via `priority_plan_ref`.

```go
func RecomputeRefsFromScope(ctx context.Context, scopeType, scopeID string, provider storage.ObjectStorageProvider) []rollback.ObjectRef {
    if provider == nil || scopeType != rollback.ScopeTypeLifecycle || scopeID == "" {
        return nil
    }
    parts := strings.SplitN(scopeID, ":", 3)
    if len(parts) < 3 {
        return nil
    }
    kind, id, toStatus := parts[0], parts[1], parts[2]
    return StatusRelevantRefs(ctx, provider, TransitionRequest{Kind: kind, ID: id, ToStatus: toStatus})
}
```

---

## 6. Retention Pruning Mechanics (`zqk rollback retain`)

To prevent unbounded disk growth, the rollback store supports periodic trimming.

### 6.1 Configuration Parameters

Configured via `rollback.Config` (`pkg/rollback/config.go`):
- `RetainCount`: Maximum number of recent points to keep (default: 50).
- `RetainDuration`: Maximum age of points to keep (default: 168h / 7 days).

### 6.2 Atomic Compaction Procedure

```mermaid
flowchart LR
    WAL["Existing WAL\nrollback_points"] -->|Scan & Filter| TempFile["Temporary File\nrollback_points.tmp"]
    TempFile -->|Flush & Sync| SyncedTemp["Synced Temp File"]
    SyncedTemp -->|Atomic Rename| WAL
```

1. Acquires exclusive write lock on `Store.mu`.
2. Scans `rollback_points` line by line.
3. Applies retention filters (keeps the most recent $N$ points within duration cutoff).
4. Streams retained records to `rollback_points.tmp`.
5. Calls `f.Sync()` on the temporary file and closes it.
6. Atomically moves `rollback_points.tmp` over `rollback_points` (`fileutil.Rename`).
7. Releases write lock.

---

## 7. Snapshot Inspection (`inspect`) & Integrity Verification (`verify`)

Before applying a rollback snapshot to production or shared repository state, operators and automated agents should inspect the target snapshot's object inventory and audit the rollback WAL for corruption.

### 7.1 Deterministic Canonical SHA-256 Digest

`pkg/rollback.ComputePointDigest` computes a deterministic 64-character hex SHA-256 digest over the canonical JSON encoding of a `RollbackPoint` (`id`, UTC `ts`, `scope_type`, `scope_id`, `object_states`, and `metadata` excluding any self-referential `metadata.sha256` key).

- If a snapshot includes `metadata.sha256`, both `inspect` and `verify` validate that the computed canonical digest matches the recorded digest (normalizing optional `sha256:` prefixes).
- Any payload tampering or digest mismatch fails closed immediately.

### 7.2 Output JSON Schemas

#### `zqk rollback inspect <point-id> --format json`

```json
{
  "id": "rb-20261216-030405.000000000",
  "timestamp": "2026-12-16T03:04:05Z",
  "scope_type": "lifecycle",
  "scope_id": "priority_plan:PRI-CLI-001:complete",
  "reason": "pre-release snapshot",
  "object_count": 2,
  "affected_ids": ["PRI-CLI-001", "BLI-CLI-001"],
  "objects": [
    {"id": "PRI-CLI-001", "kind": "priority_plan"},
    {"id": "BLI-CLI-001", "kind": "backlog_item"}
  ],
  "sha256": "a3f1...64-hex-chars...",
  "metadata": {
    "reason": "pre-release snapshot"
  }
}
```

#### `zqk rollback verify [point-id] --format json`

```json
{
  "valid": true,
  "target_point_id": "rb-20261216-030405.000000000",
  "total_points": 1,
  "valid_points": 1,
  "invalid_points": 0,
  "corrupt_lines": 0,
  "results": [
    {
      "id": "rb-20261216-030405.000000000",
      "line": 1,
      "timestamp": "2026-12-16T03:04:05Z",
      "scope_type": "lifecycle",
      "scope_id": "priority_plan:PRI-CLI-001:complete",
      "object_count": 2,
      "sha256": "a3f1...64-hex-chars...",
      "valid": true
    }
  ]
}
```

### 7.3 Exit Codes & Fail-Closed Diagnostics

| Condition | Exit Code | Behavior |
| :--- | :--- | :--- |
| Valid inspection or all verified points pass | `0` | Emits structured `InspectReport` or `VerifyReport` in `table`, `json`, or `yaml`. |
| Corrupt JSON line, schema defect, or SHA-256 mismatch (`verify`) | `1` (non-zero) | Emits the full structured `VerifyReport` with `valid: false` and per-line `errors` to stdout, then returns a non-zero diagnostic error. |
| Unknown `<point-id>` | `1` (non-zero) | Fails closed with `rollback point not found: <point-id>` (appending corrupt-line count if the WAL contains unreadable lines). |
| Missing or traversal `<point-id>` (`..`, `/`, `\`, `\x00`) | `1` (non-zero) | Fails closed immediately before touching the WAL. |
| Unreadable store (e.g., permission denied or directory conflict) | `1` (non-zero) | Fails closed with the underlying storage I/O error. |

### 7.4 Recommended Pre-Apply Recovery Workflow

1. **Discover**: Run `zqk rollback list --last 10` to locate candidate rollback point IDs.
2. **Inspect**: Run `zqk rollback inspect <point-id> --format json` to confirm affected object IDs, kinds, reason, and SHA-256 digest.
3. **Verify**: Run `zqk rollback verify <point-id>` (or `zqk rollback verify` for a full WAL audit) to confirm zero corruption before mutating storage.
4. **Restore**: Execute `zqk rollback apply <point-id>` (quick path) or fall back to `zqk rollback reconstruct --scope-id <kind:id:toStatus> --timestamp <RFC3339>` if the point was pruned or corrupted.

---

## 8. Safety Invariants & Boundary Guards

### The Three-Fold Proof Model

1. **Static Floor Invariant**:
   - The WAL path is strictly bounded under `.zqk/wal/rollback_points`.
   - Line length cannot exceed 2 MiB (`maxRollbackLineSize`).
   - Objects cannot be reconstructed backwards beyond their inception (`created_at` timestamp).
   - CLI specs (`.zqk/cli/specs/rollback/{list,inspect,verify,apply,reconstruct,retain}_command.yaml`) and generated builders (`pkg/cli/bldr_cli_cmd_v1/rollback_*`) maintain 100% `config_sync` parity.
2. **Operational Dynamic Proof**:
   - `apply` operations must be completely idempotent: applying the same point $N$ times leaves the object storage in the exact captured state.
   - `fsync` must succeed before a rollback point ID is returned to the lifecycle caller.
   - `inspect` and `verify` produce deterministic canonical SHA-256 digests across `table`, `json`, and `yaml` output formats.
3. **Negative Adversarial Boundary**:
   - Missing arguments, path traversal IDs (`../`, `/`, `\`), or malformed durations (e.g. `--within invalid`) fail-closed immediately without side-effects.
   - Truncated/corrupted JSON lines, schema violations (zero timestamp, nil object state), or `metadata.sha256` mismatches fail closed with non-zero exit codes and structured diagnostic findings.
   - Non-existent or pruned point lookups return a helpful canonical recommendation:
     ```
     rollback point not found: RBK-DEMO-001 (if pruned, use: zqk rollback reconstruct --scope-id <kind:id:toStatus> --timestamp <RFC3339>)
     ```
   - Concurrent reads during compaction receive consistent views without partial reads or file truncation errors.

---

## 9. Operational Walkthrough & Concrete Invocations

### 9.1 Listing Available Rollback Points

```bash
# List all rollback points in tabular view
zqk rollback list

# List points formatted as JSON
zqk rollback list --format json

# Filter for the last 5 points created in the past 24 hours
zqk rollback list --last 5 --within 24h
```

### 9.2 Inspecting a Rollback Point

```bash
# Inspect object inventory, metadata, and SHA-256 digest in table format
zqk rollback inspect rb-20261020-051103.123456789

# Inspect in JSON or YAML format
zqk rollback inspect rb-20261020-051103.123456789 --format json
zqk rollback inspect rb-20261020-051103.123456789 -f yaml
```

### 9.3 Verifying Snapshot Integrity

```bash
# Audit all stored rollback points in the WAL
zqk rollback verify --format json

# Verify a single rollback point before applying
zqk rollback verify rb-20261020-051103.123456789 --format yaml
```

### 9.4 Applying a Point (Quick Path)

```bash
# Apply a specific snapshot point
zqk rollback apply rb-20261020-051103.123456789

# Output:
# {"applied": "rb-20261020-051103.123456789"}
```

### 9.5 Reconstructing State from Change Journal (Deep Path)

```bash
# Reconstruct a backlog item's state before a bad transition
zqk rollback reconstruct \
  --scope-type lifecycle \
  --scope-id backlog_item:BLI-COMMUNITY-001:planned \
  --timestamp 2026-10-20T04:30:00Z \
  --format json

# Output:
# {
#   "object_count": 1,
#   "reconstructed": true,
#   "scope_id": "backlog_item:BLI-COMMUNITY-001:planned",
#   "scope_type": "lifecycle",
#   "timestamp": "2026-10-20T04:30:00Z"
# }
```

### 9.6 Pruning Old Points

```bash
# Run store retention compaction
zqk rollback retain --format json

# Output:
# {"retained": true}
```
