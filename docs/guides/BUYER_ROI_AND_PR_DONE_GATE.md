# Buyer ROI Telemetry & Drop-In PR Done-Gate Adoption Guide

## Overview

Engineering leaders and platform teams adopt ZQK to prove that autonomous and human-assisted delivery meets deterministic quality gates while controlling LLM token spend. This guide documents two production-ready capabilities:

- **`zqk reports roi`**: A deterministic CLI report aggregating Return on Investment (ROI) telemetry from the Knowledge Kernel Content-Addressable Storage (CAS) and local operational telemetry stores.
- **`.github/actions/zqk-done-gate`**: A drop-in composite GitHub Action enforcing Verifiable Decomposition Spine (VDS), Definition of Done (DoD) lineage, and `zqk-vet` static verification gates while publishing an executive ROI summary to `GITHUB_STEP_SUMMARY`.

Both capabilities are fail-closed on invalid inputs or gate failures, read-only against kernel objects, and degrade gracefully on fresh brownfield repositories where optional telemetry files do not yet exist.

## Executive ROI Proof Points

`zqk reports roi` organizes measurable engineering value into three buyer-legible domains:

1. **Verified Closures**: Counts completed backlog items (overall and within the lookback window), completed priority plans, validated criteria, and the Abstract Syntax Tree (AST) / criteria-verified closure rate (`closure_verification_rate_pct`).
2. **Defect & Gate Prevention**: Tracks resolved technical debt, active governance policies and validation rules, total CLI invocations and failures caught before merge, and ambient rollup health (system check issues, ghost references, and audit events).
3. **Token-Budget Savings**: Measures `zgrep` compliance ratio against raw shell search invocations and reports estimated tokens saved over the lookback window.

On a clean repository with zero objects and no telemetry files yet, `telemetry_status` reports `no_telemetry` with zero counts rather than crashing.

## Running `zqk reports roi`

Invoke `zqk reports roi` from any ZQK workspace with `--format` (`table`, `markdown` / `md`, `json`, `yaml`) and `--since` (duration like `30d`, `7d`, `24h`, or an RFC3339 UTC timestamp; defaults to `30d`):

```bash
# Default table summary over the last 30 days
zqk reports roi

# Markdown table for executive briefings or pull request summaries
zqk reports roi --format markdown --since 30d

# Machine-readable JSON payload since an explicit UTC timestamp
zqk reports roi --format json --since 2026-01-01T00:00:00Z

# YAML output over the last 7 days
zqk reports roi --format yaml --since 7d
```

Invalid or non-positive `--since` values (such as `-7d`, `0h`, or malformed timestamps) fail closed with a non-zero exit code.

## Multi-Repo Fleet ROI Benchmarking (`--benchmark`, `--repos`)

Platform and engineering leadership teams running ZQK across multiple services can aggregate and compare ROI metrics across a repository fleet:

```bash
# Multi-repo executive ROI rollup
zqk reports roi --repos ./svc-api,./svc-billing --since 30d

# Comparative fleet benchmark (per-repo breakdown + fleet totals) in Markdown or JSON
zqk reports roi --benchmark --repos ./svc-api,./svc-billing --since 30d --format markdown
zqk reports roi --benchmark --repos ./svc-api,./svc-billing --since 30d --format json
```

- **`--repos <paths>`**: Aggregates Verified Closures, Defect & Gate Prevention, and Token-Budget Savings across the specified repository roots.
- **`--benchmark`**: Emits comparative per-repository metrics alongside fleet-wide totals and averages (closure verification rates, `zgrep` compliance ratios, and estimated tokens saved) for executive reviews and pilot-to-production evaluations.

### Fail-Closed `--repos` Path & Security Boundaries

To prevent unintended filesystem traversal or credential exposure in CI and shared runners, `--repos` validates every target path fail-closed before reading telemetry:

- **Symlinks rejected:** Symlinked repository roots or symlink path components are refused.
- **Path-traversal globs rejected:** Relative `..` traversal sequences and unexpanded/wildcard glob patterns are refused.
- **Secret-bearing paths rejected:** Paths pointing to or containing secret/credential stores (such as `.env`, `.ssh`, or keystore/credential paths) are rejected safely without leaking secret contents.

For search-only token-savings rollups across `--lite` or uninitialized repositories, see [`zqk grep --roi --repos`](./ZGREP_POLYGLOT_AND_PILOT_ROI_GUIDE.md#4-measuring-day-0-vs-day-25-pilot-roi-zqk-grep---roi).

## Sample Output Formats

### Markdown Output (`--format markdown`)

```markdown
## Executive ROI Telemetry Summary

- **Telemetry Status:** `active`
- **Lookback Window:** `30d`
- **Window Start (UTC):** `2026-11-16T00:00:00Z`
- **Generated At (UTC):** `2026-12-16T00:00:00Z`

| Category | Metric | Value |
|---|---|---|
| Verified Closures | Completed Backlog Items | 10 / 12 (in window: 6) |
| Verified Closures | AST/Criteria-Verified Closures | 10 (100.0%) |
| Verified Closures | Completed Priority Plans | 2 / 3 |
| Verified Closures | Validated Criteria | 30 / 36 |
| Defect Prevention | Technical Debt Resolved | 4 / 5 |
| Defect Prevention | Active Policies / Rules | 8 / 14 |
| Defect Prevention | CLI Invocations / Failures Caught | 420 / 19 |
| Token Savings | zgrep Compliance Ratio | 96.0% (144/150) |
| Token Savings | Estimated Tokens Saved | 864000 |
```

### JSON Output (`--format json`)

The JSON payload mirrors the same three sections (`verified_closures`, `defect_prevention`, `token_savings`) alongside top-level `report_type`, `telemetry_status`, `since_window`, `since_utc`, and `generated_at` fields for dashboards and BI ingestion.

## 5-Minute Brownfield PR Done-Gate Adoption

Add `.github/workflows/zqk-done-gate.yml` to any existing repository to enforce ZQK PR Done-Gates in under five minutes:

```yaml
name: ZQK PR Done-Gate

on:
  pull_request:
    branches: [main]

permissions:
  contents: read

jobs:
  done-gate:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version: "1.24"
      - name: Run ZQK PR Done-Gate
        id: zqk_gate
        uses: ./.github/actions/zqk-done-gate
        with:
          zqk-version: "latest"
          run-vds: "true"
          run-dod: "true"
          run-vet: "true"
          working-directory: "."
          post-summary: "true"
```

When adopting incrementally on a brownfield codebase, teams can enable `run-vds`, `run-dod`, and `run-vet` independently and consume step outputs (`vds-status`, `dod-status`, `vet-status`, `roi-summary-path`) in downstream release or notification jobs.

## Action Inputs, Outputs & Fail-Closed Semantics

The composite action at [`.github/actions/zqk-done-gate/action.yml`](../../.github/actions/zqk-done-gate/action.yml) exposes the following contract:

| Direction | Name | Default | Purpose |
|---|---|---|---|
| Input | `zqk-version` | `latest` | CLI version to install, or `source` to build locally. |
| Input | `run-vds` | `true` | Runs `zqk workflow vds evaluate --format json`. |
| Input | `run-dod` | `true` | Runs `zqk test dashboard --check-dod`. |
| Input | `run-vet` | `true` | Runs `zqk-vet --suite hygiene,tree_police`. |
| Input | `working-directory` | `.` | Workspace directory where gates execute. |
| Input | `post-summary` | `true` | Appends Done-Gate and ROI Markdown tables to `GITHUB_STEP_SUMMARY`. |
| Output | `vds-status` | — | `pass`, `fail`, or `skipped`. |
| Output | `dod-status` | — | `pass`, `fail`, or `skipped`. |
| Output | `vet-status` | — | `pass`, `fail`, or `skipped`. |
| Output | `roi-summary-path` | — | Path to the generated Markdown ROI summary file. |

All enabled gates run to completion so reviewers see the complete failure matrix in `GITHUB_STEP_SUMMARY`, and the step exits non-zero (`exit 1`) if any enabled gate fails.

## Related Guides

- [Polyglot `zgrep` AST Search, Agent Compliance & Pilot ROI Guide](./ZGREP_POLYGLOT_AND_PILOT_ROI_GUIDE.md)
- [Kernel Object Administration](./KERNEL_OBJECT_ADMINISTRATION.md)
- [Verification Matrix Specification](../quality/VERIFICATION_MATRIX_SPECIFICATION.md)
