# Operator Guide: ZPARQL Result Streaming and EOS Integrity

## Purpose

Use this guide when consuming large ZPARQL result sets that must stream under constant memory and fail closed on truncation. The normative wire protocol lives in [`SPEC-ZPARQL-RESULT-STREAMING.md`](../specs/SPEC-ZPARQL-RESULT-STREAMING.md). Architectural package boundaries and invariants are summarized in [`ZPARQL_RESULT_STREAMING_PORTABLE_ENVELOPES.md`](../architecture/ZPARQL_RESULT_STREAMING_PORTABLE_ENVELOPES.md).

## What you get

A portable envelope is three sequential frames on the result channel:

1. **Header** — `query_hash`, projected `columns`, and `types`.
2. **Chunks** — fixed-size `records` batches with contiguous `sequence` numbers.
3. **Trailer** — `total_records`, `checksum`, and `end_token: "EOS_FINALIZED"`.

Backpressure is automatic: a bounded producer buffer of capacity $C_{\text{cap}}$ pauses traversal when the consumer slows, keeping stream memory $O(C_{\text{cap}} \times B) = O(1)$ relative to total hits ($B$ = chunk batch size).

## CLI: `--format stream` and interactive formats

Use **`--format stream`** (alias **`envelope`**) for portable envelopes (header → chunk* → trailer with `EOS_FINALIZED`):

```bash
zqk query --format stream 'MATCH (g:goal) RETURN g.id, g.title'
```

Interactive / small-cardinality formats remain:

```bash
zqk query --format table  'MATCH (g:goal) RETURN g.id, g.title LIMIT 20'
zqk query --format json   'MATCH (g:goal) RETURN g.id, g.title LIMIT 20'
zqk query --format yaml   'MATCH (g:goal) RETURN g.id, g.title LIMIT 20'
zqk query --format visual 'MATCH (g:goal)-[:items]->(b) RETURN g.id, b.id'
```

Unsupported `--format` values fail closed. Prefer `stream` whenever result cardinality is large or truncation must be detectable; do not invent alternate streaming flags outside this contract.

## Consumer verification (fail closed)

Treat a stream as successful only when all of the following hold:

| Check | Fail closed signal |
| :--- | :--- |
| Chunk sequences contiguous from 1 | Truncation / gap |
| Trailer present with `EOS_FINALIZED` | `ERR_ZPARQL_STREAM_TRUNCATED` |
| Record count equals `total_records` | `ERR_ZPARQL_STREAM_CHECKSUM_MISMATCH` |
| SHA-256 of record IDs matches `checksum` | `ERR_ZPARQL_STREAM_CHECKSUM_MISMATCH` |

On either error code: discard buffered rows, do not partial-commit downstream state, and retry or escalate.

## Minimal consumer loop (pseudocode)

```text
read header → bind column schema
for each frame:
  if chunk → append records; assert sequence == expected++
  if trailer → verify EOS_FINALIZED, count, checksum → success
end-of-input without trailer → ERR_ZPARQL_STREAM_TRUNCATED
```

## When to stream vs table/JSON

| Workload | Prefer |
| :--- | :--- |
| Interactive REPL, small LIMIT | `table` / `json` / `yaml` |
| Large cardinality / agent pipelines | `zqk query --format stream` |
| Path debugging | `visual` |

## Related guides

- [`CLI_QUERY_SUBSYSTEM_GUIDE.md`](./CLI_QUERY_SUBSYSTEM_GUIDE.md)
- [`ZQL_ZPARQL_AGENT_GUIDE.md`](./ZQL_ZPARQL_AGENT_GUIDE.md)
- [`GRAPH_TRAVERSAL_AND_QUERY_EXECUTION_GUIDE.md`](./GRAPH_TRAVERSAL_AND_QUERY_EXECUTION_GUIDE.md)
