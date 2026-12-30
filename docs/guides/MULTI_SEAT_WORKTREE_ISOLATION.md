# Multi-Seat Linked Git Worktree Isolation

When multiple agent seats operate concurrently on the same host, sharing a single git checkout risks losing kernel writes (`.zqk/process/`) and dirtying working tree state. Each seat should operate in its own linked git worktree.

## Creating an Isolated Seat Worktree

```bash
git worktree add ../wt-seat-beta -b seat/beta main
cd ../wt-seat-beta
```

Because `zqk` resolves the project root worktree-first (`FindWorkspaceRoot` / `FindNearestProjectRoot` check `.zqk/` in the linked worktree before falling back, and `ZQK_PROJECT_ROOT` overrides unconditionally), commands run inside `../wt-seat-beta` or with `ZQK_PROJECT_ROOT=../wt-seat-beta` write exclusively to `../wt-seat-beta/.zqk/`.

## Checkout Occupancy Guard

When `zqk agent claim` runs in a checkout, it records a per-checkout lease at `.zqk/state/checkout_seat.json` (gitignored runtime state). If a second seat attempts to claim work in the same checkout while the first seat's lease is active:

- By default, `zqk agent claim` emits a `warning:` (and `checkout_warning` in JSON output) instructing the operator to isolate the second seat in a linked git worktree.
- Setting `ZQK_STRICT_CHECKOUT_ISOLATION=1` makes the check fail closed.

## Sync & Merge Workflow

1. **Commit kernel + code changes on the seat's branch:**
   ```bash
   git add .zqk/process/ ...
   git commit -m "seat/beta: <summary>"
   ```
2. **Integrate into the target branch (`main` or `integration/<pri-id>`):**
   ```bash
   git -C /path/to/main fetch . seat/beta
   git -C /path/to/main merge --no-ff seat/beta
   ```
3. **Rebase or fast-forward the seat worktree for the next task:**
   ```bash
   git -C ../wt-seat-beta pull --rebase origin main
   ```
