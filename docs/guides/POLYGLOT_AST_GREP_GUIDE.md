# Polyglot `zqk grep --ast` Structural Code Search Guide

> **Audience:** Engineers and autonomous coding agents navigating polyglot repositories (Go, TypeScript/JavaScript, Python, Rust, plus Phase 2 zero-CGO adapters for Java, C#, C/C++, Ruby, and `--lang` filtering) who need fast, deterministic, token-budgeted structural symbol search without external parsers or CGO.

---

## 1. Architecture Overview

`zqk grep --ast` (alias `zgrep --ast`) executes **100% in-process in pure Go** with zero external `ripgrep`, CGO, or Tree-Sitter native library dependencies. This preserves single-binary cross-compilation across macOS, Linux, and Windows while delivering deterministic structural symbol extraction across languages.

At the core of `pkg/search` is a thread-safe, extension-keyed **`ASTExtractorRegistry`** (`DefaultASTRegistry()`) that dispatches each candidate file to a language-specific **`ASTExtractor`** adapter:

```mermaid
flowchart LR
    CLI["zqk grep --ast\n(--kind, --recv, -f compact|json)"] --> Walk["Repo Walker & Filters\n(.gitignore, --lang, --ext, --include/--exclude)"]
    Walk --> Guard["Fail-Closed Safety Guards\n(<=4 MiB file, <=64 KiB line, no NUL, no '..')"]
    Guard --> Reg["ASTExtractorRegistry\n(DefaultASTRegistry, zero-CGO)"]
    Reg --> Go["GoASTExtractor\n(.go via go/parser + go/ast)"]
    Reg --> TS["TypeScriptJSExtractor\n(.ts, .tsx, .mts, .cts, .js, .jsx, .mjs, .cjs)"]
    Reg --> Py["PythonASTExtractor\n(.py, .pyi via indent + docstring lexer)"]
    Reg --> Rs["RustASTExtractor\n(.rs via nested-comment + impl-scope lexer)"]
    Reg --> Poly["Built-in Polyglot Adapters\n(C/C++, C#, Java, Kotlin, Swift, Vue, Ruby, PHP, Shell)"]
    Go --> Sort["Deterministic Sort & Token Budget\n(Lexicographical order, --max-tokens)"]
    TS --> Sort
    Py --> Sort
    Rs --> Sort
    Poly --> Sort
    Sort --> Out["Formatted Output\n(lines, compact, table, json, yaml)"]
```

### How Each Primary Adapter Works

| Adapter | File Extensions | Parsing Strategy | Scope & Receiver Tracking |
|---|---|---|---|
| **Go** (`GoASTExtractor`) | `.go` | Standard library `go/parser` + `go/ast` (`*ast.FuncDecl`, `*ast.GenDecl`) | Exact AST receiver unwrapping (`*Engine` and `Engine` both match `--recv Engine`), full `Line`..`EndLine` spans |
| **TypeScript / JavaScript** (`TypeScriptJSExtractor`) | `.ts`, `.tsx`, `.mts`, `.cts`, `.js`, `.jsx`, `.mjs`, `.cjs` | Offset-preserving lexer masking `//`, `/* ... */`, quoted strings, and multi-line template literals | Brace-depth class stack attributing methods (`public`, `private`, `async`, `static`, `get`/`set`, etc.) to their enclosing class |
| **Python** (`PythonASTExtractor`) | `.py`, `.pyi` | Offset-preserving lexer masking `#` comments, single/double quotes, and multi-line triple-quoted strings/docstrings | Indentation-width stack (tabs expanded to 4 spaces) distinguishing top-level `def`/`async def` (`func`) from class-scoped methods (`method` with `Receiver`) |
| **Rust** (`RustASTExtractor`) | `.rs` | Offset-preserving lexer masking `//`, nested `/* ... */` block comments, strings, and char literals while preserving lifetimes (`'a`, `'static`) | Brace-depth `impl` stack (`impl Foo` and `impl Trait for Foo`) attributing `fn` declarations inside `impl` blocks as `method` with `Receiver` |

> **Note:** In addition to the four primary adapters above, `DefaultASTRegistry()` registers dedicated zero-CGO `ASTExtractor` adapters for **Kotlin**, **Swift**, **PHP**, and **Shell**, as well as built-in pure-Go extractors for C/C++, C#, Java, Vue.js (`.vue`), and Ruby.

---

## 2. Supported Language & Symbol Matrix

Passing `--kind <kind>` or `--recv <Type>` automatically activates AST structural mode even if `--ast` is omitted.

### Canonical Symbol Kinds by Language

| `--kind` Value | Go (`.go`) | TypeScript / JS (`.ts`, `.tsx`, `.mts`, `.cts`, `.js`, `.jsx`, `.mjs`, `.cjs`) | Python (`.py`, `.pyi`) | Rust (`.rs`) |
|---|---|---|---|---|
| `func` | Top-level `func` (and `method` via alias) | `function`, arrow functions (`const f = () =>`), function expressions, React wrappers | Top-level `def` / `async def` (and `method` via alias) | Free `fn` / `async fn` / `const fn` / `unsafe fn` / `extern fn` (and `method` via alias) |
| `method` | Receiver methods `func (r *T) M()` | Class body methods | Indented `def` / `async def` inside `class` | `fn` inside `impl T` or `impl Trait for T` |
| `class` | Matches `struct` (via alias) | `class` / `abstract class` / `export default class` | `class Name:` / `class Name(Base):` | Matches `struct` (via alias) |
| `struct` | `type S struct { ... }` | Matches `class` (via alias) | Matches `class` (via alias) | `struct S` / `pub struct S` |
| `interface` | `type I interface { ... }` | `interface I { ... }` | — | Matches `trait` (via alias) |
| `trait` | Matches `interface` (via alias) | Matches `interface` (via alias) | — | `trait T` / `pub unsafe trait T` |
| `enum` | — | `enum E` / `const enum E` | — | `enum E` / `pub enum E` |
| `type` | `type T ...` (and `struct`, `interface` via alias) | `type T = ...` (and `class`, `interface`, `enum` via alias) | Matches `class` (via alias) | `type T = ...` (and `struct`, `enum`, `trait` via alias) |
| `var` / `const` | Package-level `var` / `const` | — | — | — |
| `--recv <Type>` | Matches receiver type (leading `*` stripped) | Matches enclosing `class` name | Matches enclosing `class` name | Matches target type of `impl` / `impl Trait for Type` |

### Phase 2 Polyglot Adapters (zero-CGO)

| `--lang` | Extensions | Typical `--kind` hits |
|---|---|---|
| `java` | `.java` | `class`, `interface`, `enum`, `method`, `func` |
| `csharp` | `.cs` | `class`, `struct`, `interface`, `enum`, `method`, `func` |
| `c` / `cpp` | `.c`, `.h`, `.cpp`, `.cc`, `.cxx`, `.hpp`, `.hh`, `.hxx` | `func`, `struct`, `enum`, `type` / union aliases |
| `ruby` | `.rb` | `class`, `module`→`class` alias, `method`, `func` |

`--lang` accepts comma-separated values and aliases (e.g. `ts,js`, `rb`→`ruby`, `cs`→`csharp`). Unsupported values fail closed with the supported list in the error.

### Supported Dedicated Adapters: Kotlin, Swift, PHP & Shell

| Language | Extensions & `--lang` | Extracted Symbol Kinds | `--recv <Type>` |
|---|---|---|---|
| **Kotlin** | `.kt`, `.kts` (`kotlin`, `kt`, `kts`) | `class` (`data`/`sealed`/`inner`/`value`/`enum class`/`object`), `interface`, `type` (`typealias`), `func`, `method` | Enclosing class/object or extension receiver (`fun Receiver.name`) |
| **Swift** | `.swift` (`swift`) | `class` (including `actor`), `struct`, `enum`, `interface` (`protocol`), `type` (`typealias`), `func`, `method` | Enclosing `class`/`struct`/`enum`/`actor`/`extension` type |
| **PHP** | `.php` (`php`) | `class` (`abstract`/`final`/`readonly`), `interface`, `trait`, `enum`, `func`, `method` | Enclosing `class`/`trait`/`enum` name |
| **Shell** | `.sh`, `.bash`, `.zsh` (`shell`, `sh`, `bash`, `zsh`) | `func` (`function name`, `function name()`, POSIX `name()`) | — |

### Cross-Language Kind Aliases

To make polyglot repository queries effortless, `--kind` supports ergonomic cross-language equivalence aliases:

- `--kind func` matches both `func` and `method` (use `--kind method` to restrict strictly to receiver/class/impl methods).
- `--kind function` matches `func` and `method`.
- `--kind struct` matches `struct`, `class`, `record`, and `union`.
- `--kind class` matches `class`, `struct`, and `record`.
- `--kind interface` and `--kind trait` match each other seamlessly across Go, TypeScript, and Rust.
- `--kind type` matches `type`, `struct`, `interface`, `class`, `enum`, `trait`, `record`, and `union`.
- `--kind any` (or omitting `--kind`) returns all extracted symbol kinds.

Receiver matching (`--recv`) strips any leading `*` from both the filter and the extracted receiver, and honors `-i` / `--ignore-case`.

---

## 3. Kotlin, Swift, PHP & Shell Dedicated Adapters

Each dedicated adapter runs 100% in-process in pure Go with offset-preserving comment and string masking, deterministic output ordering, and fail-closed file/line size bounds.

| Adapter | Lexing & Isolation | Scoping & Declaration Semantics |
|---|---|---|
| **Kotlin** (`.kt`, `.kts`) | Masks `//` line comments, nested `/* ... */` block comments, quoted strings, and raw triple-quoted strings (`"""..."""`). | Extracts `class` (`data`, `sealed`, `inner`, `value`, `enum class`, `object`), `interface`, `typealias`, top-level `fun`, member methods, and extension functions (`fun Receiver.name` attributed to `Receiver`). |
| **Swift** (`.swift`) | Masks `//` line comments, nested `/* ... */` block comments, strings, and multiline strings (`"""..."""`). | Extracts `class`, `struct`, `enum`, `protocol` (mapped to `interface`), `actor` (mapped to `class`), `typealias`, top-level `func`, member methods, and `extension Type` method scoping. |
| **PHP** (`.php`) | Masks `//`, `#`, and `/* ... */` comments, single/double-quoted strings, and heredoc/nowdoc blocks (`<<<EOT` / `<<<'EOT'`). | Extracts `class` (`abstract`, `final`, `readonly`), `interface`, `trait`, `enum`, top-level `function`, and class/trait/enum methods with enclosing receiver attribution. |
| **Shell** (`.sh`, `.bash`, `.zsh`) | Masks `#` comments, single/double-quoted strings, and heredoc bodies (`<<EOF`, `<<'EOF'`, `<<-EOF`). | Extracts `function name`, `function name()`, and POSIX `name()` function declarations without false positives inside heredocs or strings. |

### Dedicated Adapter CLI Examples

```bash
# Kotlin: list member methods and extension functions on OrderRepository
zqk grep --ast --recv OrderRepository --lang kotlin -f compact

# Kotlin: find data/sealed classes and interfaces across .kt and .kts files
zqk grep --ast --kind type --lang kt -f compact --max-tokens 2000

# Swift: find all protocols (interfaces) and actor/class declarations
zqk grep --ast --kind interface --lang swift -f compact
zqk grep --ast --recv SessionActor --lang swift -f compact

# PHP: inspect traits, enums, and methods on a service class
zqk grep --ast --kind trait --lang php -f compact
zqk grep --ast --recv BillingService --lang php -f compact

# Shell: list all shell functions across bash/zsh/POSIX scripts
zqk grep --ast --kind func --lang shell scripts/ -f compact --max-tokens 2000
```

---

## 4. Practical CLI Examples

### Go

```bash
# Find all structs matching "Engine" in compact token-budgeted output
zqk grep --ast --kind struct "Engine" --lang go -f compact --max-tokens 2000

# List every method defined on the Engine receiver (pointer or value)
zqk grep --ast --recv Engine pkg/search -f compact

# Find all interfaces in pkg/ excluding test files
zqk grep --ast --kind interface --lang go --exclude '*_test.go' pkg/

# Regex search across function/method names
zqk grep --ast --kind func -e '^(New|Build)[A-Z]' pkg/search
```

### TypeScript & JavaScript

```bash
# Find all exported or internal interfaces and type aliases
zqk grep --ast --kind interface --lang ts -f compact --max-tokens 2000

# Find all methods on a specific TypeScript/JavaScript class
zqk grep --ast --recv OrderService --lang ts

# Locate enums across frontend packages in JSON for programmatic inspection
zqk grep --ast --kind enum --ext .ts,.tsx -f json

# Find React components or arrow functions matching a naming pattern
zqk grep --ast --kind func "Dashboard" --ext .tsx,.jsx -f compact
```

### Python

```bash
# List all classes across .py and .pyi stub files
zqk grep --ast --kind class --lang python -f compact --max-tokens 2000

# Inspect all methods on a Python service class (including async def)
zqk grep --ast --recv PaymentClient --lang python

# Find top-level and class functions matching a regex, case-insensitively
zqk grep --ast --kind func -i -e '^validate_' --lang python
```

### Rust

```bash
# Find all traits and structs in a Rust workspace
zqk grep --ast --kind trait --lang rust -f compact --max-tokens 2000
zqk grep --ast --kind struct --lang rust -f compact --max-tokens 2000

# List all methods implemented for a Rust type (inherent impl and trait impl blocks)
zqk grep --ast --recv Router --lang rust

# Find all enums in src/ formatted as JSON
zqk grep --ast --kind enum --lang rust src/ -f json
```

### Java, C#, C/C++ & Ruby (`--lang`)

```bash
# Java classes and methods on a service type
zqk grep --ast --kind class --lang java -f compact --max-tokens 2000
zqk grep --ast --recv OrderService --lang java -f compact

# C# interfaces / records and methods
zqk grep --ast --kind interface --lang csharp -f compact --max-tokens 2000
zqk grep --ast --recv PaymentClient --lang csharp -f compact

# C/C++ functions and structs (cpp covers C++ headers/sources; c for C)
zqk grep --ast --kind func --lang cpp -f compact --max-tokens 2000
zqk grep --ast --kind struct --lang c,cpp "Config" -f compact

# Ruby classes/modules and methods
zqk grep --ast --kind class --lang ruby -f compact --max-tokens 2000
zqk grep --ast --recv UserMailer --lang ruby -f compact
```

### Polyglot Cross-Language Queries

```bash
# Find every struct or class named *Config across primary + Phase 2 adapters
zqk grep --ast --kind struct "Config" -f compact --max-tokens 2000

# Narrow to Java + C# only via --lang
zqk grep --ast --kind interface "Store" --lang java,csharp -f compact --max-tokens 2000
```

### Structured JSON Output (`-f json`)

When piping results into scripts or agent tool loops, `-f json` returns a deterministic, token-budgeted envelope:

```bash
zqk grep --ast --recv Engine pkg/search -f json --max-tokens 2000
```

```json
{
  "matches": [
    {
      "file": "pkg/search/engine.go",
      "line": 112,
      "column": 1,
      "end_line": 148,
      "line_content": "func (e *Engine) Search(opts SearchOptions) (*SearchResult, error) {",
      "symbol_kind": "method",
      "symbol_name": "Search",
      "receiver": "Engine"
    }
  ],
  "total_matches": 1,
  "total_files": 1,
  "files_searched": 42,
  "duration_ns": 3120400,
  "duration_ms": 3.12,
  "estimated_tokens": 118,
  "truncated": false
}
```

---

## 5. Token-Budgeting & LLM Context Conservation Best Practices

Raw shell `grep`, `rg`, and `find` dump unbudgeted raw text—comments, string literals, test fixtures, import lines, and repeated file paths—straight into an LLM context window. `zqk grep --ast` eliminates that waste by design:

1. **Declarations Only, Zero Noise:** Because comments, docstrings, string literals, and template literals are masked before extraction, `zqk grep --ast --kind func "Parse"` never wastes tokens on log messages, comments, or call sites.
2. **Compact File-Grouped Format (`-f compact` or `--compact`):** Groups matches under each file header once instead of repeating long file paths on every line and avoids JSON key overhead:
   ```text
   pkg/search/ast_python.go
     30:[struct] PythonASTExtractor: type PythonASTExtractor struct{}
     33:[func] NewPythonASTExtractor: func NewPythonASTExtractor() *PythonASTExtractor {
     52:[method] (PythonASTExtractor) Extract: func (e *PythonASTExtractor) Extract(...)
   ```
3. **Automatic & Explicit Token Caps (`--max-tokens`):**
   - `-f compact` and `-f json` automatically enforce `DefaultMaxTokens` (`4000` tokens, estimated at 4 UTF-8 bytes per token) even when `--max-tokens` is omitted.
   - For tight multi-agent prompts, set `--max-tokens 2000` (or `1000` for quick triage).
   - When results exceed the budget, `zqk grep` truncates cleanly and emits an explicit footer (`# ... truncated (showing X of Y matches in A of B files; max_tokens budget reached)`) in compact mode or `"truncated": true` in JSON mode so agents know to narrow their query rather than assuming completeness.
4. **Progressive Narrowing Workflow for Agents:**
   - **Step 1 (Map structure):** Run `zqk grep --ast --kind type <path> -f compact --max-tokens 2000` to discover key domain types/classes/structs/traits.
   - **Step 2 (Inspect surface area):** Run `zqk grep --ast --recv <Type> -f compact` to list all methods on the target type.
   - **Step 3 (Trace impact):** Use `zqk grep --refs <Sym>`, `--callers <Sym>`, `--callees <Sym>`, or `--impact <Sym> --depth 2` when you need cross-file relationships.
   - **Step 4 (Targeted read):** Open only the exact file and line range returned by `zqk grep`.

---

## 6. Fail-Closed Boundary & Safety Guarantees

Every AST extractor in `pkg/search` enforces strict fail-closed invariants so untrusted repositories, minified bundles, binary blobs, or adversarial inputs can never crash or stall `zqk grep`:

| Safety Invariant | Enforcement Mechanism | Default Limit / Behavior |
|---|---|---|
| **File-size cap** | `isUnsafeASTInput` (`DefaultMaxASTFileBytes`) | **4 MiB** (`4 * 1024 * 1024` bytes). Files exceeding the cap fail closed (skipped cleanly without panic or OOM). |
| **Single-line length cap** | Line guard (`DefaultMaxASTLineBytes`) | **64 KiB** (`64 * 1024` bytes). Minified or adversarial lines exceeding the cap are skipped so regex matching cannot stall. |
| **Binary / NUL-byte skipping** | `isUnsafeASTInput` (`bytes.IndexByte(data, 0) != -1`) | Files containing NUL bytes are immediately skipped without attempting text or AST extraction. |
| **Path containment** | `isUnsafeASTPath` | Rejects empty paths, NUL-containing paths, and any path containing parent-directory traversal segments (`..`). |
| **Malformed syntax resilience** | Non-fatal `go/parser` errors & clamped brace/indent stacks | Partial syntax, template files, or unbalanced braces/quotes never panic; brace depth is clamped at `0` and lexers finish deterministically. |
| **Deterministic ordering** | `sortMatchesDeterministically` | All matches are sorted lexicographically by `(File, Line, Column, SymbolKind, SymbolName)` so CLI, compact, and JSON outputs are byte-for-byte stable across concurrent worker schedules. |
| **Gitignore & vendor hygiene** | Repository walker defaults | Respects `.gitignore`, skips hidden dot-directories and `vendor/` by default (opt-in via `--no-ignore`, `--hidden`, `--vendor`). |

---

## 7. Related Documentation

- [ADR: Zero-CGO Polyglot AST Call-Graph & Transitive Impact Engine](../architecture/ADR_POLYGLOT_AST_CALLGRAPH_AND_IMPACT_ENGINE.md)
- [Polyglot `zgrep` AST Search, Agent Compliance & Pilot ROI Guide](./ZGREP_POLYGLOT_AND_PILOT_ROI_GUIDE.md)
- [CLI Grep Subsystem Guide](./CLI_GREP_SUBSYSTEM_GUIDE.md)
