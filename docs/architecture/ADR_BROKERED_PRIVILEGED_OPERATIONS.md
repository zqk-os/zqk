# ADR: Brokered Privileged Operations

**Status**: Accepted  
**Date**: 2026-12-15  
**Scope**: `pkg/guard` (signed capability grants), `pkg/broker` (PrivilegedBroker, CapabilityAdapter, constraints, redaction, audit)

---

## Context

GitHub issue #2916 asks for a way to let sandboxed builder and tester agents run privileged host operations without holding the privilege. The first case is container runtime access. A container socket is root-equivalent on the host: a container can mount the disk or run privileged. Opening that socket for every sandboxed command grants every agent root. Host products also cannot exempt one persona from the sandbox while leaving the rest confined.

The kernel already brokers one class of privileged write (the privileged-writer daemon on a local UNIX socket) and already signs one class of grant (protected-path write grants, issue #2768). Issue #2916 generalizes that pair: a signed grant names a capability, and a broker is the only process that holds the host privilege.

This decision records the requirement titled "Signed Capability Grants, Role Resolution & Deny-by-Default Broker Policy Core" on the broker-core priority plan. Later capabilities (package install, hardware, remote hosts) are new names in the same mechanism.

## Decision

Privileged host operations go through `PrivilegedBroker` in `pkg/broker`. The agent submits a `BrokerRequest`. The broker authorizes it, runs a registered `CapabilityAdapter`, and returns a `BrokerResult`. The agent never receives credentials, the runtime socket, or an unbounded log.

### 1. Signed CapabilityGrant

`guard.CapabilityGrant` (schema version 1) is an Ed25519-signed document. The signature covers the canonical JSON payload: id, version, capability, principal, persona_ref, role, lifetime, constraints, reason, issued_by, issued_at, expires_at, and key_id. The signature field itself is excluded. `key_id` is the first 16 hex characters of SHA-256 over the Ed25519 public key. Verification fails closed when the grant is unsigned, the key is absent from the trusted set, or `ed25519.Verify` rejects the signature.

A grant names at least one subject: a principal (seat or account), a persona_ref, or a role. Lifetime is one of:

- `once` — one successful authorization, then consumed.
- `until` — valid only with an `expires_at` strictly after issuance.
- `standing` — valid until revocation.

Issuance (`IssueCapabilityGrant`) writes `<project>/.zqk/guard/capability_grants/<id>.json` atomically at mode `0600` and appends guard-journal event `capability_grant_issue`. Revocation (`RevokeCapabilityGrant`) records the grant id in `revocations.json` and journal event `capability_grant_revoke`. The next authorization sees the revocation immediately. One-time use is recorded in `consumptions.json` only after constraints pass. A constraint failure does not consume a `once` grant.

Authorization (`VerifyAndAuthorize`) ranks candidates as direct principal, then persona, then role; newest `issued_at` wins a tie, then the lower id. Each candidate must verify, must not be revoked, must not be expired, and must not already be consumed. Corrupt revocation or consumption ledgers fail closed at store open.

Protected-path write grants (`zqk grant issue|list|revoke`) stay a separate ledger. They do not authorize a capability.

### 2. PrivilegedBroker and CapabilityAdapter

`NewPrivilegedBroker` requires a grant store and an audit log. Adapters register under a non-blank capability name with no whitespace. `CapabilityAdapter` is vendor-neutral:

- `Capability()` returns the name.
- `ValidateConstraints` runs against the grant's constraint map before any `once` grant is consumed.
- `Execute` runs only after authorization, under a timeout context.

`Execute` order is fixed: normalize the request and mint a `BREQ-<unix nano>-<8 hex>` id when the caller omitted one; reject a blank capability or principal; refuse an unregistered capability (`denied_unknown_capability`); authorize and check constraints; run the adapter; redact; bound output; append the audit record. Adapter work is skipped on every refusal.

Timeouts default to 60 seconds and never exceed 10 minutes. Stdout and stderr default to 64 KiB. A tighter `max_output_bytes` constraint may lower that ceiling. Truncation keeps a valid UTF-8 prefix and the suffix `\n...[truncated]`. The result always carries `request_id`, and a successful result also carries `grant_id`.

### 3. Deny-by-default

No matching valid grant means denial. `CapabilityDeniedError` names the capability, the principal, the reason, and the request command `zqk grant request --capability <name>`. That command is the ask. It is not authorization and it is not execution. Unknown capabilities, blank identity, revoked grants, expired grants, consumed `once` grants, bad signatures, and untrusted keys take the same fail-closed path. Decisions are `allowed`, `denied_no_grant`, `denied_constraint`, `denied_unknown_capability`, and `execution_error`.

### 4. Constraints

Grant constraints are JSON-compatible maps (bool, string, finite number, list, nested map). Empty keys and non-finite floats are rejected at issue time. The adapter enforces the map for its capability. Shared container checks in `pkg/broker/constraints.go` cover:

- `require_digest` — image must contain `@sha256:`.
- `allowed_registries` — image host must be on the list (`docker.io` when the reference has no registry host).
- `forbid_privileged` — argument `privileged` must not be true.
- `allowed_bind_roots` — `bind_mount` and `bind_mounts` must fall under a named root.
- `max_output_bytes` — tightens the broker output cap.

A violation returns `CapabilityConstraintError` with the grant id and decision `denied_constraint`.

### 5. Audit hash chain

`AuditLog` appends JSONL at `<project>/.zqk/streams/broker_audit/audit.jsonl` (mode `0600`). Each entry stores `prev_hash` and `entry_hash`. The first `prev_hash` is the stream genesis hash (64 zero hex digits). `entry_hash` is the stream hash of the entry with the hash fields cleared, same construction as other hash-chained streams. `VerifyChain` fails closed on a broken link, a recomputed hash mismatch, reorder, or truncation. A summary is also appended to `<project>/.zqk/streams/guard_journal/journal.json` as event `broker_audit`. Argument maps stored on the entry are redacted first. Issue, use, revoke, and deny events use journal kinds `capability_grant_issue`, `capability_grant_use`, `capability_grant_revoke`, and `capability_grant_deny`.

### 6. Local socket

The sandbox reaches the broker through exactly one UNIX domain socket and through no container-runtime socket. `ResolveBrokerSocketPath` returns the canonical path `<projectRoot>/.zqk/run/zqk-broker.sock` (`BrokerSocketBasename`), then `paths.ResolveUnixSocketPath`. Paths longer than 96 bytes resolve to `$XDG_RUNTIME_DIR/zqk-<uid>/<16 hex>/zqk-broker.sock`, or `/tmp/zqk-<uid>/<16 hex>/zqk-broker.sock` when the runtime dir is unset or itself too long. The parent directory is mode `0700`. `SocketServer` binds mode `0600`.

`SocketServer` checks the peer UID (`SO_PEERCRED` on Linux, `LOCAL_PEERCRED` on Darwin) before it reads a frame. The peer UID must match the server UID. A mismatch is audited as `denied_peer_identity` with capability `broker.socket` and is not executed. Frames are one JSON object per line: action `ping` or `execute`. `execute` carries a `BrokerRequest` and returns a `BrokerResult`. Request frames cap at 1 MiB. Unknown actions, oversized frames, and unreadable peer credentials fail closed.

This socket is not `zqk-privileged-writer.sock` and it is not `/var/run/docker.sock`, the Docker Desktop socket, a Podman socket, or a containerd socket. The broker process is the only holder of the runtime socket and of operator credential helpers. The sandbox allowlist names the resolved broker socket and does not name a runtime socket. If the broker socket is absent, the agent still cannot open the runtime socket.

### 7. Credential redaction

`RedactCredentials` scrubs PEM private keys, bearer tokens, GitHub token shapes, AWS access-key ids, `DOCKER_AUTH_CONFIG`, JSON and env assignments for token, password, and secret fields, and userinfo embedded in URLs. `SecretProvider` may add extra secrets, replaced longest-first. Sensitive argument keys (password, secret, token, api key, private key, docker auth, authorization, credential) become `[REDACTED]` before the audit write. Redaction runs on stdout, stderr, errors, and denial reasons. The placeholder is `[REDACTED]`.

## Consequences

- **Positive**: One deny-by-default path covers container builds and later privileged capabilities. One-time grants survive constraint failures. Revocation is immediate. Audit and journal chains record who ran what, under which grant, with redacted arguments and a bounded result. Sandboxes open one `zqk-broker.sock`, and the peer UID must match the broker.
- **Trade-off**: Every capability needs an adapter that validates its own constraints. Write-grant CLI commands do not issue capability grants. Operators issue, list, and revoke through the capability grant store so signatures and journals stay intact.
- **Verification**: `pkg/guard/capability_grants_test.go` and `pkg/broker/broker_test.go` cover signature rejection, one-time consumption, role match, constraint refusal without consumption, revocation, redaction, output bounds, and `VerifyChain`.
