# ADR: Keychain SecretStore, Session-Bound Agent Certificates & Reliable Discord Bridge

- **Status:** Proposed (Council of Personas Strategic Alignment)
- **Date:** 2026-12-31
- **Initiative:** v0.16.0 Secure Credential Handling, Certificate-Based Internode Auth & Reliable Discord Comms
- **Council Personas:** `PER-COMMUNITY-TPM`, `PER-COMMUNITY-SYSTEM-ARCHITECT`, `PER-COMMUNITY-SOFTWARE-ENGINEER`, `PER-COMMUNITY-QA-AUDITOR`, `PER-DEFAULT-OPERATOR`
- **Target Packages:** `pkg/secretstore`, `pkg/pki`, `pkg/mcp`, `pkg/agentfeed/httpapi`, `pkg/agentfeed/bridge`, `cmd/zqk/feed`, `cmd/zqk/secret`, `cmd/zqk/ca`

---

## 1. Strategic Council Assessment & Context

Following `v0.15.8`, the Council of Personas convened (`cap_stage_planning`) to align on the next feature tranche around two operator priorities:

1. **Reliable Discord Communication:** Getting Discord working reliably out of the box for developer machines and headless/daemon deployments without requiring public inbound HTTPS webhooks or manual `.env` token juggling.
2. **Keychain & Certificate-Based Credential / Identity Architecture:** Eliminating raw passwords, shared tokens, and plaintext `.env` secrets in workspaces and public repos by moving external tokens into OS keychains and moving agent-to-agent / internode authentication onto human-CA-signed, session-bound X.509 client certificates.

### Current-State Gaps Surfaced by the Council

- **Discord Bridge Partial Wiring (`pkg/agentfeed/bridge/discord.go`, `cmd/zqk/feed/bridge_env.go`):**
  - `pkg/agentfeed/bridge/discord.go` already implements Discord Interactions webhook parsing (Ed25519 signature verification) and REST egress (`NewDiscordEgressAdapter` supporting bot token and webhook URL delivery with thread/reply correlation).
  - However, Discord is **not wired** into `cmd/zqk/feed/bridge_env.go` (unlike Slack, Twilio, Telegram, and SMS), and ZQK has **no Discord Gateway v10 WebSocket client**. Without Gateway WebSocket ingress, normal Discord channel messages, threads, and DMs cannot reach `agent_feed` (`AGF-*`), and local setups behind NAT/firewalls cannot receive inbound events without a public tunnel.
- **Plaintext / Env-Only External Credentials:**
  - External bridge tokens (`ZQK_BRIDGE_*`) and daemon/MCP credentials currently rely on environment variables or local files, increasing the risk of accidental exposure in public repos, shell history, or `.env` files.
- **Incomplete Internode / Agent-to-Agent Certificate Lifecycle (`pkg/mcp/mtls_auth.go`):**
  - `pkg/mcp/mtls_auth.go` already extracts `ACC-*` account identities from `zqk://account/<ACC-ID>` and `spiffe://.../account/<ACC-ID>` SAN URIs on CA-verified mTLS client certificates.
  - However, ZQK lacks a human-controlled Project CA lifecycle (`init`, `issue`, `revoke`), has no mechanism to bind issued certificates to Knowledge Kernel `session` (`SES-*`) objects, and does not yet encode/verify RBAC roles and session claims via X.509 extended properties for internode traffic (`pkg/agentfeed/httpapi` + `pkg/mcp`).

---

## 2. Architectural Decision

### 2.1 Pillar 1 — OS Keychain & `SecretStore` (`pkg/secretstore`, `zqk secret`)

All external provider credentials (e.g., Discord bot tokens, webhook secrets, API keys) and CA signing keys MUST be stored outside git and outside `.zqk/process/` via a unified `pkg/secretstore.Store` abstraction:

- **Backends:**
  1. **OS Native Keychain (Default on Desktop):**
     - macOS Keychain (via `security` CLI through `execwrap`, zero-CGO).
     - Linux Secret Service (`secret-tool` / D-Bus Secret Service).
     - Windows Credential Manager (`cmdkey` / DPAPI-backed store).
  2. **Encrypted Local Vault Fallback (Headless/CI/Container):**
     - AES-256-GCM / Argon2id encrypted vault file outside the repository (e.g. `~/.config/zqk/vault.enc`) when no OS keychain daemon is available, fail-closed without a master key.
- **Key Namespace:** Scoped by `<project_id>/<namespace>/<key_name>` (e.g. `bridge/discord/bot_token`, `pki/project_ca/key`), preventing cross-project secret collision.
- **Resolution Precedence:** Explicit runtime injection (tests) -> `SecretStore` (OS Keychain) -> explicit environment variable override -> fail-closed error. Error messages and logs MUST redact secret values.

### 2.2 Pillar 2 — Human-Controlled Project CA & Session-Bound Agent Certificates (`pkg/pki`, `zqk ca`, `zqk agent cert`)

Agent-to-agent and internode communications (`zqk feed serve`, `zqk mcp serve`, bridge daemons) authenticate via **mTLS client certificates** signed by a **human-controlled Project CA**, removing shared static passwords for internode traffic:

1. **Human-Controlled Root CA (`zqk ca init`):**
   - Generates a Project CA keypair (ECDSA P-256 or Ed25519).
   - The CA private key is stored **strictly in the human operator's OS Keychain** (never written plaintext into `.zqk/` or accessible to unprivileged autonomous worker seats).
   - The public CA certificate is stored at `.zqk/pki/ca.crt` so every node/daemon in the project can verify peer certificates offline.
2. **Session-Bound Agent Client Certificates (`zqk agent cert issue`):**
   - Each `zqk` agent operating on the project receives a short-lived client certificate (e.g. `--ttl 24h`) bound to a Knowledge Kernel `session` (`SES-*`), `account` (`ACC-*`), and `seat` (`agent_id`).
   - Private keys are stored in the agent's keychain entry or a `0600` ephemeral runtime directory outside git, and zeroed/removed on session close.
3. **Extended Certificate Properties (SANs + X.509 Extensions):**
   - **SAN URIs:**
     - `zqk://account/<ACC-ID>` (compatible with existing `pkg/mcp/mtls_auth.go`)
     - `zqk://session/<SES-ID>`
     - `zqk://seat/<agent-id>`
   - **Custom X.509 Extensions (ZQK Private OID Arc `1.3.6.1.4.1.61999.1.*`):**
     - `1.3.6.1.4.1.61999.1.1`: `account_id` (`ACC-*`)
     - `1.3.6.1.4.1.61999.1.2`: `roles` (comma-separated RBAC roles, e.g. `tpm,worker`)
     - `1.3.6.1.4.1.61999.1.3`: `session_id` (`SES-*`)
     - `1.3.6.1.4.1.61999.1.4`: `project_id`
4. **Fail-Closed Internode Validation & Session Revocation:**
   - Both `pkg/mcp` and `pkg/agentfeed/httpapi` verify the client certificate chain against `.zqk/pki/ca.crt`, reject ambiguous or expired certificates, extract `account_id`, `roles`, and `session_id`, and check that the linked `SES-*` session object in the Knowledge Kernel has not been revoked or closed.

### 2.3 Pillar 3 — Reliable Bidirectional Discord Bridge (`pkg/agentfeed/bridge`, `cmd/zqk/feed`)

1. **Keychain-Backed Discord Configuration (`cmd/zqk/feed/bridge_env.go`):**
   - Wire Discord bot token, public key, default channel ID, guild ID, and sender allowlist into `bridge_env.go`, reading secrets from `pkg/secretstore` (OS Keychain) first with env var fallback.
2. **Discord Gateway v10 WebSocket Ingress (`pkg/agentfeed/bridge/discord_gateway.go`):**
   - Connect to `wss://gateway.discord.gg/?v=10&encoding=json` (zero-tunnel local/daemon ingress).
   - Implement Gateway lifecycle: `Hello` (heartbeat interval + jitter), `Identify` (with required intents: `GUILDS`, `GUILD_MESSAGES`, `DIRECT_MESSAGES`, `MESSAGE_CONTENT`), `Heartbeat` / `HeartbeatACK` watchdog, `Resume` (`session_id` + `seq`), and bounded exponential backoff on disconnect.
   - Enforce fail-closed filters: ignore self/bot messages (preventing echo loops), enforce `GuildID` / `ChannelID` scope, and verify sender-to-`ACC-*` allowlist before appending `steering` events onto `agent_feed` (`AGF-*`) with `in_reply_to: ext:discord:<msg_id>`.
3. **Thread-Correlated Egress & Onboarding (`zqk feed bridge setup discord`, `zqk feed doctor`):**
   - Wire `NewDiscordEgressAdapter` into `EgressRouter` for `peer_ack`, `kernel_ack`, and `emit_status` replies back to the originating Discord channel/thread.
   - Add `zqk feed bridge setup discord` to validate the bot token (`GET /users/@me`), store it in OS Keychain via `SecretStore`, verify Gateway intent readiness, and surface live Discord bridge health in `zqk feed doctor`.

---

## 3. Architecture Diagram

```mermaid
flowchart LR
    OP["Human Operator (OS Keychain: CA Key + Discord Bot Token)"]
    CA["Project CA (.zqk/pki/ca.crt)"]
    CERT["Agent Client Cert (SAN: zqk://account, zqk://session + Roles OID)"]
    DISCORD["Discord Gateway v10 (WSS) + REST API"]
    BRIDGE["Discord Bridge (bridge_env + discord_gateway + EgressRouter)"]
    FEED["agent_feed (AGF-*)"]
    NODEA["Agent Node A (mTLS Client)"]
    NODEB["Agent Node B / MCP / HTTPAPI (mTLS Verifier + SES-* Check)"]

    OP -->|"zqk ca init / agent cert issue"| CA
    CA -->|"signs"| CERT
    CERT -->|"mTLS + X.509 Roles/Session"| NODEA
    NODEA <-->|"Internode mTLS"| NODEB
    OP -->|"zqk secret set (keychain)"| BRIDGE
    DISCORD <-->|"WSS Ingress + REST Egress"| BRIDGE
    BRIDGE <-->|"steering / ack / receipt"| FEED
```

---

## 4. Phased 3-Plan Runway

1. **Plan 377 — Keychain SecretStore & Zero-Plaintext Credential Foundation:**
   - `pkg/secretstore` (macOS Keychain, Linux Secret Service, encrypted vault fallback) + `zqk secret set/get/delete/list` CLI + `bridge_env.go` secret lookup integration.
2. **Plan 378 — Reliable Bidirectional Discord Bridge:**
   - `cmd/zqk/feed/bridge_env.go` Discord wiring, `pkg/agentfeed/bridge/discord_gateway.go` WebSocket v10 client (heartbeat, resume, allowlist, loop guard), `EgressRouter` wiring, `zqk feed bridge setup discord`, and `zqk feed doctor` checks.
3. **Plan 379 — Human-Controlled Project CA, Session-Bound Agent Certificates & Internode mTLS Auth:**
   - `pkg/pki` (CA init in keychain, agent cert issuance with `zqk://session/<SES-*>` SAN + custom X.509 role/account OIDs, revocation check against `SES-*`), `zqk ca` / `zqk agent cert` CLI, and internode mTLS enforcement in `pkg/mcp` and `pkg/agentfeed/httpapi`.
