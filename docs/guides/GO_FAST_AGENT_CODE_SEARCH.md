# Go Fast: Token-Budgeted Agent Code Search with zqk grep

> **Drop-in code search for Cursor, Claude Code, Cline, and Aider.**  
> Built into the single ZQK binary with in-tree trigram indexing, 13-language polyglot zero-CGO AST structural parsing, compact grouped output, and strict token limits.

---

## 1. Overview

ZQK provides two primary paths for developers:
1. **Go Fast:** Immediate search speed and token conservation for coding agents with zero configuration overhead.
2. **Walk Through:** The full Knowledge Kernel (5-layer graph cascade, automated done-gates, and multi-agent swarm orchestration).

This guide covers **Go Fast**: configuring your daily coding assistant to use `zqk grep` (symlinked into your PATH as `zgrep`) to eliminate context window blowouts and search latency.

---

## 2. Why Agents Need Bounded Search

When autonomous coding agents search a repository, they routinely fall back on standard shell utilities like `grep -rn` or `find .`. On any non-trivial codebase, this creates two distinct failure modes:

1. **Context Flooding & Amnesia:** A single recursive search can dump tens of thousands of tokens of file paths, comments, and boilerplate into the active prompt window. Critical architectural instructions and system constraints get pushed out of the model's high-attention zone.
2. **Truncation Blindness:** To defend against flooding, many modern harnesses arbitrarily truncate shell output after a fixed line or byte limit. The model never sees the code symbols it actually needs, leading to hallucinated imports and broken edits.
3. **Compute and VRAM Strain:** When using fine-tuned Small Language Models (SLMs) on local workstations or edge devices (like a Raspberry Pi running Linux arm64), context window budgets are scarce. Dumping unstructured text exhausts VRAM and degrades reasoning speed.

---

## 3. The zqk grep Approach

Rather than relying on unparsed text dumps, `zqk grep` treats your codebase as structured data:

* **Token-Bounded Compact Output (`--max-tokens 2000 -f compact`):** Groups matches by file (`path\n  line:text`) with no per-match JSON envelope overhead, staying within the configured token budget (use `-f json` when machine-parsed JSON is needed).
* **13-Language Polyglot Zero-CGO AST Queries (`--ast`):** Finds exact definitions (structs, classes, interfaces, traits, functions, and receiver/class methods) across Go, TypeScript/JavaScript, React, Vue.js, Python, Rust, Java, C#, C/C++, Kotlin, Swift, Ruby, PHP, and Shell—eliminating string and comment false positives with zero CGO or external parser dependencies.
* **In-Tree Trigram Indexing:** Pre-builds an in-tree trigram cache for fast multi-file candidate filtering.
* **Single Zero-Dependency Binary:** Everything is compiled directly into the single `zqk` binary (which happens to be under 70MB), requiring no external databases, Python runtimes, or background vector servers.

---

## 4. Installation

Install ZQK and link `zgrep` to your PATH:

```bash
# Automated install (canonical URL; piped runs default to Go Fast)
curl -sSL https://zqk.dev/install.sh | sh
# Direct GitHub mirror: https://raw.githubusercontent.com/zqk-os/zqk/main/scripts/install.sh
```

Or install via Homebrew:

```bash
brew tap zqk-os/tap && brew install zqk
```

Or build from source:

```bash
go install github.com/zqk-os/zqk/cmd/zqk@latest
ln -sf $(which zqk) ~/.local/bin/zgrep
```

Verify your installation:

```bash
zgrep --help
```

---

## 5. Agent Configuration Drop-Ins

Add the relevant snippet below to your project's agent configuration file. Your coding agent will immediately adopt token-budgeted code search.

### A. Cursor (`.cursorrules` or `.cursor/rules/zgrep.mdc`)

```markdown
## Code Search Discipline (Token Conservation)
- Prefer `zqk grep` with token limits and compact grouped output:
    zqk grep "<pattern>" --max-tokens 2000 -f compact
- Query polyglot AST structural symbols across 13+ languages instead of raw strings:
    zqk grep --ast --kind struct "<StructOrClassName>"
    zqk grep --ast --lang go,python,typescript --kind func "<FunctionName>"
    zqk grep --ast --recv "<ReceiverOrClassType>"
- Pre-index the repository on first run:
    zqk grep --reindex
```

### B. Claude Code (`CLAUDE.md`)

```markdown
## Code Search Rules
- Prefer `zqk grep` for multi-file codebase search:
  - Quick symbol lookup: zqk grep <pattern> --max-tokens 2000 -f compact
  - AST structural search: zqk grep --ast --kind struct|func|interface <symbol>
  - Method search on receiver: zqk grep --ast --recv <Type>
- Always respect the --max-tokens flag to prevent context window blowouts.
```

### C. Cline / Roo Code (`.clinerules`)

```markdown
## Tooling & Search Guidelines
- Prefer `zqk grep` for multi-file and AST code searches:
  - zqk grep "<query>" -p src/ --max-tokens 2000 -f compact
- For structural definitions:
  - zqk grep --ast --kind struct <query>
```

### D. Aider (`.aider.conf.yml` or system prompt)

In `.aider.conf.yml`:
```yaml
lint-cmd: "zqk grep --reindex"
```

In your custom instruction prompt:
```text
When searching for references or declarations, use `zqk grep <symbol> --max-tokens 2000 -f compact` or `zqk grep --ast --kind struct <symbol>`.
```

---

## 6. Command Reference & Examples

### 1. Token-Budgeted Compact Query (Recommended for Agents)
```bash
zqk grep "HandleMessage" --max-tokens 2000 -f compact
```
Returns file-grouped matches (`path\n  line:text`) capped at 2000 estimated tokens (use `-f json` when machine-parsed JSON is required).

### 2. AST Struct Declaration Search
```bash
zgrep --ast --kind struct MemoryStore
```
Finds struct/class definitions named `MemoryStore` across polyglot source files (13+ languages) without false-positive string or comment hits.

### 3. AST Method on Receiver
```bash
zgrep --ast --recv Engine
```
Finds all methods defined with receiver `(e *Engine)`.

### 4. Text or Regex Search
```bash
zgrep -i "database_url"
zgrep -e "func.*Start\("
```

### 5. Filter by File Extensions
```bash
zgrep "config" --ext .yaml,.json
```

### 6. Rebuild Trigram Index Cache
```bash
zgrep --reindex
```

---

## 7. Ready for Path 2 (Walk Through)?

`zgrep` gives your agents immediate speed and token discipline. When you are ready to explore the rest of the kernel, launch the interactive walkthrough:

```bash
zqk system start-here
```

**Walk Through** activates the complete Knowledge Kernel:
* **Verifiable Decomposition Spine (VDS):** 5-layer graph cascade (Vision, Goals, Priority Plans, Requirements, Backlog Items) that eliminates vibe coding.
* **Fail-Closed Done Gates:** Automated AST verification and test execution before state transitions.
* **Content-Addressable Storage (CAS):** Hash-indexed immutable project state.
* **Multi-Agent Collision Arbitration:** Plan-scoped branch isolation and distributed agent lockfiles.

Learn more at [https://github.com/zqk-os/zqk](https://github.com/zqk-os/zqk) and [https://zqk.dev](https://zqk.dev).
