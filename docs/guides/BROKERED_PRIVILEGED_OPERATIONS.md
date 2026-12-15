# Brokered Privileged Operations

Operator runbook for GitHub issue #2916. Sandboxed agents ask `PrivilegedBroker` (`pkg/broker`) to run a privileged host operation. A signed capability grant (`pkg/guard`) is the only authorization. The agent never holds the container runtime socket or a credential.

The requirement is "Signed Capability Grants, Role Resolution & Deny-by-Default Broker Policy Core".

## Issue and revoke grants

Capability grants are not protected-path write grants. `zqk grant issue`, `zqk grant list`, and `zqk grant revoke` read and write the write-grant ledger only. They do not authorize `container.build` or any other capability.

Issue and revoke through `CapabilityGrantStore` so the Ed25519 signature, the mode `0600` file, and the guard journal are written together. Hand-editing JSON breaks the signature and fails closed.

Issue with `IssueCapabilityGrant` and a `CapabilityGrantSigner` whose public key is in the store's trusted set. Supply:

- `capability` — non-blank, no whitespace (for example `container.build`).
- At least one of `principal`, `persona_ref`, or `role`.
- `lifetime` — `once`, `until`, or `standing`.
- `until` requires `expires_at` or `expires_in` in the future.
- Optional `constraints` and `reason`.

The store writes `<project>/.zqk/guard/capability_grants/CGR-*.json` and journal event `capability_grant_issue`. `key_id` is the first 16 hex characters of SHA-256 over the signer public key.

Match order at use time is principal, then persona, then role. A newer `issued_at` beats an older grant of the same rank.

Revoke with `RevokeCapabilityGrant(grantID, revokedBy, reason)`. The id is appended to `<project>/.zqk/guard/capability_grants/revocations.json` and journal event `capability_grant_revoke`. The next request is denied even if the grant file is still on disk. `once` grants that already succeeded stay consumed; revocation stops any grant that has not yet been consumed.

List with `ListCapabilityGrants`. Active listings omit revoked, consumed `once`, and expired grants unless the filter asks for them. `IsRevoked` and `IsConsumed` answer a single id.

`once` is consumed only after constraints pass, in `consumptions.json`, with the request id. A second use returns "already been consumed".

## One broker socket

A sandboxed agent may open exactly one broker socket. It may not open a container runtime socket. Allowing the runtime socket gives the agent root on the host.

Canonical rendezvous, from `ResolveBrokerSocketPath`:

`<projectRoot>/.zqk/run/zqk-broker.sock`

If that path is longer than 96 bytes, the same helper shortens it with `paths.ResolveUnixSocketPath`. The short path is `$XDG_RUNTIME_DIR/zqk-<uid>/<16 hex>/zqk-broker.sock`, or `/tmp/zqk-<uid>/<16 hex>/zqk-broker.sock` when `XDG_RUNTIME_DIR` is unset or too long. Put that resolved path on the allowlist. Do not guess a second `/tmp` name.

```bash
# After SocketServer is listening. Basename must be zqk-broker.sock.
ls -ld "$(dirname "$BROKER_SOCK")" "$BROKER_SOCK"
# directory: drwx------   socket: srw-------
```

Parent directory mode is `0700`. Socket mode is `0600`. The connecting process UID must equal the server UID. A mismatch is refused before the frame is parsed and audited as `denied_peer_identity`. Clients send one JSON line per call: `{"action":"ping"}` or `{"action":"execute","request":{...}}`. Do not follow a symlink from this path onto a runtime socket.

Leave these off the sandbox allowlist:

- `/var/run/docker.sock` and `~/.docker/run/docker.sock`
- `/run/podman/podman.sock` and `$XDG_RUNTIME_DIR/podman/podman.sock`
- containerd and nerdctl sockets

`zqk-privileged-writer.sock` is the kernel-write daemon. It is not this broker. If Mode B membrane writes are also required, that socket is a second, separate allowlist entry. It never substitutes for the broker socket, and it never carries container access.

If `BROKER_SOCK` is missing, do not widen the sandbox. Absence stays fail-closed: the agent still cannot dial the runtime.

## Deny-by-default requests

With no valid grant, `PrivilegedBroker.Execute` does not call the adapter. The error text is the request path:

```text
capability denied: capability=container.build principal=SEAT-ALICE (no matching capability grant found). Request a signed grant with: zqk grant request --capability container.build
```

`zqk grant request --capability <name>` is the ask an agent prints. It does not run the capability and it does not sign a grant. An operator reads that line and issues a signed grant for that capability, principal, persona, or role. Until `VerifyAndAuthorize` accepts a grant, every retry is denied and audited as `denied_no_grant`.

The same refusal covers a blank principal (`denied_no_grant`), an unknown capability name (`denied_unknown_capability`), a revoked or expired or consumed grant, a bad signature, and an untrusted `key_id`. Constraint failures use `denied_constraint` and name the grant id. They do not consume a `once` grant, so a corrected request can still use it.

Each denial carries its own `BREQ-` request id. The adapter execution counter stays at zero.

## Audit inspection

Broker decisions are appended to:

`<project>/.zqk/streams/broker_audit/audit.jsonl`

A summary row is also appended to `<project>/.zqk/streams/guard_journal/journal.json` with event `broker_audit` and field `audit_hash`. Grant lifecycle rows in that journal use `capability_grant_issue`, `capability_grant_use`, `capability_grant_revoke`, and `capability_grant_deny`.

Each audit line has `request_id`, `principal`, `persona_ref`, `role`, `capability`, `operation`, `grant_id`, `decision`, `reason`, `exit_code`, `duration_ms`, redacted `arguments_redacted`, `prev_hash`, and `entry_hash`. Decisions are `allowed`, `denied_no_grant`, `denied_constraint`, `denied_unknown_capability`, and `execution_error`.

`AuditLog.Query` filters on those identity fields plus `since`, `until`, and `limit`. `AuditLog.VerifyChain` walks from the genesis `prev_hash` (64 zeroes) and fails closed if a link, order, or body hash does not match.

```bash
# Confirm the log exists and contains no raw token assignment you just rotated.
test -f .zqk/streams/broker_audit/audit.jsonl
# Inspect one request. Prefer Query in process; jq is a read-only view.
jq -c 'select(.request_id=="'"$BREQ"'")' .zqk/streams/broker_audit/audit.jsonl
```

Do not truncate or rewrite the JSONL. A partial line fails the next read closed, and a rewritten body fails `VerifyChain`.

## Constraints and redaction

Container-shaped grants should set the constraints the adapter will enforce:

- `require_digest: true` refuses tags. The image reference must include `@sha256:`.
- `allowed_registries` is a host list. A name with no registry host is treated as `docker.io`.
- `forbid_privileged: true` refuses argument `privileged`.
- `allowed_bind_roots` refuses `bind_mount` and `bind_mounts` outside those roots.
- `max_output_bytes` may only tighten the default 64 KiB cap.

Stdout and stderr are redacted, then cut to that cap. Truncation sets `truncated` and keeps a UTF-8 prefix plus `\n...[truncated]`. The default timeout is 60 seconds and the hard ceiling is 10 minutes.

`RedactCredentials` replaces PEM private keys, bearer tokens, GitHub token shapes, AWS access-key ids, Docker auth payloads, password and token env assignments, and URL userinfo with `[REDACTED]`. Argument keys that contain password, secret, token, api key, private key, docker auth, authorization, or credential are replaced entirely. `SecretProvider` on the broker adds extra exact secrets, longest first. The same scrub runs on audit reasons and on returned errors. After a run, the JSONL and the agent-visible stdout must not contain the secret material.
