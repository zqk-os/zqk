# Architecture: ZPARQL Portable Result Envelopes, Backpressure, and EOS Integrity

- **Status:** Accepted architecture guide
- **Date:** 2026-12-18
- **Normative spec:** [`SPEC-ZPARQL-RESULT-STREAMING.md`](../specs/SPEC-ZPARQL-RESULT-STREAMING.md)
- **Surfaces:** `pkg/traversal` (producer), `cmd/zqk/query` (CLI projection), MCP `query_zparql` (when streaming lands)

## Context

Large graph queries historically materialize entire result sets as monolithic JSON arrays. That pattern spikes memory with result cardinality $N$, blocks slow consumers (head-of-line), and cannot distinguish a clean end-of-stream from a truncated disconnect.

The kernel therefore adopts **portable result envelopes**: a three-frame stream (header → chunk* → trailer) with bounded-buffer backpressure and fail-closed end-of-stream (EOS) verification. This guide is the operator-facing architectural companion to the normative protocol in `SPEC-ZPARQL-RESULT-STREAMING`.

## Decision

### 1. Envelope frame topology

| Frame | Role | Required fields |
| :--- | :--- | :--- |
| `header` | Schema preamble | `frame_type`, `query_hash`, `columns`, `types` |
| `chunk` | Fixed-size record batch | `frame_type`, `sequence`, `records` |
| `trailer` | Integrity close | `frame_type`, `total_records`, `checksum`, `end_token` |

`end_token` MUST be exactly `EOS_FINALIZED` for a valid close. Sequence numbers on chunks are contiguous starting at 1 with no gaps.

### 2. Package boundaries

| Layer | Responsibility |
| :--- | :--- |
| `pkg/traversal` | Produce frames; enforce bounded channel capacity $C_{\text{cap}}$; pause traversal when the buffer is full |
| `cmd/zqk/query` | Project envelopes to stdout / `-o` under existing path-containment rules |
| MCP `query_zparql` | Optional transport adapter; must not redefine frame semantics |
| Consumers (CLI scripts, agents) | Verify trailer, counts, and checksum; reject truncated streams |

Core packages remain vendor-neutral. Host-specific formatting belongs in thin CLI/MCP adapters only.

### 3. Backpressure invariant

Memory for an active stream is bounded by $O(C_{\text{cap}} \times B) = O(1)$ where $B$ is chunk batch size (spec default 50–100). When the consumer lags, the bounded buffer fills and producer sends block, suspending CAS lookups and graph expansion until capacity frees. Unbounded fan-out buffers are forbidden.

### 4. Fail-closed EOS integrity

A stream is valid **if and only if**:

1. Chunk sequences $1 \dots M$ arrive without gaps.
2. A `trailer` arrives with `end_token == "EOS_FINALIZED"`.
3. Received record count equals `trailer.total_records`.
4. SHA-256 over received record IDs matches `trailer.checksum`.

Otherwise consumers MUST fail closed:

| Condition | Error code |
| :--- | :--- |
| Missing / premature close without trailer | `ERR_ZPARQL_STREAM_TRUNCATED` |
| Count or checksum mismatch | `ERR_ZPARQL_STREAM_CHECKSUM_MISMATCH` |

Partial result sets MUST NOT be treated as success.

### 5. CLI projection: `zqk query --format stream`

Portable envelopes project through the existing `--format` flag as **`stream`**:

```bash
zqk query --format stream 'MATCH (g:goal) RETURN g.id, g.title'
```

| Format | Role |
| :--- | :--- |
| `table` / `json` / `yaml` / `visual` | Interactive or small-cardinality projections (no EOS trailer) |
| `stream` (alias `envelope`) | NDJSON header → chunk* → trailer envelopes per SPEC |

`cmd/zqk/query` is the thin projection adapter; `pkg/traversal` owns frame production and $C_{\text{cap}}$ backpressure. Unsupported formats continue to fail closed. Consumers of `--format stream` MUST apply the EOS integrity checks in §4; table/JSON/YAML MUST NOT be treated as EOS-verified streams.

Conformance tests for frame order, backpressure bounds, and truncation live under `cmd/zqk/query` alongside the projection surface.

## Operator consumption checklist

1. Read `header` before interpreting record shapes.
2. Process `chunk` frames in sequence order; detect gaps immediately.
3. Require `EOS_FINALIZED` before marking the query successful.
4. On `ERR_ZPARQL_STREAM_TRUNCATED` or checksum mismatch, discard buffered rows and retry or escalate.
5. Prefer streaming for large cardinality; keep table/JSON for interactive small projections.

## Consequences

- Query producers stay $O(1)$ in memory relative to $N$.
- Truncation and mid-stream disconnects become detectable, fail-closed events.
- Architecture INDEX/README and Knowledge Kernel `doc_entry` registration keep discovery and drift verification aligned with the SPEC.

## Related Documents

- [`SPEC-ZPARQL-RESULT-STREAMING.md`](../specs/SPEC-ZPARQL-RESULT-STREAMING.md) — normative protocol
- [`SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR.md`](../specs/SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR.md)
- [`SPEC-ZPARQL-QUERY-PLANNER.md`](../specs/SPEC-ZPARQL-QUERY-PLANNER.md)
- [`ADR_CLI_OUTPUT_MUTATE_QUERY_BOUNDARIES.md`](./ADR_CLI_OUTPUT_MUTATE_QUERY_BOUNDARIES.md)
- [`../guides/CLI_QUERY_SUBSYSTEM_GUIDE.md`](../guides/CLI_QUERY_SUBSYSTEM_GUIDE.md)
- [`../guides/ZPARQL_RESULT_STREAMING_OPERATOR_GUIDE.md`](../guides/ZPARQL_RESULT_STREAMING_OPERATOR_GUIDE.md)
