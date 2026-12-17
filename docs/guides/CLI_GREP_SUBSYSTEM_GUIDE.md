# CLI Code Search Subsystem Operational & Architectural Guide

## Overview

The ZQK Code Search Subsystem (`cmd/zqk/grep`, aliased as `zgrep`) provides an ultra-fast, pure-Go in-process code search engine engineered specifically for human pair programmers and autonomous AI agent swarms operating within the **Zen Quantum Kernel**.

In conventional AI coding harnesses, code search routinely relies on external binary forks (e.g. `ripgrep`, `grep`, `find`) or unconstrained shell dumps that flood LLM context windows with tens of thousands of unbudgeted tokens. This introduces brittle environment dependencies, unbounded token burn, and catastrophic context compaction.

The ZQK Code Search Subsystem eliminates these failure modes through four foundational pillars:
1. **Zero External Binaries**: 100% pure-Go native in-process search with persistent trigram indexing across multi-thousand file repositories.
2. **Trigram Inverted Indexing**: Persistent on-disk index cache (`.zqk/cache/search_trigram.idx`) enabling candidate pruning and instant query response.
3. **13-Language Polyglot Zero-CGO AST Semantics**: Pure-Go syntax-tree and structural extractors across 13+ languages (Go, TypeScript/JavaScript, React, Vue.js, Python, Rust, Java, C#, C, C++, Kotlin, Swift, Ruby, PHP, and Shell)—targeting structs, classes, interfaces, traits, functions, and receiver methods without false positives from strings, comments, or documentation.
4. **Token-Budgeted AI Agent Output**: Built-in context budgeting via `--max-tokens`, returning structured JSON or YAML payloads with truncation metadata to protect autonomous agent token limits.

---

## Subsystem Command Taxonomy

The `zqk grep` command group (and alias `zgrep`) provides an integrated suite of options:

| Flag / Option | Short | Type | Default | Description | Example |
|---|---|---|---|---|---|
| `[query]` | - | `string` | - | Literal string, regular expression, or AST symbol pattern | `zqk grep 'Engine'` |
| `[path]` / `--path` | `-p` | `string` | `.` | Target directory or file path to search | `zqk grep 'Engine' pkg/search` |
| `--ignore-case` | `-i` | `bool` | `false` | Case-insensitive matching across text patterns | `zqk grep -i 'wal_subscriber'` |
| `--regex` | `-e` | `bool` | `false` | Treat search query as a Go regular expression | `zqk grep -e 'func.*Start\('` |
| `--word-regexp` | `-w` | `bool` | `false` | Match whole words only, ignoring substring fragments | `zqk grep -w 'Run'` |
| `--ast` | - | `bool` | `false` | Enable polyglot AST structural symbol query mode (Go, C, C++, Rust, Java, Kotlin, Swift, Python, TypeScript, Vue.js, React, Shell, Ruby) | `zqk grep --ast --kind struct` |
| `--kind` | - | `string` | `""` | AST declaration kind (`func`, `method`, `struct`, `interface`, `type`, `var`, `const`) | `zqk grep --ast --kind func` |
| `--recv` | - | `string` | `""` | Filter AST methods by struct receiver or class name | `zqk grep --ast --recv Engine` |
| `--refs` | - | `string` | `""` | Find cross-file definitions and references for a symbol across polyglot AST languages | `zqk grep --refs Engine -f compact` |
| `--callers` | - | `bool` | `false` | Find 1-hop enclosing function/method callers of a symbol across polyglot AST languages | `zqk grep --callers Start -f compact` |
| `--callees` | - | `bool` | `false` | Find 1-hop symbols called by the target symbol across polyglot AST languages | `zqk grep --callees BootAll -f compact` |
| `--impact` | - | `bool` | `false` | Compute multi-hop transitive caller impact graph for a symbol across polyglot AST languages | `zqk grep --impact Start --depth 2 -f json` |
| `--depth` | - | `int` | `2` | Maximum hop depth for `--impact` traversal | `zqk grep --impact Start --depth 3` |
| `--graph-format` | - | `string` | `""` | Render call/impact graph diagram format: `mermaid` or `dot` (with `--callers`, `--callees`, or `--impact`) | `zqk grep --impact Start --depth 2 --graph-format mermaid` |

## Filtering, Formatting, Telemetry & Index Flags

| Flag / Option | Short | Type | Default | Description | Example |
|---|---|---|---|---|---|
| `--max-tokens` | - | `int` | `4000` | Maximum estimated tokens allowed in compact/JSON payload before truncation | `zqk grep 'error' -f compact --max-tokens 2000` |
| `--max-count` | `-m` | `int` | `100` | Maximum number of matching lines returned | `zqk grep -m 10 'Context'` |
| `--context` | `-C` | `int` | `0` | Number of context lines before and after each matching line | `zqk grep -C 2 'Validate'` |
| `--ext` | - | `[]string` | all code | Filter files by extension (e.g. `.go,.yaml`) | `zqk grep --ext .go 'type Client'` |
| `--lang` | - | `[]string` | all | Filter files by language (e.g. `go,python,typescript`) | `zqk grep --lang go,python 'Validate'` |
| `--include` | - | `[]string` | none | Repeatable glob pattern(s) restricting search to matching file paths | `zqk grep --include '*.md' -l 'release'` |
| `--exclude` | - | `[]string` | none | Repeatable glob pattern(s) excluding matching file paths from search | `zqk grep --exclude '*_test.go' 'Engine'` |
| `--format` | `-f` | `string` | `lines` | Output format: `lines` (text), `compact`, `table`, `json`, or `yaml` | `zqk grep 'TODO' -f json` |
| `--compact` | - | `bool` | `false` | Shorthand for `--format compact` (file-grouped output without JSON envelope) | `zqk grep --compact 'Engine'` |
| `--files-with-matches` | `-l` | `bool` | `false` | Print only unique file paths containing at least one match | `zqk grep -l 'Engine'` |
| `--count` | `-c` | `bool` | `false` | Print per-file match counts without emitting matching lines | `zqk grep -c 'Engine'` |
| `--stats` | - | `bool` | `false` | Display polyglot symbol-index coverage telemetry (per-language file counts, symbol counts, and coverage percentages) | `zqk grep --stats -f json` |
| `--stats-lang` | - | `string` | `""` | With `--stats`, filter telemetry by comma-separated languages (e.g. `go,python,typescript`) | `zqk grep --stats --stats-lang go,python -f json` |
| `--roi` | - | `bool` | `false` | Display zgrep compliance ratio and estimated token savings ROI scorecard | `zqk grep --roi` |
| `--min-compliance` | - | `float` | `0` | With `--roi`, fail closed if zgrep compliance ratio is below this percentage (`0`–`100`) | `zqk grep --roi --min-compliance 85` |
| `--repos` | - | `[]string` | current | With `--roi`, aggregate compliance telemetry across multiple repository root paths | `zqk grep --roi --repos /repo/a,/repo/b` |
| `--since` | - | `string` | `""` | With `--roi`, filter telemetry to events within a rolling window (e.g. `7d`, `24h`, or RFC3339 timestamp) | `zqk grep --roi --since 7d` |
| `--reindex` | - | `bool` | `false` | Force re-indexing of candidate files and update trigram cache | `zqk grep --reindex` |
| `--bench` | - | `bool` | `false` | Instant in-process self-benchmark: raw search vs token-budgeted zgrep on this repo | `zqk grep --bench "func "` |
| `--hidden` | - | `bool` | `false` | Include dotfiles and hidden directories in search | `zqk grep --hidden 'config'` |
| `--vendor` | - | `bool` | `false` | Include `vendor/` directories in search | `zqk grep --vendor 'Client'` |
| `--use-index` | - | `bool` | `true` | Utilize persistent trigram index cache if available | `zqk grep --use-index=false 'raw'` |

---

## Core Architecture

```mermaid
flowchart TD
    subgraph ClientPlane["Execution Plane (Human Developer & AI Agents)"]
        CLI["CLI Command Invocations<br/>(zqk grep / zgrep)"]
    end

    subgraph SearchEngineSubsystem["Search Engine Subsystem (cmd/zqk/grep & pkg/search)"]
        Parser["parseGrepOptions<br/>Flag parsing, token cap defaults, path resolution"]
        Engine["Search Engine Core (search.Engine)"]
        TrigramIndex["Trigram Inverted Index Cache<br/>(.zqk/cache/search_trigram.idx)"]
        ASTScanner["Polyglot Zero-CGO AST Registry<br/>(13+ languages: Go, TS/JS, React, Vue, Python,<br/>Rust, Java, C#, C/C++, Kotlin, Swift, Ruby, PHP, Shell)"]
        LineScanner["Pure-Go Regex & Literal Scanner"]
        TokenBudgeter["Token Budgeting & Truncation Engine"]
        Renderer["Result Serializer<br/>(Text Lines, Indented JSON, YAML)"]
    end

    subgraph RepositoryFilesystem["Local Repository Workspace"]
        Files["Polyglot Source Files, Specs, Documentation"]
        CacheStore[".zqk/cache/"]
    end

    CLI --> Parser
    Parser --> Engine
    Engine -->|Cache Check / Invalidate| TrigramIndex
    TrigramIndex <--> CacheStore
    Engine -->|Structural Symbol Query| ASTScanner
    Engine -->|Literal / Regex Query| LineScanner
    ASTScanner --> Files
    LineScanner --> Files
    ASTScanner --> TokenBudgeter
    LineScanner --> TokenBudgeter
    TokenBudgeter --> Renderer
    Renderer --> CLI
```

## 1. Pure-Go In-Process Search Engine

Traditional command-line developer tools rely on fork-exec calls to shell out to `grep` or `ripgrep`. In containerized, sandboxed, or embedded environments where foreign binaries are missing or restricted, those external tools immediately fail. 

ZQK implements its search engine natively in Go:
- **Zero Process Fork Overhead**: Searches execute within the active CLI runtime process, eliminating subprocess initialization latency and OS pipeline buffering.
- **Predictable Memory Footprint**: Streamed file reading and memory-mapped candidate scans ensure negligible memory churn, even across large codebases.
- **Cross-Platform Parity**: macOS, Linux, and Windows execute the exact same search logic, path normalizations, and AST parsing semantics.

## 2. Trigram Inverted Index Cache (`.zqk/cache/search_trigram.idx`)

To keep warm search lookups fast on repeated invocations:
- When a search runs with `--use-index=true` (the default), the engine evaluates 3-gram occurrences across indexed files.
- The index maps 3-byte character sequences to candidate file lists, enabling instantaneous file candidate pruning before inspecting file contents.
- The cache is automatically persisted at `.zqk/cache/search_trigram.idx`.
- Developers and agents can force a cache refresh at any time via `zqk grep --reindex`.
- Use `zqk grep --bench <query>` (and `-f json`) for an instant side-by-side raw vs budgeted search proof on the local tree; `zqk grep --reindex -f json` emits cold-index build telemetry.

## 3. Polyglot Zero-CGO AST Structural Parsing (13+ Languages)

AI agents and software engineers frequently require exact architectural symbol lookups rather than fuzzy string matches. Searching for `func Start(` or `class Engine` with regular expressions can produce hundreds of false matches across comments, test fixtures, string constants, and markdown documentation.

The zero-CGO `ASTExtractorRegistry` in `pkg/search` delivers pure-Go structural symbol extraction across **13+ languages** (Go, TypeScript/JavaScript, React, Vue.js, Python, Rust, Java, C#, C, C++, Kotlin, Swift, Ruby, PHP, and Shell) with no external parser or CGO dependencies:
- **Type & Class Declarations**: `--ast --kind struct` (or `class`, `interface`, `trait`, `enum`, `type`) matches declarations across languages using ergonomic cross-language kind aliases.
- **Method Receiver / Class Binding**: `--ast --recv <Type>` filters methods belonging specifically to a Go receiver, Python/TypeScript/Java/C#/Ruby class, or Rust `impl` target.
- **Function Declarations**: `--ast --kind func` (or `--kind method`) isolates callable declarations across any supported language; filter with `--lang go,python,typescript,rust`.
- **Zero Comment / String False Positives**: Code enclosed in comments or string/docstring literals is masked before structural extraction. See [Polyglot AST Grep Guide](./POLYGLOT_AST_GREP_GUIDE.md) for the full language and symbol matrix.

## 4. Token-Budgeted AI Agent Output

Unbounded search results are the primary cause of context blowout and context window degradation when AI agents interact with codebases.

The ZQK Code Search Subsystem integrates deterministic token estimation:
- **Token Estimation Heuristic**: Evaluates character length and token boundary approximations across file names, match content, and line numbers.
- **Hard Ceiling Enforcement**: When `--max-tokens` is specified (or defaults to `4000` when `-f json` is used), matches are accumulated until the ceiling is approached.
- **Auditable Truncation State**: If the total matches exceed the token budget, the output payload sets `"truncated": true` and `"truncate_reason": "max_tokens"`. AI agents can inspect these metadata fields and refine their queries without suffering conversational truncation.

## 5. Live Compliance Telemetry & Zero-Pollution Boundary

When running inside an initialized ZQK repository (both `.zqk/` and `.zqk/process/` directories present), native `zqk grep` (CLI) and `zqk_grep` (MCP) searches automatically record `zgrep_compliant` token-savings events:
- **Compliance Log**: Appends structured JSONL records to `.zqk/logs/zgrep_compliance.jsonl` without altering or bloating command stdout/JSON payloads.
- **Ambient Metrics Rollup**: Atomically updates `.zqk/state/ambient/metrics-rollup.json` with live search invocation counts, compliance ratio, and estimated tokens saved while preserving existing ambient wave fields (`command_errors`, `audit_events_count`, `ghost_ref_count`, `system_check_issues`).
- **Executive Reporting**: Live token savings and ambient metrics surface immediately in `zqk grep --roi`, `zqk reports roi`, and `zqk workflow whats-next`.
- **Zero-Pollution Brownfield Boundary**: In uninitialized repositories (missing `.zqk/` or `.zqk/process/`), `zqk grep` and `zqk_grep` never create `.zqk/` directories or write telemetry files to disk.

---

## Operational Usage Recipes & Common Patterns

### Recipe 1: Basic Literal and Case-Insensitive Search

```bash
# Literal substring search across repository
zqk grep 'MaterializedView'

# Case-insensitive search across a specific package
zqk grep -i 'wal_subscriber' pkg/storage
```

### Recipe 2: Regular Expression and Word Matching

```bash
# Regex search targeting function headers
zqk grep -e 'func.*Start\('

# Exact word boundary search
zqk grep -w 'Run' cmd/zqk
```

### Recipe 3: Polyglot AST Structural Symbol Queries (13+ Languages)

```bash
# Discover struct/class definitions across all supported languages
zqk grep --ast --kind struct

# Find methods declared on a Go receiver, class, or Rust impl target
zqk grep --ast --recv Engine

# Filter polyglot AST queries to specific languages
zqk grep --ast --lang python,typescript,rust --kind func 'Validate'
```

### Recipe 4: AI Agent Token-Budgeted JSON Ingestion

```bash
# Query error occurrences with a strict 2,000 token budget for agent reasoning
zqk grep 'error' -f compact --max-tokens 2000
# Or for structured JSON parsing:
zqk grep 'error' -f json --max-tokens 2000

# Filter specifically for Go files with 2 lines of surrounding context
zqk grep --ext go -C 2 'ApplyBuilder' -f json
```

### Recipe 5: Persistent Index Rebuilding

```bash
# Rebuild the trigram cache for instant subsequent searches
zqk grep --reindex

# Rebuild trigram index and immediately execute a query
zqk grep --reindex 'FlagBag'
```


### Recipe 6: Stranger Self-Benchmark & Cold-Index JSON Telemetry

```bash
# Prove token savings on this repo (table output)
zqk grep --bench "func "

# Same comparison as structured JSON for harnesses / agents
zqk grep --bench "func " -f json

# Rebuild index and emit cold-index build timing / disk footprint as JSON
zqk grep --reindex -f json
```

### Recipe 7: Polyglot Call-Graph, Impact Analysis & Diagram Export

```bash
# Cross-file symbol definitions and references across polyglot AST languages
zqk grep --refs Engine -f compact

# Find 1-hop callers or outgoing callees of a symbol
zqk grep --callers Start -f compact
zqk grep --callees BootAll -f compact

# Compute multi-hop transitive caller impact graph as JSON or Mermaid/DOT diagram
zqk grep --impact Start --depth 2 -f json
zqk grep --impact Start --depth 2 --graph-format mermaid
```

### Recipe 8: Symbol-Index Telemetry & Pilot ROI Scorecard

```bash
# Inspect polyglot symbol-index coverage across all or selected languages
zqk grep --stats
zqk grep --stats --stats-lang go,python -f json

# Check zgrep compliance ratio and enforce a minimum compliance gate in CI
zqk grep --roi --since 7d
zqk grep --roi --min-compliance 85
```

---

## Verification & Statement Coverage Invariant

The ZQK Knowledge Kernel enforces strict test-driven development (TDD) and verification invariants across all CLI subsystems:
- **Statement Test Coverage Floor**: The `cmd/zqk/grep` package is bounded by a mandatory $\ge 85.0\%$ statement test coverage gate.
- **Current Verification Benchmark**: Elevated to **99.0%** statement test coverage across all execution paths, AST parsers, and error handling boundaries.
- **Three-Fold Verification Proof**:
  1. *Static Floor Invariant*: Command construction, aliases (`zgrep`), dynamic help examples, and flag registrations are verified via AST audits and structural tests.
  2. *Operational Dynamic Proof*: Literal search, regex queries, Go AST struct/receiver extraction, trigram indexing, and multi-format JSON/YAML rendering are verified on isolated test fixtures.
  3. *Negative Adversarial Boundary*: Missing queries (`errQueryRequired`), malformed regular expressions, non-existent directories, index build failures, and token limit truncations are exercised and verified fail-closed.

---

## Autonomous Agent Integration (`AGENTS.md`)

When autonomous AI agent swarms operate inside a ZQK repository, they are bound by the Universal Agent Directives:
> **Token Conservation Rule**: Agents should prefer `zqk grep` over raw shell `grep` or `find` for multi-file codebase searches. `zqk grep` provides persistent trigram indexing, 13-language polyglot zero-CGO AST structural queries (`--ast --kind`, `--ast --recv`, `--lang`), compact grouped output, and strict token budgeting (`--max-tokens 2000 -f compact`). Using external grep dumps unbudgeted files into LLM contexts and increases token consumption.
