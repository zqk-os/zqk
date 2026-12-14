# ADR: Pluggable Zero-CGO Polyglot AST Structural Search Registry

- **Status:** Accepted
- **Date:** 2026-12-14
- **Area:** `pkg/search`, `cmd/zqk/grep`

## Context & Problem Statement

Autonomous coding agents and human engineers navigating polyglot repositories (Go, TypeScript/JavaScript, Python, Rust, and companion languages) need structural symbol discovery (`zqk grep --ast`, alias `zgrep --ast`) to locate functions, methods, structs, classes, interfaces, traits, enums, and type declarations by kind (`--kind`) and receiver/owner (`--recv`).

Relying on raw text search (`grep`, `rg`) or full-file reads fails agent workflows in two ways:
1. **Context Window Exhaustion:** Unstructured text search returns comments, string literals, docstrings, imports, and call sites, flooding LLM prompts with noise and redundant file paths.
2. **CGO & Native Dependency Fragility:** Integrating C-backed parser bindings (such as CGO `tree-sitter` grammars) violates ZQK's core distribution constraints:
   - Breaks pure-Go static cross-compilation (`CGO_ENABLED=0`) across `darwin_arm64`, `darwin_amd64`, `linux_amd64`, `linux_arm64`, and `windows_amd64`.
   - Compromises air-gapped and hermetic builds that cannot fetch or compile C toolchains or native shared libraries.
   - Increases binary footprint, cold-start latency, and C runtime memory-safety risk on untrusted or adversarial repository inputs.

## Decision: Pluggable Adapter Registry

We implement a **pure-Go, zero-CGO pluggable AST extraction architecture** inside `pkg/search` centered on a common `ASTExtractor` interface and a thread-safe, extension-keyed `ASTExtractorRegistry` (`DefaultASTRegistry()`).

```mermaid
flowchart LR
    CLI["zqk grep --ast\n(--kind, --recv, --max-tokens)"] --> Walk["Repo Walker & Filters\n(.gitignore, --lang, --ext)"]
    Walk --> Guard["Fail-Closed Guards\n(size, line, NUL, path)"]
    Guard --> Reg["ASTExtractorRegistry\n(DefaultASTRegistry)"]
    Reg --> Go["GoASTExtractor\n(.go via go/parser)"]
    Reg --> TS["TypeScriptJSExtractor\n(.ts/.tsx/.js/.jsx/.mjs/.cjs)"]
    Reg --> Py["PythonASTExtractor\n(.py/.pyi indent lexer)"]
    Reg --> Rs["RustASTExtractor\n(.rs impl-scope lexer)"]
    Reg --> Other["Built-in Polyglot Adapters\n(C/C++, C#, Java, etc.)"]
    Go --> Out["Deterministic Sort &\nToken Budget Envelope"]
    TS --> Out
    Py --> Out
    Rs --> Out
    Other --> Out
```

### Core Registry & Language Adapters

Each adapter implements the `ASTExtractor` contract, normalizing language-specific declarations into a uniform `SymbolMatch` representation (`kind`, `name`, `receiver`, `line`) before filtering and formatting:

- **`GoASTExtractor` (`.go`):** Uses Go's standard library `go/parser` and `go/ast` (`*ast.FuncDecl`, `*ast.GenDecl`) with exact pointer/value receiver unwrapping (`*Engine` and `Engine` both match `--recv Engine`) and full `Line`..`EndLine` spans.
- **`TypeScriptJSExtractor` (`.ts`, `.tsx`, `.mts`, `.cts`, `.js`, `.jsx`, `.mjs`, `.cjs`):** Zero-CGO offset-preserving lexer masking `//`, `/* ... */`, quoted strings, and multi-line template literals, paired with a brace-depth class stack to attribute methods to their enclosing class.
- **`PythonASTExtractor` (`.py`, `.pyi`):** Zero-CGO offset-preserving lexer masking `#` comments, quotes, and multi-line triple-quoted strings/docstrings, paired with an indentation-width stack (tabs expanded to 4 spaces) distinguishing top-level `def`/`async def` (`func`) from class-scoped methods (`method` with `receiver`).
- **`RustASTExtractor` (`.rs`):** Zero-CGO offset-preserving lexer masking `//`, nested `/* ... */` block comments, strings, and char literals while preserving lifetime tokens (`'a`, `'static`), paired with a brace-depth `impl` stack (`impl Foo` and `impl Trait for Foo`) attributing `fn` items to their target type.
- **Extensibility & Cross-Language Aliases:** Additional pure-Go adapters (C/C++, C#, Java, Kotlin, Swift, Vue.js, Ruby, PHP, Shell) register through the same extension table. Cross-language `--kind` aliases (`func`/`method`, `struct`/`class`, `interface`/`trait`, `type`) let agents query polyglot monorepos with a single command.

## Invariants & Fail-Closed Boundaries

All extractors and registry paths enforce strict fail-closed boundaries so untrusted, minified, binary, or malformed inputs cannot panic, stall, or produce nondeterministic output:

1. **Bounded Input Size:** `isUnsafeASTInput` enforces a **4 MiB** file-size cap (`DefaultMaxASTFileBytes`) and a **64 KiB** single-line cap (`DefaultMaxASTLineBytes`). Oversized files and minified lines are skipped cleanly without OOM or regex backtracking stalls.
2. **Binary & Path Containment:** Files containing NUL bytes (`0x00`) are rejected before scanning. `isUnsafeASTPath` rejects empty paths, NUL-containing paths, and any path containing parent-directory traversal segments (`..`).
3. **Zero-Panic Malformed Input Resilience:** Partial syntax, template files, truncated buffers, and unbalanced braces or quotes never panic; `go/parser` errors degrade non-fatally and brace/indentation stacks clamp safely at `0`.
4. **Deterministic Schema & Ordering:** Every extracted symbol populates the canonical `SymbolMatch` fields (`kind`, `name`, `receiver`, `line`) projected onto `Match`. `sortMatchesDeterministically` orders results lexicographically by `(File, Line, Column, SymbolKind, SymbolName)` so CLI, compact, and JSON outputs are byte-for-byte identical across worker schedules.
5. **Token Budgeting (`--max-tokens`):** Compact and JSON outputs enforce `DefaultMaxTokens` (`4000` tokens at `BytesPerToken = 4`) by default and honor explicit `--max-tokens` overrides, emitting a deterministic truncation signal (`# ... truncated` or `"truncated": true`) when capped.
6. **Concurrency & `-race` Safety:** Registry lookups are read-safe under concurrent worker fan-out, extractors hold zero mutable shared state across files, and the full `pkg/search` suite is verified under `go test -race`.

## Consequences & Trade-offs

### Positive
- **Pure-Go Cross-Compilation (`CGO_ENABLED=0`):** Single static binary across macOS, Linux, and Windows with reproducible, air-gapped builds and zero external runtime or native library dependencies.
- **Sub-Millisecond Cold Start:** No dynamic library loading, parser grammar compilation, or external daemon spin-up; suitable for high-frequency agent tool calls.
- **Clear Extension Point:** Supporting a new language requires implementing one isolated pure-Go `ASTExtractor` and registering its file extensions—no build pipeline or C toolchain changes.
- **Token Conservation:** Declarations-only extraction with `-f compact` and `--max-tokens` eliminates comment/string noise and prevents LLM context bloat.

### Trade-offs & Mitigations
- **Structural Lexing vs. Full Semantic Type Resolution:** Non-Go adapters do not perform full type checking, macro expansion (e.g., Rust procedural macros), or dynamic metaprogramming evaluation (e.g., runtime-generated Python/JS methods).
- **Mitigations:** Go retains exact `go/parser` AST fidelity; non-Go adapters use offset-preserving comment/string/docstring masking and explicit brace/indent scope stacks to keep precision high while staying bounded, fast, and deterministic. Deeper cross-file relationship queries compose cleanly with `--refs`, `--callers`, `--callees`, and `--impact`.

## Related Documentation

- [Polyglot `zqk grep --ast` Structural Code Search Guide](../guides/POLYGLOT_AST_GREP_GUIDE.md)
- [ADR: Zero-CGO Polyglot AST Call-Graph & Transitive Impact Engine](./ADR_POLYGLOT_AST_CALLGRAPH_AND_IMPACT_ENGINE.md)
