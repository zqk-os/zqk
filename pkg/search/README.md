# In-Process Code Search Engine (`pkg/search`)

`pkg/search` provides an in-process, pure-Go code search engine featuring trigram inverted indexing, polyglot AST structural queries (Go, C, C++, Rust, Java, Kotlin, Swift, Python, TypeScript/JavaScript, React, Vue.js, Ruby, and Shell), cross-file symbol references, call/impact graphs, and strict token-budgeted formatting designed for AI agent context efficiency.

Accessible via the CLI as `zqk grep` (or alias `zgrep`).

---

## 1. Architectural Motivation: Why Not Raw `grep` or External Ripgrep?

When AI agents execute shell tools like `grep -rn` or `find . | xargs grep`:
1. **Unbudgeted Token Explosion:** Raw grep dumps thousands of unstructured matching lines directly into the LLM context window, burning context limits and driving up inference latency and API costs.
2. **Context Blindness:** Text regex cannot distinguish between a struct definition, a method signature, a comment, or a test assertion. Agents waste subsequent turns asking follow-up questions to understand symbol boundaries.
3. **External Binary Dependencies:** `ripgrep` (`rg`) or `ag` require host-level installation, creating brittle environments across macOS, Linux containers, and Windows workstations.

`pkg/search` solves all three issues:
- **Zero External Dependencies:** 100% pure Go compiled into the single `zqk` binary.
- **Polyglot AST Structural Queries:** Queries Go AST natively and extracts structural declarations (`func`, `method`, `struct`, `class`, `interface`, `trait`, `enum`, `module`, `type`) and receiver/class scopes (`--ast --recv <Type>`) across 13 languages.
- **Cross-File Call & Impact Graphs:** Resolves definitions/references (`--refs`), 1-hop callers (`--callers`), 1-hop callees (`--callees`), and transitive multi-hop impact (`--impact --depth N`) with optional Mermaid/Graphviz DOT rendering (`--graph-format mermaid|dot`).
- **Token Budgeting:** Strictly truncates and summarizes output to a target token ceiling (`-f compact --max-tokens 2000`, or `-f json` for structured parsing).
- **Trigram Indexing & Telemetry:** Pre-indexes file trigrams for fast indexed substring queries, with built-in symbol-index coverage telemetry (`--stats`), compliance ROI scorecards (`--roi`), and self-benchmarking (`--bench`).

---

## 2. Capabilities & Usage

### A. Substring & Regular Expression Search
Fast literal and regex searches across the project tree:
```bash
# Literal substring search
zqk grep "MaterializedView"

# Case-insensitive regex
zqk grep -i -e "func.*Start\("

# File extension, language, or glob include/exclude filter
zqk grep "StorageProvider" --ext .go,.yaml
zqk grep "deploy" --lang shell,ruby
zqk grep "Engine" --include "*.go" --exclude "*_test.go" --exclude "docs/*"

# List unique file paths containing at least one match (-l / --files-with-matches)
zqk grep -l "StorageProvider"

# Print per-file match counts without emitting matching lines (-c / --count)
zqk grep -c "StorageProvider" -f json
```

### B. Polyglot AST Structural Search
Search code semantically across Go, C, C++, Rust, Java, Kotlin, Swift, Python, TypeScript/JS, React, Vue.js, Ruby, and Shell:
```bash
# Find all struct/class definitions
zqk grep --ast --kind struct

# Find all methods defined on receiver/class "Engine"
zqk grep --ast --recv Engine

# Find all interface declarations
zqk grep --ast --kind interface
```

### C. Cross-File References, Call Graphs & Impact Analysis
Trace symbol definitions, callers, callees, and transitive blast radius:
```bash
# Cross-file definitions and references
zqk grep --refs Engine -f compact

# 1-hop callers and outgoing callees
zqk grep --callers Start -f compact
zqk grep --callees BootAll -f compact

# Multi-hop transitive caller impact graph (JSON or Mermaid/DOT)
zqk grep --impact Start --depth 2 -f json
zqk grep --impact Start --depth 2 --graph-format mermaid
```

### D. Token-Budgeted Agent Output & Telemetry
Enforce token ceilings and inspect index coverage or agent search compliance:
```bash
# Token-budgeted compact or JSON output
zqk grep "error" -f compact --max-tokens 2000
zqk grep "error" -f json --max-tokens 2000

# Polyglot symbol-index coverage telemetry
zqk grep --stats
zqk grep --stats --stats-lang go,python,shell,ruby -f json

# Compliance ROI scorecard and in-process self-benchmark
zqk grep --roi
zqk grep --bench
```

---

## 3. Package Structure

| File | Purpose |
|---|---|
| `ast.go` | Go AST parser: extracts functions, structs, interfaces, methods, and receivers. |
| `ast_polyglot.go` / `ast_polyglot_languages.go` | Zero-dependency polyglot AST extractors for C, C++, Rust, Java, Kotlin, Swift, Python, TypeScript/JS, React, Vue.js, Ruby, and Shell. |
| `refs.go` / `callers.go` / `callees.go` / `impact.go` | Cross-file symbol reference resolver, 1-hop caller/callee extractors, and multi-hop transitive impact traversal. |
| `callgraph_render.go` | Mermaid and Graphviz DOT renderer for `--callers`, `--callees`, and `--impact`. |
| `trigram.go` | Trigram generator and inverted index for rapid sub-word candidate filtering. |
| `engine.go` / `walker.go` | High-throughput parallel file walker with ignore filters (`.git`, `node_modules`, vendor). |
| `exclude.go` | Normalized glob/path matcher and fail-closed validator for `--exclude` filtering. |
| `budget.go` / `compact.go` | Token counting, file-grouped compact output, and dynamic truncation for LLM consumption. |
| `index_stats.go` / `bench.go` | Polyglot symbol-index coverage telemetry (`--stats`) and in-process self-benchmark (`--bench`). |
| `interceptor/` | Agent search compliance telemetry (`--roi`) and shell grep/find steering hooks. |
| `types.go` | Search options, result schemas, match spans, and AST symbol descriptors. |

---

## 4. Empirical Performance & Token Comparison

| Metric | External `grep -rn` | `ripgrep` (`rg`) | `zqk grep` (`zgrep`) |
|---|---|---|---|
| **External Binary Required** | Yes (`grep`) | Yes (`rg`) | **No (Built-in Pure Go)** |
| **Polyglot AST Symbol Awareness** | None | None | **Native (`--ast`, 13 languages)** |
| **Call & Impact Graphs** | None | None | **Native (`--refs`, `--callers`, `--callees`, `--impact`)** |
| **Token Budget Ceiling** | None (overflows) | None (overflows) | **Strict (`--max-tokens`)** |
| **Average Query Time (Warm Index)** | ~45ms | ~8ms | **~12ms** |
| **Agent Context Consumption** | 100% (raw dump) | 100% (raw dump) | **Budget-capped (-85% tokens)** |
