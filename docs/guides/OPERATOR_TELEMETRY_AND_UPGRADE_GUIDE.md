# Operator Telemetry, Skill Verification, and One-Shot Upgrade Guide

This guide covers the core day-2 operational commands introduced in ZQK `v0.11.5` for safe binary upgrades, LLM spend & budget governance, kernel skill smoke-verification, polyglot `zgrep` cross-file navigation & ROI telemetry, and cache/index recovery.

## Table of Contents

1. [One-Shot Post-Upgrade Synchronization (`zqk system upgrade`)](#1-one-shot-post-upgrade-synchronization-zqk-system-upgrade)
2. [LLM Spend Analytics, Budget Alerts, and CSV Export (`zqk agent usage`)](#2-llm-spend-analytics-budget-alerts-and-csv-export-zqk-agent-usage)
3. [Rolling 24-Hour LLM Spend in `zqk workflow whats-next`](#3-rolling-24-hour-llm-spend-in-zqk-workflow-whats-next)
4. [Kernel Skill Seal & Rule Smoke-Verification (`zqk skill verify` & `zqk skill eval`)](#4-kernel-skill-seal--rule-smoke-verification-zqk-skill-verify--zqk-skill-eval)
5. [Polyglot `zgrep` Cross-File References & Compliance ROI (`--refs` & `--roi`)](#5-polyglot-zgrep-cross-file-references--compliance-roi---refs----roi)
6. [Cache & Reverse-Reference Index Recovery (`zqk system check --refresh-cache`)](#6-cache--reverse-reference-index-recovery-zqk-system-check---refresh-cache)

---

## 1. One-Shot Post-Upgrade Synchronization (`zqk system upgrade`)

After installing a new `zqk` release (via Homebrew, GitHub Releases, or `go build`), run `zqk system upgrade` to bring built-in specs, seeded scheduler jobs, policies, prompt templates, git hooks, agent onboarding files, supervised daemons, and project-local MCP configuration onto the new binary in a single idempotent command.

### Preview Pending Actions (`--dry-run`)

```bash
zqk system upgrade --dry-run
```

`--dry-run` inspects the workspace without mutating disk or restarting daemons. It exits `0` when everything is up to date and non-zero when upgrade actions are pending — making it safe to run in CI or pre-flight checks.

### Apply Full Post-Upgrade Synchronization

```bash
# Full upgrade (specs, jobs, policies, hooks, agent-onboard, daemon recycle, MCP doctor)
zqk system upgrade

# Headless / CI mode (skip daemon recycle and onboarding refresh)
zqk system upgrade --no-recycle --no-onboard -f json
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--dry-run` | `false` | Preview pending upgrade actions without modifying disk or restarting daemons. |
| `--no-recycle` | `false` | Skip recycling supervised daemons onto the new binary. |
| `--no-onboard` | `false` | Skip refreshing agent onboarding configs, hooks, and skill packs. |
| `-f, --format` | `table` | Output format (`table`, `json`, `yaml`). |

---

## 2. LLM Spend Analytics, Budget Alerts, and CSV Export (`zqk agent usage`)

`zqk agent usage` aggregates token counts, estimated USD spend, latency, and error rates directly from `.zqk/logs/llm_usage.jsonl` with optional budget gates and RFC 4180 CSV export.

### Common Queries

```bash
# Rolling 24-hour summary across all providers and models
zqk agent usage --since 24h

# Filter by provider, model, status, or task
zqk agent usage --since 7d --provider anthropic --status failed

# Enforce a spend budget gate in CI or autonomous loops
zqk agent usage --since 24h --budget-warn 10.00 --max-cost-usd 25.00

# Export filtered records to CSV (stdout or file path)
zqk agent usage --since 7d --export-csv -
zqk agent usage --since 30d --export-csv reports/llm-usage.csv
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--since` | `""` | Trailing duration filter (e.g. `15m`, `24h`, `7d`). |
| `--provider` | `""` | Filter by LLM provider. |
| `--model` | `""` | Filter by LLM model identifier. |
| `--status` | `""` | Filter by execution status (e.g. `success`, `failed`). |
| `--task-id` | `""` | Filter by task ID. |
| `--budget-warn` | `0` | Emit a warning when total USD spend meets or exceeds this threshold (`0` disables). |
| `--max-cost-usd` | `0` | Exit non-zero when total USD spend exceeds this threshold (`0` disables). |
| `--export-csv` | `""` | Write filtered records as RFC 4180 CSV to a file path or `-` for stdout. |
| `--limit` | `20` | Maximum recent records to include (`0` omits recent rows). |
| `-f, --format` | `table` | Output format (`table`, `json`, `yaml`, `csv`). |

---

## 3. Rolling 24-Hour LLM Spend in `zqk workflow whats-next`

`zqk workflow whats-next` automatically reads `.zqk/logs/llm_usage.jsonl` and surfaces a compact rolling 24-hour LLM spend summary (total tokens, USD cost, error count, and top model) alongside the active priority plan and kernel ambience. When no usage ledger exists yet, the section degrades cleanly without error.

```bash
zqk workflow whats-next
zqk workflow whats-next -f json
```

---

## 4. Kernel Skill Seal & Rule Smoke-Verification (`zqk skill verify` & `zqk skill eval`)

Workspace skill packs under `.zqk/skills/` carry cryptographic seals and structured operational rules. Use `zqk skill verify` to validate seals and `zqk skill eval` to smoke-test seals, manifest schema, and rule-trigger fixtures in one pass.

```bash
# Verify cryptographic seals on all workspace skill packs
zqk skill verify --all

# Smoke-test seal, schema, and rule triggers for all workspace skills
zqk skill eval --all

# Evaluate embedded built-in skills from the bootstrap archive
zqk skill eval --embedded -f json

# Evaluate with custom YAML rule-trigger fixtures (strict exit non-zero on failure)
zqk skill eval --all --fixtures ./testdata/skill-fixtures --strict
```

| Flag (`zqk skill eval`) | Default | Description |
| :--- | :--- | :--- |
| `--all` | `false` | Evaluate all skill packs under `.zqk/skills/`. |
| `--embedded` | `false` | Evaluate embedded built-in skills from the bootstrap archive. |
| `--fixtures` | `""` | Optional directory containing YAML rule-trigger fixture files. |
| `--strict` | `true` | Exit non-zero if any evaluated skill fails seal, schema, or rule checks. |
| `-f, --format` | `table` | Output format (`table`, `json`, `yaml`). |

---

## 5. Polyglot `zgrep` Cross-File References & Compliance ROI (`--refs` & `--roi`)

### Cross-File Symbol References (`--refs`)

`zqk grep --refs <symbol>` resolves cross-file definitions and call/reference sites across all 9 supported polyglot AST languages (**Go, C, C++, Rust, Java, Python, TypeScript, Vue.js, and React TSX/JSX**):

```bash
# Find cross-file definitions and references in compact token-budgeted output
zqk grep --refs Engine -f compact --max-tokens 2000

# Structured JSON output for programmatic consumption
zqk grep --refs BuildHealthDigest -f json
```

### Compliance Interceptor ROI Scorecard (`--roi`)

Track how effectively agents use `zqk grep` instead of raw shell `grep`/`rg`/`find` commands, including a live breakdown of the top intercepted legacy tools and estimated token savings:

```bash
# Rolling 24-hour compliance ROI scorecard
zqk grep --roi --since 24h

# Enforce a minimum compliance floor across one or more repositories
zqk grep --roi --since 7d --min-compliance 85.0
```

---

## 6. Cache & Reverse-Reference Index Recovery (`zqk system check --refresh-cache`)

When performing bulk object migrations or recovering from interrupted writes, run `zqk system check --refresh-cache` to force a full rebuild of both the object ID cache and `.zqk/cache/reverse-reference-index.json`, eliminating stale orphan reverse-reference false positives:

```bash
zqk system check --refresh-cache
```
