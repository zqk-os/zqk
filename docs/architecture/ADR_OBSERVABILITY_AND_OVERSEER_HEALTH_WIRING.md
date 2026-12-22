# ADR: Bounded Observability Recorders and Overseer Health Monitor Wiring (`F-OBS-003`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Scope:** `pkg/observability/recorder.go`, `pkg/observability/default_factory.go`, `pkg/daemon/overseer/registry.go`, `pkg/daemon/overseer/health.go`, `pkg/daemon/overseer/supervisor.go`, `pkg/daemon/overseer/supervisor_health.go`, `pkg/scheduler/metrics_recorder.go`, `pkg/storage/cas/cas_metrics_recorder.go`, `pkg/storage/audit_metrics_recorder.go`, `pkg/storage/spec_metrics_recorder.go`, `pkg/graph/provider/base_pool_recorder.go`
- **CEF Finding:** `F-OBS-003` (Wire observability recorders and health monitors into production)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

## Context

Codebase Excellence Framework (CEF) finding `F-OBS-003` identified two production wiring gaps:

1. **Unwired Subsystem Observability Recorders:** The metrics collectors across `pkg/scheduler`, `pkg/storage/cas`, `pkg/storage` (audit and spec), and `pkg/graph/provider` lazily cached `observability.GetNoOpRecorder()` whenever their `recorder` field was `nil`. As a result, their builder-pattern telemetry metrics were silently discarded in production and could not be enabled dynamically without restarting or mutating internal fields. Meanwhile, `observability.InMemoryRecorder` appended records to an unbounded slice, making it unsafe for long-running daemons.
2. **Unwired Overseer `HealthMonitor`:** `pkg/daemon/overseer/health.go` implemented `HealthMonitor` (active probes, heartbeat freshness tracking, and `healthy` / `degraded` / `unhealthy` transitions), but `Supervisor` never instantiated `HealthMonitor`, never exposed probe registration, never evaluated active probes during reconciliation, and never surfaced `HealthState` or `HealthFailureCount` in `DaemonStatus` or `OverseerStatusSnapshot`.

## Decision

### 1. Bounded Ring-Buffer `InMemoryRecorder` & Process-Wide `DefaultFactory`

- **Fixed-Capacity Ring Buffer (`pkg/observability/recorder.go`):**
  - Introduce `DefaultMaxRecords = 4096` and `NewBoundedInMemoryRecorder(enabled bool, maxRecords int) *InMemoryRecorder` (with non-positive capacities clamped to `DefaultMaxRecords`).
  - `NewInMemoryRecorder(enabled bool)` delegates to `NewBoundedInMemoryRecorder(enabled, DefaultMaxRecords)` so every in-memory recorder enforces bounded memory usage (`O(maxRecords)`).
  - When `len(r.records) >= r.maxRecords`, `Record` overwrites the oldest slot at `r.head`, advances `r.head = (r.head + 1) % r.maxRecords`, and increments `DroppedCount()`.
  - `MaxRecords() int` and `DroppedCount() int64` expose ring capacity and eviction accounting; `Records()` returns chronologically ordered defensive deep copies (cloning both `Tags` and `Fields`).
- **Process-Wide Default Telemetry Registry (`pkg/observability/default_factory.go`):**
  - `DefaultFactory() Factory` exposes the thread-safe process-wide factory backed by bounded `InMemoryRecorder` instances.
  - `GetDefaultRecorder(component string) Recorder` lazily registers and returns a bounded `InMemoryRecorder` for `component`.
  - `EnableDefaultTelemetry(enabled bool)` and `IsDefaultTelemetryEnabled() bool` dynamically toggle retention across the registry and every previously created default component recorder at runtime.
  - At initialization time, `ZQK_OBSERVABILITY_ENABLED=1|true` enables default telemetry; when unset, default telemetry stays disabled (`false`) so unit tests and low-overhead CLI invocations retain zero records until enabled.
  - `SnapshotAll() map[string][]Data` returns defensive copies of retained records grouped by component, omitting components with zero records.
  - `ResetDefaultFactoryForTest()` replaces the process-wide factory cleanly for hermetic tests.

### 2. Overseer `Supervisor` HealthMonitor & Lifecycle Telemetry Wiring

- **Status Surface (`pkg/daemon/overseer/registry.go`):**
  - Add `HealthState HealthState` (`json:"health_state,omitempty"`) and `HealthFailureCount int` (`json:"health_failure_count,omitempty"`) to `DaemonStatus`, automatically serialized into `OverseerStatusSnapshot` (`overseer-status.json`) and IPC status responses.
- **Health Monitor Lifecycle (`pkg/daemon/overseer/health.go`, `supervisor.go`, `supervisor_health.go`):**
  - `NewSupervisor` initializes `healthMonitor = NewHealthMonitor(3, 15*time.Second)`.
  - `Supervisor.HealthMonitor() *HealthMonitor` and `Supervisor.RegisterHealthProbe(name string, probe DaemonHealthCheck)` expose active probe registration for managed daemons.
  - `HealthMonitor.HasProbe`, `touchHeartbeat`, and `ResetDaemon` distinguish active-probe daemons from heartbeat-only daemons so refreshing OS-process liveness timestamps never clears consecutive active-probe errors before `maxErrors` is reached, while stopping or exiting a daemon clears stale failure state.
- **Lock-Free Probe Evaluation Invariant:**
  - During `Supervisor.reconcileLocked`, running managed processes are snapshotted under `s.mu` into `runningHealthCandidate` records and `s.mu` is released before any probe executes.
  - `evaluateRunningHealth` verifies each candidate has not exited and is not `ProcessStateDead`, updates heartbeat state, and executes `HealthMonitor.CheckHealth(ctx, name)` strictly outside `s.mu` so slow or failing probes never block `GetStatus`, `GetAllStatuses`, or `monitorProcessExit`.
  - Before applying `HealthState` and `HealthFailureCount` back to `DaemonStatus`, `evaluateRunningHealth` re-acquires `s.mu` and verifies process identity (`proc.gen == cand.gen`, `!isChannelClosed(proc.exited)`, `ActualState == ActualStateRunning`), preventing stale probe results from clobbering stopped or restarted daemons.
  - Health state transitions mark `s.healthDirty = true` so `writeStatusSnapshot` flushes updated health fields promptly to `overseer-status.json`.
- **Structured Lifecycle Telemetry:**
  - `Supervisor` records structured events via `observability.GetDefaultRecorder("overseer")` for `daemon_launch`, `daemon_stop`, `daemon_health_check`, and `daemon_exit`, logging any unexpected recorder error through `logging.LogSwallowedError`.

### 3. Dynamic Subsystem Default Recorder Wiring

Five subsystem metric collectors replace static `observability.GetNoOpRecorder()` caching with dynamic resolution to `observability.GetDefaultRecorder("<component>")` whenever their custom `recorder` field is `nil`:

| Package & File | Collector | Component Name |
| --- | --- | --- |
| `pkg/scheduler/metrics_recorder.go` | `DefaultSchedulerMetricsCollector` | `scheduler` |
| `pkg/storage/cas/cas_metrics_recorder.go` | `CASMetrics` | `cas` |
| `pkg/storage/audit_metrics_recorder.go` | `AuditMetricsCollector` | `storage_audit` |
| `pkg/storage/spec_metrics_recorder.go` | `SpecMetricsCollector` | `storage_spec` |
| `pkg/graph/provider/base_pool_recorder.go` | `BasePool` | `graph_pool` |
| `pkg/daemon/overseer/supervisor_health.go` | `Supervisor` | `overseer` |

Because none of these collectors mutate their `recorder` field on the nil fallback path, concurrent callers remain race-free under `-race` and immediately honor `observability.EnableDefaultTelemetry(true)` / `false` toggles at runtime.

## Invariants & Fail-Closed Boundaries

1. **Zero Unbounded Memory Growth:** Every default component recorder is bounded to `DefaultMaxRecords` (4096) with `O(1)` ring-buffer eviction and explicit `DroppedCount()` accounting.
2. **Disabled-by-Default Zero Retention:** When `ZQK_OBSERVABILITY_ENABLED` is unset and `EnableDefaultTelemetry(true)` has not been called, all default component recorders report `IsEnabled() == false` and retain zero records.
3. **Fail-Closed Builder Validation:** Passing a `nil` builder or empty operation to an enabled `InMemoryRecorder.Record` returns an explicit error without mutating the ring buffer.
4. **Lock-Free Probe Isolation:** Active `DaemonHealthCheck` probes always run outside `Supervisor.mu` with bounded context timeout and generation-fenced status updates.

## Verification

- `go test -race -count=1 ./pkg/observability/... ./pkg/daemon/overseer/... ./pkg/scheduler/... ./pkg/storage/... ./pkg/graph/provider/...` — verifies ring-buffer eviction, concurrent recording/snapshot safety, `Supervisor` health transitions (`healthy` -> `degraded` -> `unhealthy` -> `healthy`), `OverseerStatusSnapshot` persistence, non-deadlocking slow probes, and cross-subsystem live telemetry emission.
- `golangci-lint run --config=.golangci.yml ./pkg/observability/... ./pkg/daemon/overseer/... ./pkg/scheduler/... ./pkg/storage/... ./pkg/graph/provider/...` — 0 issues.
- `zqk-vet --suite docs` and `scripts/open-core/check-public-release-payload.sh` — 0 findings, PASS.

## Related Documents

- [`ADR_CEF_HARDENING_PROGRAM.md`](./ADR_CEF_HARDENING_PROGRAM.md)
- [`ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md`](./ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md)
- [`cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)
