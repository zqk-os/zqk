# ADR: TUI Modularization & Data-Port Dependency Inversion

**Status**: Accepted  
**Date**: 2026-12-22  
**Decision ID**: `DEC-1797919889255490000-ba2da4e3`  
**Scope**: `pkg/tui`, `cmd/zqk/ui`, CEF `F-ARCH-001`

---

## Context

CEF audit finding `F-ARCH-001` flagged two coupled architectural defects in the Mission Control TUI:

1. **Oversized monolithic files**: `pkg/tui/model.go` (2,468 lines) and `pkg/tui/views.go` (1,959 lines) exceeded the repository's 1,500-line per-file maintainability budget, mixing unrelated domain refresh pipelines, inbox/WAL handling, health probing, filtering, and tab renderers.
2. **Upward CLI coupling risk**: TUI data queries for state streams, TSDB telemetry, swarm status, and QA dashboards must not pull `cmd/zqk/*` packages into `pkg/tui`, which would violate package layering and complicate isolated testing.

Splitting these files and locking down package boundaries had to preserve 100% of the exported `pkg/tui` API and runtime `UIModel` behavior.

---

## Decision

Under `DEC-1797919889255490000-ba2da4e3`, `pkg/tui` is partitioned into cohesive, single-responsibility domain files under the 1,500-line ceiling while enforcing dependency inversion through `pkg/tui.DataPorts`:

1. **Model domain split (`pkg/tui/model.go`: 2,468 -> 783 lines)**:
   - `pkg/tui/model.go` (783 lines): `UIModel` struct, constructors, tab dispatch (`RefreshActiveTab`), stream/object refreshers, `Close()`, and synchronized banner/timer lifecycle.
   - `pkg/tui/model_inbox.go` (207 lines): agent correspondence inbox, TDE staging WAL acknowledgement, replies, and detail inspection.
   - `pkg/tui/model_pm_metrics.go` (617 lines): PM cascade, metrics/TSDB aggregation, scheduler jobs, and QA dashboard payload application.
   - `pkg/tui/model_health.go` (426 lines): validation cache radar, action-center status tracking, FD probing, and overseer daemon health.
   - `pkg/tui/model_filters_detail.go` (487 lines): inline search filtering, visible row projections, and drill-down modal builders.
2. **View domain split (`pkg/tui/views.go`: 1,959 -> 883 lines)**:
   - `pkg/tui/views.go` (883 lines): root `Render`, header/footer framing, viewport windowing, and state, audit, and swarm tabs.
   - `pkg/tui/views_tabs_ops.go` (719 lines): operational PM, metrics, scheduler, and QA tab renderers.
   - `pkg/tui/views_health_modal.go` (373 lines): integrity radar, action center, and drill-down detail modal rendering.
3. **Dependency inversion via `pkg/tui/ports.go`**:
   - `pkg/tui.DataPorts` defines `StateTelemetryPort`, `SwarmStatusPort`, and `QADashboardPort`.
   - `pkg/tui` carries zero imports of `cmd/zqk/*`; concrete CLI adapters (`state.NewTUIPort()`, `swarm.NewTUIPort()`, `testcmd.NewTUIPort()`) are wired solely at the `cmd/zqk/ui/ui.go` composition root.
4. **Concurrency & lifecycle hardening**:
   - `UIModel.RefreshActiveTab` serializes active-tab refreshes (`refreshMu`) and guards against nil receivers, while `DynamicMessage` mutations synchronize on `timerMu` so concurrent `RefreshActiveTab`, delayed `TriggerScheduledJob` callbacks, and idempotent `Close()` execute without data races.

### Package & Module Topology

```mermaid
flowchart TD
    Root["cmd/zqk/ui (Composition Root)"] --> Adapters["CLI Port Adapters (state / swarm / test)"]
    Root --> Ports["pkg/tui/ports.go (DataPorts Interfaces)"]
    Adapters -.->|implements| Ports
    Ports --> ModelCore["pkg/tui/model.go (UIModel Core & Lifecycle)"]
    ModelCore --> ModelInbox["pkg/tui/model_inbox.go"]
    ModelCore --> ModelPM["pkg/tui/model_pm_metrics.go"]
    ModelCore --> ModelHealth["pkg/tui/model_health.go"]
    ModelCore --> ModelFilters["pkg/tui/model_filters_detail.go"]
    ModelCore --> ViewsCore["pkg/tui/views.go (Render & Framing)"]
    ViewsCore --> ViewsOps["pkg/tui/views_tabs_ops.go"]
    ViewsCore --> ViewsHealth["pkg/tui/views_health_modal.go"]
```

### Module Inventory & Line Budget

| File | Lines | Budget | Primary Responsibility |
| --- | ---: | ---: | --- |
| `pkg/tui/model.go` | 783 | < 1,500 | `UIModel` state, constructors, `RefreshActiveTab`, banner/timer lifecycle |
| `pkg/tui/model_inbox.go` | 207 | < 1,500 | Agent correspondence inbox, TDE staging WAL acks, quick replies |
| `pkg/tui/model_pm_metrics.go` | 617 | < 1,500 | PM cascade, TSDB/metrics aggregation, scheduler jobs, QA payload load |
| `pkg/tui/model_health.go` | 426 | < 1,500 | Validation cache radar, action-center status, FD & overseer health |
| `pkg/tui/model_filters_detail.go` | 487 | < 1,500 | Inline search filtering, visible row projections, detail modal builders |
| `pkg/tui/views.go` | 883 | < 1,500 | Root `Render`, header/footer framing, viewport windowing, state/audit/swarm tabs |
| `pkg/tui/views_tabs_ops.go` | 719 | < 1,500 | PM, metrics, scheduler, and QA tab renderers |
| `pkg/tui/views_health_modal.go` | 373 | < 1,500 | Health integrity radar, action center, and drill-down modal view |
| `pkg/tui/ports.go` | 253 | < 1,500 | `DataPorts` interfaces (`State`, `Swarm`, `QA`) and DTOs |

---

## Verification (Three-Fold Proof)

1. **Static Floor Invariant**: `TestTUI_StaticFloor_LineBudgetAndDecoupledImports` in `pkg/tui/architecture_invariants_test.go` parses every `.go` file in `pkg/tui`, failing if any file reaches 1,500 lines or if any non-test file imports `github.com/zqk-os/zqk/cmd/...`.
2. **Operational Dynamic Proof**: `go test -race -count=1 ./pkg/tui/... ./cmd/zqk/ui/...` confirms unchanged `UIModel` behavior, viewport/rendering parity, and `DataPorts` delegation across all tabs.
3. **Negative Adversarial Boundary**: `TestTUI_NegativeBoundary_NilPortsAndEmptyRootSafe` and `TestTUI_NegativeBoundary_ConcurrentRefreshActiveTabAndClose` verify nil `DataPorts`, nil storage providers, empty datasets, nil receivers, and concurrent `RefreshActiveTab` / `TriggerScheduledJob` / `Close` calls across all eight tabs fail safely with zero panics or races.

---

## Consequences

- Every `.go` file in `pkg/tui/` stays strictly below the 1,500-line ceiling, enforced continuously in unit tests.
- Future TUI tabs or data sources must extend `DataPorts` (or a dedicated domain file) rather than importing `cmd/zqk/*` or re-bloating `model.go`/`views.go`.
- CEF finding `F-ARCH-001` transitions to `Applied` in [cef-follow-up-v0.15.md](../quality/cef-follow-up-v0.15.md).

## Related

- [Package Consolidation Governance](./PACKAGE_CONSOLIDATION_GOVERNANCE.md)
- [CEF Follow-Up Inventory (v0.15)](../quality/cef-follow-up-v0.15.md)
