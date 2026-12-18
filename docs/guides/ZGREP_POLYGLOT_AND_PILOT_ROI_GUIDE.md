# Polyglot `zgrep` AST Search, Agent Compliance & Pilot ROI Guide

> **Audience:** Engineering leads, AI coding practitioners, and design-partner teams running Cursor, Claude Code, Windsurf, Cline, or Antigravity on TypeScript/JavaScript, Python, Rust, and Go repositories.

---

## 1. Zero-Pollution Standalone `zgrep` & 60-Second Setup (`zqk init --lite`)

You do not need to initialize a repository at all to try `zgrep` or prove token savings on your own codebase:

```bash
# Install ZQK (Homebrew or direct installer)
brew install zqk-os/tap/zqk

# Zero-pollution standalone mode (no .zqk/ created; trigram cache lives in
# $XDG_CACHE_HOME/zqk/<repo-hash>/trigram.idx, keeping git status 100% clean)
zqk grep --bench "func "
zqk grep --bench "func " -f json
zqk grep --reindex -f json
```

When you want persistent IDE rules, MCP wiring, and PreToolUse compliance telemetry, run `zqk init --lite` (zero `.zqk/process` CAS bloat):

```bash
# Zero-bloat zgrep-first setup (creates .zqk/{cache,logs,state}, IDE rules, trigram index;
# does NOT seed .zqk/process CAS objects)
zqk init --lite

# Or wire multi-host MCP configs AND PreToolUse compliance hooks in one command:
zqk init --lite --with-mcp --with-hooks
```

When your team is ready to expand into Git-versioned Requirements, Criteria, Verification Done-Gates, and multi-agent swarms, upgrade in place with one command:

```bash
zqk init --merge
```

`zqk init --merge` preserves existing `--lite` rules, hooks, and telemetry while seeding the `.zqk/process/` CAS ontology.

| Stage | Command | Footprint | What You Get |
|---|---|---|---|
| **0. Standalone** | `zqk grep --bench "func "` | Zero repo files (XDG cache only) | Indexed trigram + 13-language AST search, clean `git status` |
| **1. Lite Profile** | `zqk init --lite [--with-mcp] [--with-hooks]` | `.zqk/{cache,logs,state}`, IDE rules, optional `.agents/hooks.json` | Persistent trigram index, multi-host IDE rules, MCP wiring, PreToolUse `zgrep` ROI telemetry (non-destructive; `--force` to overwrite) |
| **2. Full Kernel** | `zqk init --merge` | Adds `.zqk/process/` CAS & `config/` | Goals, Requirements, Criteria, VDS Done-Gates, and multi-agent swarms |

---

## 2. Polyglot `zgrep` AST Structural Queries

`zqk grep` (alias `zgrep`) runs 100% in-process in pure Go with zero external `ripgrep`, CGo, or Tree-Sitter dependencies. It supports structural AST queries (`--ast`) across **TypeScript/JS** (`.ts`, `.tsx`, `.js`, `.jsx`, `.mjs`, `.cjs`), **Python** (`.py`, `.pyi`), **Rust** (`.rs`), and **Go** (`.go`):

| Goal | Command |
|---|---|
| List all classes/structs across a polyglot repo | `zqk grep --ast --kind struct` |
| List all interfaces/traits across TS, Rust & Go | `zqk grep --ast --kind interface` |
| Find methods belonging to a class, struct, or Rust `impl` | `zqk grep --ast --recv OrderService` |
| Find functions/methods matching a symbol name | `zqk grep --ast --kind func "Validate"` |
| Token-budgeted compact output for AI coding agents | `zqk grep "payment" -f compact --max-tokens 2000` |
| Repeatable `--include` and `--exclude` glob filtering | `zqk grep --include '*.go' --exclude '*_test.go' -l "Engine"` |
| Instant side-by-side token & latency self-benchmark | `zqk grep --bench "payment"` (or `-f json`) |
| Rebuild persistent trigram index cache (with cold-index stats) | `zqk grep --reindex -f json` |

---

## 3. Agent Decision Rubric: When to Use `zgrep` vs. Standard Reads

`zqk system agent-onboard` primes every AI coding host with a clear decision rubric so agents avoid dumping entire directories into their context window:

- **USE `zgrep` (`zqk grep`)** for:
  - Cross-file codebase discovery and symbol lookup (`--ast --kind`, `--ast --recv`).
  - Regex or literal searches across repositories where raw `grep`/`rg`/`find` would overflow token budgets.
  - Token-budgeted compact agent responses (`-f compact --max-tokens 2000`, or `-f json` for structured parsing).
- **USE standard file reads** for:
  - Reading a single file whose exact path you already know.
  - Targeted line-range inspection after `zgrep` has returned the exact file and line numbers.

When a pre-command hook intercepts raw `grep`, `rg`, `git grep`, or repo-wide `find`, ZQK emits an actionable steering nudge and records a compliance observation to `.zqk/logs/zgrep_compliance.jsonl`. Inside initialized ZQK repositories (with `.zqk/process/`), native `zqk grep` and `zqk_grep` MCP searches also record `zgrep_compliant` events and refresh `.zqk/state/ambient/metrics-rollup.json` so `zqk grep --roi` and `zqk reports roi` surface live token savings (while uninitialized brownfield repositories remain 100% zero-pollution).

---

## 4. Measuring Day-0 vs. Day-25 Pilot ROI (`zqk grep --roi`)

Inspect your repository's `zgrep` compliance ratio and estimated context tokens saved at any time:

```bash
# Human-readable scorecard
zqk grep --roi

# Executive Markdown table for Slack, Notion, or Day-25 pilot renewal reviews
zqk grep --roi -f markdown

# Machine-readable JSON / YAML for dashboards
zqk grep --roi -f json
zqk grep --roi -f yaml

# Fail-closed CI / PR compliance threshold gate (exits non-zero if below 80%)
zqk grep --roi --min-compliance 80

# Rolling 7-day window across multiple repositories (ideal for Week-4 vs. Week-1 reviews)
zqk grep --roi --repos ./svc-api,./svc-billing --since 7d -f markdown --min-compliance 80
```

> **Search ROI vs. Full Executive Fleet Benchmarking:** `zqk grep --roi --repos ...` aggregates search compliance and token-budget savings across repositories. For full executive ROI benchmarking—combining **Verified Closures**, **Defect & Gate Prevention**, and **Token-Budget Savings**—use `zqk reports roi --benchmark --repos ...` (see [Buyer ROI Telemetry & Drop-In PR Done-Gate Adoption Guide](./BUYER_ROI_AND_PR_DONE_GATE.md)).

For drop-in GitHub Actions PR enforcement with automatic `GITHUB_STEP_SUMMARY` scorecards, copy [`docs/guides/examples/zgrep-compliance-gate.yml`](./examples/zgrep-compliance-gate.yml) into `.github/workflows/`.

Example output:

```text
zgrep Pilot ROI Scorecard (/path/to/repo)
------------------------------------------------------------
Total Search Invocations:      142
zgrep Compliant Invocations:   128
Raw Shell Search Intercepted:  14
zgrep Compliance Ratio:        90.1%
Estimated Tokens Saved:        816000
Telemetry Log:                 /path/to/repo/.zqk/logs/zgrep_compliance.jsonl
```

---

## 5. Polyglot Call-Graph, Transitive Impact & Symbol-Index Telemetry

Beyond literal and AST declaration queries, `zqk grep` provides zero-CGO polyglot call-graph traversal and symbol-index coverage telemetry across all 11 supported languages (Go, TypeScript/JS, React, Vue.js, Python, Rust, Java, C/C++, Ruby, and Shell):

```bash
# 1-hop incoming callers of a symbol
zqk grep --callers FindCallers pkg/search

# 1-hop outgoing callees invoked by a symbol
zqk grep --callees FindCallers pkg/search

# Multi-hop transitive impact analysis with bounded depth (default 3, max 10)
zqk grep --impact FindCallers --depth 2 pkg/search

# Export call-graph or impact subgraph as Mermaid or Graphviz DOT
zqk grep --impact FindCallers --depth 2 --graph-format mermaid pkg/search
zqk grep --callers FindCallers --graph-format dot pkg/search

# Inspect polyglot symbol-index coverage and per-language breakdown
zqk grep --stats pkg/search
zqk grep --stats --stats-lang go,python -f json
```

These graph and coverage views help agents and engineers scope blast radius before editing, verify polyglot symbol indexing health, and embed up-to-date call-graph diagrams directly into architecture docs and PR descriptions.

---

## 6. Related References

- [Community First-Run Walkthrough](../onboarding/COMMUNITY_FIRST_RUN.md)
- [Buyer ROI Telemetry & Drop-In PR Done-Gate Adoption Guide](./BUYER_ROI_AND_PR_DONE_GATE.md)
- [Verification Data Spec & Evidence Guide](./VERIFICATION_DATA_SPEC_AND_EVIDENCE_GUIDE.md)
- [Kernel Object Administration Guide](./KERNEL_OBJECT_ADMINISTRATION.md)

- [Polyglot AST Call-Graph & Transitive Impact ADR](../architecture/ADR_POLYGLOT_AST_CALLGRAPH_AND_IMPACT_ENGINE.md)
