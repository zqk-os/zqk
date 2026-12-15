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
