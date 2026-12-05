---
name: community-object-steward
description: CLI-only CAS: mint/update/promote via the branded CLI, never edit .zqk/process YAML.
seal_hash: 231cc3d53bb3a9bddcb6321b42a1104c8c747dfeee8676d7e5e6a589e8c67537
seal_version: 1.0.0
seal_issuer: system:cli
seal_date: 2026-12-04T17:04:14-08:00
---

# Kernel Object Stewardship (CLI-only CAS)

## Objective
Keep the knowledge kernel coherent. Process data under `.zqk/process/` is content-addressed. Hand-edits break filenames, caches, and `object get`.

## Protocol
1. **Mint**: `zqk new <kind> --title "..."` (draft plane; `--cas` to materialize directly). Requirements/goals/milestones auto-run `zqk workflow gen-trace-pipeline` unless `--skip-trace-pipeline`. Do not hand-mint a 1:1 REQ→CRIT.
2. **Enrich**: Use `zqk object ref add <id> <target_id>` to link graph relationships (`goal_refs`, `workstream_refs`, `priority_plan_ref`, `persona_refs`). Use `zqk object update <id> --field key=value` or `--file` strictly for scalar content (e.g. titles, descriptions, metrics). `created_at` is immutable; `updated_at`/`updated_by` advance automatically on every mutation.
3. **Promote & Sync**: `zqk object promote <id>` one hop when preconditions pass (bare ID supported; archive recovery and cascade blast-radius reporting built in). Run `zqk sync [all|specs|hooks]` after binary upgrades to refresh embedded specs, hooks, policies, and built-in scheduler jobs. Do not claim complete without VDS (`zqk workflow vds evaluate`).
4. **Forbidden**: editor save, `sed`, or rewrite of `.zqk/process/**/*.yaml`. Untracked hash YAML is kernel state — never `git clean` it.
5. **Roadmap Gantt**: Roadmaps frame products; workstreams are lanes; priority_plans are columns. A PRI stays `originated` until it has a workstream lane, written identity, and persona/team refs; grooming then active requires a shovel-ready BLI.
6. **Binary & MCP**: examples use the default executable token. Live name is `brand.executable_name`. Do not export `ZQK_PROJECT_ROOT` in the shell profile, and keep MCP configuration project-local rather than global.
