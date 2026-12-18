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

Unknown `--vendor` values fail closed. Live purge (`--dry-run=false`) is refused
until mutation gates land behind this planner.

## Never unlink

Never delete OAuth, MCP, credential, or settings files. Treat anything listed
under `preserved` as protected. Shared SQLite/JSON targets under
`scrub_candidates` may be scrubbed in place later; do not `rm` those database
files wholesale.

## Headless Claude workers

Prefer `--no-session-persistence` when spawning headless Claude workers so
session transcripts are not written to disk at all.

## Spec

Filesystem map and quiescence gates: [vendor-data-purge.md](../specs/vendor-data-purge.md).
