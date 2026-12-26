# CLI Query Subsystem Architectural & Operational Guide

## Overview

The **ZQK Query Subsystem** (`cmd/zqk/query`) provides declarative graph pattern matching, semantic relation traversal, and interactive exploration of the **Zen Quantum Kernel** using **ZPARQL** (Zen Pattern Augmented Relational Query Language).

Unlike tabular relational engines or key-value document stores, the ZQK Knowledge Kernel models goals, requirements, criteria, backlog items, policies, and audit trails as a directed multi-relational graph. The Query Subsystem enables autonomous agents, CI check-valves, and human operators to interrogate graph topology, inspect dependency chains, detect orphaned requirements, and project structured subgraphs into tables, JSON, or ASCII graph visualizations with sub-millisecond execution times.

```bash
zqk query [query_string] [flags]
```

---

## Subsystem Command Taxonomy

The `zqk query` command suite supports batch declarative execution, pipeline stdin integration, interactive REPL exploration, and graphical path projection:

| Command / Invocation | Mode | Description & Operational Behavior |
|---|---|---|
| `zqk query "MATCH (g:goal) RETURN g.id, g.title"` | Direct Argument | Parses and executes a single ZPARQL query string passed as a command-line argument. |
| `zqk query -f query.zparql` / `--file <path>` | File Execution | Reads declarative query patterns from a disk file and executes against kernel storage. |
| `cat query.zparql \| zqk query -` | Stdin Stream | Reads query strings from standard input (`-`), facilitating Unix pipelines and script automation. |
| `zqk query --format json "..."` | JSON Projection | Serializes query result rows, headers, and metadata as structured JSON for programmatic consumption. |
| `zqk query --format stream "..."` | Portable Envelope Stream | Emits NDJSON header/chunk/trailer frames with bounded-buffer backpressure and `EOS_FINALIZED` integrity (see `docs/specs/SPEC-ZPARQL-RESULT-STREAMING.md`). |
| `zqk query --visualize "..."` / `zqk query viz` | Graph Path View | Formats query results as visual ASCII edge path trees illustrating multi-hop node relationships. |
| `zqk query --explain "..."` | Plan Projection | Emits the QueryPlanner `PhysicalPlan` (operators, `IndexSeekUsed`, `PushdownDone`, Filters) without executing the query. Stream `--explain` still emits result chunks after the plan header. |
| `zqk query --explain-analyze "..."` | Plan + Runtime Stats | Emits `PhysicalPlan` plus `rows_returned` and `elapsed_ms` after indexed execution. |
| `zqk query -i` / `zqk query repl` | Interactive REPL | Starts a stateful, interactive query console with command history, schema inspection, and auto-refresh. |

### Command Flags & Options

The query subsystem exposes the following flags:

| Flag | Short | Default | Description |
|---|---|---|---|
| `--file` | `-f` | `""` | Path to file containing ZPARQL query (or `-` for stdin). |
| `--format` | | `table` | Output format: `table`, `json`, `yaml`, `visual`, `stream` (plan projection uses `--explain`; see below). |
| `--explain` | | `false` | Project the indexed physical plan (`PhysicalPlan`) for the parsed AST without executing; fail-closed if planning fails. `--format stream` still executes so chunk frames remain available. |
| `--explain-analyze` | | `false` | Project `PhysicalPlan` plus runtime stats (`rows_returned`, `elapsed_ms`) after indexed execution; incompatible with `--explain`. |
| `--interactive` | `-i` | `false` | Start interactive ZPARQL REPL console. |
| `--visualize` | | `false` | Format query results as graph edge path visualization. |
| `--output` | `-o` | `""` | Write output to specified file path. |
| `--timeout` | | `0` | Timeout for query execution (`0` = auto-calculate). |

---

## Core Architecture & Execution Topology

The Query Subsystem integrates tightly with `pkg/traversal` (the ZPARQL engine) and `pkg/storage` (the Content Addressable Storage layer). Every CLI query path (**MUST**) compile the ZPARQL AST through the indexed **QueryPlanner** into a physical plan (`IndexSeek` / `KindScan` / `EdgeExpand` with predicate **pushdown**) before result projection, per `SPEC-ZPARQL-QUERY-PLANNER` and `SPEC-ZPARQL-INDEXED-QUERY-PLANNER`. See also [ADR: Indexed QueryPlanner CLI Contract](../architecture/ADR_ZPARQL_INDEXED_QUERY_PLANNER_CLI_CONTRACT.md).

```mermaid
flowchart TD
    subgraph Input["1. Query Input Surface (cmd/zqk/query)"]
        Arg["CLI Argument ('MATCH ...')"]
        File["Script File (-f query.zparql)"]
        Stdin["Pipeline Stdin (-f - or -)"]
        REPL["Interactive Console (-i / repl)"]
    end

    subgraph Parser["2. ZPARQL Parsing Engine (pkg/traversal)"]
        Lexer["ZPARQL Lexer / Tokenizer"]
        AST["Query AST (traversal.QueryAST)<br/>PathPatterns, Expr, Returns, Limit/Offset"]
        Lexer --> AST
    end

    subgraph StorageIndex["3. Graph Indexing Engine"]
        Storage["Storage CAS Provider (proc.Storage)"]
        Populator["Index Scanner (PopulateIndexFromStorage)"]
        TargetKinds["extractTargetKinds(AST)"]
        GraphIndex["In-Memory Graph Index (traversal.GraphIndex)<br/>Nodes, ForwardEdges, BackwardEdges"]
        Storage --> Populator
        TargetKinds --> Populator
        Populator --> GraphIndex
    end

    subgraph Planner["4. Indexed QueryPlanner Physical Plans"]
        QP["QueryPlanner<br/>IndexSeek / KindScan / EdgeExpand"]
        Push["Predicate Pushdown"]
        Guards["Cycle Guards & Depth Bounds (D_max)"]
        AST --> QP
        GraphIndex --> QP
        QP --> Push --> Guards
        Plan["PhysicalPlan (O(K) inspections)"]
        Guards --> Plan
    end

    subgraph Executor["5. Execution & Projection"]
        QueryExec["Query Executor / Traversal Engine"]
        Projector["Projection & Ordering (projectRows / sortRows)"]
        Plan --> QueryExec --> Projector
        Results["QueryResult (Headers, Rows, Total)"]
        Projector --> Results
    end

    subgraph Output["6. Rendering & Projection"]
        TableOut["Tabular Aligned ASCII Printer"]
        JSONOut["Indented JSON Serializer"]
        VisOut["ASCII Tree Visualizer (FormatVisualizer)"]
        Results --> TableOut
        Results --> JSONOut
        Results --> VisOut
    end

    Input --> Parser
    AST --> TargetKinds
```

## Indexed QueryPlanner Contract (`IndexSeek` / `KindScan` / Pushdown)

| Physical operator | When selected | Complexity / guard |
|---|---|---|
| **IndexSeek** | Node pattern binds a concrete `id` | $O(1)$–$O(\log N)$ seed; avoids full kind enumeration |
| **KindScan** | Kind present without id seed | Scans only that kind’s inverted index |
| **EdgeExpand** | Relationship hops from candidates, including untyped/wildcard MATCH edges | Degree-bounded adjacency chase |
| **Predicate pushdown** | Inline equality / pushable property filters | Applied at seed seek/scan before expand |
| **Cycle + depth guards** | Every multi-hop expansion | Visited tracking; fail-closed `ERR_ZPARQL_CYCLIC_RECURSION_LIMIT` when depth exceeds $D_{\max}$ |

Matched work remains **$O(K)$** (inspections proportional to matched subgraph cardinality $K$, not total graph size $N$) whenever an id or kind index anchors the plan. See [Property Predicate Pushdown](#property-predicate-pushdown-kindscan--indexseek) for `PushdownDone` and residual `WHERE` rules.

## Property Predicate Pushdown (KindScan / IndexSeek)

ZPARQL **MUST** push equality property filters into KindScan/IndexSeek seeds so rejected nodes never enter `EdgeExpand` bindings. Post-only residual filtering alone is not sufficient for seed equality predicates.

1. **Must-push equality:** Inline `{field: value}` filters on the seeded node (and planner `FieldFilters` derived from them) evaluate during IndexSeek/KindScan candidate discovery.
2. **`PushdownDone`:** When the physical plan attached one or more property predicates to that seed seek/scan, `pushdown_done` is **true**; otherwise **false** (no pushable property filters on the seed).
3. **Residual `WHERE`:** Non-pushable expressions may still apply after expansion (for example cross-variable `OR`, `EXISTS`, or predicates that need bound variables). Residuals complement pushdown; they do not replace it for seed equality.
4. **Operator expectation:** Prefer inline equality on the seed kind/id pattern when early pruning matters; keep complex boolean logic in `WHERE` knowing residuals may run later.

Normative binding: [ADR: Indexed QueryPlanner CLI Contract](../architecture/ADR_ZPARQL_INDEXED_QUERY_PLANNER_CLI_CONTRACT.md) and `SPEC-ZPARQL-INDEXED-QUERY-PLANNER`.

## `--explain` Physical Plan Projection

Operators and agents inspect indexed physical plans with `--explain` so IndexSeek / KindScan / pushdown choices are visible without reading Go sources. `--explain` (batch, `--format stream`, or `--format envelope`) plans and projects `PhysicalPlan` without calling the executor; `--explain-analyze` still executes to record runtime stats:

```bash
zqk query --explain 'MATCH (b:backlog_item {id: "BLI-DEMO-001"}) RETURN b.id, b.title'
zqk query --explain -f json 'MATCH (g:goal) WHERE g.status == "active" RETURN g.id'
```

`zqk query --help` lists `--explain` alongside other query flags (help-golden parity).

### Fields operators see

The projection is the QueryPlanner `PhysicalPlan` (JSON keys shown):

| Field | Meaning |
|---|---|
| `root` / operators | Tree of physical ops: **`IndexSeek`**, **`KindScan`**, **`EdgeExpand`**, plus optional Filter/Project nodes |
| `root.target_kind` | Kind bound on a KindScan (or expand target) |
| `root.filters` / child `filters` | Equality predicates pushed into the seed seek/scan |
| `index_seek_used` (`IndexSeekUsed`) | **true** when the seed resolved via concrete id IndexSeek |
| `pushdown_done` (`PushdownDone`) | **true** when one or more property predicates were attached to that seed |
| `total_cost` | Planner cost estimate for the selected tree |

Id-bound seeds typically show `index_seek_used: true` with an `IndexSeek` leaf (often under `EdgeExpand`). Kind-only seeds show `KindScan` and `index_seek_used: false`. Empty result sets still emit plan metadata when planning succeeds.

### Fail-closed boundaries

1. **Parse / kind validation errors** fail before plan projection (same diagnostics as normal `zqk query`).
2. **Planning failures** fail closed: no partial plan payload, non-zero exit (no silent fallback to an executor-only story).
3. Prefer `--explain` when debugging unexpected full-kind scans or missing pushdown; use ordinary `--format` when you need rows.

Normative binding: [ADR: Indexed QueryPlanner CLI Contract](../architecture/ADR_ZPARQL_INDEXED_QUERY_PLANNER_CLI_CONTRACT.md), `SPEC-ZPARQL-QUERY-PLANNER`, `SPEC-ZPARQL-INDEXED-QUERY-PLANNER`.


## `--explain` + Portable Stream Headers

Compose plan projection with portable envelopes so agents receive `PhysicalPlan` without executing the query:

```bash
zqk query --explain --format stream 'MATCH (b:backlog_item {id: "BLI-DEMO-001"}) RETURN b.id'
```

The first NDJSON frame remains `frame_type=header` and includes `physical_plan` (operators, `index_seek_used`, `pushdown_done`, Filters). Stream and envelope `--explain` plan without calling the executor: the pipeline emits the header plus an `EOS_FINALIZED` trailer with `total_records: 0` and no result chunks. Planning failures fail closed with no stream frames. Use `--explain-analyze --format stream` when agents need executed rows plus runtime stats.


## `--explain-analyze` Runtime Plan Stats

Correlate planner choices with observed cost:

```bash
zqk query --explain-analyze 'MATCH (b:backlog_item) RETURN b.id'
```

Output is an `ExplainAnalyzeReport` JSON object:

| Field | Meaning |
|---|---|
| `plan` | Same QueryPlanner `PhysicalPlan` as `--explain` |
| `rows_returned` | Number of result rows after indexed execution |
| `elapsed_ms` | Wall time for `ExecuteIndexedQuery` in milliseconds |
| `operators` | Optional per-operator projections (`omitempty` when the plan has no operators) |

Each `operators[]` entry identifies a `PhysicalPlan` node and may carry runtime actuals:

| Operator field | Meaning |
|---|---|
| `op_type` | Operator kind (`IndexSeek`, `KindScan`, `EdgeExpand`, `Filter`, `Project`, `Distinct`, `Sort`, `Limit`) |
| `id` | Stable operator identity within the plan tree |
| `rows` | Rows attributed to that operator (present only when attributable) |
| `rows_in` | Residual Filter input rows (`FilterInput`) when filter metrics are recorded |
| `elapsed_ms` | Operator wall time in ms (present only when attributable) |

Measured attribution attaches:

- **SeedOperator** (`IndexSeek` / `KindScan`): `rows` from executor seed inspections (`LastSeedInspections`), or `LastSeedCandidates` when the scan tree is `EdgeExpand`; `elapsed_ms` from measured KindScan/IndexSeek seed selection time when recorded. Missing seed metrics omit SeedOperator rows; missing seed timing omits SeedOperator `elapsed_ms` rather than copying the root wall clock (no fabrication).
- **Residual `Filter`**: `rows` is `FilterOutput`, `rows_in` is `FilterInput`, `elapsed_ms` is filter time when recorded. Missing metrics omit Filter actuals (no fabrication).
- **`EdgeExpand`** scan root (or the EdgeExpand child of a residual Filter/Project): `rows` / `elapsed_ms` from executor relationship-walk output counts when recorded. LIMIT and Project output do not rewrite EdgeExpand rows. Missing expansion metrics omit EdgeExpand actuals (no fabrication).
- **`Project`** (planner wraps `RETURN` above Filter/scan; Distinct may wrap Project when `RETURN DISTINCT` is present; Sort may wrap Distinct/Project when `ORDER BY` is present; Limit may wrap Sort/Distinct/Project when `LIMIT`/`OFFSET` is present): `rows` / `elapsed_ms` from executor projection output before DISTINCT when recorded. Project rows stay pre-DISTINCT and pre-slice. Project `elapsed_ms` excludes measured DISTINCT, `ORDER BY`, and `LIMIT`/`OFFSET` time. Missing projection metrics omit Project actuals (no fabrication).
- **`Distinct`** (planner wraps `RETURN DISTINCT` above Project; Sort/Limit may wrap Distinct): `rows` / `elapsed_ms` from executor `deduplicateRows` output counts and timing when recorded. Missing distinct metrics omit Distinct actuals (no fabrication).
- **`Sort`** (planner wraps `ORDER BY` above Distinct/Project; Limit may wrap Sort): `rows` / `elapsed_ms` from executor `sortRows` output counts and timing when recorded. Missing sort metrics omit Sort actuals (no fabrication).
- **`Limit`** root (planner wraps `LIMIT`/`OFFSET` above Sort/Distinct/Project): `rows` / `elapsed_ms` from executor `sliceRows` output counts and timing when recorded. Missing limit metrics omit Limit actuals (no fabrication).

Other operators keep `op_type` / `id` only. When metrics are absent, those operators omit numeric actuals.

Attribution is fail-closed: `op_type` / `id` may appear without stats, but rows/elapsed are never fabricated or estimated when measurement is missing. Root `rows_returned` / `elapsed_ms` remain present even when `operators` is omitted or partial. Zero-match queries still return plan + root stats with `rows_returned: 0`. Cannot combine with `--explain`, `--interactive`, `--visualize`, or `--format visual`. Compose with `--format stream` / `envelope` for portable headers (see below).

## `--explain` / `--explain-analyze` YAML Projection

`--format yaml` / `yml` uses the same public keys as JSON (`index_seek_used`, `op_type`, `rows`, `rows_in`, `rows_returned`, `elapsed_ms`) and omits PhysicalPlan runtime counters.

## `--explain-analyze` + Portable Stream Headers

Compose runtime plan stats with portable envelopes so agents receive `ExplainAnalyzeReport` fields before result chunks in one pipeline:

```bash
zqk query --explain-analyze --format stream 'MATCH (b:backlog_item) RETURN b.id'
```

The first NDJSON frame remains `frame_type=header` and embeds ExplainAnalyzeReport fields before chunk frames:

| Header field | Meaning |
|---|---|
| `physical_plan` | QueryPlanner `PhysicalPlan` |
| `rows_returned` / `elapsed_ms` | Root runtime aggregates |
| `operators` | Same `operators[]` as batch `--explain-analyze` (`op_type`, `id`; SeedOperator rows from seed inspections/candidates and `elapsed_ms` from seed selection; residual Filter `rows`/`rows_in` from WHERE binding output/input counts; Project rows from projection output; Distinct rows from RETURN DISTINCT output when recorded; EdgeExpand rows from relationship-walk output counts; Sort rows from ORDER BY output when recorded; Limit rows from LIMIT/OFFSET slice output when recorded) |

Plain `--format stream` omits `operators` and still emits result chunks. `--explain --format stream` also omits `operators` and omits result chunks because it plans without executing. `--explain-analyze --format stream` embeds operators when present and still emits result chunks. EOS integrity still requires `EOS_FINALIZED`. Parse, plan, or execution failures fail closed with no header and no orphan chunks.

## REPL `.explain` Interactive Plan Projection

Inside `zqk query -i` / `zqk query repl`, run a successful ZPARQL statement then type `.explain` to project the last QueryPlanner `PhysicalPlan` without leaving the console:

```bash
zqk query -i
zparql> MATCH (b:backlog_item {id: "BLI-DEMO-001"}) RETURN b.id;
zparql> .explain
zparql> .explain json
```

`.help` lists `.explain [fmt]` alongside other meta-commands. Optional format argument accepts `json` (default for table mode), `yaml`, or `plan`. Calling `.explain` before any successful query fails closed with a clear diagnostic and does not emit partial plan JSON.

## REPL `.explain-analyze` Interactive Runtime Stats

Inside `zqk query -i` / `zqk query repl`, after a successful ZPARQL statement, type `.explain-analyze` to project an `ExplainAnalyzeReport` for the last query (PhysicalPlan plus `rows_returned` and `elapsed_ms`) without leaving the console:

```bash
zqk query -i
zparql> MATCH (b:backlog_item {id: "BLI-DEMO-001"}) RETURN b.id;
zparql> .explain-analyze
zparql> .explain-analyze json
```

`.help` lists `.explain-analyze [fmt]` alongside `.explain`. Optional format argument accepts `json` / `table`, `yaml`, or `plan`. Calling `.explain-analyze` before any successful query fails closed with a clear diagnostic and does not emit partial stats JSON. Parse or execution failures clear the retained plan so a subsequent `.explain-analyze` also fails closed.


## Architectural Lifecycle Stages

1. **Query Ingestion & Validation**:
   Inputs from arguments, files, or stdin are ingested. Input errors (missing argument, missing file, stream read failure) fail closed immediately with descriptive diagnostic messages.
2. **Lexical Scanning & AST Generation**:
   The query string is tokenized by `traversal.ParseZPARQL`. It extracts `NodePattern` elements, `EdgePattern` directions and constraints, optional `OPTIONAL MATCH` hops, `ComparisonExpr` or `LogicalExpr` filter trees in `WHERE` clauses, an optional `WITH` projection, projected return items, optional `LIMIT` / `OFFSET` / `SKIP` clauses, optional `UNION` arms, `UNWIND` of list literals, `MATCH` then `UNWIND`, `UNWIND` then `MATCH`, `coalesce` projections, `CONTAINS` substring predicates, `STARTS WITH` prefix predicates, `ENDS WITH` suffix predicates, `IS NULL` missing-or-null predicates, `IS NOT NULL` present non-null predicates, `=~` regex predicates, `XOR` exclusive-or predicates, `IS EMPTY` missing-null-or-empty predicates, and `IS NOT EMPTY` present non-empty predicates.
3. **Selective Entity Indexing (`extractTargetKinds`)**:
   `extractTargetKinds` inspects the AST to identify referenced entity kinds (e.g. `goal`, `priority_plan`, `backlog_item`, `criteria`). If explicit kinds are matched, only those directories in `.zqk/process/` are scanned and loaded into `GraphIndex`, conserving I/O bandwidth and token budget. If wildcards are matched, core ontology kinds are indexed.
4. **Relational Edge Derivation**:
   `PopulateIndexFromStorage` reads objects and synthesizes graph edges from relational attributes:
   - `depends_on`: creates a `depends_on` directed edge to the target ID.
   - `*_refs`: creates both full relation edge (`criteria_refs`) and shortened alias (`criteria`).
   - `*_ref`: creates both full relation edge (`priority_plan_ref`) and shortened alias (`priority_plan`).
5. **QueryPlanner Physical Planning (mandatory)**:
   The AST is compiled by `QueryPlanner` into a `PhysicalPlan` selecting `IndexSeek` or `KindScan`, applying predicate pushdown, and wiring `EdgeExpand` hops under cycle/depth guards (`SPEC-ZPARQL-QUERY-PLANNER`, `SPEC-ZPARQL-INDEXED-QUERY-PLANNER`).
6. **Plan Execution & Projection**:
   The executor/traversal engine runs the physical plan, projects attributes, sorts by `ORDER BY`, and slices `LIMIT` / `OFFSET` (`SKIP` aliases `OFFSET`).
7. **Presentation & Formatting**:
   Results are rendered in the requested format (`table`, `json`, `visual`).

---

## ZPARQL Declarative Syntax Guide

### 1. Basic Node Matching
Match nodes of a specific kind and project attributes:
```sql
MATCH (b:backlog_item)
RETURN b.id, b.title, b.status
LIMIT 10;
```

### 2. Multi-Hop Graph Traversal
Traverse relationships across entities using directed edge syntax:
```sql
MATCH (p:priority_plan)-[:items]->(b:backlog_item)-[:criteria]->(c:criteria)
RETURN p.title, b.id, c.id, c.title;
```

### 3. Edge Directionality
- Outgoing Edge: `(source)-[:relation]->(target)`
- Incoming Edge: `(target)<-[:relation]-(source)`
- Undirected / Bi-directional: `(a)-[:relation]-(b)`

Untyped and wildcard hops (`-[x]->`, `-[]->`, `<-[]-`, `-[*1..1]->`) **MUST** compile `EdgeExpand` and union every adjacency label. A missing edge type is not KindScan-only. Typed `-[:rel]->` still expands that label alone. Kind-only MATCH without a relationship hop stays `KindScan`. Malformed edge patterns fail closed.

```sql
MATCH (r:requirement)-[]->(g:goal)
RETURN r.id, g.id;
```

### 4. WHERE Filter Predicates
Filter on scalar properties, status flags, or string matches:
```sql
MATCH (g:goal)
WHERE g.status == 'active'
RETURN g.id, g.title;
```

A single `WITH` projection after `MATCH`/`WHERE` **MUST** bind aliases for the following `RETURN`. Unbound `WITH` variables fail closed. `WITH`+`WHERE` chaining and multi-`WITH` pipelines are out of scope.
```sql
MATCH (g:goal)
WITH g.id AS id
RETURN id;
```

`OPTIONAL MATCH` after `MATCH` **MUST** keep left rows when the optional hop is missing and project unmatched optional variables as nil. A single `WHERE` may appear before or after `OPTIONAL MATCH` and is evaluated after optional expansion.
```sql
MATCH (g:goal)
OPTIONAL MATCH (g)-[:goal_refs]->(r:requirement)
RETURN g.id, r.id;
```

`UNION` **MUST** concatenate compatible `MATCH`/`RETURN` arms and drop duplicate rows. Mismatched projection headers fail closed. `UNION ALL` is out of scope.
```sql
MATCH (g:goal)
RETURN g.id AS id
UNION
MATCH (r:requirement)
RETURN r.id AS id;
```

`UNWIND` of a list literal **MUST** bind each element to a variable for `RETURN`. Empty or non-list `UNWIND` inputs fail closed. `MATCH` followed by `UNWIND` **MUST** bind each list element onto the MATCH rows. `UNWIND` followed by `MATCH` **MUST** bind each list element onto the MATCH rows. `UNWIND` of collected MATCH lists is out of scope.
```sql
UNWIND ["alpha", "beta"] AS x
RETURN x;
```
```sql
MATCH (g:goal)
UNWIND ["alpha", "beta"] AS x
RETURN g.id, x;
```
```sql
UNWIND ["alpha", "beta"] AS x
MATCH (g:goal)
RETURN x, g.id;
```

### 5. Aggregations & Ordering
Aggregate counts and sort output deterministically:
```sql
MATCH (b:backlog_item)
WHERE b.status == 'planned'
RETURN count(*);
```

### 6. LIMIT, OFFSET, and SKIP
`LIMIT` is optional. `OFFSET` **MUST** parse with or without `LIMIT` and skip that many leading rows after `ORDER BY`. `SKIP` **MUST** parse as an `OFFSET` alias. `OFFSET n LIMIT m` and `SKIP n LIMIT m` **MUST** parse, skip `n` rows, then keep `m` rows. `LIMIT` then `OFFSET`/`SKIP` still works. Negative `OFFSET` or `SKIP` fails closed.
```sql
MATCH (b:backlog_item)
RETURN b.id
ORDER BY b.id
OFFSET 1
LIMIT 2;
```

## ZPARQL String, Null & Logical Predicates

String, null, empty, regex, and `XOR` predicates compose with `AND`, `OR`, and `NOT` in any `WHERE` clause. They stay in residual `WHERE` evaluation and are never pushed into `KindScan`/`IndexSeek` seeds.

`STARTS WITH` in `WHERE` **MUST** keep rows whose string property prefix matches. Non-string or malformed `STARTS WITH` fails closed.
```sql
MATCH (g:goal)
WHERE g.id STARTS WITH "GOAL"
RETURN g.id;
```

`ENDS WITH` in `WHERE` **MUST** keep rows whose string property suffix matches. Non-string or malformed `ENDS WITH` fails closed.
```sql
MATCH (g:goal)
WHERE g.id ENDS WITH "001"
RETURN g.id;
```

`CONTAINS` in `WHERE` **MUST** keep rows whose string property contains the given substring. Non-string or malformed `CONTAINS` fails closed.
```sql
MATCH (g:goal)
WHERE g.id CONTAINS "STARTER"
RETURN g.id;
```

`IS NULL` in `WHERE` **MUST** keep rows whose property is missing or null. Malformed `IS NULL` fails closed.
```sql
MATCH (g:goal)
WHERE g.note IS NULL
RETURN g.id;
```

`IS NOT NULL` in `WHERE` **MUST** keep rows whose property is present and non-null. Malformed `IS NOT NULL` fails closed.
```sql
MATCH (g:goal)
WHERE g.id IS NOT NULL
RETURN g.id;
```

`=~` in `WHERE` **MUST** keep rows whose string property matches the regular expression as a full-string match. Non-string operands, non-string properties, and invalid patterns fail closed.
```sql
MATCH (g:goal)
WHERE g.id =~ "GOAL-STARTER.*"
RETURN g.id;
```

`XOR` in `WHERE` **MUST** keep rows where exactly one combined predicate is true. Malformed `XOR` fails closed.
```sql
MATCH (g:goal)
WHERE g.status = "complete" XOR g.status = "archived"
RETURN g.id;
```

`IS EMPTY` in `WHERE` **MUST** keep rows whose property is missing, null, or empty. Malformed `IS EMPTY` fails closed.
```sql
MATCH (g:goal)
WHERE g.note IS EMPTY
RETURN g.id;
```

`IS NOT EMPTY` in `WHERE` **MUST** keep rows whose property is present and non-empty. Malformed `IS NOT EMPTY` fails closed.
```sql
MATCH (g:goal)
WHERE g.note IS NOT EMPTY
RETURN g.id;
```

## ZPARQL Projection Functions

`RETURN` items may use `coalesce`, `CASE WHEN`, or scalar literals in addition to properties, variables, and aggregates.

`coalesce` in `RETURN` **MUST** project the first non-null argument. Missing properties are null. Empty strings are kept. Malformed `coalesce` fails closed. Nested functions are out of scope.
```sql
MATCH (g:goal)
RETURN coalesce(g.note, "none") AS note;
```

`CASE WHEN` in `RETURN` **MUST** project the matching `THEN` value, otherwise `ELSE`. Malformed `CASE` fails closed. Nested `CASE` is out of scope.
```sql
MATCH (n)
RETURN CASE WHEN n.id STARTS WITH "GOAL" THEN "goal" ELSE "other" END AS kind;
```

`RETURN` **MUST** project string, number, boolean, and null literals. An optional `AS` alias names the output column; without an alias, the literal text is the column name, and string literals keep their double quotes. Malformed literal projections fail closed, including unclosed strings, numbers outside the number-literal grammar, and integer overflow. List and map literals as projections are out of scope and fail closed.
```sql
MATCH (b:backlog_item)
RETURN "literal", 42, true, null
LIMIT 1;
```

---

## Interactive REPL Console

Invoking `zqk query -i` or `zqk query repl` launches the stateful interactive query environment:

```
╔════════════════════════════════════════════════════════════════════════════╗
║                 ZPARQL Interactive Graph Query Console                     ║
║      Type ZPARQL queries ending with a semicolon (;).                      ║
║      Type .help for commands, .kinds for ontology nodes, .exit to quit.    ║
╚════════════════════════════════════════════════════════════════════════════╝
```

### Meta-Command Reference

| Meta-Command | Parameters | Description |
|---|---|---|
| `.help`, `.h`, `?` | None | Displays help documentation and query examples. |
| `.kinds` | None | Lists all indexed object kinds with node count statistics. |
| `.tables`, `.edges` | None | Lists all discovered graph relationship types and edge counts. |
| `.schema` | `[kind]` | Displays schema fields, types, and required status for an entity kind. |
| `.visualize` | `[on\|off]` | Toggles path visualizer mode for query results. |
| `.format` | `[table\|json\|visual\|stream]` | Sets default output format for query executions. |
| `.refresh`, `.reload` | None | Re-indexes kernel storage to pick up newly mutated objects. |
| `.clear` | None | Clears the multi-line query buffer. |
| `.run` | None | Immediately executes the current query buffer. |
| `.exit`, `.quit`, `.q` | None | Exits the interactive console session. |

### Statement Buffering

The REPL supports multi-line query entry. Lines are buffered with the `   ...>` prompt until terminated with a semicolon `;` or triggered explicitly with `.run`:

```bash
zparql> MATCH (p:priority_plan)-[:items]->(b:backlog_item)
   ...> WHERE b.status == 'completed'
   ...> RETURN p.title, b.id;
```

---

## Graph Path Visualization

When `--visualize` or `.visualize on` is enabled, query results are formatted into structural ASCII relationship paths:

```
=== ZPARQL Graph Path Visualization ===

[1] Path:
  ● (p:priority_plan PRI-DEMO-001)
      ───[:items]──► (b:backlog_item BLI-DEMO-001)
          ───[:criteria]──► (c:criteria CRIT-DEMO-001)
      └─ Properties: p.title=Query Elevation, b.id=BLI-DEMO-001, c.id=CRIT-DEMO-001

(Visualized 1 path(s))
```

### Relationship Arrow Notations
- Directed Outgoing: `───[:relation]──►`
- Directed Incoming: `◄──[:relation]──`
- Undirected: `───[:relation]───`

---

## Portable Result Streaming (Envelopes)

Large result sets stream as portable **header → chunk\* → trailer** envelopes with bounded-buffer backpressure ($O(C_{\text{cap}} \times B)$) and fail-closed `EOS_FINALIZED` integrity. Normative framing lives in [`SPEC-ZPARQL-RESULT-STREAMING.md`](../specs/SPEC-ZPARQL-RESULT-STREAMING.md); architecture and package boundaries are in [`ZPARQL_RESULT_STREAMING_PORTABLE_ENVELOPES.md`](../architecture/ZPARQL_RESULT_STREAMING_PORTABLE_ENVELOPES.md); operator consumption steps are in [`ZPARQL_RESULT_STREAMING_OPERATOR_GUIDE.md`](./ZPARQL_RESULT_STREAMING_OPERATOR_GUIDE.md).

Emit envelopes with:

```bash
zqk query --format stream 'MATCH (g:goal) RETURN g.id, g.title'
```

Interactive formats (`table`, `json`, `yaml`, `visual`) remain available for small projections. Unsupported `--format` values fail closed. Consumers of `--format stream` must verify the trailer `EOS_FINALIZED` token (and count/checksum) or treat the stream as truncated (`ERR_ZPARQL_STREAM_TRUNCATED`).

---

## Error Boundaries & Exit Codes

The Query Subsystem adheres to fail-closed error handling semantics:

| Error Condition | CLI Exit Code | Handling Behavior |
|---|---|---|
| Query Syntax Error | `1` | Reports parse failure with exact line and column numbers. |
| Query Planning Failure (`--explain` or execute) | `1` | Fails closed; does not emit a partial physical plan. |
| Missing Query Argument | `1` | Fails closed with syntax hints and usage instructions. |
| Non-Existent Input File | `1` | Reports file not found error before storage traversal. |
| Stdin Read Error | `1` | Fails closed if stream terminates unexpectedly. |
| Canceled Context | `1` | Cleanly aborts execution without corrupting graph index. |
| Clean Execution (0 or N rows) | `0` | Returns tabular, JSON, visual, or `--explain` plan output cleanly. |

---

## Verification & Statement Coverage Invariant

The Query Subsystem conforms to strict quality, hygiene, and verification gates:

### Mandatory Statement Coverage Threshold
- **Coverage Floor**: Statement coverage across `cmd/zqk/query` must remain strictly **>= 85.0%**.
- **Verified Coverage**: Currently elevated to **98.5%** of statements across `query.go`, `repl.go`, and `visualizer.go`.

### Engineering Invariants
1. **Zero Swallowed Errors**: No error return may be discarded with `_ = ...`. All error returns must be checked explicitly (`if err != nil` or `require.NoError`).
2. **Deterministic Storage Teardown**: In all tests initializing temporary kernels, `cli.UnregisterStorageForProjectRoot(tempRoot)` must be registered in `t.Cleanup` to guarantee no open file descriptors or cached storage handles linger.
3. **Function Length Constraint**: All test and operational functions are strictly bounded to <= 100 lines.
4. **Open-Core Payload Conformance**: No internal nanosecond kernel identifiers are hardcoded in documentation or sample scripts; canonical demo identifiers (e.g. `PRI-DEMO-001`) are used exclusively.

### Verification Execution Commands

```bash
# Run focused unit test suite
ZQK_ALLOW_FOREGROUND_GO_TEST=1 go test -v -timeout 30s ./cmd/zqk/query -run 'TestCycle138'

# Run full package test coverage report
ZQK_ALLOW_FOREGROUND_GO_TEST=1 go test -cover -timeout 90s ./cmd/zqk/query
```
