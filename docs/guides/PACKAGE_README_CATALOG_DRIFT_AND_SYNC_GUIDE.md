# Package README Catalog Drift & Sync Guide

`pkg/README.md` and `internal/README.md` are auto-generated package catalogs. When packages are added, removed, or renamed, those catalogs can drift from the live tree. The docs scrutiny suite fails closed on that drift; this guide covers detection and repair.

## Command synopsis

```bash
zqk system sync-package-readme-index [flags]
```

| Flag | Default | Description |
| --- | --- | --- |
| `--dry-run` | `false` | Report stale catalogs; no README rewrites |
| `--target` | `all` | `pkg`, `internal`, or `all` |
| `--format` | `table` | `table`, `json`, `yaml`, and other CLI formats |

## Detection vs rewrite

| Surface | Behavior |
| :--- | :--- |
| `zqk-vet -suite docs` | Check `doc/package_readme_catalog_drift` regenerates expected catalogs and compares on-disk content |
| `sync-package-readme-index --dry-run` | Same drift signal with structured `would_update` / `unchanged` |
| `sync-package-readme-index` (live) | Atomically rewrites stale `pkg/README.md` and/or `internal/README.md` |

Structured results use schema `zqk_system_sync_package_readme_index_result_v1`.

## Fail-closed write invariants

| Invariant | Enforcement |
| :--- | :--- |
| Credentials never clobbered | Planned writes equal to the project credentials path are refused |
| Symlinked README refused | Symlinked `README` / `README.md` / `readme.*` write targets are refused |
| Dry-run is mutation-free | No catalog files are rewritten under `--dry-run` |
| Target scope | Only `pkg` and `internal` catalog roots; unknown `--target` fails closed |

These guards share the same credential and symlink posture as `zqk system onboard-repo`.

## Operator recipes

```bash
# Preview drift without touching the tree
zqk system sync-package-readme-index --dry-run --format json

# Rewrite both catalogs
zqk system sync-package-readme-index

# Rewrite only the public package catalog
zqk system sync-package-readme-index --target pkg

# Confirm the docs suite is clean
zqk-vet -suite docs
```

After adding a new top-level package under `pkg/` or `internal/`, run the sync (or let CI fail the docs suite), then commit the regenerated README with the package change.

## Related docs

- Decision record: [ADR — Package README Catalog Drift Detection](../architecture/ADR_PACKAGE_README_CATALOG_DRIFT_DETECTION.md)
- Brownfield seats + prime (shared fail-closed guards): [Brownfield Onboard-Repo & Credential Safety Guide](./BROWNFIELD_ONBOARD_REPO_AND_CREDENTIAL_SAFETY_GUIDE.md)
- Docs suite policy surface: [Static AST Linting & Code Vetting Guide](./STATIC_AST_LINTING_AND_CODE_VETTING_GUIDE.md)
