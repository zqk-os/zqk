# Multi-Cluster Split-Brain Detection & Quorum Reconciliation

## 1. Overview

In multi-cluster ZQK agent swarms, network partitions can isolate clusters so that each partition independently advances local state. Without deterministic causality tracking and quorum arbitration, partition healing risks silent divergence, minority-partition overwrites, or partial state corruption.

The `pkg/consensus` split-brain reconciliation subsystem provides three composable layers:

1. **Vector Clock Fork Detection** ([vector_clock.go](../../pkg/consensus/vector_clock.go), [fork_detector.go](../../pkg/consensus/fork_detector.go)) — tracks per-node logical clocks across cluster partitions and detects both concurrent causal histories (`CausalConcurrent`) and same-clock state hash equivocation (`CausalEqual` with divergent `StateHash`).
2. **Quorum-Arbitrated Reconciliation** ([reconciler.go](../../pkg/consensus/reconciler.go)) — enforces strict majority quorum (`(totalNodes/2)+1`), rejects voter equivocation across conflicting hashes, applies deterministic tie-breaking, and synthesizes a dominating `HealedClock`.
3. **Transactional Rollback & Telemetry** ([rollback_telemetry.go](../../pkg/consensus/rollback_telemetry.go)) — wraps state application in a checkpoint/restore boundary so sub-quorum rejections perform zero mutations and apply failures automatically roll back byte-for-byte.

## 2. Pipeline Architecture

```mermaid
flowchart TD
    A["Partition States (ClusterID, PartitionID, StateHash, VectorClock)"] --> B["ForkDetector.RecordPartitionState"]
    B --> C["ForkDetector.DetectForks"]
    C -->|"CausalConcurrent or Same-Clock Equivocation"| D["TransactionalReconciler.ReconcileWithRollback"]
    D --> E["StateStore.Snapshot (Pre-Reconciliation Checkpoint)"]
    E --> F["SplitBrainReconciler.ArbitrateFork"]
    F -->|"Sub-Quorum or Equivocation"| G["Fail Closed: Zero Mutation + Telemetry Increment"]
    F -->|"Quorum Winner + HealedClock"| H["StateStore.Apply"]
    H -->|"Apply Error"| I["StateStore.Restore (Byte-for-Byte Rollback)"]
    I -->|"Restore OK"| J["ErrRollbackRequired + RollbacksExecuted++"]
    I -->|"Restore Failed"| K["ErrRollbackFailed + RollbackFailures++"]
    H -->|"Apply OK"| L["Committed State + ReconciliationsSucceeded++"]
```

## 3. Deterministic Arbitration Rules

When `SplitBrainReconciler.ArbitrateFork` evaluates a batch of `ForkProposal` candidates:

1. **Context & Topology Guard**: Fails closed on canceled contexts (`ctx.Err()`) or invalid topology (`totalNodes < 1`).
2. **Voter Deduplication & Anti-Equivocation**: Duplicate voters for the same `StateHash` are deduplicated across proposals. If the same voter signs two different `StateHash` values in the same arbitration round, arbitration immediately fails closed with `ErrVoterEquivocation`.
3. **Strict Majority Quorum**: A candidate is eligible only if its deduplicated voter count satisfies `votes >= (totalNodes/2) + 1`. If no candidate qualifies, arbitration fails closed with `ErrQuorumShortfall`.
4. **Deterministic Tie-Breaking**: Among quorum-eligible candidates, the winner is selected by:
   - Highest deduplicated vote count (`votes`)
   - Highest `Epoch` (`epoch`)
   - Highest saturating `Clock.Sum()` (`clock_sum`)
   - Lexicographically smallest `StateHash` (`state_hash`)
5. **Healed Clock Dominance**: All observed partition clocks (winning and discarded) are merged pointwise into `HealedClock`, ensuring post-reconciliation updates strictly dominate every pre-heal partition history.

## 4. Error Contracts & Rollback Boundaries

| Sentinel Error | Condition | Store Mutation Guarantee |
| :--- | :--- | :--- |
| `ErrEmptyNodeID` | Empty/blank node ID in `VectorClock.Tick` or `Validate` | N/A (input rejected) |
| `ErrClockOverflow` | `VectorClock.Tick` would overflow `uint64` | Clock unchanged |
| `ErrForkDetected` | Concurrent clocks or same-clock equivocation detected | Read-only scan |
| `ErrInvalidClusterTopology` | `totalNodes < 1` or nil reconciler | Zero mutation |
| `ErrQuorumShortfall` | No candidate reaches strict majority threshold | Zero mutation |
| `ErrVoterEquivocation` | Single voter signed conflicting `StateHash` values | Zero mutation |
| `ErrRollbackRequired` | `StateStore.Apply` failed and checkpoint was restored | Restored byte-for-byte |
| `ErrRollbackFailed` | Both `StateStore.Apply` and `StateStore.Restore` failed | Joined with `ErrRollbackRequired` |

## 5. Telemetry & Verification Surface

`ReconciliationTelemetry` exposes thread-safe, point-in-time `ReconciliationTelemetrySnapshot` counters for observability and alerting:

- `ForksDetected`: Total fork scans where `ForkReport.Detected == true`.
- `ReconciliationsAttempted` / `ReconciliationsSucceeded`: Total attempts vs. committed heals.
- `SubQuorumRejections` / `EquivocationRejections`: Security and quorum boundary rejections.
- `RollbacksExecuted` / `RollbackFailures`: Automatic checkpoint rollbacks and double-fault escalations.
- `LastHealedAt` / `LastRejectionReason`: Timestamp of the most recent commit and diagnostic reason for the latest rejection or rollback.

All components are verified under `go test -race -cover ./pkg/consensus/...` and audited for zero high/medium structural violations via `qa.NewASTAuditor()`.

## 6. Operator CLI Surface (`zqk mesh quorum` & `zqk mesh reconcile`)

Operators inspect multi-cluster partition causality and execute quorum-arbitrated heals directly from the CLI (`cmd/zqk/mesh/quorum.go` and `cmd/zqk/mesh/reconcile.go`).

### 6.1 `zqk mesh quorum`

Inspects a JSON or YAML snapshot of partition states via `pkg/consensus.ForkDetector`.

- **Flags**:
  - `--input`, `-i` (`string`, required): Path to JSON/YAML partition snapshot file, or `-` to read from `stdin`.
  - `--format`, `-f` (`string`, default `table`): Output format (`table`, `json`, `yaml`).
- **Output Schema (`--format json`)**:
  ```json
  {
    "status": "healthy | fork_detected | equivocation",
    "partition_count": 2,
    "fork_count": 1,
    "partitions": [
      {
        "cluster_id": "cluster-east",
        "partition_id": "p1",
        "state_hash": "sha256:east-111",
        "epoch": 4,
        "clock": {"east-1": 3, "west-1": 1}
      }
    ],
    "forks": [
      {
        "left_cluster_id": "cluster-east",
        "left_partition_id": "p1",
        "left_state_hash": "sha256:east-111",
        "left_epoch": 4,
        "right_cluster_id": "cluster-west",
        "right_partition_id": "p2",
        "right_state_hash": "sha256:west-222",
        "right_epoch": 4,
        "relation": "concurrent",
        "equivocation": false,
        "reason": "conflicting concurrent fork detected at index: ..."
      }
    ]
  }
  ```
- **Exit Codes**:
  - `0`: Snapshot parsed and inspected (including when `status` is `fork_detected` or `equivocation`).
  - Non-zero: Fail-closed error on missing/unreadable `--input`, empty partitions, malformed JSON/YAML, missing/invalid vector clock entries, negative epoch, or unsupported `--format`.

### 6.2 `zqk mesh reconcile`

Arbitrates a batch of `ForkProposal` candidates via `SplitBrainReconciler` and optionally commits the winning state atomically via `TransactionalReconciler.ReconcileWithRollback`.

- **Flags**:
  - `--input`, `-i` (`string`, required): Path to JSON/YAML proposal batch file, or `-` to read from `stdin`.
  - `--total-nodes`, `-n` (`int`, required, `>= 1`): Total cluster nodes used to compute strict majority threshold `(total-nodes/2)+1`.
  - `--dry-run` (`bool`, default `false`): Runs `SplitBrainReconciler.ArbitrateFork` and emits the arbitration decision without touching `--apply-state-file`.
  - `--apply-state-file` (`string`, optional): Target JSON state file updated atomically via `pkg/utils/fileutil.WriteDurableSecureFile` inside a checkpoint/restore `StateStore` boundary.
  - `--format`, `-f` (`string`, default `table`): Output format (`table`, `json`, `yaml`).
- **Output Schema (`--format json`)**:
  ```json
  {
    "winner_cluster_id": "cluster-a",
    "winner_state_hash": "sha256:majority",
    "winner_epoch": 4,
    "votes": 3,
    "quorum_required": 3,
    "total_nodes": 5,
    "tie_break": "uncontested",
    "healed_clock": {"n1": 3, "n2": 2, "n3": 5},
    "winning_voters": ["v1", "v2", "v3"],
    "discarded_count": 1,
    "dry_run": false,
    "applied": true,
    "apply_state_file": "/path/to/cluster_state.json"
  }
  ```
- **Rollback & Exit Code Guarantees**:
  - `0`: Majority quorum reached; if `--apply-state-file` was set without `--dry-run`, the winning state and healed vector clock were durably committed.
  - Non-zero: Fail-closed rejection on `--total-nodes < 1`, malformed input, `ErrQuorumShortfall` (zero mutation), `ErrVoterEquivocation` (zero mutation), or `ErrRollbackRequired` (apply failed and pre-reconciliation bytes were restored byte-for-byte, or newly created file removed).
