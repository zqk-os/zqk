---
name: community-tpm-orchestration
description: Technical program management, priority plans, and work claiming for this SKU.
seal_hash: 8561d96eea2be76f99d1df24d9be16642c5351a273026c2fb54a4d15003c7f92
seal_version: 1.0.0
seal_issuer: system:cli
seal_date: 2026-12-04T17:04:14-08:00
---

# Technical Program Management and Swarm Orchestration

## Objective
Drive coherent, deterministic progress across autonomous agent swarms by anchoring work in the knowledge kernel.

## Orchestration Protocol
1. **Self-Discovery & CAP Loop Activation**:
   - Query `zqk workflow whats-next --format json` to discover active mission, priority plans, runway depth, and kernel hygiene alerts.
   - Manage the persistent CAP gate via `zqk agent cap start|status|wait|stop`. Use `zqk agent cap wait` for event-driven wakeup instead of synthetic polling timers, and never idle at summary milestones.
2. **Atomic Task Ownership & Plan Branch Isolation**:
   - Ensure all workstreams have dedicated backlog items with clear priorities (`P0`, `P1`).
   - Provision plan branches via `zqk plan branch` (creates ref/worktree without mutating the primary working tree under live daemons) and dispatch parallel craftsmen in isolated worktrees.
   - Hydrate every subagent prompt with `zqk agent prepare-context` before launch.
   - Coordinate task claims to avoid duplicate effort across peer agents.
3. **Mesh Coordination & Project-Local MCP**:
   - Use `zqk feed emit-status` and `zqk feed steer` to maintain real-time mesh alignment with peer agents.
   - Keep MCP configuration strictly project-local (avoid global MCP pins to prevent cross-project node hijacking).
4. **Daemon Supervision, Upgrade Sync & Release Gate Verification**:
   - Run `zqk sync all` after upgrades to refresh stale built-in scheduler jobs, specs, hooks, and community policies.
   - Keep `ambient`, `privileged-writer`, `scheduler`, and `steward` supervised under the overseer (`zqk daemon status` / `zqk daemon recycle` after binary rebuilds).
   - Ensure pre-commit `zqk-vet` and `zqk system check --auto-remedy` report 0 blockers before merging.
   - Use native `zqk gate stage|review|approve|reject` for SHA-256 human-in-the-loop approvals, `zqk eval validate|run|matrix` for rubric scoring, and `zqk test discover|bind` to keep `TST-*` lineage bound to `CRIT-*`/`REQ-*` objects.

