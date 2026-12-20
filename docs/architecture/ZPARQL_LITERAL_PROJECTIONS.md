# Architecture: ZPARQL Literal Projections

- **Status:** Accepted architecture guide
- **Date:** 2026-12-19
- **Normative spec:** [`SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR.md`](../specs/SPEC-ZPARQL-GRAPH-TRAVERSAL-GRAMMAR.md)
- **Surface:** `pkg/traversal` parser, projection AST, and query executor behind `zqk query`

## Context

`RETURN "literal"` previously failed closed with `ERR_ZPARQL_SYNTAX_ERROR` and the diagnostic `invalid projection expression "literal"`. A projection item could name a variable, a property, an aggregate, or a `CASE` expression, but a scalar literal was rejected before execution.

## Decision

`RETURN` projects string, number, boolean, and null literals. The grammar production `projection_item` includes `literal`, where `literal` is a string literal, number literal, boolean literal, or null literal.

```zparql
MATCH (b:backlog_item)
RETURN "literal", 42, true, null
LIMIT 1;
```

### Parsing

The parser accepts a scalar literal in a projection item and records it on `ProjectionItem` with `is_literal` set and the decoded value in `literal`. The flag distinguishes a null literal from a projection that carries no literal. An optional `AS` identifier becomes the output column name.

Without an alias, the output column name is the literal text. A string literal keeps double quotes in that column name, including when the query wrote the string with single quotes. Number, boolean, and null literals use the text as written.

### Execution

Projection emits the literal value once for each input row. The same literal value is emitted beside aggregate results and for each element produced by `UNWIND`. A literal projected by `WITH` and named by an alias is available to the following `RETURN` under that alias. `RETURN DISTINCT` deduplicates rows whose literal values are equal.

When the `MATCH` produces no rows, a literal projection produces no rows. The column headers remain present.

### Fail-closed boundaries

Malformed literal projections return `ERR_ZPARQL_SYNTAX_ERROR`. This includes:

- an unclosed string literal;
- a number that does not match the number-literal grammar, such as `1.2.3` or `1.`;
- an integer outside the supported integer range;
- a literal projection whose `AS` clause has no identifier alias;
- a literal followed by another expression without a separating comma.

List literals and map literals are out of scope as projections and fail closed.

## Package boundaries

Parsing, the projection AST, and evaluation stay inside `pkg/traversal`. The CLI passes the query string to that package and formats the returned rows. No host-specific formatting is added to the projection logic.
