# ADR: Verified mTLS Client Certificate Authentication for MCP TCP Listeners

**Status:** Accepted  
**Date:** 2026-12-23  
**Scope:** `pkg/mcp/mtls_auth.go`, `pkg/mcp/context.go`, `pkg/mcp/server_lifecycle_builder.go`, `pkg/mcp/message_processor.go`, `pkg/mcp/server.go`, `pkg/mcp/server_tcp.go`, `pkg/mcp/server_init_helpers.go`, `pkg/mcp/mtls_client_cert_auth_test.go`

---

## Context

`Server.ServeMTLS` configures TLS 1.3 with `tls.RequireAndVerifyClientCert` and a configured CA pool so remote containers, CI runners, and key-less hosts can connect to an MCP TCP daemon without holding a local Ed25519 signing key or loopback adapter token.

Previously (GitHub #3153), `handleTCPConnection` discarded the `*tls.Conn` identity when constructing `ServerLifecycleBuilder` and `MessageProcessor`. Consequently, `handleAuthenticationFlow` in `multiClient` mode only evaluated loopback adapter tokens and explicit JSON-RPC credentials, rejecting every key-less mTLS client with:

```text
Authentication required: loopback/TCP MCP listener requires verified credentials or mTLS
```

even after Go's TLS stack had already verified the client certificate chain against the trusted CA.

---

## Decision

We propagate verified `*tls.ConnectionState` into per-connection `mcpConnectionState` and authenticate key-less `multiClient` sessions from CA-verified client certificates before falling back to `Unauthenticated`:

1. **TLS Plumbing (`server_tcp.go`, `server_lifecycle_builder.go`, `message_processor.go`, `server.go`, `context.go`):**
   - `handleTCPConnection` runs `tlsConn.HandshakeContext(s.shutdownCtx)` and captures an immutable `tls.ConnectionState` snapshot.
   - `ServerLifecycleBuilder.WithTLSConnectionState` passes the snapshot into `MessageProcessor.SetTLSConnectionState` and thread-safe `mcpConnectionState`, which `attachConnectionContext` binds onto every request `context.Context`.
2. **Certificate Identity Extraction (`pkg/mcp/mtls_auth.go`):**
   - `hasVerifiedMTLSClientCert` requires `HandshakeComplete` and non-nil `VerifiedChains[0][0]`; unverified `PeerCertificates` are never trusted.
   - `extractVerifiedMTLSIdentity` inspects SAN URIs (`zqk://account/<ACC-ID>`, `spiffe://<domain>/.../account/<ACC-ID>`), account-typed SAN DNS/Email (`ACC-*` / `account:*`), trimmed `Subject.CommonName`, and single-email SAN fallback. Ambiguous or conflicting claims fail closed.
3. **Kernel Account Verification (`pkg/mcp/mtls_auth.go`, `pkg/mcp/server_init_helpers.go`):**
   - `handleMultiClientAuthenticationFlow` preserves loopback token and explicit credential verification first, then calls `authenticateFromVerifiedMTLS` before returning `Unauthenticated`.
   - Extracted identities must resolve to a registered `account` object with `status == active` and `revoked != true`.

```mermaid
flowchart TD
    Accept["ServeMTLS accepts *tls.Conn"] --> HS["HandshakeContext (TLS 1.3 RequireAndVerifyClientCert)"]
    HS -->|"Handshake fails"| Close["Close before ServeLoop"]
    HS -->|"OK"| Snap["Snapshot tls.ConnectionState -> mcpConnectionState"]
    Snap --> Init["initialize -> handleMultiClientAuthenticationFlow"]
    Init --> Check{"Loopback token or explicit creds?"}
    Check -->|"Yes"| Existing["Existing token/credential auth"]
    Check -->|"No"| Chain{"VerifiedChains[0][0] present?"}
    Chain -->|"No"| Reject["Unauthenticated (-32000)"]
    Chain -->|"Yes"| Extract["extractVerifiedMTLSIdentity (SAN / CN)"]
    Extract -->|"Ambiguous / empty"| Reject
    Extract -->|"Single identity"| Lookup["resolveVerifiedMTLSAccount (active)"]
    Lookup -->|"Missing / revoked / inactive"| Reject
    Lookup -->|"Active ACC-*"| Claim{"capabilities.account_id matches?"}
    Claim -->|"Mismatch"| Reject
    Claim -->|"Omitted or Match"| Bind["Bind per-conn SecurityContext"]
```

---

## Security Model

- **Fail-Closed Verification Chain:** Only `tlsState.VerifiedChains[0][0]` after `HandshakeComplete == true` is accepted. Plain TCP (`ServeTCP`) and unilateral TLS (`ServeTLS`) have empty `VerifiedChains` and continue rejecting bare `account_id` claims.
- **No Raw Certificate Trust:** A CA-signed certificate alone never grants access; its identity must map to an existing, explicitly `active`, non-revoked `account` object in the project kernel.
- **Confused-Deputy Prevention:** If `capabilities.account_id` or `capabilities.accountId` is supplied during `initialize`, it must match the certificate's canonical account ID; any mismatch fails closed with `Unauthenticated (-32000)`.
- **Zero Client Self-Elevation:** `authenticateFromVerifiedMTLS` clears any client-supplied `capabilities.roles` and `capabilities.permissions` and populates `SecurityContext` strictly from the verified kernel account record. Existing MCP `--profile`, allowlist, and per-tool RBAC checks remain fully enforced.
- **Per-Connection Isolation:** TLS state and resolved `SecurityContext` remain scoped strictly to `mcpConnectionState`, preventing cross-connection clobbering on concurrent `multiClient` daemons.

---

## Operator Workflow

1. **Provision Kernel Account:** Register an active kernel account (e.g., `ACC-REMOTE-WORKER`) with least-privilege roles/permissions.
2. **Issue CA-Signed Client Certificate:** Issue a client leaf certificate signed by the MCP server's `--tls-ca` CA with either:
   - SAN URI `zqk://account/ACC-REMOTE-WORKER` (or `spiffe://<trust-domain>/.../account/ACC-REMOTE-WORKER`), or
   - `Subject.CommonName = ACC-REMOTE-WORKER` (matching SAN URI if both are set).
3. **Run MCP Daemon with mTLS:** Start `zqk mcp serve --tcp <addr> --tls-cert <server.crt> --tls-key <server.key> --tls-ca <ca.crt>`.
4. **Connect Key-Less Remote Client:** Mount only the CA cert and client cert/key into the remote container or host; no local Ed25519 signing key or loopback token is required to complete `initialize` and invoke authorized MCP tools.

---

## Consequences

- **Positive:**
  - Resolves GitHub #3153: key-less remote containers and hosts authenticate natively over mTLS using standard X.509/SPIFFE workload identities.
  - Preserves strict per-connection `SecurityContext` isolation, RBAC enforcement, and backward compatibility with loopback tokens and explicit credentials.
  - Rejects rogue-CA peers before allocating per-connection serve loops.
- **Trade-off:**
  - Certificates containing both a SAN account URI and a non-matching Common Name are rejected as ambiguous; operators must keep SAN and CN aligned or omit CN when using a SAN URI.

---

## Verification

Verified via `go test -race -count=1 ./pkg/mcp/...`, `go vet ./pkg/mcp/...`, and `go run ./cmd/zqk-vet -suite docs`, anchored by `TestMCPServer_MTLSClientCertAuth` in `pkg/mcp/mtls_client_cert_auth_test.go`:

| Proof Layer | Coverage | Verified Invariant |
|---|---|---|
| **Static Floor** | `static_floor_valid_*`, `static_floor_invalid_*`, `static_floor_authenticate_from_verified_mtls_unit` | Extracts CN, `zqk://account/...`, `spiffe://.../account/...`, account DNS SAN, and email SAN; rejects `nil` state, incomplete handshake, empty `VerifiedChains`, conflicting SAN/CN claims, malformed URIs, and suspended accounts; strips client-claimed roles/permissions. |
| **Operational Dynamic** | `operational_keyless_cn_cert_without_token_or_signing_key`, `operational_keyless_zqk_san_uri_cert`, `operational_keyless_spiffe_san_uri_cert_with_matching_account_id` | Real ephemeral TLS 1.3 `ServeMTLS` listener authenticates key-less clients without tokens or signing keys, binds per-connection `SecurityContext`, executes authorized MCP tools, and enforces viewer RBAC denial on admin tools. |
| **Negative Boundary** | `negative_untrusted_ca_client_cert_rejected`, `negative_unknown_account_*`, `negative_revoked_account_*`, `negative_inactive_account_*`, `negative_confused_deputy_*`, `negative_conflicting_san_uri_and_cn_*`, `negative_plain_tcp_*`, `negative_unilateral_tls_*` | Untrusted CA fails TLS verification; unknown/revoked/inactive accounts, `account_id`/`accountId` mismatches, conflicting SAN/CN certs, plain TCP, and unilateral TLS all fail closed with `Unauthenticated (-32000)`. |

---

## Related

- [Typed Contracts for `pkg/mcp.Server` ADR](./ADR_MCP_SERVER_TYPED_INTERFACES.md)
- [Platform Executability Probe in Portable `.mcp.json` Launcher ADR](./ADR_PORTABLE_MCP_LAUNCHER_EXEC_PROBE.md)
- [Architecture Index](./INDEX.md)
- [Core Architecture Overview](./README.md)
