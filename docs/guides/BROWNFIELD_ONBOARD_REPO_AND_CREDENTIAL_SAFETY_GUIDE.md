# Brownfield Onboard-Repo & Credential Safety Guide

`zqk system onboard-repo` is the turnkey brownfield entrypoint: scoped per-seat non-admin accounts, AST/trigram cache priming, and optional external tracker readiness — without seeding starter-spine objects.

It complements `zqk system agent-onboard` (vendor/host directive projection) and reuses the same cache plane as `zqk prime`.

## Command synopsis

```bash
zqk system onboard-repo [flags]
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dry-run` | `false` | Plan stages; no seating, priming, or tracker mutations |
| `--force` | `false` | Force AST cache rebuild; **never** overwrites `.zqk` credentials |
| `--seats` | _(auto)_ | Comma-separated seat names for non-admin per-seat accounts |
| `--skip-ast-prime` | `false` | Skip AST/trigram priming |
| `--skip-seat` | `false` | Skip scoped seat provisioning |
| `--skip-tracker-sync` | `false` | Skip optional tracker stage |
| `--github-repo` | `""` | `owner/repo` for GitHub Issues readiness (`GITHUB_TOKEN`) |
| `--linear-team` | `""` | Linear team key/id (`LINEAR_API_KEY`) |
| `--format` | `table` | `table`, `json`, `yaml`, and other CLI formats |

## Pipeline stages

```mermaid
flowchart LR
    G[guards] --> A[ast_prime]
    A --> S[scoped_seats]
    S --> T[tracker_sync]
```

1. **guards** — Validate the planned write set before any mutation. Planned targets are limited to `.zqk/cache` prime artifacts and seating state under `.zqk` — never the project credentials file or a symlinked README.
2. **ast_prime** — Invokes the prime engine (`Verify: true`) into `.zqk/cache`. Skipped or `planned` under `--dry-run`.
3. **scoped_seats** — Ensures per-seat non-admin accounts via the same seating helpers used by agent onboarding. Does **not** mint starter-spine objects. Dry-run reports `would_provision` only.
4. **tracker_sync** — When `--github-repo` or `--linear-team` is set, validates token presence and readiness. Full issue ingest remains available via `zqk sync github` / Linear adapters. Missing tokens fail closed on live runs; dry-run emits warnings.

Structured results use schema `zqk_system_onboard_repo_result_v1` with per-stage status (`ok`, `skipped`, `planned`, `failed`) plus `warnings` and `next_steps`.

## Fail-closed credential & filesystem invariants

| Invariant | Enforcement |
| :--- | :--- |
| Credentials never clobbered | Any planned write equal to the project credentials path is refused |
| Symlinked README refused | `README`, `README.md`, or `readme.*` symlink targets in the write set are refused |
| Dry-run is mutation-free | No seat writes, no AST cache files, no tracker mutations, no tracked-file changes |
| `--force` scope | Rebuilds search caches only; does not authorize credential overwrite |
| Starterless | Successful runs leave no starter-spine objects under process storage |

Blocked runs return status `blocked` with next-step guidance. Failed stage errors return status `failed`.

## Operator recipes

```bash
# Safe preview for CI or first contact
zqk system onboard-repo --dry-run --format json

# Brownfield seats + prime
zqk system onboard-repo --seats cursor-tpm,peer-agent-1

# Prime only (seats already provisioned)
zqk system onboard-repo --skip-seat --skip-tracker-sync

# Tracker readiness (requires GITHUB_TOKEN)
zqk system onboard-repo --github-repo owner/repo
```

## Related docs

- Operator walkthrough: [Brownfield Repo Onboarding](../onboarding/BROWNFIELD_REPO_ONBOARD.md)
- Decision record: [ADR — Brownfield Onboard-Repo Fail-Closed Guards](../architecture/ADR_BROWNFIELD_ONBOARD_REPO_FAIL_CLOSED.md)
- Package catalog drift (shared write guards): [Package README Catalog Drift & Sync Guide](./PACKAGE_README_CATALOG_DRIFT_AND_SYNC_GUIDE.md)
- Cache priming detail: [CLI Prime Subsystem Guide](./CLI_PRIME_SUBSYSTEM_GUIDE.md)
- Host/vendor seating: [Agent Onboard Subsystem Guide](./AGENT_ONBOARD_SUBSYSTEM_GUIDE.md)
