# Brownfield Repo Onboarding

Use this path when the repository already has source history and you need seats, search caches, and optional tracker sync **without** greenfield starter-spine noise.

For IDE vendor detection and directive projection, continue to use `zqk system agent-onboard`. This guide covers the complementary turnkey command: `zqk system onboard-repo`.

## One-command flow

```bash
# Plan only — zero tracked-file mutations
zqk system onboard-repo --dry-run --format json

# Apply: scoped non-admin seats + AST/trigram prime
zqk system onboard-repo

# Explicit seats and optional GitHub Issues readiness check
zqk system onboard-repo --seats cursor-tpm,peer-agent-1 --github-repo owner/repo
```

## What it does

| Stage | Behavior |
| :--- | :--- |
| **Guards** | Fail-closed checks before any mutation |
| **AST prime** | Seeds `.zqk/cache` search indexes (same plane as `zqk prime`) |
| **Scoped seats** | Provisions per-seat non-admin accounts (no starter spine objects) |
| **Tracker sync** | Optional GitHub / Linear readiness when flags + tokens are set |

Skip stages with `--skip-ast-prime`, `--skip-seat`, or `--skip-tracker-sync`.

## Credential & write safety (fail-closed)

- **Never clobbers** the project credentials file under `.zqk/`.
- **`--force` rebuilds AST caches only** — it does not overwrite credentials.
- **Refuses symlinked `README*` write targets** so onboarding cannot redirect through a link.
- **`--dry-run` never mutates tracked files** and does not write AST cache artifacts.

If guards block the run, remove credential overwrite intent, ensure `README.md` is not a symlink write target, then re-run.

## After onboarding

```bash
zqk workflow whats-next --format json
zqk grep --ast -f compact <symbol>
```

Deep reference: [Brownfield Onboard-Repo & Credential Safety Guide](../guides/BROWNFIELD_ONBOARD_REPO_AND_CREDENTIAL_SAFETY_GUIDE.md).  
Architecture: [ADR — Brownfield Onboard-Repo Fail-Closed Guards](../architecture/ADR_BROWNFIELD_ONBOARD_REPO_FAIL_CLOSED.md).
