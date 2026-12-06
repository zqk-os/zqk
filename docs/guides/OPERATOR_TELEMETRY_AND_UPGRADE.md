---
title: "Operator Telemetry, Cost Controls, and One-Shot Upgrade Guide"
description: "Unified reference for ZQK post-upgrade synchronization, skill evaluation, LLM usage analytics, polyglot zgrep ROI telemetry, and cache recovery."
---

# Operator Telemetry, Cost Controls, and One-Shot Upgrade Guide

This guide documents the operational CLI surface introduced across ZQK `v0.11.4` through `v0.11.6` for keeping workspaces synchronized after binary upgrades, auditing LLM spend, measuring `zgrep` token savings, and verifying kernel skill seals.

---

## 1. One-Shot Post-Upgrade Synchronization (`zqk system upgrade`)

After installing or rebuilding a newer `zqk` binary, run a single idempotent command to synchronize built-in specs, seeded scheduler jobs, built-in policies, prompt templates, git hooks, agent onboarding files, supervised daemons, and project-local MCP health:

```bash
# Preview pending upgrade actions without modifying disk or restarting daemons
# Exits 0 when up to date, non-zero when actions are pending (CI-friendly)
zqk system upgrade --dry-run

# Apply all pending updates, recycle supervised daemons, and verify MCP health
zqk system upgrade

# Headless / CI upgrade without recycling local daemons
zqk system upgrade --no-recycle

# Machine-readable JSON report
zqk system upgrade --dry-run -f json
```

### What `zqk system upgrade` checks and reconciles
1. **Built-in specs & seeded objects:** Refreshes outdated object specs, lifecycle specs, seeded scheduler jobs, built-in policies, and prompt templates.
2. **Git hooks & agent onboarding:** Re-syncs repository git hooks and agent host onboarding artifacts while preserving project-local MCP isolation (`.mcp.json`).
3. **Daemon binary freshness:** Recycles overseer-supervised daemons (`ambient`, `privileged-writer`, `scheduler`, `steward`) so `stalebinary` returns to `false`.
4. **MCP verification:** Runs `zqk mcp doctor` to confirm the project-local stdio handshake and schema surface.

---

## 2. Kernel Skill Seal & Smoke Verification (`zqk skill eval` & `zqk skill verify`)

Every materialized kernel skill pack under `.agent/skills/` carries a cryptographic seal and rule-trigger contract.

```bash
# Verify cryptographic seals for all workspace skill packs
zqk skill verify --all

# Run full smoke-verification (seal + schema + rule-trigger fixtures)
zqk skill eval --all

# Evaluate a single skill pack with JSON output for CI pipelines
zqk skill eval --skill zqk-expert -f json
```

---

## 3. LLM Usage Analytics, Budget Alerts, and CSV Export (`zqk agent usage`)

ZQK records autonomous agent LLM invocations in `.zqk/logs/llm_usage.jsonl`. Query spend, error rates, budget thresholds, and exportable ledgers directly from the CLI:

```bash
# Summarize rolling 24-hour LLM token volume, cost, and error rate
zqk agent usage --since 24h

# Filter by model or provider and emit structured JSON
zqk agent usage --since 7d --model gemini-2.5-pro -f json

# Enforce a hard USD budget ceiling (exits non-zero if exceeded) and warning threshold
zqk agent usage --since 24h --budget-warn 10.00 --max-cost-usd 25.00

# Export filtered ledger rows as RFC 4180 CSV to stdout or a file
zqk agent usage --since 24h --export-csv -
zqk agent usage --since 7d --export-csv reports/llm-usage-7d.csv
```

### Rolling 24h Spend in `zqk workflow whats-next`
`zqk workflow whats-next` automatically surfaces a compact rolling 24-hour LLM spend summary (total calls, tokens, USD cost, error count, and top model) whenever `.zqk/logs/llm_usage.jsonl` contains recent entries.

---

## 4. Polyglot `zgrep` Cross-File References & ROI Telemetry

ZQK's AST-aware search engine supports 11 priority languages: **Go, C, C++, Rust, Java, Python, TypeScript, Vue.js (`.vue`), React (`.tsx`/`.jsx`), Ruby, and Shell**.

```bash
# Find cross-file definitions and references for a symbol across all 9 languages
zqk grep --refs EvaluateLLMSpend

# Inspect zgrep compliance ratio, estimated token savings, and top intercepted legacy tools
zqk grep --roi --since 24h
zqk grep --roi --since 7d -f json
```

The `--roi` scorecard reads `.zqk/logs/zgrep_compliance.jsonl` and reports:
- Total search invocations vs. `zgrep`-compliant invocations
- Intercepted legacy shell tool breakdown (`grep`, `rg`, `find`, `ag`, `ack`)
- Estimated tokens saved by token-budgeted search

---

## 5. Cache & Reverse-Reference Index Recovery (`zqk system check --refresh-cache`)

If you pull large upstream object changes or encounter stale reverse-reference entries in `.zqk/cache/reverse-reference-index.json`, run:

```bash
zqk system check --refresh-cache
```

Starting in `v0.11.5`, `--refresh-cache` rebuilds `reverse-reference-index.json` alongside the object ID cache so Tier-1 orphan reverse-reference checks reflect the exact live CAS graph.

---

## 6. Unified Diagnostics, Self-Test, Health Digest & Daemon Telemetry (`v0.11.6`)

`v0.11.6` introduces a unified operator diagnostics suite for rapid pre-flight checks, offline verification, and live daemon resource monitoring:

```bash
# Run all 6 unified workspace pre-flight checks (daemons, MCP, skills, alignment, hygiene, disk)
zqk system doctor
zqk system doctor -f json

# Run fast (<50ms) bounded offline post-install self-test (layout, polyglot search, skill seals, MCP)
zqk system self-test

# Inspect unified 24h/7d workspace health digest (alignment score, zgrep ROI, rolling LLM spend)
zqk system health-digest --since 24h

# Monitor supervised daemon RSS, CPU, file descriptors, and active .test processes with threshold alerts
zqk daemon top --max-rss-mb 512 --max-test-procs 10

# Roll up LLM spend and daily burn-rate projections by priority plan
zqk agent usage --since 7d --by-plan
```

---

## 7. Auto-Remediation, CI/SLA Gates & Release-Docs Parity (`v0.11.7`)

`v0.11.7` extends the operator diagnostics suite with safe auto-remediation, CI/SLA threshold gates, polyglot symbol-index telemetry, and multi-surface release parity verification:

```bash
# Safe opt-in auto-remediation for stale locks, orphaned temps, and stale daemons
zqk system doctor --fix

# Run post-upgrade self-test verification automatically after sync + daemon recycle + mcp doctor
zqk system upgrade --self-test

# Enforce CI/SLA health gates on alignment score and warnings
zqk system health-digest --since 24h --min-alignment-score 95
zqk system health-digest --since 24h --strict

# Inspect per-language polyglot symbol-index coverage and kind distribution
zqk grep --stats
zqk grep --stats --stats-lang go

# Verify release notes, docs portal, and website version parity before cutting a release
zqk ci release-preflight --version v0.11.7 --check-docs-parity --website-root ../zqkos-website
```

---

## 8. Targeted Diagnostics, Strict CAP Gates & 11-Language Search (`v0.11.9`)

`v0.11.9` adds targeted filtering and fail-closed CI gates across operator diagnostics and expands `zqk grep` to 11 polyglot AST languages (including Shell and Ruby):

```bash
# Run only selected health checks (daemons, mcp, skills, alignment, hygiene, disk)
zqk system doctor --check daemons,disk

# Filter daemon telemetry to active enabled or stale-binary daemons
zqk daemon status --enabled-only
zqk daemon status --stale-only

# Fail closed if the CAP scheduler is stopped, heartbeat is overdue, or loop is quarantined
zqk agent cap status --strict

# Inspect Shell and Ruby polyglot AST symbol coverage or emit compact match summaries
zqk grep --stats --stats-lang shell,ruby
zqk grep -l 'Engine'
zqk grep -c 'Engine'

# Reverse-sort object listings without verbose sort flags
zqk object list priority_plan --sort-by id --sort-desc --limit 5
```

---

## 9. Strict Daemon Gating, MCP YAML Parity & Scoped Docman/Search Filters (`v0.11.10`)

`v0.11.10` adds fail-closed daemon fleet gating, structured YAML output for MCP diagnostics, repeatable `--include`/`--exclude` search globs, and `--path`-scoped docman registration and verification:

```bash
# Fail closed if the overseer is down or any enabled daemon is stopped/stale
zqk daemon status --strict

# Emit machine-readable YAML from MCP diagnostics and session pruning
zqk mcp doctor -f yaml
zqk mcp prune --dry-run -f yaml

# Scope docman registration and cryptographic verification to specific files or subtrees
zqk docman register --path docs/releases/v0.11.10.md
zqk docman verify --path docs/releases/v0.11.10.md -f json

# Combine repeatable --include and --exclude globs in polyglot zgrep
zqk grep --include '*.go' --exclude '*_test.go' -l "Engine"
```

---

## 10. Uniform Structured YAML (`-f yaml`) CLI Parity (`v0.11.11`)

`v0.11.11` extends machine-readable `-f yaml` structured output across ZQK's explainability, inbox, health check, matrix, query, mutation, router, vector, eval, and steering command surfaces:

```bash
# Inspect kernel acronyms, autonomy inbox, and health checks in YAML
zqk explain BLI -f yaml
zqk inbox list -f yaml
zqk healthchk run wal_backlog -f yaml

# Query vectors, ZPARQL graphs, and LLM scrutiny telemetry in YAML
zqk vector list -f yaml
zqk eval llm-scrutiny -f yaml

# Verify release notes cryptographic sealing in YAML
zqk docman verify --path docs/releases/v0.11.11.md -f yaml
```
