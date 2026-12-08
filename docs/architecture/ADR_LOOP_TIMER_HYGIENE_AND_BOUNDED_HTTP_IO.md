# ADR: Loop Timer Hygiene and Bounded HTTP I/O Invariants

## Status

Accepted

## Context

Long-running daemons, retry loops, HTTP clients, and embedded web servers in the Knowledge Kernel operate continuously across autonomous execution cycles. Two recurring resource-exhaustion anti-patterns emerged during runtime audits:

1. **Loop `time.After` allocations:** Calling `time.After(d)` inside `for` + `select` polling or retry loops allocates a new runtime timer on every iteration. When `ctx.Done()` fires early, the unreferenced timer remains live in the Go runtime heap until `d` elapses.
2. **Unbounded HTTP I/O:** Reading HTTP responses with raw `io.ReadAll(resp.Body)` or decoding inbound JSON requests without `http.MaxBytesReader` and `ReadHeaderTimeout` allows slow-loris connections or oversized payloads to exhaust daemon memory or file descriptors.

## Decision

All production packages under `pkg/` and `cmd/` MUST enforce the following invariants:

1. **Stopped timers in loops:** Polling, backoff, and retry loops MUST use `timer := time.NewTimer(d)` and call `timer.Stop()` on any early-exit branch (`ctx.Done()`, shutdown channel, or error return) instead of `time.After(d)`.
2. **Bounded outbound HTTP reads:** Every outbound HTTP response read or connection-reuse drain MUST wrap `resp.Body` in `io.LimitReader` with an explicit named byte-cap constant (for example, 64 KiB for error/webhook drains or a domain-specific payload ceiling with an overflow error check).
3. **Hardened inbound HTTP servers:** Every `http.Server` MUST declare an explicit `ReadHeaderTimeout` (and `IdleTimeout` where applicable), and every JSON mutation handler MUST wrap `r.Body` in `http.MaxBytesReader` returning HTTP `413 Request Entity Too Large` when exceeded.
4. **Constant-time secret comparison:** API key and webhook digest comparisons MUST use `crypto/subtle.ConstantTimeCompare` rather than `==` or `!=`.

## Consequences

- Daemon RSS stays flat under rapid context cancellation and retry churn.
- Embedded HTTP surfaces (Studio UI, documentation server, inbox handlers) resist slow-header and oversized-body exhaustion by default.
- New handlers and retry helpers are straightforward to verify via deterministic unit tests under `go test -race`.
