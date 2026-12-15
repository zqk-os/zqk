# ADR: Brokered Privileged Operations

> **Document ID:** `ADR-BROKERED-PRIVILEGED-OPERATIONS`
> **Status:** Accepted
> **Date:** 2026-12-15
> **Scope:** `pkg/guard` (signed capability grants), `pkg/broker` (deny-by-default broker), sibling unix-socket daemon of `PrivilegedWriterDaemon`
> **Domain:** Agent privilege boundary, capability authorization, local socket identity, audit
> **Lineage:** GitHub issue #2916; related #2768 (protected-path write grants), #2813 (seat identities), #2814 (grant and hook trust stores)
> **Operator runbook:** [BROKERED_PRIVILEGED_OPERATIONS.md](../guides/BROKERED_PRIVILEGED_OPERATIONS.md)

## Overview

Sandboxed agents never receive a container runtime socket, registry credential, or signing key. They dial one local broker socket. The socket accepts the connection only when the peer uid matches the broker, then a signed capability grant authorizes the request. Missing, revoked, expired, or mismatched grants fail closed, and every decision is hash-chained.

---

## 1. Context and Problem Statement

Agents that build and test containers run inside the host agent product's sandbox. That sandbox cannot reach the container runtime socket, so a subagent cannot build, run, or pull an image. The host product has no per-agent sandbox exemption. Its global alternatives are to exclude a command from the sandbox or to allow the runtime socket for every sandboxed command. A container that can mount the host filesystem or run privileged is root-equivalent, so "allow the socket" means "give every agent root."

An agent also must not be able to grant itself the privilege. When a subagent asks to leave the sandbox, the host permission gate correctly refuses. The privilege has to be brokered by a component that already sits on the trust side of the sandbox, the same way the privileged-writer daemon brokers kernel CAS writes and signed path grants broker protected-path edits.

Issue #2916 asks for that broker, generalized beyond containers. `container.build`, `container.run`, and `container.pull` are the first capabilities. Later privileged operations (host package installs, hardware access, remote hosts) are new capabilities on the same mechanism, not new mechanisms. The core stays vendor-neutral: no container-engine binary name is hardcoded in `pkg/broker` or `pkg/guard`. Engine-specific execution lives behind `CapabilityAdapter`.

Phase 1 on this plan implements the enforcement core in-process: `guard.CapabilityGrant` / `CapabilityGrantStore` and `broker.PrivilegedBroker`. The socket listener is the deployment contract that puts a sandboxed agent on the untrusted side of that core. It is specified here so the daemon, when wired, cannot weaken the invariants the library already enforces.

---

## 2. Decision Drivers

1. **The agent never holds the privilege.** Credentials, the runtime socket, and the grant signing key stay on the broker side of the boundary.
2. **Deny by default.** No grant, an unknown capability, a blank principal, a bad signature, a revocation, an expiry, or a constraint miss is a refusal with an audit record. There is no implicit allow.
3. **Grants are signed capabilities, not path grants.** A grant names a capability, a target (principal, persona, or role), a lifetime, and constraints. Protected-path grants (`zqk grant issue`, ids `GRT-*`) are a different family and do not authorize broker execution.
4. **Same-uid is not a seat.** Socket mode `0600` stops other users. It does not stop another process of the same user. Peer pid, bound to a kernel seat, is the caller identity.
5. **One socket, nothing else.** A host sandbox that needs container work is allowed to connect to the broker socket only. The runtime socket stays closed.
6. **Audit is tamper-evident.** Every request, decision, and execution is hash-chained, and credential material is redacted before it is stored or returned.
7. **Vendor-neutral core.** Adapters implement `CapabilityAdapter`. The broker does not import a container engine.

---

## 3. Trust Model

```mermaid
flowchart TD
  Agent["Sandboxed agent (no runtime socket, no credentials)"]
  Sock["zqk-privileged-broker.sock mode 0600"]
  Peer["Peer UID equals server UID"]
  Broker["PrivilegedBroker.Execute"]
  Store["CapabilityGrantStore.VerifyAndAuthorize"]
  Adapter["CapabilityAdapter"]
  Audit["Hash-chained audit.jsonl and guard journal"]
  Runtime["Container runtime and credential helpers"]

  Agent -->|"connect only"| Sock
  Sock --> Peer
  Peer -->|"UID match, then the request body"| Broker
  Broker --> Store
  Store -->|"grant plus constraints"| Adapter
  Adapter --> Runtime
  Broker --> Audit
  Adapter -->|"exit code, bounded output, artifact"| Agent
```

Trust is layered:

| Layer | What it proves | What it does not prove |
| :--- | :--- | :--- |
| Host sandbox | The agent process cannot open the runtime socket | That a broker request is authorized |
| Socket mode `0600` | Other uids cannot connect | Which process of this uid is calling |
| Peer credentials | The kernel uid equals the broker uid (`LOCAL_PEERCRED` on Darwin, `SO_PEERCRED` on Linux) | Which seat that uid is, or that the JSON principal is that seat |
| Signed grant | An operator-trusted Ed25519 key authorized this capability for the request's principal, persona, or role, within lifetime and constraints | That the adapter succeeded |
| Audit chain | The decision that was recorded has not been rewritten | That a human has reviewed it |

`SocketServer` rejects a different uid before it reads a frame. It does not yet map the peer pid onto a seat. After the uid matches, `execute` passes the body's `principal`, `persona_ref`, and `role` into `PrivilegedBroker.Execute`. A same-uid caller still cannot create a grant. It can only use a grant that already names the subject it puts in the body. Direct in-process callers (tests, and the server after the uid check) are inside that boundary.

---

## 4. Decision

### 4.1 CapabilityGrant

A grant is an Ed25519-signed document, schema version `1`, id prefix `CGR`, persisted at `<projectRoot>/.zqk/guard/capability_grants/<id>.json` with mode `0600`. The signature covers the canonical payload: id, version, capability, principal, persona, role, lifetime, constraints, reason, issuer, issued-at, expires-at, and key id. The signature field itself is excluded. Verification uses the store's trusted public keys and fails closed on an unknown key, a bad signature, or a tampered body.

At least one of `principal`, `persona_ref`, or `role` is required. Matching precedence is direct principal, then persona, then role (case-insensitive role match). Ties break to the newest `issued_at`, then ascending id.

Issuing, revoking, and recording consumption append to the guard journal (`capability_grant_issue`, `capability_grant_use`, `capability_grant_revoke`, `capability_grant_deny`). Revocation is immediate: a revoked id is refused on the next authorize, with no cache grace. Revocations live in `revocations.json` beside the grants. One-time consumption lives in `consumptions.json`.

Hand-editing these files is not an issuance path. A mutation of a signed field fails verification. Operators do not treat `zqk grant issue` as a capability grant; that command issues protected-path write grants only.

### 4.2 Lifetimes

| Lifetime | Meaning | Expiry | Second use |
| :--- | :--- | :--- | :--- |
| `once` | Exactly one successful authorization | Optional `expires_at`, which must be in the future if set | Refused. Consumption is persisted before the decision returns. A constraint failure does not consume the grant. |
| `until` | Repeated use until a deadline | `expires_at` is required and must be strictly after issue time | Allowed until the deadline, then refused |
| `standing` | Repeated use until revocation | Optional `expires_at` | Allowed until revoke, or until optional expiry |

`LifetimeUntil` without a future `expires_at` is refused at issue time. An expired grant is refused even if it has not been revoked. A store that cannot be read, or a consumption record that cannot be persisted, is a denial, not an allow.

### 4.3 Deny-by-default broker

`PrivilegedBroker` is constructed only with a grant store and an audit log. `Execute` proceeds in this order:

1. Normalize the request. Mint a `BREQ-<unixnano>-<hex>` request id when the caller omitted one.
2. Redact argument values whose keys look like secrets before any audit write.
3. Refuse a blank capability (`denied_unknown_capability`) and a blank principal (`denied_no_grant`).
4. Refuse a capability with no registered `CapabilityAdapter` (`denied_unknown_capability`).
5. Call `VerifyAndAuthorize` with the adapter's `ValidateConstraints` as `ConstraintCheck`, so a constraint miss is evaluated before a `once` grant is consumed.
6. On success, run the adapter under a timeout (default 60s, hard cap 10 minutes).
7. Redact stdout, stderr, and errors, then bound each stream to 64 KiB (or the tighter `max_output_bytes` constraint).
8. Record the outcome. An allow or an execution error is a hard audit failure if the log append fails. Denials are recorded best-effort and still returned as errors.

Decision vocabulary: `allowed`, `denied_no_grant`, `denied_constraint`, `denied_unknown_capability`, `denied_peer_identity`, `execution_error`.

A denial names the capability and the request path `zqk grant request --capability <name>`. That command records an operator-reviewable request (`.zqk/guard/capability_requests/CGRQ-*.json`); it does not grant or execute the capability. Approval remains an operator action (`zqk grant approve`) on the trust side of the socket.

Container constraints enforced by `broker.ValidateConstraints` when the grant sets them:

| Constraint | Refusal |
| :--- | :--- |
| `require_digest` | Image is missing or is a tag rather than `@sha256:` |
| `allowed_registries` | Image registry host is not on the allowlist |
| `forbid_privileged` | `privileged` is true |
| `allowed_bind_roots` | A bind mount is outside the named roots |
| `max_output_bytes` | Tightens the 64 KiB output cap |

The adapter interface is the extension point for the remaining #2916 container constraints (push targets, capability allowlist, resource limits, network profiles, remote-host profiles, request-id labels, and cleanup scoped to those labels). Those constraints are part of this decision's contract for `container.*` adapters. They are not a second broker.

Credential helpers stay inside the adapter. `RedactCredentials` strips bearer tokens, basic-auth URLs, PEM private keys, GitHub tokens, AWS access-key ids, `DOCKER_AUTH_CONFIG`, and common secret assignments, plus any secrets the broker's `SecretProvider` returns. Redacted text is replaced with `[REDACTED]`. The agent's result and the audit record both use the redacted form.

---

## 5. Socket Peer Identity and Audit

### 5.1 Socket peer identity

The broker daemon is a sibling of `PrivilegedWriterDaemon`, not a widening of it. The privileged-writer socket mutates CAS. The overseer socket controls daemons. Neither is a substitute for the broker socket, and neither is added to the agent sandbox allowlist.

**Socket path.** `ResolveBrokerSocketPath` uses `<projectRoot>/.zqk/run/zqk-privileged-broker.sock` (`BrokerSocketBasename`), then `paths.ResolveUnixSocketPath`. When the canonical path is longer than 96 bytes, both sides use `$XDG_RUNTIME_DIR/zqk-<uid>/<sha256(projectRoot)[:16]>/zqk-privileged-broker.sock`, or `/tmp/zqk-<uid>/<hash>/zqk-privileged-broker.sock` when `XDG_RUNTIME_DIR` is unset or still too long. The parent directory is `0700`. The socket is `0600` after listen.

**Peer credentials.** `DefaultPeerUIDVerifier` runs before a frame is parsed:

- Darwin: `getsockopt(LOCAL_PEERCRED)` and `unix.Xucred.Uid`.
- Linux: `getsockopt(SO_PEERCRED)` and `unix.Ucred.Uid`.
- Any other OS: fail closed. The connection is not accepted as anonymous.

The uid must equal `os.Getuid()`. A mismatch, or credentials that cannot be read, is audited as `denied_peer_identity` with principal `unix-peer`, capability `broker.socket`, and operation `connect`. `Execute` does not run.

**What the uid check does not do.** It does not resolve the peer pid to a seat, and it does not overwrite the request body. `execute` authorizes whatever principal, persona, and role the body names. The grant store is what stops a same-uid caller from using a subject it was not given.

**Frames.** One JSON object per line. Actions are `ping` and `execute`. Request frames cap at 1 MiB. Read and write deadlines are 10 seconds. Dial timeout is 5 seconds. Unknown actions and oversized frames fail closed.

**What the agent receives.** Exit code, redacted and bounded stdout and stderr, an artifact path, the request id, and the grant id when a grant matched. It does not receive a forwarded runtime socket, a credential, or the signing key.

**Implementation status.** `SocketServer` and `SocketClient` are in `pkg/broker/socket.go`, with `peercred_darwin.go` and `peercred_linux.go`. No `zqk` daemon verb starts that listener yet. Until a listener is bound at the resolved path and the runbook preflight passes, operators do not add any socket to the sandbox allowlist. They do not add the container runtime socket in the meantime.

### 5.2 Audit

Every broker outcome is an `AuditEntry` in `<projectRoot>/.zqk/streams/broker_audit/audit.jsonl` (mode `0600`). Each line stores `prev_hash` and `entry_hash`. `AuditLog.VerifyChain` walks the file from genesis and fails on a gap, a rewrite, or a tail that does not match. A summary is also appended to the guard journal as `broker_audit`.

The entry records timestamp, request id, principal, persona, role, capability, operation, grant id, decision, reason, exit code, duration, and redacted arguments. It does not record raw credentials. Operators do not rewrite the JSONL to "fix" a line. A broken chain is an incident, not a formatting error.

The audit must be able to answer: who ran what, under which grant, with what result. Concurrent agents are isolated by request id. Cleanup of runtime objects, when an adapter creates them, may touch only objects labeled with that request id.

---

## 6. Consequences

- A sandboxed agent with no grant is refused, and the refusal names the missing capability.
- A `once` grant authorizes a single execution. The second use is refused. A constraint violation does not burn the one-time grant.
- A role-scoped grant authorizes a seat that presents that role, and no other capability.
- Revocation and expiry stop the next call immediately; the broker reloads revocation and consumption ledgers on each authorization so an operator `zqk grant revoke` takes effect without restarting the daemon.
- Adapter stdout, stderr, errors, and audit arguments are credential-redacted and size-bounded.
- The container runtime socket, the privileged-writer socket, and the overseer socket stay out of the agent sandbox.
- `pkg/broker` and `pkg/guard` stay vendor-neutral. Engine binaries and vendor CLIs live in adapters.
- `zqk grant request|approve|list|revoke` manage signed capability grants in the project guard store; `broker.SocketServer` and `broker.SocketClient` enforce peer UID verification over `zqk-privileged-broker.sock`.
- Tests that lock the Phase 1 core live beside the implementation: `pkg/guard/capability_grants_test.go`, `pkg/broker/broker_test.go`, `pkg/broker/socket_test.go`, and `cmd/zqk/grant/capability_grant_test.go`.

---

## 7. Package Map

| Package / Surface | Responsibility |
| :--- | :--- |
| `pkg/guard` | Ed25519-signed `CapabilityGrant` schema, `CapabilityGrantStore`, role/persona resolution, immediate revocation, atomic `once` consumption |
| `pkg/broker` | Vendor-neutral `PrivilegedBroker`, `CapabilityAdapter`, `ValidateConstraints`, credential redaction, hash-chained `AuditLog`, `SocketServer`/`SocketClient` with peer UID verification |
| `cmd/zqk/grant` | `zqk grant request`, `approve`, `list --capability`, and `revoke CGR-...` CLI subcommands |
| `docs/guides/BROKERED_PRIVILEGED_OPERATIONS.md` | Operator sandbox-socket runbook and audit verification guide |
