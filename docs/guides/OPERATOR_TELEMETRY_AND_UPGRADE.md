---
title: "Operator Telemetry, Cost Controls, and One-Shot Upgrade Guide"
description: "Unified reference for ZQK post-upgrade synchronization, skill evaluation, LLM usage analytics, polyglot zgrep ROI telemetry, and cache recovery."
---

# Operator Telemetry, Cost Controls, and One-Shot Upgrade Guide

This guide documents the operational CLI surface introduced across ZQK `v0.11.4` and `v0.11.5` for keeping workspaces synchronized after binary upgrades, auditing LLM spend, measuring `zgrep` token savings, and verifying kernel skill seals.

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

ZQK's AST-aware search engine supports 9 priority languages: **Go, C, C++, Rust, Java, Python, TypeScript, Vue.js (`.vue`), and React (`.tsx`/`.jsx`)**.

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

## 6. Post-Install Self-Test, Doctor Auto-Remediation & Daemon Guardrails

For rapid offline verification after upgrading or recycling daemons, ZQK provides three complementary diagnostics commands:

```bash
# Run bounded offline self-test (<50ms): workspace layout, Go+Python call-graph, skill seals, and project-local MCP config
zqk system self-test
zqk system self-test -f json

# Inspect pre-flight health and opt-in to safe auto-remediation (stale locks, alignment cache, stale daemon binary)
zqk system doctor
zqk system doctor --fix

# Live supervised daemon RSS, CPU%, FD count, and active test-process guardrails
zqk daemon top
zqk daemon top --max-rss-mb 512 --max-test-procs 10
zqk daemon top --watch --interval 5s --max-snapshots 3 -f json
```

For release engineering pre-flight and multi-surface docs/website version-parity checks, see the [Release Operations & Multi-Surface Synchronization Runbook](./RELEASE_OPERATIONS.md) (`zqk ci release-preflight --version vX.Y.Z --check-docs-parity`).
