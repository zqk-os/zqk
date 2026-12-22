# ZPARQL WHERE Comparisons with Bound Variables and Properties

**Requirement:** ZPARQL `WHERE` comparisons accept bound variables and properties on the right-hand side.
**Plan:** ZPARQL WHERE variable comparison support.

## Purpose

`zqk query` evaluates ZPARQL `WHERE` predicates. A comparison whose right-hand side names a bound variable or a property used to fail during parsing with `ERR_ZPARQL_SYNTAX_ERROR: expected literal value`.

```zparql
MATCH (b:backlog_item) WHERE b.id = b.priority_plan_ref RETURN b.id;
MATCH (g:goal) WHERE g.id = x RETURN g.id;
```

The right-hand side of a `WHERE` comparison now accepts a literal, a bound variable, or a property reference. The query keeps the rows whose compared values are equal.

## Syntax

```ebnf
comparison_expr
    = property_ref , comparison_op , ( literal | property_ref | variable_name ) ;
```

Examples:

```zparql
MATCH (b:backlog_item)
WHERE b.id = b.priority_plan_ref
RETURN b.id;

MATCH (b:backlog_item), (g:goal)
WHERE b.priority_plan_ref = g
RETURN b.id, g.id;

MATCH (a:goal), (c:goal)
WHERE a.title = c.title AND a.id != c.id
RETURN a.id, c.id;
```

Literal comparisons keep their previous meaning:

```zparql
MATCH (b:backlog_item) WHERE b.status = "open" RETURN b.id;
```

## Evaluation

- A property on the right-hand side, such as `b.priority_plan_ref`, resolves to that field of the node bound to `b`.
- A bare variable on the right-hand side, such as `g`, resolves to the identifier of the node bound to `g`. Node identifiers are the same values stored in each node's `id` field.
- Equality uses the same value comparison as literal predicates. The operators `!=`, `<`, `<=`, `>`, `>=`, `CONTAINS`, and `STARTS WITH` also evaluate a right-hand reference. `IN` continues to require a list literal.
- Equality predicates whose right-hand side is a reference are not pushed into seed scans as constant filters. The residual `WHERE` filter evaluates them for each row.

## Fail-closed behavior

A right-hand variable that no `MATCH` or `OPTIONAL MATCH` pattern in the same query arm introduces is rejected:

```text
ERR_ZPARQL_UNDEFINED_PROJECTION: variable "x" on the right-hand side of WHERE was never bound in MATCH
```

The same rejection applies to the variable of a right-hand property reference, including references nested under `AND`, `OR`, or `NOT`, and references in a `UNION` arm.

A variable introduced by `OPTIONAL MATCH` is declared. When that optional pattern does not match a row, the variable has no binding and the comparison is unknown. `WHERE` keeps a row only when the predicate is true, so an unknown comparison excludes the row. `NOT` leaves an unknown comparison unknown, including under repeated negation, so `NOT (g.parent_ref = p)` also excludes a row whose optional variable `p` has no binding. `AND` is false when either operand is false, and `OR` is true when either operand is true; otherwise an unknown operand leaves the combination unknown.

Relationship variables can be named in a pattern, but they are not stored as node bindings. A comparison against an unbound relationship binding excludes the row.

## Scope

Comparisons inside projections, including `CASE WHEN`, still require a literal on the right-hand side. `UNWIND` list elements and `WITH` aliases are outside the `WHERE` reference binding rules described here.

## Verification

`pkg/traversal/where_variable_comparison_test.go` covers equality against another property and against a bound variable, comparisons between properties of different variables, and unchanged literal comparisons.

`pkg/traversal/where_variable_comparison_boundary_test.go` covers unbound right-hand variables and properties, nested expressions, union arms, invalid right-hand tokens, unmatched optional variables, negation of unmatched optional comparisons, inequality, and the projection restriction.
