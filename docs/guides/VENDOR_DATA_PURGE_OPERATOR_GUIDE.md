# Vendor Data Purge Operator Guide

## Purpose

`zqk system vendor-purge` plans a controlled cleanup of disposable coding-agent
session data for Antigravity, Cursor, and Claude Code. Default mode is dry-run:
it lists never-unlink (preserved) paths versus disposable wipe candidates and
scrub-in-place targets without mutating the filesystem.

## Quick start

```bash
# Plan all known vendors (no deletes)
zqk system vendor-purge --dry-run

# Scope to one vendor / OS catalog
zqk system vendor-purge --dry-run --vendor cursor --os darwin

# Machine-readable report
zqk system vendor-purge --dry-run --vendor claude -f json
```

Unknown `--vendor` values fail closed. Live mutate requires `--execute` (or
`--dry-run=false`) plus `--confirm`, and runs only after Gates 1-4 succeed.

## Report fields

Dry-run JSON (and table) reports classify paths into:

- `preserved` — never unlink (OAuth, MCP, credentials, settings)
- `candidates` — disposable session trees safe to wipe when quiescent
- `scrub_candidates` — shared SQLite/JSON stores that may be scrubbed in place later

Counts (`preserved_count`, `candidates_count`, `scrub_candidates_count`) mirror
those lists. Treat `never_unlink_warning` as mandatory operator guidance.

## Audit telemetry

Both dry-run and live modes emit a stable preserved-vs-purged audit schema so
operators can diff plans against outcomes:

| Field | Dry-run | Live |
| :--- | :--- | :--- |
| `mode` | `dry_run` | `live` |
| `preserved` / `candidates` / `scrub_candidates` | planned paths | same plan snapshot |
| `skipped` | echoes `preserved` (never-unlink) | preserved plus any disposable/scrub targets left untouched |
| `purged` | empty list | disposable paths actually removed |
| `scrubbed` | omitted / N/A | shared stores scrubbed in place |
| `gate_results` | empty list (gates not run) | Gate 1–4 pass/fail with optional `detail` |
| `*_count` | lengths of the lists above | same, plus `purged_count` / `skipped_count` / `scrubbed_count` |
| `gates_passed` / `mutated` | N/A | true only when all gates passed and mutation ran |

Live mutate remains opt-in and refuse-closed until the executor lands; dry-run
stays the default. When live is enabled, any failed gate MUST leave `purged`
empty and `mutated=false`.

## Never unlink

Never-unlink rule: never delete OAuth, MCP, credential, or settings files.
Treat anything listed under `preserved` as protected. Shared SQLite/JSON
targets under `scrub_candidates` may be scrubbed in place later; do not `rm`
those database files wholesale.

## Path catalog

OS-aware disposable vs protected roots (darwin/linux). Dry-run emits the live
classification; this table is the operator checklist. Full map:
[vendor-data-purge.md](../specs/vendor-data-purge.md).

### Antigravity

- disposable: `~/.gemini/antigravity*/brain/`, `conversations/`, `implicit/`,
  `context_state/`, `knowledge/`, `antigravity-backup/`, CLI/log trees
- scrub-in-place: Electron `state.vscdb` (chat index keys only — never unlink)
- never-unlink: `mcp_config.json`, `onboarding.json`, `installation_id`,
  `~/.gemini/config/projects/*.json`, Antigravity `state.vscdb`

### Cursor

- disposable: `~/.cursor/chats/`, `~/.cursor/acp-sessions/`,
  `~/.cursor/projects/*/agent-transcripts/`
- scrub-in-place: workspace/global `state.vscdb` composer/chat keys;
  optional `ai-code-tracking.db` hash rows
- never-unlink: `~/.cursor/mcp.json`, `cli-config.json`, `auth.json`,
  globalStorage `state.vscdb` (auth lives here)

### Claude

- disposable: `~/.claude/projects/{encoded-cwd}/*.jsonl` and session trees,
  `memory/`, `file-history/`, `todos/`, `tasks/`, `plans/`, `session-env/`,
  `shell-snapshots/`, `paste-cache/`, `debug/`, `history.jsonl`
- scrub-in-place: `~/.claude.json` `projects[path].history` (reset array;
  remove `.claude.json.backup.*`)
- never-unlink: `.credentials.json`, `~/.claude.json` file itself,
  `settings.json`, `CLAUDE.md`, `skills/`, `agents/`, `plugins/`

## Atomic purge recipes

After quiescence gates pass:

1. **Disposable epochs:** `os.Rename` the tree to a staging path on the **same
   volume**, then `RemoveAll` the staging path. Never cross-device move then
   unlink — that is not atomic.
2. **Shared SQLite scrub (unlocked):** open with `busy_timeout=0`, take
   `BEGIN IMMEDIATE`, apply deletes, `PRAGMA wal_checkpoint(TRUNCATE)`,
   `VACUUM`, commit. If busy, defer — do not force-unlink the DB file.
3. **Cursor / Antigravity `state.vscdb`:** scrub chat/composer keys in
   `ItemTable` / `cursorDiskKV` (`composerData:%`, `bubbleId:%`, …). Never
   `rm` globalStorage `state.vscdb` (OAuth).
4. **Claude `~/.claude.json`:** parse JSON, set `projects[path].history` to
   `[]`, write via temp + atomic rename; delete `.claude.json.backup.*`.
   Keep the credentials/settings files listed under never-unlink.

SQL recipes live in [vendor-data-purge.md](../specs/vendor-data-purge.md).

## Quiescence protocol

Do not wipe solely after parent CLI `cmd.Wait()`. Mutation requires all four
gates (details in the spec):

1. **Gate 1 (process-group drain):** workers spawned with `Setpgid`; confirm
   process-group gone (`ESRCH` on `-pgid`).
2. **Gate 2 (targeted agent FD scan):** no `agy` / `language_server` /
   `Antigravity` / `cursor-agent` / `Cursor` / `claude` PID holds an open FD
   under the target tree (inspect agent PIDs only — avoid slow `lsof +D`).
3. **Gate 3 (WAL-aware stability):** zero byte delta across ~500ms and latest
   `mtime` including `-wal`, `-shm`, `.lock`, `.jsonl` older than the quiet
   window (≥3s). Checking only `store.db` mtime misclassifies live WAL writers.
4. **Gate 4 (lock probe):** `_busy_timeout=0` + `BEGIN IMMEDIATE` before shared
   SQLite scrub, or same-volume atomic rename readiness for disposable trees.

Hot WAL/sidecar trees and open agent FDs fail closed — abort and retry later.

## Headless Claude workers

Prefer `--no-session-persistence` when spawning headless Claude workers so
session transcripts are not written to disk at all.

## Spec

Filesystem map and quiescence gates: [vendor-data-purge.md](../specs/vendor-data-purge.md).
