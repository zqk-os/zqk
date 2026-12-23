# ADR: Safe Stdio MCP Serve Idle-Timeout Default, Diagnostics, and Config Documentation

**Status:** Accepted  
**Date:** 2026-12-23  
**Scope:** `pkg/cli/timeout_hook_timeout_calculation.go`, `pkg/cli/timeout_hook_execution.go`, `pkg/cli/timeout_hook_resettable_timeout.go`, `pkg/mcp/serve_coordinator.go`, `pkg/mcp/server_config.go`, `cmd/zqk/mcp/mcp.go`, `cmd/zqk/system/init.go`

---

## Context

Previously, `zqk mcp serve` over stdio exited silently with exit code `0` after roughly 10–11 seconds of idle time on freshly initialized workspaces (GitHub #3161), breaking MCP clients that hold long-lived stdio connections (for example, clients using deferred tool schemas):

1. **Omitted Config Key (`cmd/zqk/system/init.go`):** `writeMCPConfigFile` generated `.zqk/mcp/config.yaml` without `mcp_server.idle_timeout` or comments describing its default and how `"0"` disables idle eviction.
2. **Premature Metrics-Baseline Fallthrough (`pkg/cli/timeout_hook_timeout_calculation.go`):** When `mcp_server.idle_timeout` was absent, `resolveMCPCommandTimeout` returned `(timeoutResolution{}, false)`. `resolveTimeoutForCommand` then fell through to `metricsStore` / `DefaultTimeoutBounds.MinTimeout` (`10s`), clamping `zqk mcp serve` to ~10–11 seconds whenever prior short runs (such as `mcp doctor` probes) existed.
3. **Silent Shutdown Diagnostics (`pkg/mcp/serve_coordinator.go` and `pkg/cli/timeout_hook_resettable_timeout.go`):** When idle timeout fired, `ServeCoordinator` logged `[MCP_INFO]`, which `server_trace.go` intentionally drops when writing to `os.Stderr` with trace disabled, and `wrapCommandWithResettableTimeout` logged only at info level to the internal event logger before returning `nil` (exit code `0`). Operators and MCP clients observed a completely silent exit.

---

## Decision

We align stdio MCP lifecycle defaults, validation, configuration generation, and shutdown diagnostics around four invariants:

1. **Non-Premature Safe Default (`pkg/cli/timeout_hook_timeout_calculation.go`):**
   - `resolveMCPCommandTimeout` always handles every `isMCPLongLivedCommand` (`mcp serve`, `mcp daemon`, `mcp proxy`, `mcp supervise`, `mcp ide-adapter`, `mcp cursor-adapter`).
   - When `mcp_server.idle_timeout` is unset or `.zqk/mcp/config.yaml` is absent, it resolves to `InfiniteTimeout` (`detail: "default: disabled (unset)"`) instead of falling through to the CLI metrics baseline. Stdio client stdin EOF and OS signals govern session lifetime.
   - Explicit `"0"` (or zero-equivalent durations such as `"0s"`) resolves to `InfiniteTimeout` (`detail: "idle_timeout=0"`).
   - Positive Go durations (e.g., `"30m"`, `"1h"`) remain honored as resettable idle timeouts.
2. **Fail-Closed Validation of Invalid `idle_timeout` (`pkg/mcp/server_config.go`, `pkg/cli/timeout_hook_execution.go`, `cmd/zqk/mcp/mcp.go`):**
   - `mcp.ParseIdleTimeout` and `mcp.ValidateIdleTimeout` fail closed on malformed or negative duration strings (e.g., `"not-a-duration"`, `"-5m"`, `"10days"`).
   - `mcp.LoadMCPConfig`, `TimeoutHook.ValidateMCPCommandConfig`, `handleDaemonCommandTimeout`, and `cmd/zqk/mcp/mcp.go:runServe` return the validation error immediately instead of silently falling back to a short timeout.
3. **Documented Generated Config (`cmd/zqk/system/init.go`, `pkg/mcp/server_config.go`):**
   - `writeMCPConfigFile` emits `idle_timeout: "0"` with inline comments explaining the default, how `"0"` disables idle eviction, and how to opt into a positive Go duration.
4. **Explicit Idle-Shutdown Diagnostics (`pkg/mcp/serve_coordinator.go`, `pkg/cli/timeout_hook_resettable_timeout.go`):**
   - When an explicit `idle_timeout` triggers shutdown, `ServeCoordinator` emits `[MCP_WARN] MCP server idle_timeout shutdown triggered (idle_timeout=...)` through `traceLogf` (which passes `[MCP_WARN]` through to `os.Stderr` even when trace is disabled) and increments `timeoutShutdownsTotal` across both read-error and serve-loop timeout paths.
   - `wrapCommandWithResettableTimeout` logs a warning and writes `[MCP_WARN] <cmd> shutting down due to idle_timeout=<dur>` to its configured diagnostic writer (defaulting to `os.Stderr`).

```mermaid
flowchart TD
    Start["zqk mcp serve starts"] --> ReadCfg["Load .zqk/mcp/config.yaml"]
    ReadCfg --> CheckVal{"Validate mcp_server.idle_timeout"}
    CheckVal -->|"Malformed or negative"| FailClosed["Fail closed with config error (no 11s fallback)"]
    CheckVal -->|"Unset, missing, or 0"| Infinite["Resolve InfiniteTimeout (stdin EOF / OS signal lifecycle)"]
    CheckVal -->|"Positive duration D"| Resettable["Resettable idle timer (resets on client activity)"]
    Resettable -->|"No activity for D"| WarnLog["Emit [MCP_WARN] idle_timeout diagnostic to stderr / trace"]
    WarnLog --> GracefulExit["Graceful shutdown (exit 0)"]
```

---

## Verification Evidence (Three-Fold Proof)

All three proof layers execute hermetically under `-race` with zero `time.Sleep` calls:

| Proof Layer | Test Coverage | Verified Invariant |
|---|---|---|
| **Static Floor** | `TestMCPServe_StdioIdleTimeoutDefaultsAndLogging/static_floor_generated_config_and_safe_default`, `TestWriteMCPConfigFile_DocumentsIdleTimeoutDefault` | `writeMCPConfigFile` emits documented `idle_timeout: "0"` matching `mcp.DefaultMCPConfigYAML()`; unset or missing `idle_timeout` resolves to `InfiniteTimeout` even when a `3s` CLI metrics baseline is present. |
| **Operational Dynamic** | `TestMCPServe_StdioIdleTimeoutDefaultsAndLogging/operational_dynamic_default_stays_alive_and_explicit_idle_logs`, `TestServeCoordinator_HandleIdleTimeoutEmitsExplicitDiagnostic` | Default `mcp serve` runs without a deadline on `GetServerContext()`; explicit `idle_timeout: "60ms"` triggers graceful shutdown in both `TimeoutHook` and `ServeCoordinator` and emits explicit `[MCP_WARN]` diagnostics naming `idle_timeout` and the configured duration. |
| **Negative Boundary** | `TestMCPServe_StdioIdleTimeoutDefaultsAndLogging/negative_adversarial_boundary_invalid_fails_closed_and_zero_disables`, `TestServeCoordinator_HandleTimeoutAndNilContextSafe` | `"0"` / `"0s"` cleanly disable idle eviction; malformed and negative values (`"not-a-duration"`, `"-5m"`, `"10days"`, `"-1s"`) fail closed in `ParseIdleTimeout`, `LoadMCPConfig`, `ValidateMCPCommandConfig`, and `WrapCommandWithContext` without falling back to a short timeout. |

---

## Consequences

- **Positive:**
  - Freshly initialized workspaces and existing repos without `idle_timeout` stay connected cleanly past 11 seconds under deferred-schema MCP clients.
  - Operators opting into finite idle timeouts receive an explicit `[MCP_WARN]` stderr/trace line explaining why the server exited and how to adjust `idle_timeout`.
  - Misconfigured `idle_timeout` strings fail loudly at startup instead of causing mysterious timed exits.
- **Trade-off:**
  - Workspaces that intentionally want idle stdio server eviction must explicitly configure a positive Go duration under `mcp_server.idle_timeout`.

---

## Related

- [Platform Executability Probe in Portable `.mcp.json` Launcher ADR](./ADR_PORTABLE_MCP_LAUNCHER_EXEC_PROBE.md)
- [Typed Contracts for `pkg/mcp.Server` ADR](./ADR_MCP_SERVER_TYPED_INTERFACES.md)
- [Architecture Index](./INDEX.md)
- [Core Architecture Overview](./README.md)
