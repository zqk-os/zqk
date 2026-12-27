# Disk Maintenance Guide: Build Caches, Test Scratch & Agent Worktrees (`pkg/diskmaint`)

## 1. Why this exists

Machines that run many agents fill their disks with three kinds of leftovers:

- **Build caches.** The Go build cache (`GOCACHE`) and the golangci-lint cache grow without bound between Go's own infrequent trims.
- **Test and build scratch.** `go-build*` work directories, `t.TempDir()` leftovers (`TestName123`), and `zqk-test-*` homes stay in `TMPDIR` when a process is killed.
- **Agent worktrees.** Every orchestrated task gets a git worktree. When the task ends, the worktree stays.

`zqk system disk-maintenance` frees space from all three, but only when free space is low and only where removal is provably safe. It keeps anything uncertain and reports why. It never runs `go clean -cache`, which would throw away the whole cache and slow every agent's next build.

## 2. Commands

| Command | What it does |
| :--- | :--- |
| `zqk system disk-maintenance --dry-run` | Prints the plan for the current free space; removes nothing. |
| `zqk system disk-maintenance --dry-run --ignore-threshold` | Prints the plan for the mildest level even when free space is fine. |
| `zqk system disk-maintenance` | Runs maintenance if free space is below the threshold. |
| `zqk system disk-maintenance --only worktrees` | Limits the run to `caches`, `scratch` and/or `worktrees` (comma-separated). |
| `zqk system disk-maintenance --verbose-skips` | Lists every kept candidate with its reason, not just counts. |
| `zqk system disk-maintenance --format json` | Machine-readable report (`report.categories[].removals`, `skipped`). |
| `zqk system link-worktree <path> --task <ID>` | Ties a hand-made worktree to the task that owns it. |

Exit codes: `0` success, `2` free space is still below the threshold afterwards (an `ALERT:` line is printed), `1` the run itself failed (for example, free space could not be measured, or the config is invalid).

## 3. Configuration (`maintenance.disk` in `config/zqk.yaml`)

Override any key in `config/zqk-local.yaml`; keys you set there win.

| Key | Default | Meaning |
| :--- | :--- | :--- |
| `enabled` | `true` | Master switch for the command, the scheduler step and the idle-cleanup reaper. |
| `log_path` | `.zqk/logs/disk-maintenance.jsonl` | Removal log for real runs (relative to the project root). |
| `levels` | see section 4 | Escalation levels, from mildest to strictest. |
| `go_build_cache.enabled` / `.dir` | `true` / `""` | `""` uses `GOCACHE`, then `go env GOCACHE`. `GOCACHE=off` disables trimming. |
| `golangci_lint_cache.enabled` / `.dir` | `true` / `""` | `""` uses `GOLANGCI_LINT_CACHE`, then `<user cache dir>/golangci-lint`. |
| `scratch.enabled` / `.roots` | `true` / `[]` | `[]` means `TMPDIR`. Add roots such as `/tmp/vt` if agents set their own `TMPDIR`. |
| `scratch.patterns` | `["go-build*", "Test*[0-9]", "zqk-test-*"]` | Glob patterns for top-level entries in each root. |
| `worktrees.enabled` / `.base_ref` | `true` / `""` | `""` tries `origin/main`, then `main`, then `master`. |

Validation rejects levels whose `free_below` does not strictly decrease, patterns containing a path separator, and patterns with fewer than three literal characters before the first wildcard (so `*` or `T*` can never match a whole temp directory). Ages below the floors (2h for caches, 1h for scratch) are raised to the floor with a warning, because Go refreshes a cache entry's mtime at most once an hour.

## 4. Free-space levels

Free space is measured on the project volume with the same probe as `zqk system doctor`. Above the first level's `free_below`, nothing happens. Below it, the lowest level that matches applies:

| Level | `free_below` | `cache_max_age` | `scratch_max_age` |
| :--- | :--- | :--- | :--- |
| 1 | 20GiB | 5d | 24h |
| 2 | 10GiB | 48h | 6h |
| 3 | 5GiB | 12h | 2h |

Sizes accept `K`/`M`/`G`/`T` with optional `iB`/`B`. Durations accept Go syntax plus `d` for days.

## 5. Build caches

Both caches use the same layout: two-hex-digit subdirectories holding `<64 hex>-a` and `<64 hex>-d` entries, plus a `README` that starts with "This directory holds cached build artifacts from". A directory without that README is refused, so a misconfigured `dir` cannot delete anything else.

An entry is removed when its mtime is older than `cache_max_age`. Go and golangci-lint refresh the mtime when they use an entry, so this trims by last use, and everything used recently stays warm. Other files (`README`, `trim.txt`, `testexpire.txt`, `fuzz/`) are never touched. A build running at the same time just sees a cache miss for a removed entry.

## 6. Test and build scratch

For each root, only **top-level** entries matching a pattern are considered. A candidate is removed only when all of these hold:

- it is a real directory (symlinks and files are kept);
- it has no top-level `.git` (git worktrees are kept);
- it does not contain, and is not inside, the project root, the agent worktree container, or either cache;
- its newest file is older than `scratch_max_age`;
- no process has a file, working directory or executable inside it.

The open-file check lists every process's open paths once per run: `lsof -n -P -w -F pn` on macOS and other Unixes, and `/proc/<pid>/{fd,cwd,exe}` on Linux. If the check fails for any reason (lsof missing, non-zero exit, our own process absent from the output, an unreadable process owned by the current user), **every** scratch candidate is kept and reported as `open_check_unavailable`. Processes owned by other users whose `/proc` entries cannot be read are counted, not guessed at.

## 7. Agent worktrees

Every worktree is tied to the kernel object that owns it by a link record, `zqk-task.json`, in the worktree's private git directory (`git rev-parse --absolute-git-dir`, under `.git/worktrees/<name>/`). It never shows up in `git status`, and git deletes it with the worktree. Links are written by:

- agent orchestration, for `agent/<ATK-id>` worktrees;
- `zqk plan branch <PRI> --worktree <path>`, linked to the plan;
- `zqk system link-worktree <path> --task <ID>`, for anything else.

Worktrees named `ATK-*` directly inside the agent worktree container are linked by their directory name.

A worktree is removed only when **all** of these hold:

1. it is not the primary checkout and not bare;
2. it is linked to an object, and that object's lifecycle marks its status terminal or archived (for agent tasks: `implemented`, `archived`);
3. `git status --porcelain --untracked-files=all` is empty;
4. it is not locked (`git worktree lock`) and not detached;
5. its branch is merged into the base ref, either as an ancestor or as a squash merge (`git merge-tree --write-tree <base> <branch>` produces exactly the base's tree);
6. no process holds a file inside it.

Removal runs `git worktree remove` **without** `--force`, then saves the branch tip as `refs/archive/<branch>` and deletes the branch. To restore a branch: `git branch <name> refs/archive/<name>`.

Everything else is kept and reported with a reason: `primary_checkout`, `no_task_link`, `task_not_ended`, `dirty`, `unmerged`, `locked`, `detached_head`, `missing_directory`, `open_by_process`, `open_check_unavailable`, `no_base_ref` or `check_failed`. A worktree is also kept if any check returns an error. The reaper refuses to run at all unless the project root is the top level of its git checkout.

## 8. Dry runs, the removal log and the low-space alert

`--dry-run` performs every check and prints the same plan a real run would carry out, but removes nothing and writes no log. Its "free after" figure is a projection: current free space plus the bytes that would be reclaimed.

A real run re-measures free space afterwards and appends JSON lines to `log_path`:

- `kind: removal`, one per removed scratch directory or worktree (with `path`, `bytes`, `reason`, `task`, `branch`);
- `kind: cache_trim`, one per trimmed cache (with `entries` and `bytes`);
- `kind: run`, the summary (`level`, reclaimed `bytes`, `free_after_bytes`, and the `alert` and `interrupted` cause if any).

If free space is still below the threshold, the command prints `ALERT: free space on <volume> is <X> after maintenance, below the <Y> threshold` and exits with code 2. The scheduler step fails with the same error, so the job is visible as failed rather than silently green.

If the run's time limit or a cancellation ends it early, the category in progress reports the error, later categories are listed as `not run`, and the run reports `Interrupted (<cause>)` and exits non-zero. Anything not yet checked is kept. The CLI rule in `config/command_timeouts.yaml` allows 30 minutes.

## 9. Scheduling

The existing `SCH-cleanup` job (every 4h) runs the steps in `.zqk/cleanup/config.yaml`. The `disk_maintenance` step runs this command in-process:

```yaml
steps:
  - type: disk_maintenance      # keep last: a still-low result fails the step
    # dry_run: true
    # ignore_threshold: false
    # only: [caches, scratch, worktrees]
```

The idle-cleanup job (`SCH-IDLE-WORKTREE-CLEANUP`, when installed) removes worktrees only through the same reaper and the same rules. It no longer removes worktrees by age, or when their task object is missing.

## 10. Troubleshooting

- **A worktree you expected to go is kept.** Run `zqk system disk-maintenance --dry-run --ignore-threshold --only worktrees --verbose-skips` and read the reason. `no_task_link`: link it with `zqk system link-worktree`. `unmerged`: the branch has changes that are not in the base ref. `dirty`: commit, stash or delete the changes yourself.
- **Scratch is never removed.** Look for `open_check_unavailable`. On macOS, `lsof` must be on `PATH`.
- **Nothing happens.** Free space is above the first `free_below`. Use `--ignore-threshold` to preview the mildest level.
- **`Interrupted` or `not run`.** The run hit its time limit. Rerun with a longer `--timeout`, or narrow it with `--only`.
- **Tests.** In test binaries, cache auto-detection and the default `TMPDIR` scratch root are disabled. Tests must pass explicit temp directories, so they can never touch the real caches or temp dirs.
