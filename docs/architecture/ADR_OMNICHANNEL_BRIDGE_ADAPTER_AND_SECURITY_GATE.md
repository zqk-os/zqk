# ADR: Omnichannel Bridge Adapter & Security Gate Architecture

- **Status:** Accepted
- **Date:** 2026-12-14
- **Scope:** `pkg/agentfeed/bridge`, `pkg/agentfeed/httpapi`, `cmd/zqk/feed`
- **Operator Runbook:** [`docs/guides/REMOTE_COMMS_BRIDGES.md`](../guides/REMOTE_COMMS_BRIDGES.md)

---

## 1. Context & Problem Statement

Operators and Technical Program Managers (TPMs) need seamless human-in-the-loop steering and multi-agent status collaboration across mobile and team messaging surfaces—including SMS, embedded Web Chat, Slack, Telegram, Discord, and Microsoft Teams—without requiring an active IDE session.

Naively integrating external messaging platforms into the ZQK Knowledge Kernel introduces three architectural risks:

1. **Vendor SDK Coupling & Bloat:** Importing heavyweight third-party SDKs for Slack, Twilio, Telegram, Discord, and Microsoft Teams inflates binary size, expands the supply-chain attack surface, and leaks provider-specific models into `pkg/agentfeed`.
2. **Direct Internet Exposure:** Binding a local Knowledge Kernel node directly to public interfaces exposes steering endpoints and operational telemetry to unauthenticated probing, CSRF, and denial-of-service attacks.
3. **Inconsistent Security & Delivery Semantics:** Ad-hoc webhook handlers risk inconsistent signature checks, replay attacks, wildcard sender bypasses, unbounded HTTP response reads, secret leakage in error logs, and silent message drops during upstream outages.

ZQK requires a vendor-neutral bridge architecture that normalizes external messaging onto the append-only `agent_feed` ledger while enforcing uniform cryptographic verification, private-first networking, and durable outbound delivery.

---

## 2. Architecture Overview

External surfaces communicate with a loopback-bound `zqk feed serve` listener (`127.0.0.1:8787`) fronted by private-first tunnels (Tailscale Serve or path-scoped Cloudflare Tunnel). Inbound messages pass through cryptographic verification, sender allowlisting, and payload normalization before appending to `agent_chat_channel.jsonl`. Outbound events dispatch through `EgressRouter` with bounded retries and an atomic dead-letter queue (DLQ).

```mermaid
flowchart LR
    subgraph Surfaces["External Messaging Surfaces"]
        WebChat["Embedded Web Chat (/chat)"]
        SMS["SMS (Twilio / Generic)"]
        Slack["Slack (Events / Slash / Web API)"]
        Telegram["Telegram (Bot API)"]
        Discord["Discord (Interactions / Webhook)"]
        Teams["Microsoft Teams (Webhook / Cards)"]
    end

    subgraph Ingress["Private-First Network Edge"]
        Tailscale["Tailscale Serve (Tailnet HTTPS)"]
        Cloudflare["Cloudflare Tunnel (Path-Scoped)"]
    end

    subgraph Node["Local ZQK Node (127.0.0.1:8787)"]
        HTTPAPI["pkg/agentfeed/httpapi\n(/chat, /v1/feed/stream, /v1/bridge/*)"]
        Gate["SecurityGate\n(SignatureVerifier + ReplayWindow + SenderAllowlist)"]
        Adapters["Ingress Adapter Registry\n(Adapter -> IngressMessage -> ToSteerInput)"]
        Ledger["agent_feed Ledger\n(agent_chat_channel.jsonl)"]
        Router["EgressRouter\n(goroutinelabels + Retry/Backoff)"]
        DLQ["Atomic JSONL DLQ\n(fileutil + RedactString)"]
    end

    WebChat <-->|"HTTPS + Bearer / SSE"| Tailscale
    SMS --> Cloudflare
    Slack --> Cloudflare
    Telegram --> Cloudflare
    Discord --> Cloudflare
    Teams --> Cloudflare

    Tailscale --> HTTPAPI
    Cloudflare --> HTTPAPI
    HTTPAPI --> Gate
    Gate -->|"IdentityBinding"| Adapters
    Adapters -->|"AppendEvent"| Ledger
    Ledger -->|"EgressMessage"| Router
    Router -->|"Exhausted Budget"| DLQ
    Router -->|"Outbound HTTPS"| Surfaces
```

---

## 3. Decision: Vendor-Neutral Common Core

All provider-agnostic contracts and reliability primitives live in `pkg/agentfeed/bridge`, keeping `pkg/agentfeed` and the Knowledge Kernel completely decoupled from external messaging protocols.

### 3.1 Ingress Normalization (`ingress.go`, `registry.go`)

- Every inbound surface implements `Adapter` (`Channel() Channel`, `Parse(payload []byte) (IngressMessage, error)`), registered in a thread-safe registry (`MustRegister`, `Lookup`, `RegisteredChannels`).
- `Parse` enforces a hard `1 MiB` (`maxBridgePayloadBytes`) payload cap before dispatching to the channel adapter.
- `ToSteerInput` maps `IngressMessage` directly onto `agentfeed.AppendEventInput` with `EventType: steering`, channel-scoped sender attribution (`messaging_bridge_<channel>`), and external correlation (`InReplyTo: "ext:<channel>:<external_id>"`).

### 3.2 Fail-Closed Security Gate (`security.go`)

- `SecurityGate` composes pluggable `SignatureVerifier` implementations with an explicit, wildcard-free `SenderAllowlist`.
- `Authorize(WebhookVerifyInput)` executes in strict fail-closed order:
  1. Resolve the channel's `SignatureVerifier` (fails closed with `ErrVerifierNotConfigured` if absent).
  2. Validate cryptographic signature and freshness via `ReplayWindowValidator` (default `5m` skew bound on Unix-second timestamps).
  3. Resolve `(channel, normalized_sender_id)` against `SenderAllowlist` to obtain a validated `IdentityBinding` (`AccountID` with mandatory `ACC-` prefix, optional `PersonaRef` and `AgentID`). Wildcards (`*`) are explicitly prohibited.

### 3.3 Outbound Egress Router & Atomic DLQ (`egress.go`, `egress_router.go`, `dlq_ops.go`)

- Outbound adapters implement `EgressAdapter` (`Channel() Channel`, `Send(ctx context.Context, msg EgressMessage) error`) and register in `EgressRegistry` (failing closed on nil, empty, duplicate, or unknown channels).
- `EgressRouter` provides `Dispatch`, `FanOut`, and `DispatchBatch` with:
  - **Bounded Concurrency:** Concurrent fan-out and batch workers execute via `goroutinelabels.NewGoroutine` (`egress_fanout`, `egress_batch`) joined with `sync.WaitGroup`, with deep-cloned `EgressMessage` metadata to prevent map races.
  - **Context-Driven Exponential Backoff:** Retries default to `3` attempts (`50ms` initial backoff, `2s` cap) using `sleepWithContext` so context cancellation aborts immediately without dead-lettering.
  - **Atomic JSONL DLQ & Day-2 Operations:** Deliveries exhausting retry budget persist via `fileutil.WriteDurableSecureFile` to `.zqk/state/agent_feed/egress_dlq.jsonl`. Operators inspect and recover queues via `zqk feed bridge status`, `zqk feed bridge dlq-list`, and `zqk feed bridge dlq-replay` (`--dry-run` preview + atomic rewrite via `WriteDLQAtomic`).

---

## 4. Decision: Thin, Zero-SDK Vendor Adapters

Each messaging provider is implemented as a minimal, pure-Go stdlib adapter (`net/http`, `crypto/*`, `encoding/json`) with zero external vendor SDK dependencies.

| Channel | Ingress Verification & Parsing | Outbound Egress Surface |
|---|---|---|
| **Twilio & Generic SMS** (`sms.go`, `security.go`) | `TwilioSignatureVerifier` (`X-Twilio-Signature` Base64 `HMAC-SHA1` over full URL + sorted form params); `GenericHMACVerifier` (`X-ZQK-Signature: sha256=` `HMAC-SHA256` over `<ts>.<body>`). `SMSAdapter` normalizes E.164 numbers and parses shortcuts (`go`, `status`, `approve <code>`, `steer <seat> <msg>`). | `TwilioSMSSender` (REST Messages API, Basic Auth) and `GenericSMSSender` (JSON POST, optional Bearer auth); rune-safe `1600`-character truncation (`MaxSMSBodyLength`). |
| **Slack** (`registry.go`, `security.go`, `chatops_egress.go`) | `SlackSignatureVerifier` (`X-Slack-Signature: v0=` `HMAC-SHA256` over `v0:<ts>:<body>` with `5m` replay guard). `SlackAdapter` normalizes Events API and slash-command payloads. | `SlackEgressSender` supports Incoming Webhooks or Web API `chat.postMessage` with `thread_ts` threading and fail-closed `{"ok": true}` envelope verification. |
| **Telegram** (`adapters_extra.go`, `chatops_egress.go`) | Webhook secret validation via `X-Telegram-Bot-Api-Secret-Token`. `TelegramAdapter` parses Bot API `Update` and direct message payloads (`chat.id`, `message_id`, `from`). | `TelegramEgressSender` posts to `/bot<token>/sendMessage` with optional `reply_to_message_id`, fail-closed `{"ok": true}` checks, and bot-token redaction on transport errors. |
| **Discord** (Adapter Pattern) | `Ed25519` signature verification (`crypto/ed25519`) over `X-Signature-Timestamp` + raw body with `X-Signature-Ed25519` header; Interactions / Webhook JSON normalized to `IngressMessage`. | Standard `net/http` JSON POST to Discord Webhook / Bot REST endpoints implementing `EgressAdapter` with bounded timeouts and rate-limit awareness. |
| **Microsoft Teams** (`adapters_extra.go` + Card Pattern) | `Authorization: HMAC <base64>` verification for Outgoing Webhooks (HMAC-SHA256 over raw body). `TeamsAdapter` parses Bot Framework / webhook JSON (`from`, `conversation.id`, `channelData`). | Outbound webhook / connector POST delivering Adaptive Card v1.4 JSON payloads via `EgressAdapter`, preserving thread context without Bot Framework SDK bloat. |
| **Embedded Web Chat** (`httpapi/webchat.go`, `stream.go`) | Private-first embedded UI served at `GET /chat` with `Authorization: Bearer` authentication; operator directives submit to `POST /v1/feed/steer`. | Authenticated Server-Sent Events (`GET /v1/feed/stream`) tailing `events.jsonl` with `Last-Event-ID` / `since` resume, `15s` keepalives, and cleared per-request write deadlines. |

Additional lightweight adapters (`SignalAdapter`, `GenericAdapter`) follow the exact same `Adapter` contract in `pkg/agentfeed/bridge`.

---

## 5. Concurrency, Security & Hygiene Invariants

All bridge and HTTP API components enforce strict operational and security invariants verified by race-enabled unit tests and `zqk-vet`:

1. **Tracked Concurrency (`goroutinelabels`):** Every background listener and concurrent egress worker (`feed_httpapi_serve`, `egress_fanout`, `egress_batch`) MUST launch through `goroutinelabels.NewGoroutine` with structured wait-group or context teardown—no untracked raw `go` statements.
2. **Bounded I/O & Body Hygiene:**
   - Every outbound HTTP call (`executeSMSRequest`, `postJSONWithAuth`) enforces bounded client timeouts (`10s` default), caps response reads with `io.LimitReader` (`4 KiB` SMS error snippet, `64 KiB` ChatOps response), drains remaining bytes, and closes bodies via `defer resp.Body.Close()` / `drainAndCloseBody`.
   - Inbound webhook bodies are capped at `1 MiB` (`httpapi/bridge.go`, `registry.go`); DLQ reads are capped at `16 MiB` (`dlq_ops.go`) and fail closed on malformed JSONL lines or NUL bytes in paths.
3. **Fail-Closed Auth & Constant-Time Cryptography:**
   - All MAC and Bearer token comparisons use `crypto/subtle.ConstantTimeCompare` (`ConstantTimeEqualMAC` fails closed on empty slices).
   - Missing secrets, missing timestamps, expired replay windows, unknown channels, or non-allowlisted senders immediately abort before touching `agent_chat_channel.jsonl`.
4. **Multi-Layer Zero Secret Leakage:**
   - Secrets are injected strictly via environment variables at runtime (never committed to Git or `.zqk/process/`).
   - `RedactString` and `RedactDeadLetterEntry` scrub URL userinfo, webhook secret path segments (`/webhooks/...`, `/services/...`, `/bot.../...`), sensitive query parameters, `Authorization` / `Bearer` / `Basic` headers, inline secret assignments, and sensitive metadata keys with `[REDACTED]`.
   - Transport errors (such as `url.Error` containing Telegram bot tokens) are scrubbed via `redactSecretError` before surfacing to callers, logs, DLQ files, CLI outputs (`credentials_redacted: true`), or HTTP telemetry surfaces (`/v1/bridge/status`, `/v1/bridge/dlq`).
5. **Private-First Network Posture (`httpapi/server.go`, `webchat.go`):**
   - `zqk feed serve` defaults to `127.0.0.1:8787` and auto-generates a 256-bit Bearer token if `--token` is omitted. Binding to any non-loopback address without **both** TLS (`--tls-cert`/`--tls-key`) and `--token` is rejected fail-closed.
   - `validateCSRFAndHeaders` rejects non-loopback `Origin` and `Host` headers and requires `Content-Type: application/json` on authenticated `POST` requests.
   - `/chat` sets strict browser hardening headers: `Content-Security-Policy`, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Cache-Control: no-store`, and `Referrer-Policy: no-referrer`.

---

## 6. Consequences & Trade-offs

### Positive Consequences

- **Zero External Vendor SDK Bloat:** Pure Go standard library HTTP and cryptographic primitives keep `zqk` builds fast, auditable, and immune to breaking third-party SDK dependency churn.
- **Uniform Fail-Closed Security Posture:** Every external channel inherits identical replay protection, constant-time signature validation, wildcard-free sender allowlisting, bounded payload caps, and multi-layer secret redaction.
- **Trivial Provider Onboarding:** Adding a new messaging platform requires only implementing three small interfaces (`Adapter`, `SignatureVerifier`, `EgressAdapter`) without modifying `pkg/agentfeed` or the Knowledge Kernel.
- **Resilient Day-2 Operations:** Atomic JSONL dead-lettering, dry-run replay previews, and `zqk feed doctor` health integration make transient provider outages recoverable without data loss.

### Trade-offs & Mitigations

- **Manual Wire-Format Maintenance:** Because provider SDKs are excluded, upstream webhook schema changes (e.g., new Slack Events fields or Adaptive Card schema updates) must be updated directly in thin adapter structs. *Mitigation:* Focused table-driven unit tests per adapter (`sms_test.go`, `security_test.go`, `chatops_egress_test.go`, `ingress_test.go`) lock wire contracts.
- **Scoped Feature Surface:** Rich proprietary platform widgets (interactive dialogs, stateful bot sessions) are intentionally omitted in favor of deterministic text/card steering and status replies. *Mitigation:* Operators needing richer local telemetry use the embedded `/chat` SSE surface over Tailscale.
