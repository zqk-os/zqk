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
