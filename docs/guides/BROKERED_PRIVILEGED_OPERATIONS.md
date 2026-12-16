# Brokered Privileged Operations — Operator Sandbox-Socket Runbook

## Overview

Operators let a sandboxed agent reach exactly one unix socket, the broker, and nothing else. The broker checks an Ed25519 capability grant, runs the privileged operation, and returns a redacted result. The agent never receives the container runtime socket or a credential.

**Architecture:** [ADR_BROKERED_PRIVILEGED_OPERATIONS.md](../architecture/ADR_BROKERED_PRIVILEGED_OPERATIONS.md)
**Host Sandbox Profiles:** [BROKER_SANDBOX_HOST_GUIDES.md](BROKER_SANDBOX_HOST_GUIDES.md)
**Issue:** GitHub #2916 (Brokered Privileged Operations)

---

## 1. What you are deciding

A container that can mount the host or run privileged is root-equivalent. Allowing every sandboxed command to open the runtime socket gives every agent that privilege. This runbook is the opposite move: the sandbox may connect to the broker socket, and the broker decides each call.

Do this only after the preflight in section 4 passes. If the broker socket is not listening, start it with `zqk broker serve` and re-run `zqk broker doctor`. Do not add the runtime socket as a temporary exception.

Start the turnkey Unix-socket broker listener with `zqk broker serve` (which binds the project-scoped `0600` socket, enforces `LOCAL_PEERCRED`/`SO_PEERCRED` peer UID verification, wires the vendor-neutral container runtime adapters, verifies the tamper-evident audit hash chain, and drains cleanly on `SIGINT`/`SIGTERM`). Issue signed `CGR-*` capability grants with `zqk broker grants issue`. If nothing is listening on `zqk-privileged-broker.sock`, the preflight fails and the sandbox allowlist stays unchanged.

---

## 2. Identity, in the order the broker trusts it

1. **Peer uid** on the accepted connection. Darwin reads `LOCAL_PEERCRED`. Linux reads `SO_PEERCRED`. The uid must equal the broker process uid. Any other uid, or a platform that cannot report a uid, is `denied_peer_identity` and the frame is not read.
2. **Signed capability grant** for the principal, persona, or role in the request. Precedence is principal, then persona, then role. The uid check does not rewrite those fields and does not look up a seat for the peer pid.
3. **Constraints** on the grant, checked before a one-time grant is consumed.
4. **Audit record** for the decision, including refusals.

Socket mode `0600` and the uid check stop other users. They do not stop another process of the same user. That process still needs a grant for the subject it names.

`zqk grant issue` authorizes protected-path writes (`GRT-*`). It does not authorize `container.build`, `container.run`, or `container.pull`. Capability grants are `CGR-*` files under `.zqk/guard/capability_grants/`, signed by a key the grant store trusts. Do not hand-edit them. A changed signed field fails verification and the call is denied.

---

## 3. Lifetimes you can issue

| Lifetime | Issue when | What the agent gets |
| :--- | :--- | :--- |
| `once` | One build, one pull, or one run you are willing to approve individually | A single authorized execution. The second call is refused. A constraint refusal does not consume it. |
| `until` | A bounded working session | Calls until `expires_at`. That timestamp is required and must be in the future at issue time. |
| `standing` | A role that should keep the capability until you revoke it | Calls until you revoke the grant id, or until an optional `expires_at`. |

Revocation takes effect on the next call. There is no drain period.

Container grants should carry constraints rather than a blank map. The enforcement core already refuses, when the grant sets the matching constraint:

- an image that is not a digest (`require_digest`, the reference must contain `@sha256:`)
- a registry host outside `allowed_registries`
- `privileged: true` when `forbid_privileged` is set
- a bind mount outside `allowed_bind_roots`

Push targets, Linux capability lists, resource limits, network profiles, and remote-host profiles are part of the same grant contract for container adapters. A grant you would not give to a root shell on the host is a grant you do not sign.

---

## 4. Start and preflight the broker socket

Start the host-side broker daemon from the project root before launching any sandboxed agent:

```bash
# Start the local Unix-socket broker listener (0600 permissions, peer UID enforcement)
zqk broker serve

# Optional: override socket path, select runtime (docker|podman|nerdctl), or emit JSON readiness
zqk broker serve --socket /tmp/zqk-broker.sock --runtime podman --format json

# Optional: suppress stdout readiness output under a supervisor (systemd/launchd)
zqk broker serve --quiet
```

`zqk broker serve` binds the resolved Unix socket with mode `0600`, enforces same-UID peer credentials (`LOCAL_PEERCRED` on macOS, `SO_PEERCRED` on Linux), loads trusted Ed25519 public keys from `.zqk/guard/trusted_keys/*.pub` (and any `--trusted-key` paths), verifies the existing audit hash chain fail-closed, wires `container.pull`, `container.build`, and `container.run` adapters confined to the project root, and removes the socket file upon graceful `SIGINT`/`SIGTERM` shutdown.

Run the built-in preflight check to verify the live listener, socket permissions, owner UID, grant store, and audit chain:

```bash
zqk broker doctor
zqk broker doctor --json
```

Canonical path, before shortening:

```text
<projectRoot>/.zqk/run/zqk-privileged-broker.sock
```

Listeners and clients both shorten that path with `paths.ResolveUnixSocketPath` when it is longer than 96 bytes. The short directory is `$XDG_RUNTIME_DIR/zqk-<uid>/<hash>/` or `/tmp/zqk-<uid>/<hash>/`. `<hash>` is the first 16 hex characters of SHA-256 over the cleaned project root. The socket file is mode `0600`. The directory is mode `0700`.

Resolve and check it from the project root:

```bash
python3 - <<'PY'
import hashlib, os, stat, sys
root = os.path.realpath(os.getcwd())
canonical = os.path.join(root, ".zqk", "run", "zqk-privileged-broker.sock")
if len(canonical.encode()) <= 96:
    sock = canonical
else:
    digest = hashlib.sha256(root.encode()).hexdigest()[:16]
    base = os.path.basename(canonical)
    xdg = os.environ.get("XDG_RUNTIME_DIR", "").strip()
    user = f"zqk-{os.getuid()}"
    short_dir = os.path.join(xdg, user, digest) if xdg else ""
    if not short_dir or len(short_dir.encode()) + 1 + len(base.encode()) > 96:
        short_dir = os.path.join("/tmp", user, digest)
    sock = os.path.join(short_dir, base)
print(sock)
st = os.lstat(sock)
if not stat.S_ISSOCK(st.st_mode):
    sys.exit("not a socket")
mode = stat.S_IMODE(st.st_mode)
if mode != 0o600:
    sys.exit(f"mode is {mode:o}, want 600")
if st.st_uid != os.getuid():
    sys.exit(f"owner uid {st.st_uid} is not {os.getuid()}")
print("preflight ok")
PY
```

Any exit other than `preflight ok` means you do not change the sandbox. A missing socket, a regular file, a symlink, mode other than `600`, or a different owner is a failed preflight.

These paths are never the broker socket, and they stay out of the allowlist:

- `/var/run/docker.sock` and `~/.docker/run/docker.sock`
- `/run/podman/podman.sock` and the containerd socket
- the privileged-writer socket (CAS writes)
- the overseer socket (daemon control)

---

## 5. Allow the sandbox to reach that one socket

The host agent product cannot grant a single subagent a wider sandbox than the session, and a hook cannot move one command out of the sandbox. The only host-independent exception is a unix-socket connect allowlist.

1. Copy the absolute path printed by the preflight. Use the path itself, not its directory.
2. Add that path as the only unix-socket connect exception for the session that runs builder and tester agents.
3. Leave the runtime sockets, the privileged-writer socket, and the overseer socket off the list.
4. Apply the exception in the host's own sandbox control. Do not start the agent with the sandbox disabled, and do not mark a container CLI as globally unsandboxed. Those two switches are the failure this broker exists to avoid.
5. Start a sandboxed shell and check both sides:
   - a connect to the broker socket succeeds
   - a connect to the runtime socket fails

A Python probe that only attempts `connect` and prints `ok` or `denied`. Set `PROBE_SOCK` to the path under test:

```bash
PROBE_SOCK="$BROKER_SOCK" python3 - <<'PY'
import os, socket, sys
path = os.environ["PROBE_SOCK"]
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
try:
    s.connect(path)
except OSError as exc:
    print(f"denied {path}: {exc.strerror}")
    sys.exit(1)
print(f"ok {path}")
PY
```

Run it once with `PROBE_SOCK` set to the preflight path (expect `ok`) and once with the runtime socket path (expect `denied`). If the runtime socket connects, remove the allowlist entry and stop.

---

## 6. Confirm peer identity on a real call

After a sandboxed agent sends one request:

1. From a different uid, a connect must be audited as `denied_peer_identity` with principal `unix-peer`, capability `broker.socket`, and operation `connect`. No adapter runs.
2. From the broker's uid, a request with no grant must be `denied_no_grant` and must name the capability. The principal on that line is the principal in the request, because the uid check does not replace it.
3. Confirm the agent transcript contains no token, key, password, or `DOCKER_AUTH_CONFIG` value. Those strings are replaced with `[REDACTED]` before the result is returned and before the audit line is written.

---

## 7. Read the audit trail

The hash-chained log is:

```text
<projectRoot>/.zqk/streams/broker_audit/audit.jsonl
```

Each line is one JSON object with `request_id`, `principal`, `persona_ref`, `role`, `capability`, `operation`, `grant_id`, `decision`, `reason`, `exit_code`, `duration_ms`, `arguments_redacted`, `prev_hash`, and `entry_hash`. Decisions are `allowed`, `denied_no_grant`, `denied_constraint`, `denied_unknown_capability`, `denied_peer_identity`, and `execution_error`.

```bash
tail -n 20 .zqk/streams/broker_audit/audit.jsonl
```

Do not rewrite a line, truncate the file, or recompute hashes by hand. `AuditLog.VerifyChain` walks `prev_hash` from the first line. A gap or a rewritten line is an incident. A parallel summary is appended to the guard journal as `broker_audit`.

Grant files, when you need to see what was signed rather than what ran:

| Path | Contents |
| :--- | :--- |
| `.zqk/guard/capability_grants/CGR-*.json` | Signed grants, mode `0600` |
| `.zqk/guard/capability_grants/revocations.json` | Revoked grant ids |
| `.zqk/guard/capability_grants/consumptions.json` | Consumed `once` grants, with request id |

## 7b. Issue, inspect, revoke, tail, and verify from the CLI

```bash
zqk broker grants issue --subject <principal> --capability <name> [--lifetime once|until|standing] [--expires <RFC3339|duration>] [--image-prefix <prefix>] [--network-mode <mode>] [--reason "<why>"] --key <ed25519-key> [--format table|json|yaml]
zqk broker grants list [--status active|consumed|expired|revoked] [--capability <name>] [--principal <id>] [--json]
zqk broker grants show CGR-<id> [--trusted-key <pub>] [--format table|json|yaml]
zqk broker grants revoke CGR-<id> --reason "<why>" [--json]
zqk broker audit tail [--limit 1..1000] [--subject <principal>] [--capability <name>] [--since <duration|RFC3339>] [--format table|json|yaml]
zqk broker audit --verify [--json]
```

- `grants issue` signs and persists a new Ed25519 `CGR-*` capability grant (supporting `--subject`, `--persona`, or `--role`, lifetimes `once`/`until`/`standing`, `--expires` as RFC3339 or Go duration, `--image-prefix`, and `--network-mode`). It fails closed on blank subject, invalid capability, invalid lifetime, `until` without a future `--expires`, forbidden `host` network mode, or a missing/in-project signing key. Never prints private keys or raw signatures.
- `grants list` reports each signed grant with a computed lifecycle status (`active`, `consumed`, `expired`, `revoked`). It never prints signatures. A corrupt grant store fails the command and points at `zqk broker doctor`.
- `grants show` inspects a single `CGR-*` capability grant, displaying its subject, capability, lifetime, timestamps, constraints, reason, computed lifecycle status (`active`, `consumed`, `expired`, `revoked`), and Ed25519 cryptographic signature verification status against `.zqk/guard/trusted_keys/*.pub` (or `--trusted-key`). It fails closed on blank, non-`CGR-`, or unknown IDs, corrupt grant files, or tampered Ed25519 signatures, and never exposes private key material.
- `grants revoke` takes effect on the broker's next authorization. It requires a non-blank `--reason`, refuses unknown ids and `GRT-` write grants, and refuses an already revoked grant so the original revocation record is never overwritten. The revocation is journaled in the guard journal.
- `audit tail` queries `.zqk/streams/broker_audit/audit.jsonl` in deterministic newest-first order with a bounded `--limit` (default `20`, max `1000`) and optional `--subject`, `--capability`, and `--since` (Go duration such as `1h`/`24h` or RFC3339 timestamp) filters in `table`, `json`, or `yaml` format. It handles an empty or missing log cleanly and fails closed on invalid `--limit`, malformed `--since`, or corrupt JSONL lines.
- `audit --verify` recomputes every `entry_hash` and `prev_hash` link, then cross-checks the log against the `broker_audit` summaries mirrored in the guard journal. The cross-check catches tail truncation or a deleted log, which a self-contained chain cannot see. Any `error` finding exits non-zero with the entry index, line, request id, and a remediation. Entries with no journal mirror are `warning` findings (an interrupted write) and do not fail the command.

A refusal with no grant still names the capability and tells the agent to ask with `zqk grant request --capability <name>`. That line is the ask from issue #2916. Approval is an operator signature with a trusted key. An agent prompt is not an approval.

---

## 8. Checks that must pass before you call the sandbox open

| Check | Pass | Fail closed |
| :--- | :--- | :--- |
| Broker socket preflight | Prints `preflight ok` | Socket missing, wrong mode, wrong owner, or not a socket |
| Allowlist contents | Only the broker socket path | Any runtime socket, directory allow, or sandbox disabled |
| Sandboxed connect | Broker connects; runtime socket does not | Runtime socket connects |
| No grant | Audit `denied_no_grant`, capability named, nothing executed | Any exit 0 or artifact produced |
| `once` grant | First call `allowed` with exit code and artifact; second call refused | Second call runs |
| Constraint miss | `denied_constraint`, audited, `once` grant still unconsumed | Privileged mode, tag image, or foreign registry runs |
| Revoke | Next call refused | Call succeeds after the id is in `revocations.json` |
| Transcript | No credential material | Token, key, or registry password visible |
| Peer uid | A different uid is `denied_peer_identity` and is not executed | A different uid reaches `Execute` |

Two agents at once must not share request ids. Cleanup of runtime objects may delete only objects labeled with the caller's `request_id`.

---

## 9. Vendor-Neutral Container Runtime Adapter (Docker, Podman, nerdctl)

`pkg/broker/container` implements `broker.CapabilityAdapter` for `container.pull`, `container.build`, and `container.run` without hardcoding any container runtime binary inside `pkg/broker` core.

### Runtime selection and registration

Select the host engine via `container.Config{Runtime: container.RuntimeDocker | container.RuntimePodman | container.RuntimeNerdctl}` and register all three capabilities on a `PrivilegedBroker` via `container.RegisterAll(broker, cfg)`. Every invocation executes explicit `argv` via `exec.CommandContext` (never via `sh -c`).

### Fail-closed guardrails (always enforced)

Even if an operator grant omits optional constraints, `pkg/broker/container` enforces these hard refusals before invoking the runtime binary:

| Control | Enforcement |
| :--- | :--- |
| Digest-only image refs | Rejects tag-only references (`alpine:latest`); requires valid `@sha256:<64 hex>` when `require_digest` is enabled (default `true`). |
| Registry allowlist | Rejects images from hosts outside `allowed_registries` (unqualified names normalize to `docker.io`). |
| Privileged & host namespaces | Always refuses `--privileged`, host `network`/`pid`/`ipc`/`uts`/`userns` namespaces, and dangerous Linux capabilities (`CAP_SYS_ADMIN`, `CAP_SYS_PTRACE`, `ALL`). |
| Socket mounts | Always refuses bind mounts targeting `/var/run/docker.sock`, `docker.sock`, `podman.sock`, `containerd.sock`, `crio.sock`, `zqk-privileged-writer.sock`, or `zqk-privileged-broker.sock`. |
| Root-confined bind mounts | Canonicalizes mount paths, rejects `..` traversal, and refuses mounts outside `allowed_bind_roots` (fail-closed when empty). |
| Resource & network ceilings | Clamps `--cpus`, `--memory`, and `--pids-limit` to adapter/grant ceilings; restricts `--network` to explicit named `NetworkProfiles` (e.g. `none`, `isolated-build`). |

### Concurrent multi-agent isolation and labelled-only cleanup

Every `container.build` and `container.run` invocation stamps `--label zqk.request_id=<id>`, `--label zqk.principal=<principal>`, and `--label zqk.capability=<cap>`. `CleanupRequest(ctx, requestID, principal)` filters exclusively on BOTH `zqk.request_id` and `zqk.principal` labels (refusing blank identities fail-closed) so concurrent agents never touch or prune peer-agent containers or images.

---

## 10. Sandbox Host Socket-Allowlist Examples (Claude Code, Cursor, Antigravity)

Expose ONLY the resolved broker socket (`$BROKER_SOCK` from section 4) to sandboxed agent sessions. Never allowlist `/var/run/docker.sock`, Podman sockets, `zqk-privileged-writer.sock`, or the overseer socket.

### Claude Code

Configure a session-scoped Unix-socket allowlist pointing strictly to the resolved `$BROKER_SOCK` path (never disable the sandbox and never add `docker`, `podman`, or `nerdctl` to unsandboxed command allowlists):

```json
{
  "sandbox": {
    "enabled": true,
    "allowUnixSockets": [
      "/path/to/resolved/zqk-privileged-broker.sock"
    ]
  }
}
```

### Cursor

Keep Cursor's terminal sandbox active and grant connect-only access to the single resolved `$BROKER_SOCK` file path rather than widening filesystem or runtime-socket access:

```json
{
  "cursor.sandbox.enabled": true,
  "cursor.sandbox.allowedUnixSockets": [
    "/path/to/resolved/zqk-privileged-broker.sock"
  ]
}
```

### Antigravity

Keep workspace isolation enabled and pass the resolved broker socket path via environment variable (`ZQK_BROKER_SOCKET`) to builder/tester subagents while leaving container runtime sockets denied by the host sandbox:

```bash
export ZQK_BROKER_SOCKET="$BROKER_SOCK"
# Verify fail-closed isolation inside the sandbox:
# 1) PROBE_SOCK="$ZQK_BROKER_SOCKET" -> ok
# 2) PROBE_SOCK="/var/run/docker.sock" -> denied
```

---

## 11. Overseer-Supervised Privileged Broker Daemon Lifecycle

For persistent workspaces, run `privileged-broker` under the ZQK daemon overseer instead of keeping a manual foreground `zqk broker serve` shell open. The `privileged-broker` spec is registered **opt-in (`disabled` by default)** so existing workspaces never spawn a privileged broker socket until an operator explicitly enables it.

### Enable, inspect, restart, and disable

```bash
# 1. Opt in and start supervised `zqk broker serve --quiet` under the overseer
zqk daemon enable privileged-broker

# 2. Verify supervision state and live broker socket health
zqk daemon status privileged-broker
zqk broker doctor

# 3. Restart after binary upgrades or configuration changes
zqk daemon restart privileged-broker

# 4. Gracefully stop the broker and remove its socket without leaving stale locks
zqk daemon disable privileged-broker
```

### Supervision guarantees

- **Fail-closed opt-in:** While `privileged-broker` is `disabled`, the overseer never launches `zqk broker serve` and no `zqk-privileged-broker.sock` file is created.
- **Crash recovery:** Configured with `on-failure` restart policy (`max_restarts: 10`, exponential backoff `500ms`–`30s`) so transient failures recover automatically without tight-loop CPU thrashing.
- **Clean shutdown:** `zqk daemon disable privileged-broker` sends `SIGTERM` to the broker process group so `zqk broker serve` drains in-flight calls and unlinks the Unix socket cleanly.
