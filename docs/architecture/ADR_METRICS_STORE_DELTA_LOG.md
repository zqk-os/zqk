# ADR: Append-Only Delta Log for CLI Command Metrics Store

- **Status:** Accepted
- **Date:** 2026-12-22
- **Scope:** `pkg/cli` (`FileMetricsStore`), `cmd/zqk/app` (CLI metrics flush lifecycle)
- **CEF Finding:** `F-PERF-004` (preserves `F-OBS-007` cardinality cap and cross-process locking)

---

## Context

Previously, `pkg/cli.FileMetricsStore.RecordCommandExecution` reloaded and rewrote the entire pretty-printed daily aggregate snapshot (`command_metrics.json`) on every CLI command invocation. As the number of tracked command series grew toward the 256-series cardinality cap (`F-OBS-007`), every invocation incurred $O(N)$ JSON marshaling, heap allocation, and full-file atomic rewrite overhead proportional to total tracked cardinality.

CEF finding `F-PERF-004` identified this per-invocation full-file rewrite as an avoidable hot-path bottleneck, while requiring complete compatibility with:

1. Cross-process write serialization (`F-OBS-007`) across concurrent CLI invocations and daemon workers.
2. Secret redaction (`RedactSecrets`) on every recorded command string and normalized key before persistence.
3. The 256-series cardinality cap with `<other>` overflow folding.
4. Existing readers of `command_metrics.json`, historical day-rolled chunks (`command_metrics_YYYYMMDD.json`), and binary `.chunk` time-series files.

---

## Decision

Introduce a sibling append-only JSONL delta log (`<filePath>.deltas.jsonl`, permissions `0600`) in `pkg/cli/metrics_store_delta.go`, wired into `pkg/cli/metrics_store.go`, with bounded automatic compaction back into the daily aggregate snapshot.

### 1. On-Disk Layout & Append Hot Path

- **Aggregate Snapshot:** `<filePath>` (e.g., `command_metrics.json`, `0600`) remains the canonical daily aggregate JSON file with unchanged schema (`metrics`, `updated`, `window_date`).
- **Sibling Delta Log:** `<filePath>.deltas.jsonl` (`0600`) stores compact, single-line redacted JSON records (`commandMetricDelta`: `c`, `n`, `d`, `s`, `to`, `t`, `m`) appended via `fileutil.OpenFile(..., O_CREATE|O_WRONLY|O_APPEND, 0600)`.
- **Zero Full-File Rewrite on Common Invocations:** On same-day `RecordCommandExecution`, the store acquires its lock, appends one compact JSONL line to `.deltas.jsonl`, updates the in-memory snapshot, and returns without rewriting `command_metrics.json`.

### 2. Concurrency & Lock-Free Read Safety

- **Two-Layer Serialization (`F-OBS-007` Preserved):** Writes, loads, compactions, and day rollovers acquire a bounded 64-stripe FNV-1a in-process path mutex (`metricsPathStripes`) followed by a cross-process auto-cleanup file lock (`<filePath>.lock`, 10s timeout) via `pkg/storage/file`.
- **Copy-on-Write In-Memory Updates:** `applyDeltaInMemory` clones the map header (`maps.Clone`) and copies only the single mutated `*CommandMetrics` entry before atomically publishing the new map via `atomic.Value`. Lock-free readers (`GetCommandMetrics`, `GetAllMetrics`) never observe partial or concurrent struct mutation.

### 3. Bounded Automatic Compaction & Day Rollover

- **Automatic Compaction Thresholds:** Compaction (`compactUnlocked`) runs automatically once either `pendingDeltaRecords >= 64` (`defaultDeltaCompactionMaxRecords`) or the delta log size reaches `>= 64 KiB` (`defaultDeltaCompactionMaxBytes`). Compaction replays the baseline snapshot plus all delta records, atomically writes `command_metrics.json`, and removes `.deltas.jsonl`.
- **Explicit Lifecycle Cleanup:** `Save()` compacts and removes any pending delta log; `RollDay()` and UTC midnight rollover (`recordWithDayRolloverUnlocked`) archive the prior day's merged metrics into `chunksDir`, prune expired chunks, write the fresh daily snapshot, and clear `.deltas.jsonl`.

### 4. Redaction, Cardinality Cap & Crash-Resilient Replay

- **Pre-Write Secret Redaction & Cardinality Enforcement:** `newCommandMetricDelta` applies `RedactSecrets` to both raw and normalized command strings before marshaling. Replay re-applies `RedactSecrets` defensively and routes new series beyond 255 distinct keys into `<other>` (`maxCommandMetricSeries = 256`).
- **Resilient Line-by-Line Replay:** `Load()` reads `command_metrics.json` (tolerating missing, empty, or corrupt baseline files) and replays `.deltas.jsonl` line-by-line via `bufio.Reader`, skipping empty, malformed, or truncated trailing lines from crashes while logging errors via `logging.LogSwallowedError`.
- **Fail-Closed Validation & Fileutil Hygiene:** Nil receivers, nil metrics, and blank store paths fail closed with explicit errors; all filesystem I/O uses `pkg/utils/fileutil` with explicit error handling.

---

## Verified Evidence & Benchmark

Benchmark executed with `go test -bench=BenchmarkRecordCommandExecution -benchmem -run=^$ ./pkg/cli/...` on a 200-series command metrics store (Apple M1 Max):

| Mode | Wall Time (`ns/op`) | Memory (`B/op`) | Allocations (`allocs/op`) |
| :--- | ---: | ---: | ---: |
| `FullFileRewrite-4` (previous) | 35,251,385 | 766,842 | 3,621 |
| `AppendDeltaLog-4` (new) | 20,716,670 | 148,186 | 1,733 |
| **Improvement** | **1.70x faster (-41.2%)** | **5.17x less (-80.7%)** | **2.09x fewer (-52.1%)** |

Verification coverage:

- Unit, concurrency, corruption-recovery, redaction, cardinality-cap, rollover, and legacy-compatibility tests in `pkg/cli/metrics_store_delta_test.go`, `pkg/cli/metrics_store_atomic_test.go`, and `pkg/cli/secret_redaction_test.go`.
- End-to-end CLI flush verification in `cmd/zqk/app/metrics_flush_e2e_test.go`.
- All 7 `./pkg/cli/...` packages and the CLI metrics flush E2E test pass under `-race`.

---

## Consequences & Trade-Offs

### Positive

- Hot-path CLI execution telemetry scales in $O(1)$ per invocation instead of $O(N)$ over tracked command cardinality, cutting write-path allocations by 80.7%.
- Backward compatible with existing `command_metrics.json` files and historical day-rolled chunks; legacy JSON-only deployments upgrade seamlessly without migration.
- Crash-safe against mid-write process termination: a torn final delta line is skipped on replay without losing earlier deltas or the baseline snapshot.

### Trade-Offs

- **Additional Sibling File:** Active workspaces contain an extra `<filePath>.deltas.jsonl` file between compactions (bounded to 64 records or 64 KiB and cleaned on compaction, `Save()`, and `RollDay()`).
- **Read-Side Replay Cost:** Cold `Load()` replays up to 64 uncompacted JSONL lines on top of `command_metrics.json`; because the delta log is tightly bounded, replay latency remains sub-millisecond.
- **Cross-Process Freshness Window:** An already-loaded `FileMetricsStore` instance tracks its own in-memory deltas until `Load()`, `Save()`, day rollover, or threshold compaction reconciles disk state across processes.

---

## Related Documents

- [`cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md) (`F-PERF-004`, `F-OBS-007`)
- [`ADR_CEF_HARDENING_PROGRAM.md`](./ADR_CEF_HARDENING_PROGRAM.md)
- [`FAIL_CLOSED_ERROR_PROPAGATION.md`](./FAIL_CLOSED_ERROR_PROPAGATION.md)
