# ADR: Omnichannel Remote Communications & Unified Agent Feed Gateway

- **Status:** Accepted
- **Date:** 2026-12-14
- **Initiative:** v0.15.0 Omnichannel Remote Communications & Bidirectional Feed Gateway
- **Target Packages:** `pkg/agentfeed`, `pkg/agentfeed/bridge`, `pkg/agentfeed/httpapi`, `cmd/zqk/feed`

---

## 1. Context

Autonomous ZQK agent swarms operate locally via the Knowledge Kernel CAS and the append-only `agent_feed` (`AGF-*`) JSONL ledger. Historically, human operators interacted with the swarm primarily through an IDE chat surface or local CLI (`zqk feed steer`, `zqk feed ack`).

To enable remote human-in-the-loop steering, asynchronous mobile/chat oversight (Slack, Microsoft Teams, Telegram, Signal), and a zero-dependency browser console (`/chat`), ZQK requires an omnichannel remote communications gateway. Without a unified architecture, each external transport risks fragmenting conversation history, bypassing peer-ack correlation, or introducing unauthenticated HTTP ingress surfaces.

The Strategic Council architecture decision for the v0.15.0 Bidirectional Feed Gateway mandates that **all** remote communication surfaces terminate on the single canonical `agent_feed` (`AGF-*`) bus under strict fail-closed security boundaries.

---

## 2. Decision

### 2.1 Unified `agent_feed` (`AGF-*`) Bus

Every inbound and outbound message across all surfaces—IDE chat, CLI, embedded Web UI (`/chat`), and external messaging providers—flows through the canonical `agent_feed` JSONL ledger (`AGF-*`):

- **Single Source of Truth:** No sidecar databases or provider-specific message silos. Every event carries a deterministic `event_id` (`AFE-<nano>-<hex>`), `feed_id` (`AGF-*`), `sender` (e.g., `http_api`, `messaging_bridge_slack`), `event_type` (`steering`, `mesh_status`, `peer_ack`, `kernel_ack`, `delivery_receipt`), and `timestamp`.
- **Correlation Spine:** External provider message identifiers are mapped into `in_reply_to` (`ext:<channel>:<external_id>`) so `kernel_ack`, `peer_ack`, and outbound replies correlate cleanly back to the originating remote thread.

### 2.2 Bidirectional Transport Contracts (`IngressAdapter` & `EgressAdapter`) — Common Core & Thin Specialized Adapters

Remote transports follow ZQK's **Existing Adapter Pattern**: a single common core implementation owns all shared concerns—payload normalization, auth/CSRF/rate/size guards, `agent_feed` append, peer-wake dispatch, and SSE framing—while vendor-specific protocol nuance is isolated strictly inside thin specialized adapters:

1. **`IngressAdapter` (`pkg/agentfeed/bridge.Adapter`):**
   - Registered per channel (`slack`, `teams`, `telegram`, `signal`, `generic`) in `pkg/agentfeed/bridge`.
   - Thin, stateless adapters parse provider-specific webhook JSON payloads into a normalized `bridge.IngressMessage` (`Channel`, `ExternalID`, `Text`, `FromUser`, `ThreadID`, `AgentID`, `ToAgentID`)—zero direct file I/O, zero auth logic, zero `agent_feed` coupling.
   - The common core (`httpapi.handleBridgeIngress` + `bridge.ToSteerInput` + `agentfeed.AppendEvent`) enforces uniform size/auth/identity guards, maps normalized messages onto the durable `agent_feed` write path, and triggers self-ACK and the peer-wake membrane identically to `zqk feed steer`.
2. **`EgressAdapter` (Outbound Router):**
   - A single shared outbound router tails `agent_feed`, performs correlation/deduplication, and records idempotent `delivery_receipt` rows keyed by `in_reply_to`.
   - Thin provider-specific `EgressAdapter` implementations handle only vendor-specific payload formatting and HTTP delivery.

### 2.3 HTTP Gateway Surface (`pkg/agentfeed/httpapi` / `zqk feed serve`)

`zqk feed serve` exposes the unified HTTP gateway, preserving all existing node-local routes (`/v1/health`, `/v1/openapi.json`, `/v1/feed/steer`, `/v1/feed/ack`, `/v1/feed/pending`, `/v1/feed/wake`) and adding:

1. **`GET /v1/feed/stream` (Server-Sent Events Live Tail):**
   - Streams live `agent_feed` events as `text/event-stream` (`Cache-Control: no-cache`, `Connection: keep-alive`, `X-Accel-Buffering: no`) with periodic SSE keepalive comments (`: keepalive`).
   - Supports bounded backlog replay via `?since=<event_id>` (or standard `Last-Event-ID` header) and `?limit=<N>` (default `50` without a cursor and `500` with one, capped at `500`; `limit=0` tails live only).
   - Every frame carries an SSE `id:`; rows without an `event_id` (e.g. `kernel_change`) get a synthetic `FLN-<offset>-<hash>` id. A cursor that is unknown or older than the replay window yields an `event: gap` frame (`reason`, `requested_id`, `oldest_servable_id`, `skipped`, `replay_limit`) before replay instead of silent loss.
   - Clears the per-request write deadline via `http.ResponseController` while retaining `http.Server.WriteTimeout` for non-streaming endpoints, and terminates cleanly on client disconnect (`r.Context().Done()`).
2. **`POST /v1/bridge/{channel}` (Webhook Ingress):**
   - Routes webhook payloads through `pkg/agentfeed/bridge.Parse(channel, body)` and appends a typed `steering` event onto `agent_feed` via `bridge.ToSteerInput` + `agentfeed.AppendEvent`, triggering the peer-wake membrane and returning a structured JSON receipt (`event_id`, `feed_id`, `sender`, `channel`, `external_id`, `peer_wake`).
   - Enforces a strict `1 MiB` payload cap (`413 Request Entity Too Large`), `400 Bad Request` on unknown channels, malformed JSON, empty text, or reserved caller IDs, and `401 Unauthorized` on missing/invalid Bearer credentials.
3. **`/chat` (Embedded Web Chat UI):**
   - Served by the same HTTP gateway, consuming `GET /v1/feed/stream` for real-time updates and `POST /v1/feed/steer` for operator input under the same authentication boundary.

---

## 3. Fail-Closed Security Boundaries

All remote surfaces MUST enforce fail-closed invariants:

1. **TLS + Bearer Token Mandatory on Non-Loopback (`F-SEC-005` / `CRIT-CEF-R2-SEC-FEED-AUTH`):**
   - `httpapi.New` refuses to bind to any non-loopback address unless **both** TLS (`TLSCertFile` + `TLSKeyFile`) and `Token` authentication are configured.
   - Bearer tokens are verified in constant time (`crypto/subtle.ConstantTimeCompare`).
2. **CSRF, Host & Content-Type Guards (`Issue #1965`):**
   - Cross-origin `Origin` headers (non-loopback) and DNS-rebinding `Host` headers are rejected with `403 Forbidden`.
   - `POST` endpoints require `application/json` (`415 Unsupported Media Type` otherwise) while still returning `401 Unauthorized` to unauthenticated callers.
   - Path traversal sequences, flag-like prefixes, and reserved caller identities (`kernel`, `operator`) are rejected with `400 Bad Request`.
3. **Strict Payload Bounding:**
   - Webhook bodies exceeding `1 MiB` are rejected fail-closed with `413 Request Entity Too Large` without unbounded memory allocation.
4. **Provider HMAC Signature Verification & Replay Window:**
   - External internet-facing webhook ingress MUST verify provider-specific HMAC signatures (e.g., Slack `X-Slack-Signature` / `X-Slack-Request-Timestamp`, Telegram secret token, Teams JWT) over the raw request body using constant-time comparison.
   - Requests outside the bounded replay window (default `±5 minutes`) or with replayed delivery nonces/`external_id` values MUST be rejected fail-closed.
5. **Sender-to-`ACC-*` Allowlist:**
   - External sender identities (`from_user`) MUST resolve against an explicit operator-configured allowlist mapping provider identities to authorized Knowledge Kernel accounts (`ACC-*`). Unmapped or revoked external senders are denied fail-closed before appending to `agent_feed`.
6. **Zero Secrets in Repository:**
   - Bearer tokens, TLS private keys, and provider webhook signing secrets MUST NEVER be committed to git or stored in `.zqk/process/`. They are injected strictly via environment variables or an external secret manager.

---

## 4. Architecture Diagram

```mermaid
flowchart LR
    subgraph External["Remote Operator Surfaces"]
        S["Slack / Teams / Telegram / Signal"]
        W["Embedded Web Chat UI (/chat)"]
    end

    subgraph Gateway["HTTP Gateway (zqk feed serve / pkg/agentfeed/httpapi)"]
        AUTH["Fail-Closed Auth Guard (TLS + Bearer + CSRF + HMAC + ACC-* Allowlist)"]
        BR["POST /v1/bridge/{channel} (1 MiB Cap -> bridge.Parse)"]
        ST["POST /v1/feed/steer"]
        SSE["GET /v1/feed/stream (SSE Live Tail + ?since & ?limit)"]
    end

    subgraph Kernel["Unified Knowledge Kernel Bus"]
        FEED["agent_feed (AGF-* Append-Only JSONL)"]
        WAKE["Peer Wake Membrane & MCP ActionRequired"]
    end

    subgraph Agents["Swarm & Egress"]
        SWARM["Swarm Agents (Seats / CLI / MCP)"]
        EGRESS["EgressAdapter Router (Outbound Replies + delivery_receipt)"]
    end

    S -->|"Signed Webhook POST"| AUTH
    W -->|"Bearer Steer / SSE"| AUTH
    AUTH --> BR
    AUTH --> ST
    AUTH --> SSE
    BR -->|"bridge.ToSteerInput -> AppendEvent"| FEED
    ST -->|"AppendEvent"| FEED
    FEED --> WAKE
    WAKE --> SWARM
    SWARM -->|"peer_ack / mesh_status"| FEED
    FEED -->|"Bounded Tail"| SSE
    SSE -->|"text/event-stream"| W
    FEED -->|"Outbound Cursor"| EGRESS
    EGRESS -->|"Formatted Reply"| S
```

---

## 5. Consequences & Operational Invariants

- **Positive:**
  - Unifies local IDE/CLI steering, browser chat, and enterprise messaging onto a single auditable `AGF-*` ledger with uniform peer-ack correlation.
  - Preserves zero external runtime dependencies in `pkg/agentfeed/httpapi` and `pkg/agentfeed/bridge`.
  - Guarantees `POL-CODE-006` file-I/O hygiene (`pkg/utils/fileutil`) and race-free concurrent tailing.
- **Architectural & Operational Invariants:**
  - **Single Common Core + Thin Specialized Adapters:** Shared normalization, auth/rate/size guards, `agent_feed` append, and SSE framing MUST remain centralized in the common core (`pkg/agentfeed/httpapi` and `pkg/agentfeed/bridge`). Vendor-specific payload parsing and delivery MUST be isolated strictly inside thin `bridge.Adapter` / `EgressAdapter` implementations; never duplicate gateway/security logic per provider.
  - **Concurrency & Code Hygiene:** Every goroutine MUST be launched via `pkg/goroutinelabels` with context-driven shutdown and bounded buffers/clean drain (`go test -race` clean). All file I/O MUST use `pkg/utils/fileutil` (`POL-CODE-006`, zero raw `os.*` file calls), all errors MUST use `pkg/errfmt`, all timeouts/limits/buffer sizes MUST be named constants (no magic literals), and `zqk-vet ./...` MUST pass with 0 errors.
  - **OpenAPI Parity:** `/v1/openapi.json` MUST remain synchronized with all active gateway routes (`/v1/feed/stream`, `/v1/bridge/{channel}`, and legacy endpoints).
  - **Verification Gate:** Any new messaging channel MUST register an `IngressAdapter` in `pkg/agentfeed/bridge` with unit + adversarial tests before exposure on `/v1/bridge/{channel}`. Regression and adversarial tests (401/400/413/415/cancel) MUST pass under `go test -race ./pkg/agentfeed/...`.
