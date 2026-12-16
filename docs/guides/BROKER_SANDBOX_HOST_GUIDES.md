# Brokered Privileged Operations — Host Sandbox & Single-Socket Guides

## Overview

This guide provides copy-paste host sandbox profiles that expose **only** the local ZQK privileged broker Unix socket (`zqk-privileged-broker.sock`) to sandboxed AI coding agents while blocking direct access to container runtime sockets (`/var/run/docker.sock`, OrbStack, Podman), cloud credentials, and SSH agents.

Every privileged call traverses the broker socket, where the host verifies the peer UID (`LOCAL_PEERCRED` on macOS, `SO_PEERCRED` on Linux), checks an Ed25519-signed capability grant (`CGR-*`), enforces grant constraints, redacts credentials from stdout/stderr, and records a hash-chained audit entry.

- **Architecture:** [ADR_BROKERED_PRIVILEGED_OPERATIONS.md](../architecture/ADR_BROKERED_PRIVILEGED_OPERATIONS.md)
- **Operator Runbook:** [BROKERED_PRIVILEGED_OPERATIONS.md](BROKERED_PRIVILEGED_OPERATIONS.md)

---

## Start the Broker, Issue Grants, and Run Preflight (`zqk broker serve` / `grants issue` / `doctor`)

Start the host-side privileged broker listener from your project root (outside the agent sandbox):

```bash
# 1. Start the local 0600 Unix-socket broker listener (Ctrl+C / SIGTERM drains and cleans up the socket)
zqk broker serve --format json

# 2. Issue an Ed25519-signed CGR-* capability grant for a sandboxed agent seat
zqk broker grants issue \
  --subject agent-seat-1 \
  --capability container.build \
  --lifetime until \
  --expires 2h \
  --image-prefix ghcr.io/zqk/ \
  --network-mode none \
  --reason "Scoped release build window" \
  --key ~/.zqk-keys/approver.pem \
  --format json
```

Before adding any socket path to a host sandbox allowlist, run `zqk broker doctor` from your project root. It resolves the active Unix socket path (accounting for the 96-byte Unix socket path length fallback), verifies socket file type, enforces owner-only `0600` permissions, checks owner UID parity, pings the live listener, counts active signed capability grants, and validates the tamper-evident audit hash chain.

```bash
# Human-readable preflight check
zqk broker doctor

# Machine-readable JSON check for CI or shell wrappers
zqk broker doctor --json
```

Extract the resolved socket path for use in sandbox profiles below:

```bash
BROKER_SOCK="$(zqk broker doctor --json | jq -r '.socket.path')"
echo "Resolved broker socket: ${BROKER_SOCK}"
```

**Fail-closed rules:**

- If `zqk broker doctor` exits non-zero (for example, socket mode is `0644` instead of `0600`, owner UID mismatches, or the audit hash chain is tampered), **stop immediately** and remediate before starting any sandboxed agent.
- If `socket.reachability` is `not_listening`, start the host broker daemon with `zqk broker serve` first; never fall back to exposing `/var/run/docker.sock`.

---

## macOS Seatbelt (`sandbox-exec`)

Use a macOS Seatbelt profile that denies all Unix domain sockets and host credential paths by default, permitting `network-outbound` **only** to the resolved `zqk-privileged-broker.sock` path.

Save as `zqk-agent-seatbelt.sb`:

```scheme
(version 1)
(deny default)

;; Basic process execution and read-only system libraries
(allow process-exec process-fork)
(allow file-read*
  (subpath "/usr/lib")
  (subpath "/usr/bin")
  (subpath "/bin")
  (subpath "/System/Library")
  (subpath "/Library/Frameworks")
  (subpath (param "PROJECT_ROOT")))

;; Allow workspace writes only inside the active project root and /tmp
(allow file-write*
  (subpath (param "PROJECT_ROOT"))
  (subpath "/tmp"))

;; Explicitly deny host container sockets and credential directories
(deny file-read* file-write* network-outbound
  (literal "/var/run/docker.sock")
  (subpath (string-append (param "HOME") "/.orbstack"))
  (subpath (string-append (param "HOME") "/.docker"))
  (subpath (string-append (param "HOME") "/.aws"))
  (subpath (string-append (param "HOME") "/.ssh")))

;; Allow connecting ONLY to the resolved ZQK privileged broker Unix socket
(allow network-outbound
  (remote unix-socket (path-literal (param "BROKER_SOCK"))))
```

Launch a sandboxed agent shell with the resolved socket path:

```bash
BROKER_SOCK="$(zqk broker doctor --json | jq -r '.socket.path')"
sandbox-exec -f zqk-agent-seatbelt.sb \
  -D PROJECT_ROOT="$(pwd)" \
  -D HOME="${HOME}" \
  -D BROKER_SOCK="${BROKER_SOCK}" \
  /bin/zsh
```

---

## Linux `bubblewrap` (`bwrap`) & `systemd` Sandboxing

### Option A: `bubblewrap` (`bwrap`) single-socket wrapper

`bwrap` mounts a minimal read-only root, isolates namespaces (`--unshare-all`), and bind-mounts **only** the project workspace and the resolved broker socket:

```bash
BROKER_SOCK="$(zqk broker doctor --json | jq -r '.socket.path')"
BROKER_DIR="$(dirname "${BROKER_SOCK}")"

bwrap \
  --ro-bind /usr /usr \
  --ro-bind /bin /bin \
  --ro-bind /lib /lib \
  --ro-bind-try /lib64 /lib64 \
  --proc /proc \
  --dev /dev \
  --tmpfs /tmp \
  --unshare-pid \
  --unshare-ipc \
  --unshare-uts \
  --unshare-net \
  --die-with-parent \
  --bind "$(pwd)" "$(pwd)" \
  --dir "${BROKER_DIR}" \
  --bind "${BROKER_SOCK}" "${BROKER_SOCK}" \
  --chdir "$(pwd)" \
  -- /bin/sh
```

Because `--unshare-net` drops all IP networking and only `--bind "${BROKER_SOCK}"` is mounted, the sandboxed process cannot reach `/var/run/docker.sock`, Podman sockets, or metadata endpoints.

### Option B: `systemd` user unit sandboxing

For long-running autonomous agent workers on Linux, bind only the broker socket inside a hardened `systemd` unit (`~/.config/systemd/user/zqk-agent-worker.service`):

```ini
[Unit]
Description=Sandboxed ZQK Agent Worker (Single Broker Socket)
After=network-online.target

[Service]
Type=simple
WorkingDirectory=%h/projects/my-repo
ExecStartPre=/usr/local/bin/zqk broker doctor
ExecStart=/usr/local/bin/my-agent-runner

# Filesystem & privilege hardening
NoNewPrivileges=yes
PrivateTmp=yes
PrivateDevices=yes
PrivateNetwork=yes
ProtectSystem=strict
ProtectHome=tmpfs
ReadWritePaths=%h/projects/my-repo
BindPaths=%t/zqk-%U

# Block all container runtime sockets explicitly
InaccessiblePaths=/var/run/docker.sock /run/podman

[Install]
WantedBy=default.target
```

Reload and start with `systemctl --user daemon-reload && systemctl --user enable --now zqk-agent-worker.service`.

---

## Docker & OrbStack Host Isolation

Never bind-mount `/var/run/docker.sock` or `~/.orbstack/run/docker.sock` into an agent container. Instead, run the ZQK broker on the host (where Docker or OrbStack runs) and bind-mount **only** the single `zqk-privileged-broker.sock` file into the agent container with matching UID so peer credential checks (`SO_PEERCRED`) succeed:

```bash
BROKER_SOCK="$(zqk broker doctor --json | jq -r '.socket.path')"

docker run --rm -it \
  --user "$(id -u):$(id -g)" \
  --cap-drop=ALL \
  --security-opt=no-new-privileges:true \
  --read-only \
  --tmpfs /tmp:rw,noexec,nosuid \
  -v "$(pwd):/workspace:rw" \
  -v "${BROKER_SOCK}:/run/zqk/zqk-privileged-broker.sock:rw" \
  -e ZQK_BROKER_SOCKET="/run/zqk/zqk-privileged-broker.sock" \
  -w /workspace \
  alpine:3.21 /bin/sh
```

**OrbStack note:** On macOS with OrbStack, Linux containers run inside the OrbStack VM, so a macOS host Unix socket cannot be directly shared across the VM boundary without a host-side forwarder. Keep the ZQK broker on the host for macOS Seatbelt / IDE agents, or run a dedicated Linux broker inside the OrbStack machine that enforces the same signed capability grants under `.zqk/guard/capability_grants/`.

---

## IDE & Agent Host Allowlists (Cursor, Claude Code, Antigravity)

Modern agent harnesses support per-workspace filesystem and command allowlists. Restrict every harness to the single resolved broker socket and verify with `zqk broker doctor` before enabling privileged workflows.

### Cursor

In your workspace sandbox policy (`.cursor/sandbox.json` or Cursor Settings → Agent Sandbox):

```json
{
  "allowUnixSockets": [
    "<PROJECT_ROOT>/.zqk/run/zqk-privileged-broker.sock"
  ],
  "denyPaths": [
    "/var/run/docker.sock",
    "~/.orbstack/run/docker.sock",
    "~/.docker/config.json"
  ]
}
```

### Claude Code

In `.claude/settings.local.json`, allow `zqk broker doctor` and `zqk grant request` while denying direct `docker`, `podman`, or `kubectl` shell invocations:

```json
{
  "permissions": {
    "allow": [
      "Bash(zqk broker doctor*)",
      "Bash(zqk grant request*)",
      "Bash(zqk grant list*)"
    ],
    "deny": [
      "Bash(docker *)",
      "Bash(podman *)",
      "Bash(kubectl *)"
    ]
  }
}
```

### Antigravity

Keep Antigravity agent sessions bound to the workspace root and invoke privileged operations exclusively through the broker client. Never grant blanket host-socket exceptions in workspace rules; instead, run `zqk broker doctor` as a preflight check before requesting capability grants.

---

## Omnichannel Approval Workflow

When a sandboxed agent calls a brokered capability without an active grant, the broker fails closed and returns the exact request command. Operators can approve grants either locally via CLI or remotely via Slack, Microsoft Teams, Discord, SMS, or Web Chat through the vendor-neutral `CapabilityApprovalBridge`:

1. **Agent requests capability:**
   ```bash
   zqk grant request \
     --capability container.build \
     --account ACC-AGENT-01 \
     --lifetime once \
     --constraint repo=zqk/core \
     --reason "Build release container image"
   ```
2. **Interactive approval card delivered:** The bridge scrubs any secret patterns from the reason and constraints, then renders a vendor-neutral approval card with lifetime choices (`once`, `until`, `standing`) and `reject`.
3. **Fail-closed verification:** Inbound callbacks must pass cryptographic signature verification (`CallbackVerifier`), explicit approver allowlist checks (`ApprovalGate`), TTL expiry checks, and single-resolution replay protection. Forged, unauthorized, expired, or replayed callbacks are rejected and recorded in `.zqk/streams/broker_audit/audit.jsonl`.
4. **Signed grant minted & broker unblocked:** On verified human approval, an Ed25519-signed `CGR-*` grant is persisted to `.zqk/guard/capability_grants/` and the next broker call succeeds immediately.
5. **Post-approval verification & live observability:** Run `zqk broker doctor` to confirm active grant counts and hash-chain health, inspect a specific signed grant with `zqk broker grants show`, and tail recent invocations with `zqk broker audit tail`:
   ```bash
   # Inspect a single grant's constraints, lifecycle status, and Ed25519 signature validity
   zqk broker grants show CGR-<id> --trusted-key ~/.zqk-keys/approver.pub --json

   # Tail recent broker invocations in newest-first order with subject/capability/time filters
   zqk broker audit tail --limit 20 --subject agent-seat-1 --capability container.build --since 1h
   ```

---

## Overseer-Supervised Broker Daemon Lifecycle

Instead of running `zqk broker serve` manually in a terminal, you can supervise the broker through the ZQK daemon overseer. The `privileged-broker` daemon ships **disabled by default** (fail-closed opt-in) and launches `zqk broker serve --quiet` once enabled.

### Manage `privileged-broker` with `zqk daemon`

```bash
# Opt in and launch privileged-broker under the overseer
zqk daemon enable privileged-broker

# Confirm overseer supervision and broker socket preflight
zqk daemon status privileged-broker
zqk broker doctor --json

# Restart the supervised broker (for example, after upgrading the zqk binary)
zqk daemon restart privileged-broker

# Stop and disable the broker (drains connections and cleans up the socket)
zqk daemon disable privileged-broker
```

### Operational defaults

- **Default state:** `disabled` — never spawns a listener or creates `zqk-privileged-broker.sock` until explicitly enabled.
- **Restart policy:** `on-failure` with exponential backoff (`500ms` min, `30s` max, `10` max restarts).
- **Preflight pairing:** Always run `zqk broker doctor` after `zqk daemon enable privileged-broker` or `zqk daemon restart privileged-broker` before launching sandboxed agent sessions.
