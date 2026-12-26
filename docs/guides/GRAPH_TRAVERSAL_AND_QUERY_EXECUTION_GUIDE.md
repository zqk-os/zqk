# Knowledge Graph Traversal & Query Execution Subsystem Guide (`pkg/traversal`)

## 1. Executive Summary & Architectural Overview

The `pkg/traversal` subsystem delivers the declarative graph query compilation, cost-based planning, cycle-safe graph traversal, and bounded result streaming engine within the ZQK Knowledge Kernel.

As the ZQK Knowledge Graph scales across diverse ontological planes (goals, requirements, test cases, backlog items, runtime components, and policies), human operators and autonomous AI agents require an expressive, low-overhead query language to navigate complex multi-hop relationships without writing imperative traversal loops.

The query engine implements **ZPARQL** (ZQK Pattern Action Relational Query Language)—a declarative, Cypher-inspired graph pattern matching DSL tailored for knowledge graphs. Normative contracts live in `SPEC-ZPARQL-QUERY-PLANNER` and `SPEC-ZPARQL-INDEXED-QUERY-PLANNER`; the CLI binding is [ADR: Indexed QueryPlanner CLI Contract](../architecture/ADR_ZPARQL_INDEXED_QUERY_PLANNER_CLI_CONTRACT.md). The subsystem is engineered around three foundational pillars:

1. **Cycle-Safe Graph Traversal:** In-memory, bounded depth-first search (DFS) equipped with local branch path trackers and global visited sets, preventing infinite recursion on cyclic and self-referencing relationship graphs (fail-closed depth / cycle guards).
2. **Cost-Based Query Optimization:** Physical execution planning that differentiates between $O(1)$ indexed key lookups (`IndexSeek`) and kind scans (`KindScan`), with predicate **pushdown** into candidate discovery so matched work stays **$O(K)$**.
3. **Bounded Reactive Streaming:** Streaming chunk producer-consumer pipelines that stream tabular projections across bounded channels with checksum validation and end-of-stream guarantees.

**CLI invariant:** `zqk query` MUST execute via indexed **QueryPlanner** physical plans (`IndexSeek` / `KindScan` / `EdgeExpand` + pushdown) before projection—never a planner-free full-graph scan when an id or kind index is available.

```mermaid
flowchart TD
    Query["ZPARQL Query String"] --> Lexer["Lexer (Token Stream)"]
    Lexer --> Parser["AST Parser (QueryAST)"]
    Parser --> Planner["Query Planner / Cost Optimizer"]
    Planner --> Exec["Query Executor / Traversal Engine"]
    Exec --> Index["In-Memory GraphIndex"]
    Exec --> Streamer["Stream Producer (Chunked Frames)"]
    Streamer --> Consumer["Stream Consumer (Integrity Verification)"]
    Consumer --> Tabular["Tabular QueryResult"]
```

---

## 2. Component Topology & Subsystem Boundaries

The subsystem is decoupled into modular layers operating in harmony:

```mermaid
graph TD
    subgraph Frontend["Compilation & Parsing"]
        LexerComponent["Lexer<br/>(unicode tokens, comments, escapes)"]
        ParserComponent["Parser<br/>(patterns, predicates, returns, order by)"]
        ASTComponent["QueryAST<br/>(PathPattern, Expr, ProjectionItem)"]
    end

    subgraph Optimization["Planning & Physical Engine"]
        PlannerComponent["QueryPlanner<br/>(IndexSeek, KindScan, Pushdown)"]
        IndexComponent["GraphIndex<br/>(Forward & Backward Adjacency)"]
        EngineComponent["TraversalEngine<br/>(Cycle Guards & Depth Bounds)"]
    end

    subgraph Runtime["Execution & Streaming"]
        ExecutorComponent["QueryExecutor<br/>(Path Solving, Filter, Aggregates)"]
        HashJoinComponent["Hash-Join Coordinator<br/>(Smaller-Set Build / Probe)"]
        StreamingComponent["StreamProducer / StreamConsumer<br/>(Chunk Frames & Checksums)"]
    end

    Frontend --> Optimization
    Optimization --> Runtime
```

### Component Roles

- **Lexer (`lexer.go`):** Tokenizes ZPARQL syntax, handling single-line (`//`, `--`) and multi-line (`/* */`) comments, arrow tokens (`<-`, `->`, `-`), the comparison and logical operators listed under ZPARQL Operator Coverage, numeric literals, and escape sequences in string literals.
- **Parser (`parser.go`):** Compiles the token stream into a structured `QueryAST`. Validates clause ordering (`MATCH`, optional `WHERE`, optional `OPTIONAL MATCH`, optional `WHERE` if unused, optional `WITH`, then `RETURN ... ORDER BY`, then `LIMIT`/`OFFSET`/`SKIP` in either order, then optional `UNION` arms). A query may also start with `UNWIND` of a non-empty list literal `AS` a variable, then `RETURN` or `MATCH`. After `UNWIND`, `MATCH` **MUST** bind each list element onto the MATCH rows. After `MATCH` (and optional `WHERE` / `OPTIONAL MATCH` / `WITH`), `UNWIND` of a non-empty list literal **MUST** bind each element onto the MATCH rows. Verifies that projected variables are bound, and enforces valid depth bounds.
- **AST Nodes (`ast.go`):** Defines immutable expression trees including `ComparisonExpr`, `LogicalExpr` (AND/OR/XOR), `NotExpr`, and `ExistsExpr` for existential sub-queries.
- **Graph Index (`planner.go`):** Read-write locked thread-safe adjacency index maintaining forward and backward edge maps by relationship name, as well as an index of entity kinds.
- **Query Planner (`planner.go`):** Generates physical execution operators (`PhysicalOperator`, `PhysicalPlan`) calculating estimated costs, selecting index seeks when start IDs are present, and pushing down predicate filters.
- **Traversal Engine (`planner.go`):** Executes depth-bounded, cycle-safe DFS traversal across the graph index with strict recursion caps.
- **Query Executor (`executor.go`):** Coordinates multi-pattern path solving, applies `OPTIONAL MATCH` left-preserving hops, evaluates WHERE predicate filters after optional expansion, concatenates distinct `UNION` arm rows, expands `UNWIND` list literals into one row per element, evaluates the predicates and projection functions listed under ZPARQL Operator Coverage, performs in-memory hash joins, runs aggregate projections (`COUNT`, `COLLECT`), handles sorting (`ORDER BY`), and enforces `LIMIT`/`OFFSET` slicing.
- **Streaming Pipeline (`streaming.go`):** Encapsulates result sets into sequenced chunks (`ChunkFrame`), prefaces them with projection headers (`HeaderFrame`), and terminates with an integrity-checked trailer (`TrailerFrame`).

---

## ZPARQL Operator Coverage

- **Comparison operators:** `=`, `!=`, `<`, `<=`, `>`, `>=`, `CONTAINS`, `IN`, `STARTS WITH`, `ENDS WITH`, `IS NULL`, `IS NOT NULL`, `IS EMPTY`, `IS NOT EMPTY`, and `=~`.
- **String predicates:** `STARTS WITH` keeps string-prefix matches, `ENDS WITH` keeps string-suffix matches, `CONTAINS` keeps substring matches, and `=~` keeps full-string regex matches. Non-string operands fail closed.
- **Null and empty predicates:** `IS NULL` keeps missing-or-null properties, `IS NOT NULL` keeps present non-null properties, `IS EMPTY` keeps missing, null, or empty properties, and `IS NOT EMPTY` keeps present non-empty properties.
- **Logical operators:** `AND`, `OR`, `XOR`, and `NOT` use three-valued logic. `XOR` keeps rows where exactly one side is true; an unknown side, such as an unmatched `OPTIONAL MATCH` right-hand variable, makes the result unknown and excludes the row.
- **UNWIND composition:** `MATCH` then `UNWIND`, and `UNWIND` then `MATCH`, bind each list element onto the MATCH rows.
- **Projection functions:** `CASE WHEN` projects the matching `THEN` or `ELSE` value, and `coalesce` projects the first non-null argument.

These predicates are evaluated as residual `WHERE` filters; only `=` equalities under `AND` reach `KindScan`/`IndexSeek` seeds.

---

## 3. ZPARQL Pattern Grammar & AST Transformations

### Syntax Structure

ZPARQL queries declare graph pattern topology with Cypher-like ASCII-art conventions:

```cypher
MATCH (g:Goal)-[r:rel*1..3]->(t:Task)
WHERE g.status = "active" AND NOT (t.priority < 2)
RETURN g.title AS goal_title, t.title AS task_title, t.priority
ORDER BY t.priority DESC, t.title ASC
LIMIT 25 OFFSET 0
```

### Pattern Matching Rules

1. **Node Patterns:** `(variable:Kind {property: "literal"})`
   - Variable binding is optional for anonymous nodes: `(:Kind)`.
   - Kind is optional for wildcards: `(n)`.
   - Inline property filters enforce exact equality matching during candidate discovery.

2. **Edge Patterns:** `-[variable:rel*min..max]->`
   - **Outgoing Direction:** `-[r:rel]->` (target must be child/successor).
   - **Incoming Direction:** `<-[r:rel]-` (target must be parent/predecessor).
   - **Undirected / Bidirectional:** `-[r:rel]-` (traverses both incoming and outgoing edges).
   - **Variable Depth Quantifier:** `*min..max` (e.g. `*1..3`), fixed depth `*depth`, or open lower bound `*..max`.

3. **Filter Expressions (WHERE):**
   - Supports binary comparisons: `=`, `!=`, `<`, `<=`, `>`, `>=`, `CONTAINS`, `IN [literal_list]`, `STARTS WITH`, `ENDS WITH`, `=~`. `CONTAINS`, `STARTS WITH`, `ENDS WITH`, and `=~` require string operands and fail closed otherwise. `=~` is a full-string match; invalid patterns fail closed.
   - Supports null checks: `IS NULL` keeps rows whose property is missing or null. `IS NOT NULL` keeps rows whose property is present and non-null.
   - Supports empty checks: `IS EMPTY` keeps rows whose property is missing, null, or empty. `IS NOT EMPTY` keeps rows whose property is present and non-empty.
   - Supports composite boolean logic: `AND`, `OR`, `XOR`, parenthesized grouping, and unary `NOT`. `XOR` keeps rows where exactly one combined predicate is true.
   - Supports structural existential subqueries: `EXISTS ((a)-[:rel]->(b))`.

4. **Projection & Aggregation (RETURN):**
   - Supports raw variables `RETURN a`, field dereferences `RETURN a.title`, aliases `RETURN a.title AS name`, `CASE WHEN ... THEN ... ELSE ... END`, `coalesce` of the first non-null argument, and string, number, boolean, and null literal projections such as `RETURN "literal"`. Malformed literal projections fail closed. List and map literal projections are out of scope.
   - Supports `RETURN DISTINCT` for deduplicating result rows.
   - Aggregate functions: `COUNT(*)`, `COUNT(var.field)`, `COLLECT(var.field)`, `MIN(var.field)`, `MAX(var.field)`.

---

## 4. Query Planning & Physical Execution

The query planner inspects the input query spec and selects the optimal physical operator path to minimize memory allocations and node evaluations.

```mermaid
flowchart TD
    QuerySpec["QuerySpec"] --> HasStart{"StartID Specified?"}
    HasStart -->|"Yes"| Seek["IndexSeek Operator<br/>Cost: 1"]
    Seek --> HasRel{"Relation Specified?"}
    HasRel -->|"Yes"| Expand["EdgeExpand Operator<br/>Cost: 3"]
    HasRel -->|"No"| DirectSeek["Root = IndexSeek<br/>Cost: 1"]
    HasStart -->|"No"| HasKind{"TargetKind Specified?"}
    HasKind -->|"Yes"| Scan["KindScan Operator<br/>Cost: 5"]
    HasKind -->|"No"| Error["Error: Unspecified Target"]
```

### Cost Optimization Heuristics

1. **Indexed Key Seeks ($O(1)$):** When `StartID` is provided, the planner anchors traversal at a single node ID using direct hash-table retrieval, avoiding full node enumeration.
2. **Predicate Pushdown:** Field filters declared in `FieldFilters` or inline node pattern filters are evaluated during candidate discovery (`findCandidateNodes`), pruning unviable branches before edge expansion occurs.
3. **Edge Expand Optimization:** Forward (`forwardEdges[sourceID][relation]`) and backward (`backwardEdges[targetID][relation]`) adjacency lookups run in constant time ($O(1)$), allowing rapid degree evaluation.

---

## Property Predicate Pushdown Semantics

This section binds the planner flag and executor seed path for property equality pushdown (see also the [CLI Query Subsystem Guide](./CLI_QUERY_SUBSYSTEM_GUIDE.md) and the [Indexed QueryPlanner ADR](../architecture/ADR_ZPARQL_INDEXED_QUERY_PLANNER_CLI_CONTRACT.md)).

| Concern | Contract |
|---------|----------|
| Seed equality | Property equality on the first node pattern **MUST** be enforced in IndexSeek/KindScan candidate selection (`findCandidateNodes` / `nodeMatches`) |
| Early rejection | Nodes that fail equality **MUST NOT** enter `EdgeExpand` path bindings |
| `PushdownDone` | `PhysicalPlan.PushdownDone` / `pushdown_done` is **true** iff the plan recorded property filters on the seed seek/scan (`FieldFilters` non-empty for the traversal planner); otherwise **false** |
| Residual `WHERE` | `filterBindings` **MAY** still evaluate non-pushable `WHERE` trees after path solving; residuals are allowed and expected for non-equality / multi-var expressions |
| Anti-pattern | Relying solely on post-expand `filterBindings` for seed property equality violates the pushdown contract |

```text
MATCH (b:backlog_item {status: "planned"})-[:criteria]->(c)
WHERE c.priority = "high" OR EXISTS ((b)-[:depends_on]->())
```

Here `{status: "planned"}` **MUST** push into KindScan seeds (`PushdownDone=true` when recorded). The `WHERE` clause may remain residual if parts are not seed-local equality.

---

## 5. Traversal Mechanics & Cycle Safety Invariants

Knowledge graphs frequently feature mutual dependencies, bidirectional links, and circular references. Without explicit safeguards, recursive DFS or BFS traversals can cause stack overflow crashes or infinite loops.

```mermaid
sequenceDiagram
    participant Engine as TraversalEngine
    participant Path as currentPath (Branch Set)
    participant Visited as visitedGlobal (DAG Set)
    participant Index as GraphIndex

    Engine->>Path: Add startNodeID
    Engine->>Visited: Add startNodeID
    loop For each Neighbor in OutEdges(currID, rel)
        alt Neighbor in currentPath
            Engine->>Engine: Set CycleDetected = true (Skip Branch)
        else Neighbor in visitedGlobal
            Engine->>Engine: Skip (Already Processed in DAG)
        else Depth > MaxDepth
            Engine->>Engine: Fail-Closed ErrCyclicRecursionExceeded
        else Unvisited Valid Node
            Engine->>Visited: Mark Visited
            Engine->>Path: Push Node
            Engine->>Engine: Recurse DFS(depth + 1)
            Engine->>Path: Backtrack (Delete Node)
        end
    end
```

### Invariants Enforced During Traversal

1. **Cycle Detection Invariant:** The traversal engine tracks the active call branch using an in-memory set (`currentPath`). If a neighbor is encountered that already exists in `currentPath`, `CycleDetected` is flagged, and the cyclic edge is safely skipped without recursing.
2. **DAG Deduplication:** Nodes already visited in other branches are recorded in `visitedGlobal`. This guarantees linear time complexity across Directed Acyclic Graphs (DAGs) rather than exponential tree-expansion paths.
3. **Fail-Closed Depth Bound:** If recursion depth exceeds `MaxDepth` (defaulting to 16 if unspecified), traversal immediately aborts and returns `ErrCyclicRecursionExceeded`, protecting host resources against malicious queries.
4. **Context Cancellation Propagation:** Every traversal step and pattern matching iteration checks `ctx.Done()`, yielding control immediately upon timeout or operator abort.

---

## 6. Hash Join Coordinator & Streaming Pipelines

### Indexed Hash Joins

When multiple path patterns are joined (e.g. `MATCH (a)-[:rel1]->(b), (b)-[:rel2]->(c)`), the subsystem uses an indexed hash join:

```mermaid
flowchart LR
    SetA["Binding Set A"] --> Compare{"len(A) > len(B)"}
    SetB["Binding Set B"] --> Compare
    Compare -->|"True"| BuildB["Build Hash Index on Set B (Smaller)"]
    Compare -->|"False"| BuildA["Build Hash Index on Set A (Smaller)"]
    BuildB --> ProbeA["Probe with Set A (Larger)"]
    BuildA --> ProbeB["Probe with Set B (Larger)"]
    ProbeA --> Joined["Joined Result Bindings"]
    ProbeB --> Joined
```

- **Linear Complexity:** Building the hash index on the smaller set and probing with the larger set ensures $O(|A| + |B|)$ performance rather than $O(|A| \times |B|)$ Cartesian degradation.
- **Compound Join Keys:** When multiple variables are shared across patterns, keys are serialized with a null byte delimiter (`\0`) to avoid collision between distinct field boundaries.
- **Cartesian Fallback:** If two patterns share zero variables, a cross-product is generated.

### Reactive Streaming Protocol

The streaming subsystem (`pkg/traversal/streaming.go`) streams large query results without accumulating full datasets in memory:

```mermaid
sequenceDiagram
    participant P as StreamProducer
    participant Ch as Bounded Channel
    participant C as StreamConsumer

    P->>Ch: HeaderFrame (columns, types, query hash)
    C->>Ch: Read HeaderFrame (Initialize schema)

    loop Chunks (ChunkSize)
        P->>Ch: ChunkFrame (sequence = N, records)
        C->>Ch: Read ChunkFrame (Assert sequence == expected)
    end

    P->>Ch: TrailerFrame (total_records, checksum, EOS_FINALIZED)
    C->>Ch: Read TrailerFrame (Verify count & SHA-256 checksum)
    Note over C: Finalized = true
```

### Stream Integrity Invariants

- **Fail-Closed Sequence Validation:** If a chunk arrives out of order or with a sequence gap, consumption fails with `ErrStreamSequenceGap`.
- **Premature Channel Closure:** If the channel closes before receiving the `TrailerFrame`, the stream is rejected with `ErrStreamTruncated`.
- **End-to-End Cryptographic Checksum:** The `TrailerFrame` computes a deterministic SHA-256 digest over sorted record identifiers. The consumer verifies the checksum and record count against received records; any mismatch returns `ErrStreamChecksumMismatch`.

---

## 7. Operational CLI Recipes

The traversal subsystem powers the primary query commands in the ZQK CLI:

### 1. Basic Graph Traversal
Query all active tasks linked to a high-level goal:
```bash
zqk query "MATCH (g:goal)-[r:child_of]->(t:task) WHERE g.status = 'active' RETURN g.title, t.title, t.status"
```

### 2. Multi-Hop Traversal with Depth Quantifiers
Traverse up to 3 hops of dependency relationships:
```bash
zqk query "MATCH (a:task)-[r:depends_on*1..3]->(b:task) RETURN a.title AS blocker, b.title AS blocked"
```

### 3. Aggregations & Group Summaries
Compute task distributions per status category:
```bash
zqk query "MATCH (t:task) RETURN t.status, COUNT(t.id) AS total ORDER BY total DESC"
```

### 4. Interactive Console & Path Visualization
Launch the interactive ZPARQL REPL with ASCII edge path visualization:
```bash
zqk query --interactive --visualize
```

---

## 8. Verification & Subsystem Quality Invariants

The `pkg/traversal` package adheres to strict quality metrics enforced in automated continuous integration:

- **Statement Coverage Floor:** Minimum 85.0% statement test coverage across all package routines.
- **Zero Swallowed Errors:** All error channels and return values are explicitly asserted; unhandled error assignments (`_ = ...`) are prohibited.
- **AST Verification:** Every grammar specification change must conform to `SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR` validated via `zparql_spec_test.go`.
- **Planner Spec Conformance:** `SPEC-ZPARQL-QUERY-PLANNER` and `SPEC-ZPARQL-INDEXED-QUERY-PLANNER` remain the source of truth for IndexSeek/KindScan selection, predicate pushdown, $O(K)$ inspection bounds, and cycle/depth negatives.
- **Cycle Safety Proofs:** Unit test suites verify terminating behavior on 3-node cycles, self-loops, and deep hierarchy trees.
