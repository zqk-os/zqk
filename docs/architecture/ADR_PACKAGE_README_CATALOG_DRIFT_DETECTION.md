# ADR: Package README Catalog Drift Detection

**Status**: Accepted  
**Date**: 2026-12-17  
**Scope**: `pkg/packagereadme`, `pkg/vet` docs suite (`doc/package_readme_catalog_drift`), `zqk system sync-package-readme-index`

---

## Context

`pkg/README.md` and `internal/README.md` list every top-level package discovered from the filesystem. Manual edits and package add/remove churn leave those catalogs stale, so portal and contributor indexes disagree with the live module tree. A docs quality gate that only scrutinized prose would miss this class of drift.

## Decision

1. **Canonical generator.** `pkg/packagereadme` regenerates deterministic catalog markdown from the live `pkg/` and `internal/` trees (AppleDouble and symlink hygiene included).
2. **Fail-closed docs suite check.** `zqk-vet -suite docs` enables `check_package_readme_catalog` by default. Stale or missing catalogs emit `doc/package_readme_catalog_drift` errors with a remediation pointing at `zqk system sync-package-readme-index`.
3. **First-class sync command.** Operators and CI rewrite catalogs via `zqk system sync-package-readme-index` (`--dry-run`, `--target pkg|internal|all`). Live writes are atomic; dry-run never mutates tracked files.
4. **Shared write guards.** Sync refuses project-credential paths and symlinked README targets — the same fail-closed posture as brownfield `onboard-repo`.

## Consequences

- Adding a package without regenerating catalogs fails the docs suite until sync runs.
- Contributors have one remediation command instead of invoking Python generators by hand.
- Public docs stay free of cycle narratives and kernel ID leaks; package catalogs remain machine-owned indexes.

## Related

- [Package README Catalog Drift & Sync Guide](../guides/PACKAGE_README_CATALOG_DRIFT_AND_SYNC_GUIDE.md)
- [ADR: Brownfield Onboard-Repo Fail-Closed Guards](./ADR_BROWNFIELD_ONBOARD_REPO_FAIL_CLOSED.md)
- [ADR: Docs Portal Quality Gate, Brevity & Kernel ID Scrutiny](./ADR_DOCS_PORTAL_QUALITY_GATE_BREVITY_AND_KERNEL_ID_SCRUTINY.md)
