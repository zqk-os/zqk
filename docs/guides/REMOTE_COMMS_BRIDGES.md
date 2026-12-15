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
