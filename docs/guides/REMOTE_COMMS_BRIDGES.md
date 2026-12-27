# Remote Comms Bridges & Operator Runbook

> **Audience:** Operators, Technical Program Managers (TPMs), and Swarm Administrators  
> **Scope:** Remote human-in-the-loop steering, Web Chat UI (`/chat`), SSE streaming (`/v1/feed/stream`), Tailscale / Cloudflare Tunnel private-first ingress, signed SMS (Twilio & Generic), and bidirectional ChatOps (Slack & Telegram).  
> **Security Invariant (`POL-DOC-001` / `CRIT-CEF-R2-SEC-FEED-AUTH`):** Zero secrets in Git or `.zqk/process/`. All signing secrets, bearer tokens, and webhook URLs are injected strictly via environment variables at runtime.

---

## 1. Architecture Overview

ZQK's remote communications layer bridges external human surfaces into the append-only Agent Feed ledger (`agent_chat_channel.jsonl`) and dispatches outbound replies back to the originating channel through thin, vendor-neutral egress adapters (`pkg/agentfeed/bridge`).

```mermaid
flowchart LR
    subgraph Remote["Remote Operator Surfaces"]
        WebUI["Web Chat UI (/chat)"]
        SMS["SMS (Twilio / Generic)"]
        Slack["Slack (Events / Slash / Web API)"]
        Telegram["Telegram (Bot API Webhook)"]
    end

    subgraph Tunnel["Private-First Ingress"]
        TS["Tailscale Serve / Tailnet"]
        CF["Cloudflare Tunnel (cloudflared)"]
    end

    subgraph LocalNode["Local ZQK Node (127.0.0.1:8787)"]
        FeedAPI["zqk feed serve --token"]
        SSE["SSE Stream (/v1/feed/stream)"]
        Verifier["Signature & Allowlist Gate"]
        Ledger["Agent Feed Ledger (events.jsonl)"]
        Egress["Outbound Egress Adapters\n(SlackEgressSender / TelegramEgressSender / SMS)"]
    end

    WebUI <-->|HTTPS + Bearer / SSE| TS
    SMS -->|Signed Webhook POST| CF
    Slack -->|Signed Events / Slash POST| CF
    Telegram -->|Secret-Token Webhook POST| CF

    TS --> FeedAPI
    CF --> FeedAPI
    FeedAPI --> SSE
    FeedAPI --> Verifier
    Verifier -->|Authorized Ingress| Ledger
    Ledger -->|Reply / Status Events| Egress
    Egress -->|chat.postMessage / Webhook| Slack
    Egress -->|Bot API sendMessage| Telegram
    Egress -->|Outbound SMS API| SMS
```

### Design Principles
- **Private-First Loopback Binding:** `zqk feed serve` defaults to `127.0.0.1:8787`. Binding to any non-loopback address without **both** TLS (`--tls-cert`/`--tls-key`) and `--token` is rejected fail-closed.
- **Cryptographic Ingress Verification:** External webhooks are verified before any feed event is appended (HMAC signatures, Bearer tokens, bounded 1 MiB payload cap).
- **Fail-Closed Outbound Egress:** `SlackEgressSender` and `TelegramEgressSender` validate non-empty targets/text, enforce bounded HTTP timeouts, cap response reads (`io.LimitReader`), check provider `{"ok": true}` envelopes fail-closed, and redact secrets from transport errors.

---

## 2. Environment Variable Secret Management

**Never** store tokens, signing secrets, webhook URLs, or phone credentials in `.zqk/process/`, YAML/JSON config files checked into Git, or CLI history. Load them from a local, git-ignored `.env` file or a secret manager (1Password CLI, Vault, macOS Keychain, systemd `EnvironmentFile`).

### Canonical Environment Variables

| Variable | Surface | Purpose |
|---|---|---|
| `ZQK_FEED_TOKEN` | Feed HTTP API & Web Chat | Bearer token passed to `zqk feed serve --token "$ZQK_FEED_TOKEN"` |
| `ZQK_BRIDGE_ALLOWLIST` | All Bridges | Comma-separated allowlist of authorized sender IDs (E.164 phone numbers, Slack user IDs `U...`, Telegram user/chat IDs) |
| `TWILIO_ACCOUNT_SID` | Twilio SMS | Twilio Account SID for outbound SMS replies |
| `TWILIO_AUTH_TOKEN` | Twilio SMS | Used to verify `X-Twilio-Signature` HMAC-SHA1 on inbound webhooks and authenticate outbound SMS |
| `TWILIO_FROM_NUMBER` | Twilio SMS | E.164 sender number owned by your Twilio account (e.g. `+15550100000`) |
| `ZQK_GENERIC_SMS_SECRET` | Generic SMS | Shared HMAC-SHA256 signing secret for generic SMS gateways |
| `SLACK_SIGNING_SECRET` | Slack Ingress | Verifies `X-Slack-Signature` (`v0=...`) and `X-Slack-Request-Timestamp` |
| `SLACK_BOT_TOKEN` | Slack Egress (Web API) | Bot User OAuth Token (`<SLACK_BOT_TOKEN>`) for `chat.postMessage` with thread support |
| `SLACK_WEBHOOK_URL` | Slack Egress (Webhook) | Optional Incoming Webhook URL if not using `chat.postMessage` |
| `SLACK_DEFAULT_CHANNEL` | Slack Egress | Fallback Slack channel ID (e.g. `C0123456789`) |
| `TELEGRAM_BOT_TOKEN` | Telegram Bidirectional | Bot token issued by `@BotFather` for `/bot<token>/sendMessage` |
| `TELEGRAM_WEBHOOK_SECRET` | Telegram Ingress | Verified against `X-Telegram-Bot-Api-Secret-Token` header |
| `TELEGRAM_DEFAULT_CHAT_ID` | Telegram Egress | Fallback numeric Telegram `chat_id` (user or group) |

### Safe Local Loading Pattern
```bash
# 1. Generate a high-entropy feed bearer token (32 bytes hex)
export ZQK_FEED_TOKEN="$(openssl rand -hex 32)"

# 2. Load operator secrets from a git-ignored file (chmod 600 ~/.config/zqk/bridges.env)
set -a
source ~/.config/zqk/bridges.env
set +a

# 3. Verify no secrets exist in the repo before committing
git status --short
```

---

## 3. Private-First Deployment (`zqk feed serve`)

Start the local feed HTTP server bound strictly to loopback with Bearer token authentication:

```bash
zqk feed serve \
  --listen 127.0.0.1:8787 \
  --token "$ZQK_FEED_TOKEN"
```

### Core HTTP Endpoints
- `GET /v1/health` — Unauthenticated liveness probe.
- `GET /chat` — Browser-based **Web Chat UI** for interactive steering and live status observation.
- `GET /v1/feed/stream` — **Server-Sent Events (SSE)** stream pushing real-time feed events (`steering`, `peer_ack`, `mesh_status`, `chat`) to `/chat` and thin remote clients.
- `POST /v1/feed/steer` — Append a steering directive (requires `Authorization: Bearer <token>` and `Content-Type: application/json`).
- `POST /v1/feed/ack` — Submit a peer acknowledgment.
- `GET /v1/feed/pending` — Inspect unacknowledged inbox/outbox items.

### Option A: Tailscale Serve (Recommended for Personal / Team Tailnets)
Tailscale keeps your ZQK node completely off the public internet while providing automatic HTTPS certificates inside your tailnet:

```bash
# Expose loopback feed server privately over HTTPS to your tailnet only
tailscale serve --bg https / http://127.0.0.1:8787

# Inspect active serve configuration
tailscale serve status
```

Open `https://<your-node>.<tailnet>.ts.net/chat` from your laptop or phone, enter `$ZQK_FEED_TOKEN`, and watch live agent progress over `/v1/feed/stream`.

> **Tip:** If you also need public webhook callbacks (Twilio, Slack, Telegram), prefer **Cloudflare Tunnel** scoped strictly to webhook paths rather than exposing `/chat` publicly.

### Option B: Cloudflare Tunnel (`cloudflared`)
Use a named Cloudflare Tunnel to terminate TLS at the edge and forward only specific routes to `127.0.0.1:8787` without opening inbound firewall ports:

```yaml
# ~/.cloudflared/config.yml (do NOT commit secrets)
tunnel: <your-tunnel-uuid>
credentials-file: /Users/<you>/.cloudflared/<your-tunnel-uuid>.json

ingress:
  - hostname: zqk-hooks.example.com
    path: ^/v1/bridge/(sms|slack|telegram)$
    service: http://127.0.0.1:8787
  - service: http_status:404
```

Run the tunnel:
```bash
cloudflared tunnel run <your-tunnel-name>
```

---

## 4. Web Chat UI (`/chat`) & SSE Streaming (`/v1/feed/stream`)

1. Start `zqk feed serve --listen 127.0.0.1:8787 --token "$ZQK_FEED_TOKEN"`.
2. Navigate to `http://127.0.0.1:8787/chat` (or your Tailscale HTTPS URL).
3. Authenticate with your Bearer token (`$ZQK_FEED_TOKEN`).
4. The UI opens an authenticated SSE connection to `/v1/feed/stream` for zero-polling event updates and submits operator directives via `POST /v1/feed/steer`.

To test the SSE stream directly from the CLI:
```bash
curl -N \
  -H "Authorization: Bearer $ZQK_FEED_TOKEN" \
  http://127.0.0.1:8787/v1/feed/stream
```

Every streamed event, including `kernel_change`, carries an SSE `id:`. To resume after a disconnect, send the last id you processed:
```bash
curl -N \
  -H "Authorization: Bearer $ZQK_FEED_TOKEN" \
  -H "Last-Event-ID: $LAST_ID" \
  http://127.0.0.1:8787/v1/feed/stream
```
Without a cursor the newest 50 events replay; with a cursor at most 500 replay (`?limit=` overrides, capped at 500). If the cursor can no longer be served in full, the stream sends an `event: gap` frame (`requested_id`, `oldest_servable_id`, `reason`) before replaying. See "SSE Stream Resume & Replay Limits" in the [CLI Agent Feed Subsystem Guide](CLI_FEED_SUBSYSTEM_GUIDE.md).

---

## 5. SMS Bridge Setup (Twilio & Generic) & Command Shortcuts

### Inbound SMS Verification
- **Twilio:** Configure your Twilio phone number's **Messaging Webhook** (`HTTP POST`) to point to your tunnel URL (e.g. `https://zqk-hooks.example.com/v1/bridge/sms`). Every request is verified against `X-Twilio-Signature` using `TWILIO_AUTH_TOKEN` and checked against `ZQK_BRIDGE_ALLOWLIST`.
- **Generic SMS Gateway:** Send `application/json` payloads signed with `ZQK_GENERIC_SMS_SECRET` (HMAC-SHA256).

### SMS Command Shortcuts
Mobile operators can issue concise single-word or short commands over SMS, which normalize into structured `agent_feed` steering events:

| SMS Text | Normalized Action | Example |
|---|---|---|
| `go` | Resume / advance the active priority plan or unblock waiting gate | `go` |
| `status` | Request an immediate swarm status summary (`mesh_status` / active BLI progress) | `status` |
| `approve` | Approve the pending human-in-the-loop decision or merge gate | `approve` |
| `steer <directive>` | Send an explicit free-form steering instruction to the TPM / active seat | `steer prioritize bridge tests before release cut` |

> **CLI Fallback:** You can also test bridge ingestion locally without a tunnel via:
> ```bash
> zqk feed bridge-ingest --channel generic --payload '{"text":"status","from_user":"+15550101234"}'
> ```

---

## 6. Slack Bidirectional Setup

### 1. Create a Slack App
1. In [api.slack.com/apps](https://api.slack.com/apps), create a new app in your workspace.
2. **Ingress (Events API or Slash Commands):**
   - Enable **Event Subscriptions** (or create a `/zqk` Slash Command) pointing to `https://zqk-hooks.example.com/v1/bridge/slack`.
   - Copy the **Signing Secret** into `SLACK_SIGNING_SECRET`.
   - Subscribe to bot events such as `app_mention` or `message.im`.
3. **Egress (`SlackEgressSender`):**
   - **Recommended — Slack Web API (`chat.postMessage`):** Grant the `chat:write` Bot Token Scope, install the app, and set `SLACK_BOT_TOKEN` (`<SLACK_BOT_TOKEN>`) and `SLACK_DEFAULT_CHANNEL` (`C...`). This supports threaded replies via `thread_ts` and checks `{"ok": true}` fail-closed.
   - **Alternative — Incoming Webhook:** Enable Incoming Webhooks, select a channel, and set `SLACK_WEBHOOK_URL`.

### 2. Local CLI Ingestion Smoke Test
```bash
zqk feed bridge-ingest \
  --channel slack \
  --payload '{"event_id":"Ev-smoke-1","event":{"type":"message","user":"U01234567","text":"status","ts":"1710000000.000100","channel":"C01234567"}}'
```

---

## 7. Telegram Bidirectional Setup

### 1. Provision a Bot via `@BotFather`
1. Message `@BotFather` on Telegram and run `/newbot`.
2. Store the issued token in `TELEGRAM_BOT_TOKEN` (never commit it).
3. Generate a random webhook secret header token:
   ```bash
   export TELEGRAM_WEBHOOK_SECRET="$(openssl rand -hex 32)"
   ```

### 2. Register the Webhook
```bash
curl -sS -X POST "https://api.telegram.org/bot${TELEGRAM_BOT_TOKEN}/setWebhook" \
  -H "Content-Type: application/json" \
  -d "{
    \"url\": \"https://zqk-hooks.example.com/v1/bridge/telegram\",
    \"secret_token\": \"${TELEGRAM_WEBHOOK_SECRET}\"
  }"
```

### 3. Outbound Replies (`TelegramEgressSender`)
`TelegramEgressSender` posts JSON payloads (`chat_id`, `text`, and optional `reply_to_message_id`) to `<BaseURL>/bot<Token>/sendMessage`, verifies `{"ok": true}` fail-closed, and redacts the bot token from any transport error logs.

### 4. Local CLI Ingestion Smoke Test
```bash
zqk feed bridge-ingest \
  --channel telegram \
  --payload '{"update_id":101,"message":{"message_id":42,"text":"status","from":{"id":12345,"username":"operator"},"chat":{"id":12345}}}'
```

---

## 8. Sender Allowlists & Security Checklist

### Configuring Sender Allowlists
Always restrict inbound bridges to explicitly authorized human operators via `ZQK_BRIDGE_ALLOWLIST`:

```bash
# Example ~/.config/zqk/bridges.env (chmod 600, git-ignored)
ZQK_BRIDGE_ALLOWLIST="+15550101234,U01234567,12345"
```

- **Fail-Closed Default:** Unknown or unverified senders are rejected before touching `agent_chat_channel.jsonl`.
- **Per-Channel Identity Formats:**
  - SMS (Twilio / Generic): E.164 phone number (e.g. `+15550101234`)
  - Slack: Member ID (e.g. `U01234567`)
  - Telegram: Numeric user/chat ID (e.g. `12345`) or username

### Pre-Production Security Checklist
- [ ] `zqk feed serve` binds to `127.0.0.1:8787` (never `0.0.0.0` without TLS + `--token`).
- [ ] `ZQK_FEED_TOKEN` has at least 256 bits of entropy (`openssl rand -hex 32`).
- [ ] All bridge secrets live exclusively in environment variables / secret manager — zero secrets in Git or `.zqk/process/`.
- [ ] `ZQK_BRIDGE_ALLOWLIST` contains only authorized operator identities.
- [ ] Cloudflare Tunnel ingress rules restrict public exposure to webhook paths only; `/chat` is accessed over Tailscale or localhost.
- [ ] `zqk feed doctor` reports healthy feed state and valid seating.

---

## 9. Day-2 Bridge Operations & Status

Once remote bridges are running in production, operators can inspect adapter health, triage failed outbound deliveries in the dead-letter queue (DLQ), replay messages atomically, and verify webhook signature plumbing using the `zqk feed bridge` command group (also accessible under `zqk agent feed bridge`).

All commands in this group enforce **strict credential redaction** (`credentials_redacted: true`), replacing tokens, signing secrets, webhook paths, authorization headers, and sensitive query parameters with `[REDACTED]` before rendering output.

### 9.1 Inspecting Bridge Status (`zqk feed bridge status`)

Use `zqk feed bridge status` to inspect registered ingress/egress adapters and current DLQ depth (defaults to `.zqk/state/agent_feed/egress_dlq.jsonl`, overridable with `--dlq-path`):

```bash
# Machine-readable JSON health snapshot
zqk feed bridge status -f json

# Human-readable table output (or custom DLQ location)
zqk feed bridge status --dlq-path /path/to/egress_dlq.jsonl -f table
```

Key JSON output fields:

| Field | Description |
|---|---|
| `status` | Overall bridge health: `"healthy"` or `"degraded"` |
| `healthy` | Boolean health indicator |
| `ingress_channels` | Registered inbound bridge adapters |
| `egress_channels` | Registered outbound egress adapters |
| `dlq_path` | Resolved path to the egress dead-letter queue JSONL file |
| `dlq_exists` | Whether the DLQ file currently exists on disk |
| `dlq_count` | Total number of dead-lettered outbound entries |
| `dlq_by_channel` | Per-channel breakdown of queued DLQ entries |
| `credentials_redacted` | Always `true`; confirms secret scrubbing was applied |
| `dlq_error` | Present only when the DLQ file is unreadable or malformed (redacted) |

### 9.2 Inspecting Dead-Lettered Deliveries (`zqk feed bridge dlq-list`)

When an outbound egress adapter fails to deliver a reply (for example, due to an upstream outage, rate limit, or revoked token), the failed message is recorded in the egress DLQ. Inspect queued entries without exposing secrets:

```bash
# List up to 10 dead-letter entries as JSON
zqk feed bridge dlq-list --limit 10 -f json

# Filter dead-letter entries for a specific channel in table format
zqk feed bridge dlq-list --channel slack -f table
```

Flags:
- `--channel`, `-c`: Filter entries by channel (`slack`, `teams`, `telegram`, `signal`, `generic`).
- `--limit`, `-n`: Maximum number of entries to return (`0` = all).
- `--dlq-path`: Override the default DLQ JSONL path.
- `-f` / `--format`: Output format (`json` or `table`).

Output fields include `dlq_path`, `total`, `returned`, `credentials_redacted` (`true`), `entries` (with sensitive fields redacted), and `channel` when filtered.

## 10. Safe DLQ Replay Workflow (`zqk feed bridge dlq-replay`)

`zqk feed bridge dlq-replay` dispatches dead-lettered entries through the registered `EgressRegistry` and **atomically rewrites** the DLQ file via durable file replacement so successfully delivered messages are removed while entries that still fail remain safely queued.

Always follow a **preview → targeted replay → verify** sequence:

```bash
# 1. Dry-run preview (no outbound HTTP traffic, no DLQ file mutation)
zqk feed bridge dlq-replay --dry-run -f json

# 2. Targeted live replay for a single channel after fixing its upstream issue
zqk feed bridge dlq-replay --channel slack -f json

# 3. Full live replay across all channels (if desired)
zqk feed bridge dlq-replay -f json

# 4. Confirm DLQ depth has drained
zqk feed bridge status -f json
```

Flags:
- `--dry-run`: Preview replay counts (`total`, `replayed`, `failed`, `remaining`) without dispatching or mutating the DLQ file.
- `--channel`, `-c`: Replay only entries matching the specified channel.
- `--dlq-path`: Override the default DLQ JSONL path.
- `-f` / `--format`: Output format (`json` or `table`).

Output fields: `dlq_path`, `dry_run`, `total`, `replayed`, `failed`, `remaining`, `credentials_redacted` (`true`), plus `channel` (when filtered) and `errors` (redacted, when any replay attempt fails).

#### Troubleshooting Transient vs. Permanent Delivery Failures

| Failure Class | Typical Symptoms in `dlq-list` / `errors` | Operator Action |
|---|---|---|
| **Transient** | Upstream `429 Too Many Requests`, `502`/`503`/`504`, brief DNS/TLS timeout, or tunnel restart | Wait for provider recovery or rate-limit window reset, run `zqk feed bridge dlq-replay --dry-run`, then execute live replay. |
| **Permanent (Auth / Config)** | `401 Unauthorized`, `403 Forbidden`, `invalid_auth`, `missing_scope`, or `channel_not_found` | Rotate or repair the relevant environment variable (e.g. `SLACK_BOT_TOKEN`, `TELEGRAM_BOT_TOKEN`, `TWILIO_AUTH_TOKEN`), restart `zqk feed serve`, verify with a probe, then replay. |
| **Permanent (Target / Payload)** | Invalid recipient `chat_id`/phone number, archived Slack channel, or malformed JSONL line | Inspect with `dlq-list`, fix target routing or quarantine/repair the malformed line in `egress_dlq.jsonl`, then re-run `zqk feed bridge status`. |

## 11. Signed Webhook Probes (`zqk feed bridge test-webhook`)

Use `zqk feed bridge test-webhook` to generate and optionally transmit cryptographically signed HMAC webhook probes for `generic`, `slack`, or `twilio` endpoints. The signing secret is loaded strictly by **environment variable name** via `--secret-env` — never passed as a raw CLI argument — preventing credential leakage into shell history, process listings, or terminal logs.

```bash
# 1. Dry-run preview (omitting --url automatically defaults to --dry-run=true)
zqk feed bridge test-webhook \
  --channel generic \
  --secret-env ZQK_GENERIC_SMS_SECRET \
  -f json

# 2. Live signed Slack webhook probe against a local or tunneled endpoint
zqk feed bridge test-webhook \
  --channel slack \
  --url http://127.0.0.1:8787/v1/bridge/slack \
  --secret-env SLACK_SIGNING_SECRET \
  --from U01234567 \
  --message "status" \
  -f json

# 3. Live signed Twilio SMS probe (HMAC-SHA1 form-encoded)
zqk feed bridge test-webhook \
  --channel twilio \
  --url http://127.0.0.1:8787/v1/bridge/sms \
  --secret-env TWILIO_AUTH_TOKEN \
  --from "+15550101234" \
  --message "status" \
  -f json
```

Flags:
- `--channel`, `-c`: Provider protocol (`generic` default, `slack`, `twilio`).
- `--secret-env` *(required)*: Name of the environment variable holding the signing secret (fails closed if unset or empty).
- `--url`: Target `http://` or `https://` webhook URL. Omitting `--url` defaults to `--dry-run=true`; passing `--dry-run=false` without `--url` fails closed.
- `--dry-run`: Print signed headers and body without sending HTTP traffic.
- `--from`: Probe sender identifier (default `"operator"`).
- `--message`: Probe message text (default `"zqk bridge probe"`).

Provider signature headers generated automatically:
- **`generic`**: `Content-Type: application/json`, `X-ZQK-Timestamp`, `X-ZQK-Signature: sha256=<HMAC-SHA256>`
- **`slack`**: `Content-Type: application/json`, `X-Slack-Request-Timestamp`, `X-Slack-Signature: v0=<HMAC-SHA256>`
- **`twilio`**: `Content-Type: application/x-www-form-urlencoded`, `X-Twilio-Signature: <Base64 HMAC-SHA1>`

JSON output includes `channel`, `dry_run`, `secret_env`, `secret_redacted` (`true`), `credentials_redacted` (`true`), `headers`, `body`, and (for live probes) `url`, `http_status`, `latency_ms`, `ok`, and `response_body` (all scrubbed of secret material).

## 12. `zqk feed doctor` Bridge Health & Incident Triage

`zqk feed doctor` automatically incorporates live bridge diagnostics under the top-level `bridge_health` object:

```bash
zqk feed doctor -f json
```

`bridge_health` fields:
- `status`: `"healthy"` or `"degraded"`
- `healthy`: Boolean health flag
- `dlq_depth`: Count of currently queued dead-letter entries
- `dlq_exists`: Whether `egress_dlq.jsonl` exists
- `registered_channels`: Deduplicated, sorted list of registered ingress/egress channels
- `credentials_redacted`: Always `true`
- `dlq_by_channel`: Per-channel DLQ counts (present when `dlq_depth > 0`)
- `dlq_error`: Redacted error message (present only when the DLQ cannot be read or parsed; also appended to top-level `issues` as `bridge_dlq_degraded: ...`)

#### Day-2 Incident Triage Playbook

1. **Detect:** Run `zqk feed doctor -f json` and inspect `bridge_health.status`, `bridge_health.dlq_depth`, and `issues`.
2. **Scope:** Run `zqk feed bridge status -f json` to identify which channels have backlogged deliveries (`dlq_by_channel`) or whether an adapter is missing from `ingress_channels` / `egress_channels`.
3. **Inspect:** Run `zqk feed bridge dlq-list --channel <ch> --limit 10 -f json` to classify failures as transient (429/5xx/network) vs. permanent (auth/config/target).
4. **Verify Ingress & Signing:** If inbound webhooks are failing with `401`/`403`, run `zqk feed bridge test-webhook --channel <ch> --url <endpoint> --secret-env <ENV_VAR> -f json` to isolate signature mismatches, tunnel routing, or `ZQK_BRIDGE_ALLOWLIST` rejections without leaking secrets.
5. **Recover:** After fixing credentials or confirming upstream recovery, preview with `zqk feed bridge dlq-replay --channel <ch> --dry-run -f json`, then execute `zqk feed bridge dlq-replay --channel <ch> -f json`.
6. **Confirm Green:** Re-run `zqk feed doctor -f json` and confirm `bridge_health.status == "healthy"` and `bridge_health.dlq_depth == 0`.

---

## 10. Web Chat Ops Console v2 & Bridge Telemetry HTTP API

The embedded Web Chat UI (`GET /chat`) and its backing read-only bridge telemetry endpoints (`GET /v1/bridge/status` and `GET /v1/bridge/dlq`) provide an omnichannel browser operations console on top of `zqk feed serve`. Both telemetry endpoints reuse the core `pkg/agentfeed/bridge` state with strict Bearer-token gating and zero secret leakage.

## 10.1 Bridge Status Endpoint (`GET /v1/bridge/status`)

Returns a read-only summary of bridge security posture, registered ingress/egress channels, and current dead-letter queue depth.

- **Auth:** Requires `Authorization: Bearer <token>` when `zqk feed serve --token` is configured. Unauthenticated or invalid requests fail closed with `401 Unauthorized`.
- **Method:** `GET` only (other HTTP methods return `405 Method Not Allowed`).
- **Zero-Secret-Leakage Guarantee:** Never exposes signing secrets, provider bot tokens, webhook URLs, allowlist phone numbers, server tokens, or host filesystem paths (`dlq_path_configured` is a boolean indicator only).

```bash
curl -sS \
  -H "Authorization: Bearer $ZQK_FEED_TOKEN" \
  http://127.0.0.1:8787/v1/bridge/status | jq
```

Example response (`200 OK`):

```json
{
  "status": "ok",
  "security_enabled": true,
  "egress_enabled": true,
  "ingress_channels": ["generic", "slack", "sms", "telegram"],
  "egress_channels": ["slack", "sms", "telegram"],
  "dlq_depth": 2,
  "dlq_path_configured": true
}
```

| Field | Type | Description |
|---|---|---|
| `status` | `string` | Always `"ok"` on healthy responses. |
| `security_enabled` | `bool` | `true` when `BridgeSecurity` (HMAC signature verification + sender allowlist gate) is active. |
| `egress_enabled` | `bool` | `true` when `EgressRouter` is configured for outbound bridge replies. |
| `ingress_channels` | `[]string` | Sorted list of registered inbound webhook channels. |
| `egress_channels` | `[]string` | Sorted list of registered outbound egress channels. |
| `dlq_depth` | `int` | Current count of dead-lettered outbound deliveries (`0` when empty or unconfigured). |
| `dlq_path_configured` | `bool` | `true` when an outbound DLQ file path is configured on the router. |

## 10.2 Redacted Bridge DLQ Endpoint (`GET /v1/bridge/dlq`)

Returns redacted dead-letter queue entries with optional channel filtering and bounded pagination.

- **Auth:** Requires `Authorization: Bearer <token>` (`401 Unauthorized` if missing or invalid).
- **Method:** `GET` only (`405 Method Not Allowed` for non-GET).
- **Query Parameters (Fail-Closed Validation):**
  - `channel` *(optional)*: Case-insensitive channel filter (e.g., `slack`, `sms`, `telegram`, `generic`). Unsafe or malformed characters fail closed with `400 Bad Request`.
  - `limit` *(optional)*: Maximum entries to return. Default `50`, hard cap `200`. Values that are non-integer, `<= 0`, or `> 200` fail closed with `400 Bad Request`.

```bash
curl -sS \
  -H "Authorization: Bearer $ZQK_FEED_TOKEN" \
  "http://127.0.0.1:8787/v1/bridge/dlq?channel=slack&limit=20" | jq
```

Example response (`200 OK`):

```json
{
  "status": "ok",
  "entries": [
    {
      "channel": "slack",
      "attempts": 3,
      "error": "upstream 429 Too Many Requests (Authorization: Bearer [REDACTED])",
      "dead_lettered_at": "2026-12-14T20:15:00Z",
      "message": {
        "event_id": "evt-0190-example",
        "summary": "Status update dispatched",
        "body": "Active plan progress report",
        "metadata": {
          "channel_id": "C01234567",
          "webhook_url": "[REDACTED]"
        }
      }
    }
  ],
  "total": 1,
  "returned": 1,
  "truncated": false
}
```

| Field | Type | Description |
|---|---|---|
| `status` | `string` | Always `"ok"` on success. |
| `entries` | `[]object` | Redacted `DeadLetterEntry` records matching the query. |
| `total` | `int` | Total number of matching DLQ entries before `limit` is applied. |
| `returned` | `int` | Number of entries included in `entries`. |
| `truncated` | `bool` | `true` when `total > limit`. |

#### Multi-Layer Redaction
Before serialization, every DLQ entry's `error`, `message.summary`, `message.body`, and `message.metadata` values pass through multi-layer scrubbing:
1. **Known Provider Secret Patterns:** Matches from `pkg/security/secretpatterns` are replaced with `[REDACTED]`.
2. **Protocol & URL Credentials:** `Bearer`/`Basic` auth headers, Telegram `/bot<token>` path segments, and `http(s)://user:pass@` URL userinfo are scrubbed.
3. **Key-Value Secret Assignments:** Inline `token=`, `secret=`, `password=`, `api_key=`, `auth_token=`, `signing_secret=`, `access_token=`, `webhook_url=`, and `authorization=` values are replaced with `[REDACTED]`.
4. **Active Server Token & Metadata Keys:** Exact matches of the running server's Bearer token are stripped, and any `message.metadata` key containing `secret`, `token`, `password`, `passwd`, `authorization`, `api_key`, `apikey`, `webhook`, or `credential` has its value masked to `[REDACTED]`.

## 10.3 Web Chat Ops Console v2 (`GET /chat`)

Opening `http://127.0.0.1:8787/chat` (or the equivalent Tailscale / HTTPS tunnel URL) loads the self-contained Web Chat Ops Console v2 with four core operational capabilities:

1. **Live Bridge Health Strip (`#bridgeHealthStrip`):**
   - Polls `GET /v1/bridge/status` every 15 seconds (and on-demand via **Refresh**; automatically halts on `401` until a valid Bearer token is saved).
   - Displays the active security gate badge (**HMAC Armed** when `security_enabled` is `true`, **Bearer Only** otherwise).
   - Renders per-channel status badges for **SMS**, **Slack**, **Telegram**, and **Generic** indicating live directionality (`IN/OUT`, `IN`, `OUT`, or `OFF`).
   - Displays a `DLQ: N` pill button (`#dlqPillBtn`) that highlights in amber whenever `dlq_depth > 0`.

2. **Inline Redacted DLQ Drawer (`#dlqDrawer`):**
   - Clicking `DLQ: N` expands the inline drawer and fetches `GET /v1/bridge/dlq?limit=20` using the active Bearer token.
   - Displays each entry's channel badge, `event_id`, attempt count, timestamp, redacted error line, and message preview, with **Reload** and **Close** controls for rapid triage before running `zqk feed bridge dlq-replay`.

3. **Omnichannel Filter Pills (`#channelFilterBar`):**
   - One-click client-side stream filters: **All**, **Web**, **SMS**, **Slack**, **Telegram**, and **Agent**, paired with a live visible counter (`X of Y visible`).
   - Events are classified by explicit `channel` / `metadata.channel` fields or seat identifiers; switching filters preserves all buffered SSE and pending events in memory.

4. **One-Click Quick-Launch Prompt Templates (`#quickLaunchBar`):**
   - Pre-built operator commands for common swarm workflows:
     - **TPM Kick-Off:** Initializes a session, inspects `workflow whats-next`, and claims the highest-priority backlog item.
     - **Roadmap Status:** Runs `zqk workflow whats-next` and reports active priority plan progress, blockers, and next milestone.
     - **PR Triage:** Audits open PRs, CI/`zqk-vet` status, and blocking review feedback or test flakes.
     - **System Check:** Verifies agent feed bridge health, DLQ depth, MCP seat connectivity, and test suite baseline.
   - By default, clicking a template populates and focuses the composer for review before sending. Checking **Instant send** (`#quickLaunchAutoSend`) dispatches the template immediately via `POST /v1/feed/steer`.

#### Strict CSP & Zero-CDN Security Posture
`GET /chat` is embedded directly in the `zqk` binary (`go:embed webchat.html`) with **zero external CDN scripts, stylesheets, or font requests**:
- **Content Security Policy:** `default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'`
- **Hardening Headers:** `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Cache-Control: no-store`, and `Referrer-Policy: no-referrer`.
- **Token & DOM Hygiene:** The Bearer token is persisted only in `window.sessionStorage` (never `localStorage`, cookies, or query strings) and can be wiped at any time via **Clear**. All feed messages and DLQ entries are rendered strictly via `textContent` / DOM node creation (never `innerHTML`).

---

## 11. Discord & Microsoft Teams Bidirectional Bridges

ZQK extends its vendor-neutral bridge layer (`pkg/agentfeed/bridge`) with bidirectional adapters for **Discord** (`pkg/agentfeed/bridge/discord.go`) and **Microsoft Teams** (`pkg/agentfeed/bridge/teams.go` and `pkg/agentfeed/bridge/adapters_extra.go`). Both adapters uphold the same fail-closed invariants as Slack and Telegram: cryptographic ingress verification before ledger append, explicit sender allowlisting, bounded HTTP I/O, UTF-8 rune-safe outbound formatting, and automatic secret redaction across logs and DLQ entries.

## 11.1 Environment Variables & Tunnel Ingress

Inject all Discord and Microsoft Teams credentials strictly via environment variables at runtime (never commit secrets to Git or `.zqk/process/`):

| Variable | Surface | Purpose |
|---|---|---|
| `DISCORD_PUBLIC_KEY` | Discord Ingress | 32-byte hex-encoded Ed25519 application public key used to verify `X-Signature-Ed25519` and `X-Signature-Timestamp` |
| `DISCORD_WEBHOOK_URL` | Discord Egress (Webhook) | Discord Webhook URL (`https://discord.com/api/webhooks/<id>/<token>`); supports automatic `?thread_id=` routing |
| `DISCORD_BOT_TOKEN` | Discord Egress (Bot API) | Discord Bot token used for `POST /channels/{channel_id}/messages` when operating in Bot API mode |
| `DISCORD_DEFAULT_CHANNEL_ID` | Discord Egress (Bot API) | Fallback numeric Discord snowflake channel ID when no target channel is specified |
| `TEAMS_HMAC_SECRET` | Microsoft Teams Ingress | Base64-encoded security token issued by a Teams Outgoing Webhook to verify `Authorization: HMAC <base64>` |
| `TEAMS_WEBHOOK_URL` | Microsoft Teams Egress | Teams Incoming Webhook or Power Automate Workflow URL receiving Adaptive Card v1.4 JSON payloads |
| `ZQK_BRIDGE_ALLOWLIST` | All Bridges | Comma-separated allowlist of authorized external sender IDs (including Discord snowflake user IDs and Teams user / AAD Object IDs) |

#### Example Runtime Configuration (`~/.config/zqk/bridges.env`, `chmod 600`)

```bash
# Discord (Ed25519 ingress + Webhook or Bot API egress)
export DISCORD_PUBLIC_KEY="<your-discord-public-key-hex>"
export DISCORD_WEBHOOK_URL="https://discord.com/api/webhooks/<your-webhook-id>/<your-webhook-token>"
# Optional: use Bot API egress instead of (or alongside) a Webhook URL
export DISCORD_BOT_TOKEN="<your-discord-bot-token>"
export DISCORD_DEFAULT_CHANNEL_ID="<your-discord-channel-id>"

# Microsoft Teams (Outgoing Webhook HMAC-SHA256 ingress + Adaptive Card egress)
export TEAMS_HMAC_SECRET="<your-teams-hmac-secret-base64>"
export TEAMS_WEBHOOK_URL="https://example.webhook.office.com/webhookb2/<your-teams-webhook-path>"

# Explicit operator sender allowlist (no wildcards)
export ZQK_BRIDGE_ALLOWLIST="+15550101234,U01234567,12345,123456789012345678,00000000-0000-0000-0000-000000000001"
```

#### Cloudflare Tunnel Ingress Extension

If you expose webhook callbacks through `cloudflared`, extend the path regex in `~/.cloudflared/config.yml` to include `discord` and `teams` while keeping `/chat` private:

```yaml
ingress:
  - hostname: zqk-hooks.example.com
    path: ^/v1/bridge/(sms|slack|telegram|discord|teams)$
    service: http://127.0.0.1:8787
  - service: http_status:404
```

---

## 11.2 Discord Bidirectional Adapter (`pkg/agentfeed/bridge/discord.go`)

#### Supported Inbound Payloads
The Discord ingress adapter normalizes both Discord **Interaction Webhooks** and **Bot / Relay Message Events** into `IngressMessage`:

- **Interaction Type 1 (`PING`):** Handled for Discord's mandatory Interactions Endpoint URL verification handshake. Requests are cryptographically verified first and acknowledged with `{"type": 1}` (`PONG`) without appending noise to the feed ledger.
- **Interaction Type 2 (`APPLICATION_COMMAND` / Slash Commands):** Extracts the slash command name and option values (for example, `/zqk status` or `/zqk steer directive:<text>`) into `IngressMessage.Text`, attributes the sender from `member.user` (guild) or `user` (DM), and preserves `channel_id` / thread context.
- **Interaction Type 3 (`MESSAGE_COMPONENT`):** Normalizes interactive button clicks and select-menu submissions (`custom_id` and selected values) into actionable steering text.
- **Bot / Relay Message Events:** Parses standard Discord message JSON (`content`, `id`, `author`, `channel_id`, and optional thread ID) when forwarding messages from a Discord gateway bot or relay worker.

#### Cryptographic Verification (Ed25519 + Replay Window)
Discord signs every interaction webhook with **Ed25519** rather than HMAC:

1. The verifier reads `X-Signature-Ed25519` (64-byte hex-encoded signature) and `X-Signature-Timestamp` (Unix seconds).
2. `ReplayWindowValidator` checks `X-Signature-Timestamp` against `DefaultReplayWindow` (5 minutes) to reject stale or replayed deliveries fail-closed.
3. The Ed25519 signature is verified over the exact byte concatenation `X-Signature-Timestamp + raw_request_body` using the configured 32-byte hex `DISCORD_PUBLIC_KEY`.
4. Register the verifier on `SecurityGate` via `SecurityGate.RegisterDiscordVerifier` so both cryptographic verification and `SenderAllowlist` enforcement run fail-closed before any event reaches `agent_chat_channel.jsonl`.

#### Outbound Egress (`DiscordEgressAdapter`)
`DiscordEgressAdapter` supports two outbound delivery modes:

- **Discord Webhook URL Mode:** Posts JSON message payloads to `DISCORD_WEBHOOK_URL`. When replying to a Discord thread, the adapter safely appends `?thread_id=<thread_id>` to the webhook URL.
- **Discord Bot API Mode:** Posts JSON message payloads to `POST https://discord.com/api/v10/channels/{channel_id}/messages` authenticated with `Authorization: Bot <token>` using `DISCORD_BOT_TOKEN` and the target or `DISCORD_DEFAULT_CHANNEL_ID`.
- **UTF-8 Rune-Safe 2000-Character Chunking:** Discord enforces a 2000-character limit per message. Long agent updates are split into sequential chunks along UTF-8 rune boundaries (preserving multi-byte characters and emoji without corruption).
- **Automatic Secret Redaction:** Webhook URL tokens, Bot tokens, and `Authorization` headers are scrubbed to `[REDACTED]` before any transport error or DLQ entry is persisted or displayed.

#### Setup Walkthrough & Local Smoke Test

1. In the [Discord Developer Portal](https://discord.com/developers/applications), create or select your application.
2. Copy the **Public Key** from **General Information** into `DISCORD_PUBLIC_KEY`.
3. Under **Interactions Endpoint URL**, configure `https://zqk-hooks.example.com/v1/bridge/discord` (Discord immediately sends a signed `type: 1` `PING` to verify Ed25519 handling).
4. For outbound replies, either create a channel **Webhook** (`DISCORD_WEBHOOK_URL`) or enable a **Bot** user with `Send Messages` / `Send Messages in Threads` permissions (`DISCORD_BOT_TOKEN` + `DISCORD_DEFAULT_CHANNEL_ID`).
5. Run a local CLI ingestion smoke test:

```bash
zqk feed bridge-ingest \
  --channel discord \
  --payload '{"id":"1234567890123456789","type":2,"channel_id":"987654321098765432","member":{"user":{"id":"123456789012345678","username":"operator"}},"data":{"name":"zqk","options":[{"name":"command","value":"status"}]}}'
```

---

## 11.3 Microsoft Teams Bidirectional Adapter (`pkg/agentfeed/bridge/teams.go` & `adapters_extra.go`)

#### Supported Inbound Payloads (`TeamsAdapter`)
`TeamsAdapter` (defined in `pkg/agentfeed/bridge/adapters_extra.go`) parses Microsoft Teams Outgoing Webhook and Bot Framework activity JSON:

- Extracts `text` into `IngressMessage.Text` and `id` into `IngressMessage.ExternalID` (fails closed if `text` is empty).
- Resolves sender identity (`FromUser`) from `from.name`, `from.id`, or `from.aadObjectId`.
- Resolves conversation context (`ThreadID`) from `conversation.id`, falling back to `channelData.teamsChannelId` or `channelData.teamsTeamId`.

#### Cryptographic Verification (HMAC-SHA256)
Microsoft Teams Outgoing Webhooks authenticate every HTTP `POST` using a Base64-encoded shared secret:

1. Teams computes `HMAC-SHA256(base64_decode(TEAMS_HMAC_SECRET), raw_request_body)` and sends `Authorization: HMAC <base64-digest>`.
2. `VerifyTeamsHMAC` decodes the Base64 secret and provided digest, recomputes the HMAC-SHA256 over the exact raw request body, and validates equality with constant-time comparison (`ConstantTimeEqualMAC`).
3. Register the verifier on `SecurityGate` via `SecurityGate.RegisterTeamsVerifier`. Missing secrets, malformed headers, invalid Base64, or digest mismatches fail closed before allowlist resolution or ledger append.

#### Outbound Egress (`TeamsEgressAdapter`)
`TeamsEgressAdapter` delivers structured operator updates to Microsoft Teams Incoming Webhook or Power Automate Workflow URLs:

- **Adaptive Card v1.4 Payloads:** Wraps outbound replies in a standard Teams attachment envelope (`contentType: "application/vnd.microsoft.card.adaptive"`, `version: "1.4"`) compatible with both legacy Incoming Webhooks and modern Teams Workflows.
- **UTF-8 Rune-Safe Truncation:** Caps oversized outbound message bodies on UTF-8 rune boundaries so payloads remain within Teams card size limits without splitting multi-byte characters.
- **URL & Query Secret Redaction:** Automatically redacts sensitive webhook path tokens and signed query parameters (such as Workflow `sig` tokens) from all transport errors and DLQ records.

#### Setup Walkthrough & Local Smoke Test

1. **Ingress (Outgoing Webhook):** In your Microsoft Teams channel, open **Manage team → Apps → Create an outgoing webhook**, set the Callback URL to `https://zqk-hooks.example.com/v1/bridge/teams`, and save the generated Base64 security token into `TEAMS_HMAC_SECRET`.
2. **Egress (Workflow / Incoming Webhook):** Add a **Post to a channel when a webhook request is received** Workflow (or Incoming Webhook connector) to the target channel and store the generated endpoint URL in `TEAMS_WEBHOOK_URL`.
3. Run a local CLI ingestion smoke test:

```bash
zqk feed bridge-ingest \
  --channel teams \
  --payload '{"type":"message","id":"1710000000001","text":"status","from":{"id":"29:operator-id","name":"operator","aadObjectId":"00000000-0000-0000-0000-000000000001"},"conversation":{"id":"19:channel-thread@thread.tacv2"}}'
```

---

## 11.4 Security Best Practices & Troubleshooting (Discord & Teams)

#### Security Best Practices
- **Immutable Sender Allowlists:** Populate `ZQK_BRIDGE_ALLOWLIST` with immutable provider identifiers (Discord numeric snowflake user IDs and Microsoft Teams user / `aadObjectId` values) rather than mutable display names. Wildcard entries (`*`) are rejected fail-closed by `SenderAllowlist.Allow`.
- **Zero-Downtime Secret Rotation:**
  1. Generate or regenerate the new credential in Discord Developer Portal or Microsoft Teams.
  2. Update `~/.config/zqk/bridges.env` (or your secret manager) and restart `zqk feed serve`.
  3. Confirm adapter health via `zqk feed bridge status -f json` and `zqk feed doctor -f json`.
  4. Revoke the superseded webhook URL, bot token, or Teams HMAC token immediately after verification.
- **Replay Window & Clock Discipline:** Keep NTP synchronized on the host running `zqk feed serve` so Discord `X-Signature-Timestamp` validation stays within `DefaultReplayWindow` (5 minutes). Never disable signature verification or widen replay windows in production.
- **DLQ Hygiene:** If an upstream Discord or Teams outage causes outbound failures, inspect queued items safely with `zqk feed bridge dlq-list --channel discord` or `--channel teams` (all secrets redacted) and recover using `zqk feed bridge dlq-replay --dry-run` followed by live replay.

#### Troubleshooting Matrix

| Symptom | Likely Cause | Resolution |
|---|---|---|
| Discord Developer Portal rejects Interactions Endpoint URL (`401`) | `DISCORD_PUBLIC_KEY` mismatch, proxy altered raw request body, or missing `type: 1` `PING` handling | Verify `DISCORD_PUBLIC_KEY` is the exact 64-character hex public key, ensure your reverse proxy forwards raw bytes unmodified, and confirm `RegisterDiscordVerifier` is active. |
| Discord requests fail with `ErrReplayWindowExpired` | Host clock drift exceeds `DefaultReplayWindow` (5 minutes) or stale test payload replayed | Synchronize host clock via NTP/chrony and retry with a live Discord interaction. |
| Discord outbound replies fail with HTTP `400` / `404` | Invalid `thread_id` query parameter, deleted webhook, or Bot missing `Send Messages in Threads` permission | Verify `DISCORD_WEBHOOK_URL` or Bot channel permissions, inspect `zqk feed bridge dlq-list --channel discord`, and replay once fixed. |
| Teams inbound webhook fails with `ErrInvalidSignature` | `TEAMS_HMAC_SECRET` has trailing newline/whitespace, is not valid Base64, or reverse proxy re-encoded JSON body | Re-export `TEAMS_HMAC_SECRET` cleanly without quotes/newlines and verify raw body passthrough in your tunnel/proxy. |
| Teams outbound egress fails with HTTP `400` / `401` | Expired Workflow `sig` query parameter or connector expects Adaptive Card v1.4 attachment envelope | Regenerate the Teams Workflow / Incoming Webhook URL in `TEAMS_WEBHOOK_URL`, restart `zqk feed serve`, and run `zqk feed bridge dlq-replay --channel teams`. |
| Valid signature still rejected with `ErrSenderNotAllowed` | Sender ID is missing from `ZQK_BRIDGE_ALLOWLIST` or uses a display name instead of the normalized user ID | Add the exact Discord snowflake user ID or Teams sender ID to `ZQK_BRIDGE_ALLOWLIST` and restart `zqk feed serve`. |

---

## 12.1 Interactive Omnichannel Slash Commands

`CommandDispatcher` (`pkg/agentfeed/bridge/commands.go`) gives human operators a uniform, vendor-neutral slash-command surface across all connected bridge channels (`sms`, `slack`, `teams`, `telegram`, `signal`, and `generic`).

| Command | Arguments | Auth Level | Purpose |
|---|---|---|---|
| `/status` | *(none)* | `read-only` | Return current bridge health, registered ingress/egress counts, and DLQ depth |
| `/whats-next` | *(none)* | `read-only` | Return the next recommended workflow action (`zqk workflow whats-next`) |
| `/approve` | `<id> [note]` | `approver` | Approve a pending gated target (optional approval note recorded to feed) |
| `/reject` | `<id> <reason>` | `approver` | Reject a gated target with a mandatory non-empty reason |
| `/pause` | `[reason]` | `approver` | Pause autonomous execution with an optional operator reason |
| `/resume` | `[note]` | `approver` | Resume autonomous execution with an optional operator note |
| `/help` | *(none)* | `read-only` | Print the vendor-neutral slash-command reference |

### Plain-Text Steering Passthrough & Thread-Bound Replies
- **Plain-Text Passthrough:** `ParseCommand` only intercepts messages whose trimmed body begins with `/`. Normal prose steering directives (and legacy non-slash SMS shortcuts) pass through untouched to the standard `agent_feed` ingress path.
- **Input Hygiene Bounds:** Slash commands are capped at `MaxCommandLength` (`2048` bytes), must not contain Unicode control characters, and validate required arguments before dispatch (`malformed` / `too_long` / `unknown_command`).
- **Thread-Bound Egress:** Every command outcome constructs an `OutboundReply` preserving the originating `channel`, `thread_id`, and `recipient`, then routes it back through `EgressRouter` so replies land in the exact Slack thread, Telegram reply chain, or chat conversation where the operator issued the command.

## 12.2 Fail-Closed Approval Gate & Sender Allowlists

Privileged state-mutating commands (`/approve`, `/reject`, `/pause`, `/resume`) are guarded by `ApprovalGate` with strict defense-in-depth before any handler executes or feed event is recorded:

```bash
# Example ~/.config/zqk/bridges.env (chmod 600, git-ignored; zero wildcards)
export ZQK_BRIDGE_APPROVER_ALLOWLIST="slack:U01234567,sms:+15550101234"
export ZQK_BRIDGE_COMMAND_ALLOWLIST="slack:U01234567,telegram:12345"
```

- **Sender Allowlist Variables:**
  - `ZQK_BRIDGE_APPROVER_ALLOWLIST`: Comma-separated list of global sender IDs or channel-prefixed `<channel>:<sender_id>` entries authorized for privileged commands. If unset or empty, `ApprovalGate` fails closed on all privileged commands (`approver_gate_fail_closed: true`).
  - `ZQK_BRIDGE_COMMAND_ALLOWLIST`: Optional comma-separated allowlist restricting read-only commands (`/status`, `/whats-next`, `/help`). When unset, any `SecurityGate`-verified sender may run read-only commands. Approvers remain authorized for read-only commands when operator restriction is active.
  - **No Wildcards:** Any `*` entry in either variable is rejected fail-closed at startup.
- **`SecurityGate` Prerequisite:** `ApprovalGate.Authorize` requires `CommandRequest.Verified == true` (cryptographic webhook signature and replay-window check passed). Unverified requests fail closed immediately with `denial_code: "unverified"`.
- **Anti-Replay Idempotency Guard:** `ApprovalGate` tracks decided `target_id` values in a bounded FIFO ring (`DefaultMaxTrackedDecisions = 1024`). Duplicate `/approve` or `/reject` attempts against an already-decided target fail closed with `denial_code: "replay"`. If handler execution itself errors, the decision lock is released so operators can retry safely.
- **Zero State Mutation on Denial:** Denied commands never invoke mutating handlers, never record an approval decision, and never append `approval_decision` or steering events to the feed—only an immutable `CommandAuditEntry` (`denied: true`) and redacted reply.

## 12.3 Command Audit API & Operator CLI

Operators and dashboards can inspect slash-command posture and audit history without exposing credentials or raw sender secrets.

### Command Audit HTTP Endpoint (`GET /v1/bridge/commands/audit`)
- **Auth & Method:** Requires `Authorization: Bearer <token>` when `zqk feed serve --token` is active (`401 Unauthorized` if invalid) and accepts `GET` only (`405 Method Not Allowed` otherwise).
- **Pagination:** Optional `?limit=N` query parameter (default `20`, capped at `100`; non-positive or non-integer values fail closed with `400 Bad Request`).
- **Secret Redaction:** `credentials_redacted` is always `true`; `thread_id`, `external_id`, `sender_id`, `account_id`, `target_id`, and `error` fields pass through `bridge.RedactString`.

```bash
curl -sS \
  -H "Authorization: Bearer $ZQK_FEED_TOKEN" \
  "http://127.0.0.1:8787/v1/bridge/commands/audit?limit=20" | jq
```

Example JSON response (`200 OK`):
```json
{
  "status": "success",
  "configured": true,
  "count": 1,
  "credentials_redacted": true,
  "entries": [
    {
      "timestamp": "2026-12-14T23:00:00Z",
      "channel": "slack",
      "thread_id": "1710000000.000100",
      "sender_id": "U01234567",
      "command": "approve",
      "target_id": "PR-2930",
      "verified": true,
      "denied": false
    }
  ]
}
```

### Operator CLI (`zqk feed bridge commands`)
Inspect supported slash commands, required authorization levels, and redacted approver/operator counts directly from the terminal:

```bash
# Human-readable table of supported commands and auth levels
zqk feed bridge commands --format table

# Machine-readable JSON with redacted allowlist counts and fail-closed status
zqk feed bridge commands --format json
```

Key JSON fields: `status`, `command_count`, `configured_approver_count`, `configured_operator_count`, `approver_gate_fail_closed`, `credentials_redacted` (`true`), and `commands` (`command`, `usage`, `auth_level`, `privileged`, `description`).

---

## 13. Interactive Approval Callbacks (Slack Block Kit, Teams Adaptive Cards & Discord Components)

In addition to text slash commands, ZQK supports one-click **Interactive Approval Callbacks** from **Slack Block Kit**, **Microsoft Teams Adaptive Cards**, and **Discord Message Components** (`pkg/agentfeed/bridge`). Operators click **Approve** or **Reject** directly inside their chat client while preserving the same fail-closed cryptographic verification, allowlist enforcement, and idempotency guarantees as `/approve` and `/reject`.

### Architecture Overview

Vendor-specific interaction payloads are normalized at the edge before touching core approval state:

```mermaid
flowchart LR
    Chat["Chat Client Button Click\n(Slack Block Kit / Teams Adaptive Card / Discord Component)"]
    Endpoint["POST /v1/bridge/actions/{channel}"]
    Sig["Cryptographic Signature &\nReplay-Window Verifier"]
    Parser["Thin Vendor ActionParser\n(Slack / Teams / Discord)"]
    Model["Vendor-Neutral\nInteractiveAction"]
    Router["ActionRouter +\nIdempotent Replay Cache"]
    Gate["ApprovalGate &\nApprover Allowlist"]
    Ledger["Agent Feed Ledger\n(approval_decision)"]

    Chat --> Endpoint --> Sig --> Parser --> Model --> Router --> Gate --> Ledger
```

- **Thin Vendor `ActionParser` Adapters:** Parse each platform's interactive callback envelope (Slack Block Kit `block_actions` JSON or form `payload=`, Teams Adaptive Card `Action.Submit` / Bot Framework invoke payload, Discord `MESSAGE_COMPONENT` `type: 3` interaction) and extract the actor ID, channel context, and action value without leaking provider types into core packages.
- **Vendor-Neutral `InteractiveAction`:** Canonical internal struct carrying normalized `channel`, `actor_id`, `decision` (`approve` or `reject`), `approval_id`, `thread_id`, and `external_id`.
- **`ActionRouter` & Idempotent Replay Cache:** Routes verified `InteractiveAction` events to `ApprovalGate` while tracking already-resolved `approval_id` decisions. Identical duplicate deliveries from the same decision return `200 OK` (`idempotent_replay: true`) without mutating state twice; conflicting decisions against an already-resolved approval fail closed with `409 Conflict`.
- **`ApprovalGate`:** Enforces `ZQK_BRIDGE_APPROVER_ALLOWLIST` (zero wildcards, fail-closed when unset) before recording any `approval_decision` to the feed ledger.

## 13.1 Callback Endpoint, Request Signing & Payload Contract

Configure your chat app's interactive callback URL to target `POST /v1/bridge/actions/{channel}` where `{channel}` is `slack`, `teams`, or `discord` (for example, `https://webhook.example.test/v1/bridge/actions/slack`).

If forwarding through Cloudflare Tunnel (`~/.cloudflared/config.yml`), allow the interactive actions path alongside standard webhook routes while keeping `/chat` private:

```yaml
ingress:
  - hostname: webhook.example.test
    path: ^/v1/bridge/(sms|slack|telegram|discord|teams|actions/(slack|teams|discord))$
    service: http://127.0.0.1:8787
  - service: http_status:404
```

### Per-Channel Request Signing Headers

Every callback request is cryptographically verified over the raw request body before parsing or routing:

| Channel | Endpoint | Required Signing Headers | Secret Env Var |
|---|---|---|---|
| **Slack (Block Kit)** | `POST /v1/bridge/actions/slack` | `X-Slack-Signature` (`v0=<hex>`) + `X-Slack-Request-Timestamp` | `SLACK_SIGNING_SECRET` |
| **Teams (Adaptive Cards)** | `POST /v1/bridge/actions/teams` | `Authorization: HMAC <base64>` | `TEAMS_HMAC_SECRET` |
| **Discord (Components)** | `POST /v1/bridge/actions/discord` | `X-Signature-Ed25519` + `X-Signature-Timestamp` | `DISCORD_PUBLIC_KEY` |

### Action Payload Format & Actor Allowlist

Interactive buttons encode the target decision and identifier using the canonical `<decision>:<approval_id>` format:

- **Approve action value:** `approve:<approval_id>` (for example, `approve:apr-2026-0042`)
- **Reject action value:** `reject:<approval_id>` (for example, `reject:apr-2026-0042`)

Provider button mappings:
- **Slack Block Kit:** `actions[0].value` (or `actions[0].action_id`) set to `approve:<approval_id>` or `reject:<approval_id>`.
- **Teams Adaptive Cards:** `Action.Submit` data payload carrying `action: "approve:<approval_id>"` or `"reject:<approval_id>"`.
- **Discord Components:** Button `data.custom_id` set to `approve:<approval_id>` or `reject:<approval_id>`.

The normalized actor ID (`U...` for Slack, `aadObjectId` / user ID for Teams, numeric snowflake ID for Discord) must match an explicit entry in `ZQK_BRIDGE_APPROVER_ALLOWLIST` (global or `<channel>:<actor_id>`). Wildcard entries (`*`) are rejected fail-closed.

### HTTP Status Code Contract

| Status Code | Meaning | State Effect |
|---|---|---|
| `200 OK` | Decision recorded, or **idempotent replay** of an identical prior decision for the same `approval_id` | Mutates once on first valid decision; no-op on identical replay |
| `400 Bad Request` | Malformed JSON/form envelope, unknown `{channel}`, missing fields, or invalid `<decision>:<approval_id>` format | Zero state mutation |
| `401 Unauthorized` | Missing, malformed, forged, or stale/expired cryptographic signature (`X-Slack-Signature`, `Authorization: HMAC`, `X-Signature-Ed25519`) | Zero state mutation |
| `403 Forbidden` | Cryptographically valid request from an actor not listed in `ZQK_BRIDGE_APPROVER_ALLOWLIST` (or allowlist unset) | Zero state mutation; denied audit entry recorded |
| `404 Not Found` | Unknown or unqueued `approval_id` | Zero state mutation |
| `409 Conflict` | Conflicting decision received for an `approval_id` already resolved with the opposite outcome (e.g., `reject` after `approve`) | Zero state mutation; original decision preserved |

## 13.2 Interactive Callback Troubleshooting Checklist

| Symptom | Likely Cause | Operator Resolution |
|---|---|---|
| `401 Unauthorized` on Slack or Discord button click | Forged/mismatched signing secret (`SLACK_SIGNING_SECRET` / `DISCORD_PUBLIC_KEY`), reverse proxy re-encoded raw body, or host clock drift exceeds the 5-minute replay window | Confirm raw request body passthrough in your tunnel/proxy, synchronize host time via NTP/chrony, and verify the exact signing secret or 64-char hex public key. |
| `401 Unauthorized` on Teams Adaptive Card submit | `TEAMS_HMAC_SECRET` contains trailing whitespace/newlines, invalid Base64, or `Authorization: HMAC <base64>` header was stripped by a proxy | Re-export `TEAMS_HMAC_SECRET` cleanly and ensure your ingress proxy forwards the `Authorization` header unmodified. |
| `403 Forbidden` despite valid signature | Clicking user's immutable provider ID is missing from `ZQK_BRIDGE_APPROVER_ALLOWLIST`, or `ZQK_BRIDGE_APPROVER_ALLOWLIST` is empty/unset | Add `<channel>:<actor_id>` (e.g., `slack:U01234567`, `discord:123456789012345678`) to `ZQK_BRIDGE_APPROVER_ALLOWLIST`, restart `zqk feed serve`, and verify via `zqk feed bridge commands -f json`. |
| Duplicate webhook deliveries (Slack 3s retry / Discord retry) | Provider retried the callback after a brief network delay | Expected behavior: `ActionRouter`'s idempotent replay cache returns `200 OK` without duplicating ledger entries when the decision matches; confirm via `GET /v1/bridge/commands/audit`. |
| `409 Conflict` when clicking **Reject** after **Approve** (or vice versa) | Another operator (or earlier click) already finalized the `approval_id` with the opposite decision | Expected fail-closed guard: inspect the authoritative decision in `GET /v1/bridge/commands/audit` or `zqk feed status`. |
| `400 Bad Request` or `404 Not Found` | Button payload does not match `approve:<approval_id>` / `reject:<approval_id>`, or the `approval_id` is unknown/expired | Verify the card/button template emits the exact `<decision>:<approval_id>` value and confirm the target approval is pending. |

---

## 14. Proactive Alert Rules, Quiet Hours & Operator Digests

## 14.1 Proactive Alert Rules & Severity Routing

The vendor-neutral `AlertRouter` (`pkg/agentfeed/bridge/notify`) evaluates operational lifecycle events against declarative `AlertRule` definitions and dispatches outbound notifications through `bridge.EgressRouter` across all connected channels (`sms`, `slack`, `telegram`, `discord`, `teams`, `generic`). Failed deliveries inherit the existing egress retry and dead-letter queue (`egress_dlq.jsonl`) guarantees, with zero provider credentials stored inside rule definitions.

### Supported Event Kinds & Severity Levels

Every alert event carries a typed `EventKind` and minimum-threshold `Severity` (`info` < `warning` < `critical`):

| `EventKind` | Typical `Severity` | Trigger Condition |
|---|---|---|
| `pr_merged` | `info` | A pull request merges into the target integration or release branch. |
| `release_complete` | `info` | A release cut finishes verification and publication. |
| `gate_blocked` | `warning` | A verification gate, policy check, or merge precondition blocks execution. |
| `approval_required` | `warning` | Human-in-the-loop sign-off is required before advancing a gated transition. |
| `daemon_unhealthy` | `critical` | A background daemon, tunnel, or bridge adapter fails health checks. |
| `digest_summary` | `info` | A scheduled or operator-triggered rollup of buffered events is emitted. |
| `*` | *(wildcard)* | Matches any `EventKind` meeting or exceeding the rule's `min_severity`. |

### `AlertRule` Schema Example

Rules specify matching criteria, target channels/recipients, throttle limits, and quiet-hours policies. Store channel tokens exclusively in environment variables; rules reference only non-secret destination identifiers (such as Slack channel IDs or E.164 phone numbers):

```yaml
rules:
  - id: "critical-ops-page"
    enabled: true
    event_kinds: ["daemon_unhealthy", "approval_required"]
    min_severity: "critical"
    channels: ["sms", "slack"]
    recipients:
      sms: "+15550101234"
      slack: "C01234567"
    rate_limit_per_hour: 12
    cooldown: "5m"
    quiet_hours:
      timezone: "America/Los_Angeles"
      start: "22:00"
      end: "07:00"
      bypass_critical: true

  - id: "release-and-pr-updates"
    enabled: true
    event_kinds: ["pr_merged", "release_complete", "gate_blocked"]
    min_severity: "info"
    channels: ["slack", "telegram", "discord", "teams", "generic"]
    recipients:
      slack: "C01234567"
    rate_limit_per_hour: 30
    cooldown: "10m"
    digest_when_suppressed: true
    quiet_hours:
      timezone: "UTC"
      start: "23:00"
      end: "06:00"
      bypass_critical: false
```

## 14.2 Rate Limiting, Deduplication & Quiet Hours

To prevent alert storms during cascading CI or infrastructure incidents, `AlertRouter` enforces three deterministic policy gates before handing a message to `bridge.EgressRouter`:

1. **Per-`(rule, channel)` Sliding-Window Rate Limit (`rate_limit_per_hour`):**
   - Tracks recent dispatch timestamps independently for each `(ruleID, channel)` pair over a rolling 60-minute window.
   - Once the configured hourly ceiling is reached for a channel, additional dispatches on that channel are suppressed (and optionally queued into `DigestBuffer`) without blocking other channels or rules.
   - Setting `rate_limit_per_hour: 0` disables the hourly cap for that rule.

2. **Deduplication Cooldown (`cooldown`):**
   - Computes a composite suppression key of `ruleID + channel + dedupKey` (where `dedupKey` identifies the recurring incident, such as a specific gate or daemon check).
   - Repeated identical events arriving within the `cooldown` duration (e.g. `"5m"`, `"15m"`) are suppressed so noisy flapping checks cannot flood operator channels.
   - Distinct `dedupKey` values under the same rule remain unaffected and dispatch normally.

3. **IANA Timezone Quiet Hours (`quiet_hours`):**
   - Evaluates the event timestamp in the configured IANA timezone (e.g. `"America/Los_Angeles"`, `"Europe/London"`, `"UTC"`), handling daylight saving transitions automatically.
   - Supports both daytime windows (`09:00`–`17:00`) and **overnight wrap-around windows** (`22:00`–`07:00`, where `start > end` spans midnight into the next morning).
   - **`bypass_critical: true`:** Allows `critical` severity alerts (such as `daemon_unhealthy`) to break through quiet hours immediately while holding `info` and `warning` alerts until the window closes or rolling them into a digest.

### Fail-Closed Configuration Validation

All rules are validated fail-closed at load time before `AlertRouter` accepts traffic. Invalid configurations are rejected immediately with explicit errors rather than silently degrading:
- **Invalid Timezone:** Any `quiet_hours.timezone` not recognized by the IANA tzdata database fails validation.
- **Malformed Window Bounds:** `start` or `end` values outside strict `HH:MM` 24-hour format (or missing one bound when the other is set) are rejected.
- **Negative Durations or Limits:** Negative `cooldown` durations or negative `rate_limit_per_hour` values fail closed.
- **Empty Routing Targets:** A rule with empty `channels`, empty `event_kinds`, an unknown `min_severity`, or a missing `id` is rejected before activation.

## 14.3 Operator Digests & CLI Operations

### Digest Aggregation (`DigestBuffer`)

When non-critical alerts are suppressed by `quiet_hours`, throttled by `rate_limit_per_hour`, or explicitly routed for batch delivery, `DigestBuffer` aggregates them in memory (bounded and concurrency-safe) rather than dropping operational signal:
- Events are grouped by `EventKind` and `Severity`, preserving counts, first/last timestamps, and concise summaries while stripping any sensitive tokens via the bridge redaction pipeline.
- Flushing the buffer emits a single `digest_summary` event through `bridge.EgressRouter` once quiet hours end or on a scheduled interval, giving operators a scannable catch-up briefing instead of dozens of overnight pings.

### CLI Operations (`zqk feed bridge`)

Inspect active alert rules and validate end-to-end routing safely from the CLI:

```bash
# List loaded alert rules, channels, rate limits, cooldowns, and quiet-hours windows
zqk feed bridge rules -f table
zqk feed bridge rules -f json

# Dry-run a synthetic notification through AlertRouter (evaluates rules, quiet hours,
# cooldowns, and rate limits without sending outbound network traffic)
zqk feed bridge notify-test \
  --event gate_blocked \
  --severity warning \
  --summary "Verification gate blocked on release branch" \
  --dry-run \
  -f json

# Dispatch a live test alert to matching rules/channels (requires configured egress env vars)
zqk feed bridge notify-test \
  --event daemon_unhealthy \
  --severity critical \
  --summary "Synthetic operator alert probe" \
  --dedup-key "probe-smoke-1" \
  -f json
```

### Verification & Redaction Guarantees
- Both `zqk feed bridge rules` and `zqk feed bridge notify-test` emit `credentials_redacted: true` in JSON output and never print provider tokens, webhook URLs, or signing secrets.
- Use `--dry-run` first after editing alert rules or quiet-hours timezones to verify matched rule IDs, target channels, and suppression decisions before enabling live dispatches.
- If a live dispatch fails at the provider boundary, inspect and recover the message using the standard DLQ workflow (`zqk feed bridge dlq-list` and `zqk feed bridge dlq-replay`).

---

## 15.1 Outbound Delivery Receipts & Idempotent Correlation

Every outbound notification dispatched through `EgressRouter` records a structured, vendor-neutral `DeliveryReceipt` in `.zqk/state/agent_feed/delivery_receipts.jsonl` using atomic `fileutil` append hygiene (`0600` permissions, lock-safe rotation, and fail-closed corruption accounting).

- **Idempotent Correlation Key:** Each receipt is keyed by `(channel, event_id)` (or deterministic correlation hash) so duplicate replays or retry loops are detected before re-delivering an already-acknowledged event to Slack, Discord, Teams, Telegram, Signal, or SMS.
- **Bounded In-Memory Ring & JSONL Persistence:** `DeliveryReceiptStore` bounds in-memory correlation history while persisting append-only receipts on disk, preserving `status` (`delivered`, `failed`, `duplicate_skipped`, `dlq`), `latency_ms`, `attempts`, and `provider_message_id`.
- **Fail-Closed Credential Redaction:** Webhook URLs, bearer tokens, bot secrets, and query parameters are stripped before any receipt is persisted or returned by HTTP/CLI surfaces (`credentials_redacted: true`).

## 15.2 Bridge Telemetry Metrics API (`GET /v1/bridge/metrics`)

`zqk feed serve` exposes an authenticated, localhost-first telemetry endpoint for dashboards and automated SLO monitors:

```bash
curl -sS -H "Authorization: Bearer $ZQK_FEED_HTTP_TOKEN" \
  "http://127.0.0.1:8787/v1/bridge/metrics?receipts_limit=5" | jq .
```

- **Per-Channel Counters:** `BridgeMetrics` tracks bounded, concurrency-safe per-channel totals (`delivered`, `failed`, `dlq`, `duplicate_skipped`) plus latency percentiles (`p50_ms`, `p95_ms`, `max_ms`) with zero unbounded slice growth.
- **Query Parameters:** `receipts_limit` (optional integer `1..200`) attaches the most recent redacted `DeliveryReceipt` entries alongside aggregate channel metrics.
- **Security Posture:** Requires the same bearer token authentication as `/v1/bridge/status` and `/v1/bridge/dlq`, and always returns `credentials_redacted: true`.

## 15.3 Operator CLI (`zqk feed bridge metrics`)

Inspect persisted delivery receipts, per-channel delivery success/failure counts, and latency telemetry directly from the terminal without running an HTTP server:

```bash
# Machine-readable JSON telemetry summary
zqk feed bridge metrics -f json

# Human-readable table with up to 5 recent redacted receipts
zqk feed bridge metrics --receipts-limit 5 -f table

# Inspect a custom receipts JSONL path (for incident forensics or backups)
zqk feed bridge metrics --receipts-file /path/to/delivery_receipts.jsonl -f json
```

Key JSON fields: `status`, `receipts_file`, `receipts_exists`, `receipt_count`, `corrupt_lines`, `credentials_redacted` (`true`), `metrics` (per-channel counts and latency percentiles), and `receipts` (bounded list of recent redacted delivery receipts).

---

## 16. Session Threading & Bidirectional Reply-Context Propagation

ZQK preserves conversation continuity across remote operator surfaces through a vendor-neutral `ThreadStore` contract in `pkg/agentfeed/bridge`. Rather than coupling core feed orchestration to provider-specific reply headers, every bridge adapter translates between its native thread identifier and a canonical `feed_thread_id` stored in the Agent Feed ledger (`agent_chat_channel.jsonl`).

#### `BoundedThreadStore` Capacity & TTL Tuning
The default in-memory implementation, `BoundedThreadStore`, is concurrency-safe (`sync.RWMutex`) and bounds resource consumption under sustained omnichannel traffic:

- **Bounded LRU Capacity (default `4096`):** Active thread mappings are tracked in an LRU cache. When the table reaches capacity, the least-recently-used mapping is evicted automatically so memory usage remains strictly bounded.
- **Configurable TTL (default `24h`):** Each binding carries an expiration timestamp. Deployments with shorter incident-response windows or longer asynchronous reviews can tune the TTL via `BoundedThreadStore` configuration; expired entries are never reused.

#### Canonical `feed_thread_id` Correlation Flow
1. **Ingress Binding:** When an inbound webhook or message arrives, the channel adapter extracts its native thread identifier and resolves (or mints) a canonical `feed_thread_id` in `ThreadStore`.
2. **Ledger Continuity:** The canonical `feed_thread_id` is attached to the normalized feed event so agents and operators operate on a single thread identity regardless of channel.
3. **Egress Propagation:** When an agent replies to a `feed_thread_id`, the outbound egress router resolves the originating channel's native reply handle from `ThreadStore` and injects it into the provider request.

#### Strict Cross-Channel Isolation
Every binding in `ThreadStore` is keyed strictly by `(channel, external_thread_id)` and scoped to its owning channel on reverse lookup. **Channel A can never look up, mutate, or hijack a thread belonging to Channel B** (for example, a Slack event cannot resolve or overwrite an active Discord or SMS thread even if it supplies a colliding identifier). Cross-channel lookups fail closed.

---

## 16.1 Channel Reply-Context Matrix

Each bidirectional bridge adapter maps its provider's native reply-context mechanism to and from `feed_thread_id`:

| Channel | Native Thread Identifier | Ingress Extraction | Egress Reply Propagation |
|---|---|---|---|
| **`slack`** | `thread_ts` | Extracts `event.thread_ts` (falling back to root message `event.ts`) | Sets `thread_ts` on Slack Web API `chat.postMessage` payloads to keep replies inside the thread |
| **`discord`** | `message_reference` | Extracts `message_reference.message_id` (or Discord thread `channel_id`) | Propagates `message_reference` on Bot API replies (or `?thread_id=` query parameter in Webhook mode) |
| **`teams`** | `replyToId` | Extracts `replyToId` (falling back to `conversation.id` / root activity `id`) | Attaches `replyToId` / conversation thread context to outbound Adaptive Card replies |
| **`sms`** | `[#t:<short>]` correlation token | Parses the `[#t:<short>]` token from inbound SMS text to resolve the active thread | Prefixes outbound SMS replies with `[#t:<short>]` so mobile operators can reply in context |
| **`webchat`** | `thread_id` | Reads `thread_id` from `POST /v1/feed/steer` JSON payloads | Emits `thread_id` on SSE `/v1/feed/stream` events so `/chat` groups replies by thread |

When an inbound message arrives without an existing thread reference, the bridge starts a new canonical `feed_thread_id` and records the provider's root identifier so subsequent outbound replies thread cleanly back to the originating message.

---

## 16.2 SMS Correlation Tokens & Fail-Closed Security

#### Human-Friendly SMS Correlation Tokens (`[#t:<short>]`)
Standard SMS gateways do not carry native protocol-level thread headers. To preserve multi-thread operator workflows over SMS without sacrificing usability, ZQK prefixes outbound SMS replies with a compact, opaque correlation token formatted as `[#t:<short>]` (for example, `[#t:a7f3c9]`):

- **Operator Reply Flow:** Mobile operators reply by including the token anywhere in their response (for example, `[#t:a7f3c9] approve` or `[#t:a7f3c9] steer run bridge tests first`). The SMS adapter extracts `[#t:<short>]`, looks up the bound `feed_thread_id` in `ThreadStore`, and strips or normalizes the directive for the feed ledger.
- **Zero-Secret-Leakage Design:** The `<short>` suffix is a random, opaque correlation handle that exists solely as a lookup key inside `ThreadStore`. It never encodes bearer tokens, signing secrets, phone numbers, internal filesystem paths, or raw credentials.

#### Fail-Closed Thread Safety Invariants
All `ThreadStore` lookups, bindings, and egress reply resolutions enforce strict fail-closed validation before mutating state or dispatching outbound HTTP requests:

| Security Boundary | Fail-Closed Behavior |
|---|---|
| **Expired Threads** | Entries older than the configured TTL (default `24h`) are rejected on lookup and evicted rather than silently reviving stale sessions. |
| **Cross-Channel Mismatch** | Attempting to resolve or propagate a `feed_thread_id` or external thread ID from a different channel is rejected fail-closed, preventing cross-channel thread hijacking. |
| **Control & NUL Characters** | Any thread identifier or correlation token containing ASCII control bytes (`0x00`–`0x1F`, `0x7F`, including NUL `\x00`, CR `\r`, and LF `\n`) is rejected fail-closed to block header and log injection. |
| **Oversized Identifiers (`>256` bytes)** | Any external thread identifier or `feed_thread_id` exceeding `256` bytes is rejected fail-closed before reaching `ThreadStore` or provider egress payloads, preventing memory abuse and payload smuggling. |
