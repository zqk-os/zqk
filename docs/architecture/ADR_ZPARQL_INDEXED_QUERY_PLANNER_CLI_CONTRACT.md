# ADR: Indexed QueryPlanner Physical Plans for `zqk query`

**Status:** Accepted (library planner exists in `pkg/traversal`; CLI path MUST route through it)  
**Date:** December 2026  
**Scope:** `cmd/zqk/query`, `pkg/traversal` QueryPlanner / TraversalEngine, ZPARQL CLI and MCP query surfaces  
**Domain:** Declarative graph query execution complexity, cycle safety, and operator documentation

---

## Context

`zqk query` parses ZPARQL into an AST and executes against an in-memory `GraphIndex`. Historical CLI documentation described a direct `NewQueryExecutor` → path-solver pipeline without stating that every AST MUST compile through the indexed **QueryPlanner** into physical operators (`IndexSeek`, `KindScan`, `EdgeExpand`, predicate pushdown) before projection.

Without that contract:

1. Operators and agents cannot distinguish $O(K)$ indexed seeks from accidental full-graph scans.
2. Cycle and depth guardrails (`VisitedSet`, $D_{\max}$, `ERR_ZPARQL_CYCLIC_RECURSION_LIMIT`) appear optional rather than mandatory.
3. `SPEC-ZPARQL-QUERY-PLANNER` and `SPEC-ZPARQL-INDEXED-QUERY-PLANNER` lack a CLI-facing ADR that binds the specs to the shipped command.

## Decision

`zqk query` (argument, `--file`, stdin, and REPL paths) MUST execute each ZPARQL AST via indexed QueryPlanner physical plans:

| Operator | Selection rule | Complexity intent |
|----------|----------------|-------------------|
| **IndexSeek** | Node pattern binds a concrete `id` | $O(1)$–$O(\log N)$ seed resolve |
| **KindScan** | Kind present without id seed | Scan only that kind’s inverted index |
| **EdgeExpand** | Relationship hops from candidates | Degree-bounded adjacency chase |
| **Filter (pushdown)** | `WHERE` / inline property predicates | Evaluate as close to seed/scan as possible |

Matched subgraph work MUST remain **$O(K)$** (inspections proportional to matched cardinality $K$, not total graph size $N$) whenever an id seed or kind index is available.

Traversal MUST enforce **cycle detection** (active-path / visited tracking) and **depth bounds** (default $D_{\max} = 16$, absolute ceiling enforced fail-closed). Exceeding depth yields `ERR_ZPARQL_CYCLIC_RECURSION_LIMIT`.

Canonical specs (normative):

- [SPEC-ZPARQL-QUERY-PLANNER](../specs/SPEC-ZPARQL-QUERY-PLANNER.md) — planner phases, physical ops, $O(K)$ proof, cycle/depth guards.
- [SPEC-ZPARQL-INDEXED-QUERY-PLANNER](../specs/SPEC-ZPARQL-INDEXED-QUERY-PLANNER.md) — IndexSeek/KindScan/EdgeExpand pushdown contract and recursion negative.

Operator guides: [CLI Query Subsystem Guide](../guides/CLI_QUERY_SUBSYSTEM_GUIDE.md), [Graph Traversal & Query Execution Guide](../guides/GRAPH_TRAVERSAL_AND_QUERY_EXECUTION_GUIDE.md).

## Non-goals

- Redefining portable stream envelopes (`SPEC-ZPARQL-RESULT-STREAMING`).
- Replacing ZPARQL grammar (`SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR`).
- Guaranteeing $O(K)$ for fully unbound wildcard scans with no kind or id anchors (those remain kind- or graph-scoped scans by necessity).

## Consequences

- Docs, CLI help narratives, and docman conformance tests MUST describe planner-backed IndexSeek/KindScan/pushdown execution, not a planner-free executor-only story.
- Functional and boundary suites in `pkg/traversal` / `cmd/zqk/query` prove physical-plan selection and fail-closed depth/cycle behavior; this ADR is the architectural binding for those surfaces.
