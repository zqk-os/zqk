# ADR: Unified Operator Diagnostics and Post-Upgrade Self-Healing Architecture

- **Status:** Accepted
- **Date:** 2026-12-05
- **Scope:** CLI ergonomics (`cmd/zqk/system`, `cmd/zqk/daemon`), workspace health aggregation (`pkg/system`), daemon lifecycle management (`pkg/daemon`)

## Context

As the ZQK Knowledge Kernel matured to manage supervised background daemons (`ambient`, `privileged-writer`, `scheduler`, `steward`), project-local MCP configurations (`.mcp.json`), workspace skill packs (`.agent/skills/`), and continuous alignment indexes, operators faced fragmented post-upgrade and troubleshooting workflows. Diagnosing a degraded workspace required running five or more separate commands (`daemon status`, `mcp doctor`, `skill eval`, `system check`, and manual filesystem inspection for stale locks or orphaned temp files), and upgrading the binary required manually synchronizing assets and recycling daemons in the right order.

Furthermore, unguarded host-level test runs or stale binary daemons could silently starve host resources or serve outdated schemas after a release upgrade.

## Decision

We standardize operator diagnostics and post-upgrade recovery around a cohesive, layered surface in `pkg/system` and `cmd/zqk`:

1. **One-Shot Post-Upgrade Orchestrator (`zqk system upgrade`):**
   - Executes deterministic, ordered convergence steps: workspace asset synchronization, atomic daemon recycle (`stalebinary: false` verified via `binarysha256`), and project-local MCP verification.
   - Supports `--dry-run` for zero-mutation pre-flight previews.

2. **Unified Pre-Flight Diagnostics (`zqk system doctor`):**
   - Aggregates five canonical health probes into a single pass/warn/fail table and structured JSON report:
     - `daemons`: overseer liveness and enabled daemon binary freshness (`stalebinary == false`).
     - `mcp`: strictly project-local `.mcp.json` configuration health (never mutates global user IDE configs).
     - `skills`: cryptographic seal, schema, and rule verification across all workspace skills (`zqk skill eval --all`).
     - `alignment`: Knowledge Kernel alignment score and freshness.
     - `hygiene`: zero stale lock files and zero orphaned temporary files.

3. **Rolling Health Digest (`pkg/system/health_digest.go` & `zqk system health-digest`):**
   - Computes bounded time-window (`--since 24h`) workspace health summaries combining daemon stability, LLM usage/cost telemetry, and kernel integrity metrics.

4. **Bounded Offline Self-Test (`pkg/system/self_test.go`):**
   - Provides a fast, deterministic post-install verification suite that runs strictly offline with bounded concurrency so operators can validate a fresh binary without spawning unbounded `.test` processes.

5. **Live Daemon Resource Telemetry (`zqk daemon top`):**
   - Surfaces per-daemon RSS, CPU, file descriptors, child process counts, and active `.test` process pressure to detect resource starvation or fork-bomb conditions early.

## Invariants

- **Project-Local Isolation:** Diagnostics and upgrade flows MUST target only the active project workspace (`.mcp.json`, `.zqk/`, `.agent/`) and MUST NOT write to global user configuration directories.
- **Read-Only by Default:** `doctor`, `health-digest`, `self-test`, and `daemon top` perform zero mutations to repository or kernel state.
- **Structured Parity:** Every diagnostic surface emits both human-readable tables and machine-parseable JSON (`-f json`) for CI and autonomous agent consumption.
- **Bounded Resource Footprint:** All diagnostic probes execute with explicit timeouts and bounded concurrency.

## Consequences

- **Positive:** Operators and autonomous agents have a single, predictable command vocabulary for post-upgrade verification and triage, reducing mean time to recovery after upgrades.
- **Positive:** Binary staleness across supervised daemons is caught deterministically via SHA-256 comparison rather than ad-hoc PID checks.
- **Trade-off:** Adding new diagnostic domains requires maintaining parity between `pkg/system` engines, CLI command specs (`.zqk/cli/specs/`), and `zqk-vet` validation rules.
