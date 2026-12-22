# ADR: Observer Stream Schema and Path Helper Consolidation

**Status:** Accepted (`DEC-1797919921563853000-8fae5927`)  
**Date:** 2026-12-22  
**Scope:** `pkg/observer` (`stream_schema.go`, `stream_tee.go`, `stream_interpreter.go`), `pkg/paths`, `pkg/workflow/whatsnext`, `cmd/zqk/observer`  
**Finding:** CEF `F-ARCH-009`

---

## Context

CEF finding `F-ARCH-009` identified two schema and path duplication hazards in `pkg/observer`:

1. **Duplicated JSON wire fields between producer and consumer.** `StreamEvent` (`pkg/observer/stream_tee.go`) and `StreamEventRecord` (`pkg/observer/stream_interpreter.go`) independently declared eight identical JSON wire fields (`Hook`, `Vendor`, `ToolName`, `Decision`, `Reason`, `CommandLine`, `TargetPath`, `Metadata`). Because producer and consumer intentionally use distinct representations for sequence numbers (`uint64` vs `int64`) and timestamps (`time.Time` vs RFC3339 `string`), collapsing them into a single struct would break JSONL compatibility for existing stream readers.
2. **Dead duplicate path constants alongside an exported helper.** `pkg/observer/stream_interpreter.go` kept unused constants (`streamObserverSubdir`, `streamObserverEventsFile`) alongside exported `StreamObserverEventsPath(projectRoot string)`. Removing `StreamObserverEventsPath` outright would break callers across `pkg/observer`, `pkg/workflow/whatsnext`, `cmd/zqk/observer`, and `cmd/zqk/workflow`.

---

## Decision

Under `DEC-1797919921563853000-8fae5927`, `pkg/observer` consolidates the shared wire fields and canonical path delegation without breaking JSONL wire compatibility or exported Go APIs:

1. **Embedded Shared Wire Struct (`pkg/observer/stream_schema.go`).**
   - Extract the eight canonical wire fields into `StreamEventCommon`: `Hook`, `Vendor`, `ToolName`, `Decision`, `Reason`, `CommandLine`, `TargetPath`, and `Metadata`.
   - Embed `StreamEventCommon` anonymously in both `StreamEvent` and `StreamEventRecord`.
   - Go's `encoding/json` flattens anonymously embedded structs, preserving the exact top-level JSONL keys (`hook`, `vendor`, `tool_name`, `decision`, `reason`, `command_line`, `target_path`, `metadata`) with zero wrapper object overhead.
2. **Lossless, Overflow-Safe Conversion (`(e StreamEvent) ToRecord() StreamEventRecord`).**
   - Deep-clones nested `Metadata` maps and slices (`cloneStreamEventCommon`) so post-conversion mutations cannot race or alias across goroutines.
   - Formats non-zero producer timestamps in UTC via `time.RFC3339Nano` and preserves zero `time.Time` as an empty string.
   - Bounds `uint64` sequence numbers above `math.MaxInt64` safely via `safeStreamSeqToInt64`, eliminating integer overflow risks (gosec G115-compliant).
   - Runs `normalizeStreamEventRecord` so legacy consumer fields (`HookPhase`, `Command`, `Args`, `Error`) populate consistently.
3. **Canonical Path Delegation (`pkg/observer/stream_interpreter.go`).**
   - Delete dead duplicate path constants (`streamObserverSubdir`, `streamObserverEventsFile`).
   - Retain exported `StreamObserverEventsPath(projectRoot string)` as a direct single-line delegate to `paths.ObserverStreamEventsPath(projectRoot)`.

```mermaid
flowchart TD
    Common["StreamEventCommon (pkg/observer/stream_schema.go)"]
    Paths["paths.ObserverStreamEventsPath (Canonical Path)"]
    Helper["StreamObserverEventsPath (Exported Delegate)"]
    Tee["StreamTee (StreamEvent: uint64 Seq, time.Time Timestamp)"]
    Wire["JSONL Wire Format (.zqk/streams/observer/events.jsonl)"]
    Interp["StreamInterpreter (StreamEventRecord: int64 Seq, string Timestamp)"]

    Common -->|"embedded"| Tee
    Common -->|"embedded"| Interp
    Paths -->|"delegates"| Helper
    Helper -->|"resolves"| Wire
    Tee -->|"flat JSONL write"| Wire
    Wire -->|"compatible JSONL decode"| Interp
    Tee -.->|"ToRecord() lossless & gosec-safe"| Interp
```

---

## Compatibility Guarantees & Non-Goals

- **Backward-compatible JSONL decoding:** Legacy alias-only JSONL records (`hook_phase`, `command`, `args`, `error`, `status`, `exit_code`, `object_id`, `target_id`) continue to decode into `StreamEventRecord` and normalize cleanly.
- **Fail-closed stream replay:** Malformed JSON lines are skipped without panics, and stale or compacted cursor offsets trigger a clean restart from the beginning of `.zqk/streams/observer/events.jsonl` while filtering already-processed sequence numbers.
- **Non-goal:** Merging `StreamEvent` and `StreamEventRecord` into a single type or introducing a breaking v2 stream wire format is intentionally out of scope.

---

## Verification Evidence (Three-Fold Proof)

All three proof layers are enforced in `pkg/observer/stream_schema_test.go` and verified under `-race` across `pkg/observer/...`, `pkg/workflow/whatsnext/...`, and `cmd/zqk/observer/...`:

| Proof Layer | Test Coverage | Verified Invariant |
|---|---|---|
| **Static Floor** | `TestStreamSchema_StaticFloor_EmbeddedCommonAndPathDelegation` | Go AST inspection (`go/parser`) proves `StreamEventCommon` owns all 8 canonical JSON tags, both `StreamEvent` and `StreamEventRecord` embed it without duplicating shared fields, dead constants are absent, and `StreamObserverEventsPath` delegates directly to `paths.ObserverStreamEventsPath`. |
| **Operational Dynamic** | `TestStreamSchema_OperationalDynamic_JSONRoundTripAndToRecordParity`, `TestStreamSchema_OperationalDynamic_LiveTeeWriteAndInterpreterReplayUnderRace` | Verifies flat wire JSON without a nested `StreamEventCommon` wrapper, exact parity between JSON-decoded `StreamEventRecord` and `StreamEvent.ToRecord()`, deep-copied metadata isolation, and concurrent multi-writer `StreamTee` + `InterpretStream` replay under `-race` with zero event loss. |
| **Negative Boundary** | `TestStreamSchema_NegativeBoundary_LegacyAliasesMalformedLinesPrunedCursorAndMaxUint64Seq` | Verifies `math.MaxUint64` / `math.MaxInt64+1` saturate safely to `math.MaxInt64`; legacy alias-only records decode compatibly; malformed JSON lines skip safely; and compacted/pruned cursor offsets restart cleanly without losing post-compaction events. |

---

## Consequences

- **Zero wire or API breakage:** Existing `.zqk/streams/observer/events.jsonl` streams, legacy interpreter consumers, and callers of `StreamObserverEventsPath` remain 100% compatible.
- **Single source of truth:** Future shared observer fields are added once in `StreamEventCommon`, preventing producer/consumer JSON tag drift.
- **CEF closure:** Closes `F-ARCH-009` with full Three-Fold Proof test coverage and static AST regression guards.

---

## Related

- [CEF Follow-up Inventory for v0.15](../quality/cef-follow-up-v0.15.md)
- [Storage Write Queue & Observer Governance](./STORAGE_WRITE_QUEUE_OBSERVER_GOVERNANCE.md)
- [Architecture Index](./INDEX.md)
- [Core Architecture Overview](./README.md)
