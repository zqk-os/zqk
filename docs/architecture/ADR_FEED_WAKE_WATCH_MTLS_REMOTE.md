# ADR: Remote MCP TCP and mTLS Client Certificate Authentication for `feed wake` and `feed watch`

**Status:** Accepted  
**Date:** 2026-12-23  
**Scope:** `pkg/zqkenv/vars.go`, `pkg/mcp/client_tls.go`, `pkg/mcp/proxy.go`, `pkg/mcp/feed_steer_wake.go`, `pkg/mcp/server_handlers_events.go`, `pkg/mcp/message_processor.go`, `cmd/zqk/feed/mcp_daemon.go`, `cmd/zqk/feed/helpers.go`, `cmd/zqk/feed/wake.go`, `cmd/zqk/feed/watch.go`, `cmd/zqk/feed/remote_mtls_3167_test.go`, `.zqk/cli/specs/{feed,agent/feed}/{wake,watch}_command.yaml`, `pkg/cli/bldr_cli_cmd_v1/*{wake,watch}_command_builder.go`

---

## Context

When an operator runs the MCP daemon on a host with mutual TLS (`zqk mcp serve --tcp <addr> --tls-cert ... --tls-key ... --tls-ca ...`) and shares project files with a container or remote seat, the remote seat can append events to the local feed JSONL stream but previously could not participate in live MCP event notification or subscription (GitHub #3167):

- `zqk feed wake` exposed no `--tcp` or client TLS/mTLS flags and dialed loopback plaintext only.
- `zqk feed watch` exposed `--tcp`, but had no client certificate/key/CA flags and relied on a local loopback `daemon.token` file.
- `Server.handleEventsSubscribe` resolved `clientID` from the single-client `Server.clientID` field instead of per-connection `mcpConnectionState`, causing multi-client TCP/mTLS subscribers without an explicit `clientId` param to bind to a stale `transportWriter`.
- `ProxyDaemon.PublishDaemonEvent` and `ProxyDaemon.queryRPC` did not enforce TLS 1.3 client authentication or fail closed on `initialize` errors over mTLS.

---

## Decision

We introduce a shared, fail-closed MCP TCP + mTLS client dialer in `pkg/mcp`, wire identical flags and environment variables into `feed wake`, `agent feed wake`, `feed watch`, and `agent feed watch`, and close multi-client event subscription and pre-auth notification gaps on the MCP server:

1. **Canonical Client Env Vars (`pkg/zqkenv/vars.go`):**
   - `ZQK_MCP_TCP`, `ZQK_MCP_TLS_CERT`, `ZQK_MCP_TLS_KEY`, and `ZQK_MCP_TLS_CA` (brand-prefixed via `brand.EnvVar`).
2. **Shared Client TLS Config & Dialer (`pkg/mcp/client_tls.go`):**
   - `ClientTLSOptions`, `ResolveDaemonTCPWithEnv`, `ResolveClientTLSOptions`, `ValidateClientDialConfig`, `BuildTLSConfig`, `DialTCP`, and `DialTCPWithTimeout`.
   - Enforces TLS 1.3 (`MinVersion: tls.VersionTLS13`), sets `ServerName` from the dial host (supporting both DNS names such as `host.docker.internal` and IP literals), verifies server certificates against `--tls-ca`, and presents `--tls-cert` + `--tls-key`.
   - **Fail-Closed Boundaries:**
     - Partial client keypair (`--tls-cert` without `--tls-key` or vice versa) fails closed.
     - Unreadable or invalid PEM files fail closed without plaintext fallback.
     - Non-loopback `--tcp` addresses without full mTLS (`--tls-cert`, `--tls-key`, `--tls-ca`) fail closed with an actionable error.
     - Plaintext loopback TCP with no TLS options preserves backward-compatible local behavior including `ReadLoopbackDaemonToken`.
3. **Authenticated mTLS Event Publish, Subscribe & Query (`pkg/mcp/proxy.go`, `pkg/mcp/feed_steer_wake.go`, `pkg/mcp/server_handlers_events.go`, `pkg/mcp/message_processor.go`):**
   - `ProxyDaemon.WithTLS(opts)` dials through `DialTCPWithTimeout`. When client certificates are configured, `ProxyDaemon` and `feed watch` omit local `daemon_token` so the daemon authenticates strictly via the verified mTLS client certificate and binds its registered kernel account.
   - Over TLS/mTLS, `PublishDaemonEvent` authenticates via `initialize` (failing closed on JSON-RPC errors), emits `notifications/event`, and synchronizes on a follow-up `ping` response so delivery completes before socket teardown.
   - `MessageProcessor` rejects unauthenticated `notifications/event` and `events/list` on TLS/mTLS multi-client connections until `initialize` succeeds.
   - `Server.handleEventsSubscribe` resolves per-connection `clientID` from `mcpConnectionState` so concurrent multi-client mTLS `feed watch` subscribers bind to their own connection writer and message queue.
4. **CLI Surface & Spec/Builder Parity (`cmd/zqk/feed/`, `.zqk/cli/specs/`, `pkg/cli/bldr_cli_cmd_v1/`):**
   - Added `--tcp`, `--tls-cert`, `--tls-key`, `--tls-ca` (plus env var fallbacks and container-to-host examples) to `feed wake`, `agent feed wake`, `feed watch`, and `agent feed watch` specs and regenerated builders.
   - `feed watch` validates dial/TLS config before entering its reconnect loop and exits fail-closed on TLS certificate/CA or MCP authentication rejection instead of spinning silently.
   - `feed wake` validates explicit remote/TLS dial config before appending and surfaces remote mTLS publish/query errors fail-closed.

```mermaid
flowchart LR
    ContainerWake["Container: zqk feed wake --tcp host:8443 --tls-*"] -->|"TLS 1.3 mTLS (Client Cert)"| Daemon["Host: zqk mcp serve --tcp :8443 --tls-*"]
    Daemon -->|"Verify CA + Active Kernel Account"| Auth["handleMultiClientAuthenticationFlow"]
    Auth -->|"Publish action.required + ping sync"| Emitter["EventEmitter"]
    Emitter -->|"Per-Connection Queue (mcpConnectionState)"| Watch["Remote/Host: zqk feed watch --tcp host:8443 --tls-*"]
```

---

## Operator Workflow (Container-to-Host mTLS)

1. **Provision Kernel Accounts:** Ensure active, non-revoked kernel accounts exist for both sender and listener certificates (e.g., `ACC-CONTAINER-WAKE` and `ACC-REMOTE-WATCH`).
2. **Run Host MCP Daemon with mTLS:**
   ```bash
   zqk mcp serve --tcp 0.0.0.0:8443 --tls-cert /certs/server.crt --tls-key /certs/server.key --tls-ca /certs/ca.crt
   ```
3. **Configure Remote/Container Environment (or CLI Flags):**
   ```bash
   export ZQK_MCP_TCP=host.docker.internal:8443
   export ZQK_MCP_TLS_CERT=/certs/client.crt
   export ZQK_MCP_TLS_KEY=/certs/client.key
   export ZQK_MCP_TLS_CA=/certs/ca.crt
   ```
4. **Watch and Wake Over mTLS:**
   ```bash
   zqk feed watch --agent-id remote-worker-01
   zqk feed wake --agent-id container-01 --to-agent-id remote-worker-01 --await-peer-ack --message "ATTN host: task ready"
   ```

---

## Verification

Verified via `go test -race -count=1 ./pkg/mcp/... ./cmd/zqk/feed/... ./pkg/cli/bldr_cli_cmd_v1/...` and `go run ./cmd/zqk-vet -suite docs`, anchored by `TestFeedWakeAndWatch_RemoteMTLS3167` in `cmd/zqk/feed/remote_mtls_3167_test.go`:

| Proof Layer | Coverage | Verified Invariant |
|---|---|---|
| **Static Floor** | `static_floor_flags_help_and_spec_builder_parity` | `feed wake`, `agent feed wake`, `feed watch`, and `agent feed watch` expose `--tcp`, `--tls-cert`, `--tls-key`, `--tls-ca`, env var fallbacks, and container-to-host mTLS help docs with zero YAML-spec/builder drift. |
| **Operational Dynamic** | `operational_remote_mtls_wake_delivers_to_mtls_watch_via_flags_and_env` | Real ephemeral TLS 1.3 `ServeMTLS` server authenticates both `feed watch` and `feed wake` (via CLI flags and via `ZQK_MCP_*` env vars, without any local `daemon.token`) using distinct active kernel accounts, reports `mcp_subscribers >= 1`, and delivers `action.required` end-to-end. |
| **Negative Boundary** | `negative_non_loopback_without_tls_fails_closed`, `negative_partial_and_corrupt_tls_flags_fail_closed`, `negative_untrusted_ca_and_revoked_cert_fail_closed` | Non-loopback `--tcp` without full mTLS, partial `--tls-cert`/`--tls-key`, missing/corrupt PEM files, untrusted CAs, and revoked-account client certificates all fail closed without falling back to plaintext. |

---

## Related

- [Verified mTLS Client Certificate Authentication for MCP TCP Listeners ADR](./ADR_MCP_MTLS_CLIENT_CERT_AUTH.md)
- [`mcp ensure --tcp` IDE Config Propagation and Daemon Runtime `.gitignore` Hygiene ADR](./ADR_MCP_ENSURE_TCP_AND_GITIGNORE_HYGIENE.md)
- [Architecture Index](./INDEX.md)
- [Core Architecture Overview](./README.md)
