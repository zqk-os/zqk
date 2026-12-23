# ADR: `mcp ensure --tcp` IDE Config Propagation and Daemon Runtime `.gitignore` Hygiene

**Status:** Accepted  
**Date:** 2026-12-23  
**Scope:** `cmd/zqk/mcp/ensure.go`, `cmd/zqk/mcp/ensure_ide_sync.go`, `cmd/zqk/mcp/ensure_tcp_gitignore_3160_test.go`, `cmd/zqk/system/init.go`, `cmd/zqk/system/init_gitignore_mcp_3160_test.go`, `.gitignore`

---

## Context

Running multiple ZQK projects concurrently on a single host requires binding secondary project daemons to distinct loopback TCP ports (for example, `zqk mcp ensure --tcp 127.0.0.1:8444` in Project B while Project A owns the default `127.0.0.1:8443`).

Two hygiene and isolation defects surfaced in GitHub Issue #3160:

1. **Hardcoded Default Address in Generated IDE Configs:** `runEnsure` resolved `--tcp` for daemon probing and spawning, but delegated workspace IDE configuration refresh to `AutoInstallProjectOnly`, which hardcoded `DefaultDaemonTCP` (`127.0.0.1:8443`) into daemon-bridging workspace configs (`.cursor/mcp.json`, `.ide/mcp.json`). Opening Project B in an IDE silently bridged into Project A's daemon instead of Project B's `--tcp` target.
2. **Unignored Daemon Secret and PID Files:** Starting the loopback MCP daemon writes a `0600` bearer token (`.zqk/mcp/daemon.token`) and port-scoped PID files (`.zqk/mcp/daemon-<port>.pid`). Neither `cmd/zqk/system/init.go` (`defaultRequiredGitignorePatterns`) nor `mcp ensure` ensured these runtime artifacts were listed in `.gitignore`, risking accidental secret staging via `git add .zqk` or `git add -A`.

---

## Decision

We enforce fail-closed `--tcp` validation, deterministic workspace IDE config synchronization, and automatic `.gitignore` protection across both `zqk mcp ensure` and `zqk system init`:

1. **Fail-Closed `--tcp` Address Validation (`cmd/zqk/mcp/ensure_ide_sync.go`):**
   - `validateMCPTCPAddr(raw, explicit)` rejects explicitly empty values, missing hosts, non-numeric or out-of-range ports (`< 1` or `> 65535`), malformed `host:port` syntax, and non-loopback addresses (`!IsLoopbackAddr`) before any IDE config or daemon action runs.
   - Invalid `--tcp` inputs never silently fall back to `127.0.0.1:8443`.
2. **Workspace-Scoped IDE Config TCP Synchronization (`cmd/zqk/mcp/ensure_ide_sync.go`):**
   - `ensureProjectIDEConfigsWithTCP` runs `AutoInstallProjectOnly` and immediately executes `syncProjectIDEConfigsTCPAddr(projectRoot, validatedAddr, logger)` across all workspace JSON configs discovered via `ide.FindConfigs("", projectRoot)`.
   - Only workspace-local configs (`ide.IsWorkspaceConfig`) and ZQK server entries are updated; host-global IDE configs and unrelated third-party MCP servers are untouched.
   - Every daemon-bridging entry (`ide-adapter`, `cursor-adapter`, `proxy`, or existing `--tcp` / `--tcp=` flags) is synchronized to the validated `--tcp` address.
3. **Canonical `.gitignore` Protection (`cmd/zqk/system/init.go`, `cmd/zqk/mcp/ensure_ide_sync.go`, `.gitignore`):**
   - Add `.zqk/mcp/daemon.token`, `.zqk/mcp/daemon-*.pid`, and `.zqk/mcp/*.pid` to `defaultRequiredGitignorePatterns` in `cmd/zqk/system/init.go` and to repository root `.gitignore`.
   - Call `ensureMCPGitignoreHygiene(target.projectRoot)` idempotently in `runEnsure` so existing repositories initialized before this change are also protected non-destructively while keeping `.zqk/mcp/config.yaml` trackable.

```mermaid
flowchart TD
    Start["zqk mcp ensure --tcp addr"] --> Validate{"validateMCPTCPAddr(raw, explicit)"}
    Validate -->|"Invalid / empty / non-loopback"| FailClosed["Fail closed with error; write zero IDE configs"]
    Validate -->|"Valid loopback host:port"| Install["AutoInstallProjectOnly(projectRoot)"]
    Install --> Sync["syncProjectIDEConfigsTCPAddr(projectRoot, addr)"]
    Sync --> Gitignore["ensureMCPGitignoreHygiene(projectRoot)"]
    Gitignore --> Probe{"Existing daemon listening on addr?"}
    Probe -->|"Yes"| Done["Keep running daemon & update PID file"]
    Probe -->|"No"| Spawn["Spawn zqk-mcp-daemon --tcp addr"]
```

---

## Verification Evidence (Three-Fold Proof)

All three proof layers are verified hermetically with `t.TempDir()` under `-race`:

| Proof Layer | Test Coverage | Verified Invariant |
|---|---|---|
| **Static Floor** | `TestMCPEnsure_TCPAddressAndGitignoreHygiene/static_floor_propagates_custom_tcp_and_gitignore_patterns`, `TestUpdateGitignore_IgnoresMCPDaemonTokenAndPIDs_3160` | Generated `.cursor/mcp.json` and `.ide/mcp.json` carry `--tcp 127.0.0.1:8444` with zero `127.0.0.1:8443` references; extra workspace adapter entries rewrite while preserving third-party servers; `.gitignore` includes `.zqk/mcp/daemon.token`, `.zqk/mcp/daemon-*.pid`, and `.zqk/mcp/*.pid` idempotently. |
| **Operational Dynamic** | `TestMCPEnsure_TCPAddressAndGitignoreHygiene/operational_dynamic_ensure_writes_custom_tcp_and_git_ignores_secret_and_pid`, `TestUpdateGitignore_IgnoresMCPDaemonTokenAndPIDs_3160` | Running `mcp ensure --tcp <customAddr>` against a live loopback listener writes `<customAddr>` into workspace IDE configs without mutating host-global configs, and `git check-ignore` confirms `.zqk/mcp/daemon.token` and `.zqk/mcp/daemon-*.pid` are ignored while `.zqk/mcp/config.yaml` stays trackable. |
| **Negative Boundary** | `TestMCPEnsure_TCPAddressAndGitignoreHygiene/negative_adversarial_invalid_tcp_fails_closed_and_repairs_legacy_gitignore` | Eleven malformed, empty, out-of-range, and non-loopback `--tcp` values fail closed with zero IDE config writes; legacy `.gitignore` files missing `daemon.token` are repaired non-destructively. |

---

## Consequences

- **Positive:**
  - Multi-project operators running distinct `--tcp` ports receive accurate workspace IDE configs with zero cross-project daemon hijacking.
  - Loopback bearer tokens and PID files are ignored by default in new and existing repositories without hiding `.zqk/mcp/config.yaml`.
  - Malformed `--tcp` flags fail fast instead of stalling for 8 seconds or silently defaulting to port `8443`.
- **Trade-off:**
  - `mcp ensure` performs one lightweight workspace-local JSON pass and `.gitignore` check per invocation; both are idempotent no-ops when already synchronized.

---

## Related

- [Platform Executability Probe in Portable `.mcp.json` Launcher ADR](./ADR_PORTABLE_MCP_LAUNCHER_EXEC_PROBE.md)
- [Deterministic Test Isolation, Host-Global Config Guards & LIFO TempDir Teardown ADR](./ADR_DETERMINISTIC_TEST_ISOLATION_AND_TEARDOWN.md)
- [Architecture Index](./INDEX.md)
- [Core Architecture Overview](./README.md)
