# ADR: `.zqk/logs` Total-Budget Tail-Truncation Fallback

**Status:** Accepted  
**Date:** 2026-12-22  
**Scope:** `pkg/resourcehygiene` (`logs_budget_fallback.go`, `file_budgets.go`, `logs_budget_fallback_test.go`)

---

## Context

Layer 0 disk-hygiene enforcement (`SweepFileBudgets`) assigns `.zqk/logs` a 16 MiB total budget under `rotate_and_prune`. Previously, `enforceDirectoryBudget` reclaimed log bytes through four passes:

1. Orphaned temp file reaping (`IsTempFileName` older than `TempOrphanAge`).
2. Age retention removal (`MaxAge`, default 48 hours).
3. Per-file truncation (`MaxFileBytes`, default 2 MiB) on individually oversized logs.
4. Oldest-first eviction restricted to rotated backups matching `<base>-<timestamp>-<n>.log`.

When multiple active logs stayed below `MaxFileBytes` while their aggregate exceeded `MaxBytes` (e.g., four 5 MiB logs under a 10 MiB cap, or ten 1.8 MiB logs under the 2 MiB default), none of the four passes reclaimed bytes, leaving `.zqk/logs` permanently over 16 MiB and failing `zqk system check`.

---

## Decision

We add a deterministic, newline-safe total-budget tail-truncation fallback in `pkg/resourcehygiene/logs_budget_fallback.go`, invoked as Step 6 of `enforceDirectoryBudget` in `pkg/resourcehygiene/file_budgets.go`:

1. **Strict Trigger Guard:** Runs only for `.zqk/logs` (`dirKey == paths.LogsDir || pol.Policy == "rotate_and_prune"`) when `pol.MaxBytes > 0` and `st.currentBytes > pol.MaxBytes` after standard passes.
2. **Protection & Containment:**
   - Adds `paths.AgentChatChannelEventsFile` (`agent_chat_channel.jsonl`) to `isProtectedStewardFile` alongside `issues.json`, `*-summary.json`, locks, PIDs, keepalives, and steward metrics, preserving 1-based chat sequence cursors.
   - Verifies `isRealDir(logsDir)`, skips symlinks and non-regular entries, confines paths via `safepath.JoinUnderRoot`, and re-verifies `fileutil.Lstat` (`Mode().IsRegular()`) before reading or atomically writing (`fileutil.WriteFileAtomic`).
   - Restricts truncation to line-oriented log extensions (`.log`, `.jsonl`, `.txt`, `.stdout`, `.stderr`, `.stdio`, `.out`, `.err`) so structured `.json` files (e.g., `reports_index.json`) and binaries are never line-sliced.
3. **Deterministic Two-Pass Convergence:**
   - Sorts eligible candidates largest-first, tie-broken lexicographically by slash-normalized relative path (`relSlash`).
   - Targets `75%` of `MaxBytes` (`logsFallbackTargetBytes`), shifting `effectiveTarget` to `MaxBytes` when protected/non-eligible files already occupy `>= 75%` of the budget.
   - **Pass 1 (Fair-Share Headroom):** Trims largest-first while keeping at least `fairShare = availableForLogs / len(candidates)` per active log when multiple files share the trim.
   - **Pass 2 (Residual Hard Ceiling):** If long lines leave `totalBytes > MaxBytes`, re-sorts largest-first and trims down to `MaxBytes`.
4. **Newline-Safe Tail & Fail-Closed Errors:**
   - `selectNewlineAlignedTail` keeps the longest suffix `<= maxKeepBytes` starting right after `\n` (or `nil` if no complete trailing line fits), preserving valid JSONL and complete log lines. Associativity on decreasing targets gives byte-exact `DryRun` parity.
   - Unexpected walk, `Lstat`, read, and atomic-write errors propagate fail-closed through `SweepFileBudgetsWithOptions` with zero swallowed errors.

```mermaid
flowchart TD
    Sweep["SweepFileBudgets (.zqk/logs)"] --> Std["Steps 1-5: Temp Reap, Age Prune, MaxFileBytes Cap, Rotated Backup Evict"]
    Std --> Over{"currentBytes > MaxBytes?"}
    Over -->|"No"| Done["Return Telemetry (Within Budget)"]
    Over -->|"Yes"| RealDir{"isRealDir(logsDir)?"}
    RealDir -->|"No (symlink / missing)"| FailClosed["Fail Closed: No Mutation"]
    RealDir -->|"Yes"| Walk["Walk & Filter: safepath + Lstat Regular + Line-Log Ext + !Protected"]
    Walk --> Sort["Sort Candidates: Size Desc, RelPath Asc"]
    Sort --> Pass1["Pass 1: Trim Largest-First Toward Effective Headroom Target (75% or MaxBytes)"]
    Pass1 --> StillOver{"totalBytes > MaxBytes?"}
    StillOver -->|"No"| WriteCheck["Update Telemetry & Verify BytesAfter <= MaxBytes"]
    StillOver -->|"Yes"| Pass2["Pass 2: Re-Sort & Trim Largest-First to Hard MaxBytes Ceiling"]
    Pass2 --> WriteCheck
```

---

## Verification Evidence (Three-Fold Proof)

All three proof layers are verified by hermetic `t.TempDir()` tests under `go test -race -cover ./pkg/resourcehygiene/...` and `zqk-vet -suite docs,tree,hygiene`:

| Proof Layer | Test Coverage | Verified Invariant |
|---|---|---|
| **Static Floor** | `TestSweepFileBudgets_LogsTotalBudgetTailTruncation/static_floor_invariants`, `zqk-vet -suite docs,tree,hygiene` | Verifies headroom target math, line-log extension allowlist, `agent_chat_channel.jsonl` protection, deterministic largest-first + lexicographical sorting, `selectNewlineAlignedTail` edge cases, and Go AST invariants (`<= 100` lines per function and zero blank-identifier error swallows in `logs_budget_fallback.go`). |
| **Operational Dynamic** | `TestSweepFileBudgets_LogsTotalBudgetTailTruncation/operational_multi_file_over_16mib_and_dry_run_parity`, `TestSweepFileBudgets_LogsTotalBudgetTailTruncation/operational_pass2_residual_and_protected_headroom` | Multi-file active `.log`/`.jsonl`/`.txt` workloads summing `> 16 MiB` (each `< 10 MiB`) converge to `<= 16 MiB` with exact `DryRun` parity, idempotent second sweeps, contiguous valid trailing JSONL lines, untouched protected files, and Pass 2 residual hard-ceiling convergence under tight protected-file pressure. |
| **Negative Boundary** | `TestSweepFileBudgets_LogsTotalBudgetTailTruncation/negative_symlinks_protected_and_fail_closed_boundaries`, `TestSweepFileBudgets_LogsTotalBudgetTailTruncation/negative_helper_and_io_error_propagation` | External symlink file targets, dangling symlinks, symlinked directories, symlinked `logsDir`, traversal paths (`../`), empty logs, non-log binaries, and protected files are never mutated; unreadable logs, read-only directories, and unreadable subdirectories propagate fail-closed I/O errors with zero panics. |

---

## Consequences

- **Positive:**
  - `.zqk/logs` reliably self-heals within its 16 MiB Layer 0 budget even when disk growth is spread across many active logs below `MaxFileBytes`.
  - Truncated JSONL and structured text logs remain parseable and preserve the most recent trailing records.
  - Security boundaries (`safepath` + `Lstat` + protected file list) prevent symlink escapes and protect cursor-sensitive operational files such as `agent_chat_channel.jsonl`.
- **Trade-off:**
  - Tail truncation rewrites eligible active logs via `fileutil.WriteFileAtomic` (inode replacement); long-lived writers holding open file descriptors continue writing until their next open or rotation cycle, at which point subsequent sweeps bound the new file.

---

## Related

- [Stream Chain Tip Orphan GC & Eviction Sidecar Unlinking ADR](./ADR_STREAM_CHAIN_TIP_ORPHAN_GC.md)
- [Operational Hygiene Rollup ADR](./ADR_OPERATIONAL_HYGIENE_ROLLUP.md)
- [Tiered Storage and Archival Lifecycle](./TIERED_STORAGE_AND_ARCHIVAL_LIFECYCLE.md)
- [Architecture Index](./INDEX.md)
- [Core Architecture Overview](./README.md)
