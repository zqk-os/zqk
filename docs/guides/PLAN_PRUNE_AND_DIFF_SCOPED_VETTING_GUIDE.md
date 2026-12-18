# Plan Worktree Prune & Diff-Scoped Pre-Push Vetting Guide

Operator guide for reclaiming merged agent worktrees with `zqk plan prune` and
keeping pre-push verification fast by scoping tests and local probes to the
changed package set before the fail-closed `zqk-vet` hook runs.

---

## 1. `zqk plan prune`

After plan-scoped worktrees finish and their commits land on the trunk base,
isolated agent worktrees linger until removed. `zqk plan prune` lists linked
agent worktrees and removes only those whose `HEAD` is an ancestor of the base
ref **and** whose working tree is clean.

```bash
# Preview candidates (no removals)
zqk plan prune --dry-run

# Apply against an explicit base
zqk plan prune --base origin/main

# Structured report for swarm automation
zqk plan prune --dry-run -f json
```

| Flag | Default | Description |
| :--- | :--- | :--- |
| `--dry-run` | `false` | List merge-clean candidates without removing worktrees |
| `--base` | *(auto trunk)* | Ref used for `merge-base --is-ancestor` checks |
| `-f, --format` | text | `table` / `json` / `yaml` emit the same membership fields |

Dry-run JSON highlights `would_prune` versus `skipped`. Applied runs fill
`pruned` instead of `would_prune`, then run `git worktree prune` when at least
one worktree was removed.

### Fail-closed guards

| Condition | Outcome |
| :--- | :--- |
| Working tree has uncommitted changes | Skipped (`dirty`); never removed |
| `HEAD` not ancestor of `--base` | Skipped (`unmerged`); never removed |
| Primary checkout or non-agent path | Skipped (`primary`) |
| Detached `HEAD` | Skipped (`detached`) |

Only isolated agent worktree paths (temp `zqk-worktrees` bucket, `.zqk/worktrees`,
`AGENT_WORKTREE_ROOT`, or `ATK-*` under system temp) are eligible. Always prefer
`--dry-run` on a shared host before applying.

Companion: [CLI Plan Subsystem Guide](./CLI_PLAN_SUBSYSTEM_GUIDE.md) for
`zqk plan branch` provisioning.

---

## 2. Diff-scoped pre-push vetting

Full-repo gates are correct but slow. Agents must **prove the diff first**, then
let the pre-push hook run its configured `zqk-vet` suites as the safety net.

```bash
# 1) Map the push range to packages
git diff --name-only origin/main...HEAD

# 2) Narrow Go probes on touched packages (raise timeout for heavy pkgs)
go test ./cmd/zqk/plan -timeout 60s -count=1
go test ./pkg/vet -timeout 60s -count=1

# 3) Diff-only transitive test selection (fail-open widens, never silent-skips)
zqk test impacted --diff origin/main --dry-run
zqk test impacted --diff origin/main

# 4) Optional local suite probe before push
./bin/zqk-vet --suite hygiene,tree_police
```

### Boundaries

- Prefer package-scoped `go test` and `zqk test impacted --diff <base>` before
  every push; do not burn CI on untested commits.
- The git `pre-push` hook still runs `zqk-vet` with
  `ZQK_VET_SUITE` (default `hygiene,tree_police`) across the repo as a
  fail-closed secondary gate—narrow probes never replace that hook.
- Cross-cutting churn (`go.mod`, CI workflows, selector code) fail-opens
  impacted selection to a wider suite; treat expansion as required, not optional.
- Direct pushes to `main` / `master` remain forbidden; stale bases behind
  `origin/main` fail closed unless an emergency override is set.

Architecture for impacted receipts:
[ADR: Content-Addressed Diff-Only Test Verification](../architecture/ADR_CONTENT_ADDRESSED_DIFF_ONLY_TEST_VERIFICATION.md).
Deep vet suites: [Static AST Linting & Code Vetting Guide](./STATIC_AST_LINTING_AND_CODE_VETTING_GUIDE.md).

---

## 3. Related surfaces

| Surface | Role |
| :--- | :--- |
| `zqk plan branch` | Provision `integration/<plan-id>` refs / worktrees |
| `zqk plan prune` | Remove merged, clean agent worktrees |
| `zqk test impacted --diff` | Transitive test package selection + receipts |
| `tools/git-hooks/pre-push` | Branch protection + `zqk-vet` safety net |
| `pkg/paths` | Agent worktree path recognition |
