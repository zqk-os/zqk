# ADR: Zero-CGO Polyglot AST Call-Graph & Transitive Impact Engine

- **Status:** Accepted
- **Date:** 2026-12-05
- **Area:** `pkg/search`, `cmd/zqk/grep`

## Context

Autonomous coding agents and human engineers working across polyglot repositories need fast, deterministic structural code intelligence beyond raw regex search:

1. **Cross-file definitions & references (`--refs`)**
2. **1-hop incoming callers (`--callers`)**
3. **1-hop outgoing callees (`--callees`)**
4. **Multi-hop transitive impact analysis (`--impact`)**
5. **Machine- and human-readable call-graph exports (Mermaid `flowchart LR` and Graphviz DOT)**

Our priority language matrix spans **9 languages**: **Go, C, C++, Rust, Java, Python, TypeScript, Vue.js (`.vue` SFC), and React (`.tsx`/`.jsx`)**.

Using C-backed parsers (e.g., CGO `tree-sitter` bindings) would break ZQK's single-binary cross-compilation (`goreleaser` across `darwin_arm64`, `darwin_amd64`, `linux_amd64`, `linux_arm64`, `windows_amd64`), increase binary size, and introduce C runtime memory-safety risk.

## Decision

We implement a **pure-Go, zero-CGO polyglot AST & call-graph engine** in `pkg/search` built on four composable layers:

```mermaid
flowchart LR
    A["Trigram & File Filter\n(pkg/search/engine.go)"] --> B["9-Language Declaration & Body Scanner\n(Go go/ast + Polyglot Brace/Indent Scoping)"]
    B --> C["1-Hop Engines\nFindRefs / FindCallers / FindCallees"]
    C --> D["Bounded Cycle-Safe BFS\nFindImpact (default depth=2, max=5)"]
    C --> E["Deterministic Renderers\nMermaid flowchart LR & Graphviz DOT"]
    D --> E
```

### Key Architectural Invariants

1. **Exact Go AST + Deterministic Polyglot Scoping:**
   - Go files use `go/parser` and `go/ast` (`*ast.FuncDecl`, `*ast.CallExpr`, generic `*ast.IndexExpr` / `*ast.IndexListExpr` unwrapping, primitive type conversion filtering).
   - C, C++, Rust, Java, TypeScript, Vue.js (`.vue` `<script>` block extraction), and React (`.tsx`/`.jsx`) use deterministic comment/string/template-literal masking paired with brace-depth body scoping and keyword/declaration-header filtering.
   - Python uses indentation-scoped block extraction with docstring/comment/string masking.
2. **Fail-Closed Validation & Bounded Execution:**
   - Empty or whitespace-only symbols and unsupported language filters fail closed with explicit errors.
   - Multi-hop `FindImpact` enforces bounded BFS depth (default `2`, hard cap `5`), node limits (default `100` with explicit `Truncated` signal), and visited-set cycle safety (`ping <-> pong` mutual recursion terminates deterministically).
3. **Deterministic Ordering & Deduplication:**
   - All results (`RefMatch`, `CallerMatch`, `CalleeEntry`, `ImpactNode`, `CallGraphEdge`) are deduplicated and sorted lexicographically by `(File, Line, Symbol)` so CLI output, JSON payloads, and Mermaid/DOT graphs are byte-for-byte stable across runs and concurrency schedules.
4. **Zero-Conflict Modular File Layout:**
   - `pkg/search/refs.go` — Cross-file symbol definitions and references
   - `pkg/search/callers.go` — 1-hop incoming caller lookup
   - `pkg/search/callees.go` — 1-hop outgoing callee lookup
   - `pkg/search/impact.go` — Multi-hop cycle-safe BFS transitive impact graph
   - `pkg/search/callgraph_render.go` — Deterministic Mermaid & Graphviz DOT renderers

## Consequences

### Positive
- **Zero CGO dependencies:** Preserves fast, reproducible cross-platform releases via `goreleaser`.
- **Token-budgeted agent navigation:** Agents can answer "who calls X?", "what does X call?", and "what breaks if I change X?" in one bounded CLI call instead of reading dozens of files.
- **Race-free & deterministic:** All 5 engine modules pass `go test -race` across all 9 priority languages.

### Trade-offs & Mitigations
- **Heuristic polyglot call resolution vs. full type-checked LSP:** Dynamic dispatch or shadowed identifiers across non-Go languages may include conservative over-approximations. Mitigated by comment/string/docstring masking, declaration-header filtering, self-definition exclusion, and `--lang` / path scoping flags.
