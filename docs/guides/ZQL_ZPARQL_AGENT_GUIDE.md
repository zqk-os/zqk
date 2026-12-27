# Agent & Developer Guide: Declarative Graph Queries (ZPARQL) and Atomic Mutations (ZQL)

## 1. Executive Summary

Autonomous agents and human operators interact extensively with the **ZQK Knowledge Kernel**, a rich multi-layered directed graph where nodes represent typed entities (`goal`, `milestone`, `priority_plan`, `backlog_item`, `criteria`, `test_case`, `policy`, `persona`, `prompt`) and edges represent semantic relationships (`parent_ref`, `depends_on`, `criteria_refs`, `test_case_refs`, etc.).

Historically, querying topological relationships required multi-step sequential CLI scripts or procedural BFS/DFS traversals in Go. Similarly, creating interdependent object trees required multiple CLI calls (`zqk object create ...`) with manual ID extraction, creating fragility and risking orphaned objects when intermediate steps failed.

With the introduction of **ZPARQL** (Declarative Graph Query Language) and **ZQL** (Declarative Mutation Language), agents achieve dramatic friction reduction:
- **Declarative Graph Queries**: Complex multi-hop traversals and Definition of Done (DoD) verification run in a single Cypher/SPARQL-like pattern query.
- **Atomic Multi-Object Mutations**: Multi-object creation and relationship wiring execute in a single ACID transaction with Kahn topological variable resolution and guaranteed rollback.
- **Native Dual Interfaces**: Accessible both via CLI (`zqk query`, `zqk mutate`) and MCP tools (`query_zparql`, `mutate_zql`).

---

## 2. ZPARQL: Declarative Graph Query Language

Conforming to `SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR`. Execution MUST compile each AST through the indexed **QueryPlanner** (`IndexSeek` / `KindScan` / predicate pushdown, $O(K)$, cycle/depth guards) per `SPEC-ZPARQL-QUERY-PLANNER` and `SPEC-ZPARQL-INDEXED-QUERY-PLANNER` (see [CLI Query Guide](./CLI_QUERY_SUBSYSTEM_GUIDE.md)).

### 2.1 Core Syntax

```zparql
MATCH path_pattern [, path_pattern ...]
[WHERE boolean_expression]
[OPTIONAL MATCH path_pattern [, path_pattern ...]]
[WHERE boolean_expression]
[WITH projection [, projection ...]]
RETURN [DISTINCT] projection [, projection ...]
[ORDER BY property [ASC | DESC]]
[ ( LIMIT n [ OFFSET m | SKIP m ] ) | ( ( OFFSET m | SKIP m ) [ LIMIT n ] ) ]
[UNION MATCH path_pattern ... RETURN ...];

UNWIND list_literal AS variable
RETURN [DISTINCT] projection [, projection ...]
[ORDER BY property [ASC | DESC]]
[ ( LIMIT n [ OFFSET m | SKIP m ] ) | ( ( OFFSET m | SKIP m ) [ LIMIT n ] ) ];

MATCH path_pattern [, path_pattern ...]
[WHERE boolean_expression]
UNWIND list_literal AS variable
RETURN [DISTINCT] projection [, projection ...];

UNWIND list_literal AS variable
MATCH path_pattern [, path_pattern ...]
[WHERE boolean_expression]
RETURN [DISTINCT] projection [, projection ...];
```

### 2.2 Path Patterns & Edge Traversals

| Pattern | Meaning | Example |
| :--- | :--- | :--- |
| `(n:kind)` | Node of specific kind | `(b:backlog_item)` |
| `(n {prop: val})` | Node filtered by property | `(p {status: 'in_progress'})` |
| `-[r:rel]->` | Directed outgoing edge | `(p)-[:items]->(b)` |
| `<-[r:rel]-` | Directed incoming edge | `(c)<-[:criteria_refs]-(b)` |
| `-[r:rel]-` | Undirected edge | `(a)-[:connected_to]-(b)` |
| `-[r:rel*min..max]->` | Depth-bounded multi-hop | `(b)-[:depends_on*1..4]->(dep)` |

### 2.3 WHERE Predicates

Supports binary comparisons and boolean logic:
- Equality & Inequality: `=`, `!=`
- Ordering comparisons: `<`, `<=`, `>`, `>=` (null-safe; see [§3](#3-zparql-comparison-and-grouping-semantics))
- String matching: `CONTAINS`, `STARTS WITH`, `ENDS WITH` (string operands only; non-string operands fail closed)
- Regex matching: `=~` (full-string match; string operands only; invalid patterns and non-string operands fail closed)
- Null checks: `IS NULL`, `IS NOT NULL`
- Empty checks: `IS EMPTY` (missing, null, or empty), `IS NOT EMPTY` (present and non-empty)
- Set inclusion: `IN ["val1", "val2"]`
- Logical composition: `AND`, `OR`, `XOR`, `NOT`, `(...)`
- Right-hand operands: a literal, a bound variable, or a property reference, for example `WHERE b.id = b.priority_plan_ref` or `WHERE b.priority_plan_ref = g`. A bare bound variable compares as the identifier of its node. A right-hand variable that no pattern binds fails with `ERR_ZPARQL_UNDEFINED_PROJECTION`. See [WHERE variable comparison](../architecture/ZPARQL_WHERE_VARIABLE_COMPARISON.md).

### 2.4 Projections & Aggregates

- Scalar properties: `RETURN b.id AS bli_id, b.title AS title`
- Conditional projection: `CASE WHEN ... THEN ... ELSE ... END`
- First non-null projection: `coalesce(g.note, "none")`
- Literal projection: `RETURN "literal", 42, true, null` projects string, number, boolean, and null literals; malformed literal projections fail closed
- Aggregations: `COUNT(*)`, `COUNT(b.id)`, `COLLECT(b.id)`, `MIN`, `MAX` (grouping: [§3.3](#33-implicit-aggregate-grouping))
- Deduplication: `RETURN DISTINCT b.priority_tier`

### 2.5 Practical Examples

#### Multi-Hop DoD Verification Query
```zparql
MATCH (p:priority_plan {status: "in_progress"})-[:items]->(b:backlog_item),
      (b)-[:criteria_refs]->(c:criteria),
      (c)-[:test_case_refs]->(t:test_case)
WHERE b.status != "complete"
RETURN p.title AS plan, b.id AS bli_id, c.title AS criterion, t.id AS test_case
ORDER BY b.id ASC;
```

#### Cycle-Safe Dependency Traversal (1 to 4 Hops)
```zparql
MATCH (b:backlog_item {id: "BLI-1001"})-[:depends_on*1..4]->(dep:backlog_item)
RETURN dep.id AS dependency, dep.status AS status, dep.priority_tier AS tier;
```

---

## 3. ZPARQL Comparison and Grouping Semantics

### 3.1 Null-safe Ordering Comparisons

`<`, `<=`, `>`, and `>=` never match a row where either operand is unset or `null`. The comparison is *unknown*, not false, so `NOT` does not turn it into a match either. Select unset rows explicitly with `IS NULL`.

```zparql
// Only plans that actually have an active_order of at least 100000.
MATCH (p:priority_plan) WHERE p.active_order >= 100000 RETURN p.id;
// NOT keeps unset rows out; add them explicitly when you want them.
MATCH (p:priority_plan) WHERE NOT (p.active_order < 100000) OR p.active_order IS NULL RETURN p.id;
```

Operands must share an ordered domain. Numbers compare numerically, and strings that parse completely as finite numbers count as numbers (`'120000' > 100000`). Booleans compare `false < true`. Other strings compare lexicographically. A pair with no shared domain, such as a number against `'first'` or a boolean against a number, is unknown and never matches. The same rules apply to literal and property right-hand operands (`a.active_order < b.active_order`), and on every seed path (kind scan, untyped scan, ID seek, and equality pushdown).

### 3.2 Chronological Date Comparison

When both operands are instants, ordering operators compare points in time, not text. An instant is a timestamp field value, an RFC3339 string with any UTC offset or fractional seconds, or a date-only `YYYY-MM-DD` string, which means midnight UTC that day.

```zparql
// Plans created on or after 2026-12-26 00:00:00Z, whatever offset they were stored with.
MATCH (p:priority_plan) WHERE p.created_at >= '2026-12-26' RETURN p.id, p.created_at;
// One whole UTC day: use a half-open range, because '2026-12-26' alone is midnight.
MATCH (b:backlog_item) WHERE b.updated_at >= '2026-12-26' AND b.updated_at < '2026-12-27' RETURN b.id;
// Offsets and fractions compare as instants: 2026-12-25T20:00:00-08:00 is after 2026-12-26T00:00:00.5Z.
MATCH (p:priority_plan) WHERE p.created_at > '2026-12-26T00:00:00.5Z' RETURN p.id;
```

An instant never orders against a number. A plain string that is not a timestamp still compares lexicographically. Equality (`=`) is unchanged and compares text.

### 3.3 Implicit Aggregate Grouping

When `RETURN` mixes aggregates (`COUNT`, `COLLECT`, `MIN`, `MAX`) with other projections, every non-aggregate, non-literal projection is a grouping key. The result has one row per distinct key tuple, in first-seen order unless `ORDER BY` is given. `null` is its own key, and `1` and `'1'` are different keys. With no keys, the whole match is one group, so `RETURN count(*)` over no rows still returns `0`.

```zparql
// One row per status; the counts sum to the total plan count.
MATCH (p:priority_plan) RETURN p.status AS status, count(*) AS n ORDER BY n DESC;
// Several keys, plus per-group COLLECT/MIN/MAX (MIN/MAX skip nulls).
MATCH (b:backlog_item) RETURN b.status AS status, b.priority_tier AS tier, count(b) AS n, collect(b.id) AS ids, min(b.created_at) AS first;
```

`DISTINCT`, `ORDER BY`, `LIMIT`, and `SKIP`/`OFFSET` apply to the grouped rows. `ORDER BY` and `MIN`/`MAX` use the comparison rules above, so counts sort numerically and timestamps chronologically. Alias aggregates with `AS` for stable column names. An unaliased aggregate that would share a column with a key is renamed, so `RETURN p.status, count(p.status)` returns `p.status` and `count(p.status)` columns.

---

## 4. ZQL: Declarative Atomic Mutations

Conforming to `SPEC-ZQL-DECLARATIVE-MUTATION-GRAMMAR`.

### 4.1 Core Syntax

```zql
BEGIN TRANSACTION [ISOLATION LEVEL STAGED_SNAPSHOT | SERIALIZABLE | READ_COMMITTED];

LET $variable = expression;
LET $variable = UPSERT kind [ID id] WITH { ... } [RETURNING ...];

UPSERT kind [ID id] WITH {
    field1: value1,
    field2: $variable.field
};

DELETE kind id [CASCADE | RESTRICT];

COMMIT TRANSACTION;
```

### 4.2 Topological Variable Resolution (Kahn's Algorithm)

Statements in a ZQL transaction block can reference variables defined anywhere in the block. The compiler constructs a dependency DAG ($s_j \to s_i$) and schedules execution order via Kahn's algorithm:
- Forward references and backward references resolve automatically.
- Unbound variables trigger `ERR_ZQL_UNBOUND_VARIABLE` before write initiation.
- Circular references trigger `ERR_ZQL_CIRCULAR_DEPENDENCY` before write initiation.

### 4.3 Atomic Workstream Initiation Example

```zql
BEGIN TRANSACTION ISOLATION LEVEL STAGED_SNAPSHOT;

LET $ws_title = "Swarm Telemetry Overhaul";

LET $plan = UPSERT priority_plan {
    title: $ws_title,
    priority_tier: "P1",
    status: "in_progress",
    description: "Multi-seat event streaming pipeline"
} RETURNING id;

UPSERT backlog_item {
    title: "Implement Stream Consumer Daemon",
    priority_plan_ref: $plan.id,
    priority_tier: "P1",
    status: "planned",
    estimated_effort: "4h"
};

UPSERT backlog_item {
    title: "Stream Buffer Shockwave Verification",
    priority_plan_ref: $plan.id,
    priority_tier: "P1",
    status: "planned",
    estimated_effort: "2h"
};

COMMIT TRANSACTION;
```

---

## 5. Usage Interfaces

### 5.1 CLI Frontends

#### `zqk query`
```bash
# Direct inline query
zqk query "MATCH (b:backlog_item) WHERE b.status = 'planned' RETURN b.id, b.title;"

# Output as structured JSON
zqk query "MATCH (p:priority_plan) RETURN p.id, p.title;" --format json

# Project indexed physical plan (IndexSeek / KindScan / PushdownDone)
zqk query --explain "MATCH (b:backlog_item {id: \"BLI-DEMO-001\"}) RETURN b.id;"

# Execute from query file
zqk query -f queries/open_dependencies.zparql
```

Use `--explain` (batch) or REPL `.explain` (interactive) when agents need to verify IndexSeek vs KindScan selection, `index_seek_used`, `pushdown_done`, and seed `filters` without scraping source. Use `--explain-analyze` (batch) or REPL `.explain-analyze` (interactive) when agents also need `rows_returned` / `elapsed_ms` runtime stats for the same plan, plus optional per-operator `operators[]` actuals (`op_type`/`id`; `rows`/`elapsed_ms` only when attributable, never fabricated). Compose `--explain --format stream` when agents need the PhysicalPlan header without result chunks. Compose `--explain-analyze --format stream` when agents need those ExplainAnalyzeReport fields in the portable HeaderFrame ahead of NDJSON chunks. See [CLI Query Subsystem Guide — `--explain` Physical Plan Projection](./CLI_QUERY_SUBSYSTEM_GUIDE.md#-explain-physical-plan-projection), [`--explain-analyze` Runtime Plan Stats](./CLI_QUERY_SUBSYSTEM_GUIDE.md#-explain-analyze-runtime-plan-stats), [`--explain-analyze` + Portable Stream Headers](./CLI_QUERY_SUBSYSTEM_GUIDE.md#-explain-analyze--portable-stream-headers), and [REPL `.explain-analyze` Interactive Runtime Stats](./CLI_QUERY_SUBSYSTEM_GUIDE.md#repl-explain-analyze-interactive-runtime-stats).

#### `zqk mutate`
```bash
# Validate mutations in preflight dry-run (no storage writes)
zqk mutate --file scripts/init_stream.zql --dry-run

# Commit atomic transaction
zqk mutate --file scripts/init_stream.zql

# Inline mutation
zqk mutate "BEGIN; UPSERT priority_plan { title: 'P1 Plan', description: 'Deliver the P1 increment.', priority_tier: 'P1', status: 'in_progress' }; COMMIT;"
```

Every `create_node` runs the same mint validation as `zqk new` during preflight (also under `--dry-run`): titles need at least 5 characters, descriptions at least 10, and a backlog item crossing CAS needs `requirement_refs` or `goal_refs`. Backlog items and workflows also refuse fields their resolved spec does not define (for example `technical_debt_refs` on a backlog item), with the same `unknown_field` error `zqk object promote` reports. A create without `status` crosses the CAS membrane like `zqk new --cas` (for example a goal lands at `originated`), so `zqk object list`, `zqk object count` and `zqk query` see it. A create with a preliminary status such as `status: 'conceptual'` stays on the draft plane. The receipt header then reads `[STAGED AS DRAFTS]` (or `[PARTIALLY STAGED AS DRAFTS]`), each such row reads `staged_draft`, and the output lists the `zqk object promote <id>` command. JSON receipts carry the same list under `staged_drafts`. Writes are persisted one object at a time; if storage rejects a later write, the error names the objects already persisted (they are not rolled back).

### 5.2 MCP Server Tools (For AI Agents)

Agents connected over Model Context Protocol (MCP) can invoke declarative tools directly without invoking subshell commands:

#### Tool: `query_zparql`
- **Parameters**:
  - `query` (string, required): The ZPARQL query string.
  - `format` (string, optional): `"json"` (default) or `"table"`.
- **Response**: Tabular JSON object containing `headers`, `rows`, and `total`.

#### Tool: `mutate_zql`
- **Parameters**:
  - `script` (string, required): The ZQL script.
  - `dry_run` (boolean, optional): Default `false`. If `true`, runs preflight validation without writing.
- **Response**: `ZQLExecutionReceipt` containing `transaction_id`, `isolation_level`, `committed`, `receipts`, and `bindings`.

---

## 6. Performance Benchmarks

Performance was verified using Go benchmarks on Apple Silicon (M1 Max):

| Component / Operation | Graph Scale / Scope | Latency | Throughput | Allocations |
| :--- | :--- | :--- | :--- | :--- |
| **ZPARQL Lexing & Parsing** | Complex query with WHERE, ORDER BY, LIMIT | **7.6 µs** | 148,221 ops/sec | 9.7 KB / op |
| **ZPARQL Multi-Hop Traversal** | 100 nodes, 2 hops, filtered & projected | **103 µs** | 9,616 ops/sec | 107 KB / op |
| **ZPARQL Multi-Hop Traversal** | 1,000 nodes, 2 hops, filtered & projected | **1.29 ms** | 770 ops/sec | 1.03 MB / op |
| **ZPARQL Multi-Hop Traversal** | 10,000 nodes, 2 hops, filtered & projected | **11.3 ms** | 88 ops/sec | 9.46 MB / op |
| **ZQL Lexing & Parsing** | 5-statement atomic transaction | **10.5 µs** | 117,129 ops/sec | 15.3 KB / op |
| **ZQL Kahn Topological Sort** | 5 interdependent statements DAG resolution | **1.6 µs** | 719,541 ops/sec | 5.3 KB / op |
| **ZQL Atomic Execution** | Full validation, staging, commit, receipt | **7.2 µs** | 169,521 ops/sec | 10.0 KB / op |

### Key Takeaways
1. **Sub-millisecond Traversals**: Standard query workloads on graphs up to 1,000 nodes complete in ~1 ms with bounded memory overhead.
2. **High-Frequency Mutations**: Atomic mutations complete in ~7 µs, capable of supporting swarms issuing hundreds of transactions per second.
3. **No Database Dependencies**: The engine operates purely in-memory and against CAS storage, eliminating the need for Neo4j/MemGraph daemon processes.

---

## 7. Large Result Sets & Streaming Envelopes

For high-cardinality queries, prefer portable result envelopes via `zqk query --format stream` (header/chunk/trailer with `EOS_FINALIZED`) over assuming a monolithic JSON array is complete. `--explain --format stream` plans without executing and emits a plan header with no result chunks. See:

- [`SPEC-ZPARQL-RESULT-STREAMING.md`](../specs/SPEC-ZPARQL-RESULT-STREAMING.md)
- [`ZPARQL_RESULT_STREAMING_PORTABLE_ENVELOPES.md`](../architecture/ZPARQL_RESULT_STREAMING_PORTABLE_ENVELOPES.md)
- [`ZPARQL_RESULT_STREAMING_OPERATOR_GUIDE.md`](./ZPARQL_RESULT_STREAMING_OPERATOR_GUIDE.md)

Truncated streams without a valid trailer MUST surface `ERR_ZPARQL_STREAM_TRUNCATED` (or checksum mismatch) and must not be treated as successful query completion.
