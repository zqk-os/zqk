# Root Artifact Maintenance Sweep

## Summary

Long-running builds and test binaries leave untracked project-root debris (`*.out`, `*.test`, `*.tar.gz`). The maintenance sweep removes those stale root files during resource hygiene and `system doctor --fix`, without touching git-tracked files or active `bin/` role symlinks.

## Behavior

- Scope is **project root only** (non-recursive). Matching names under `bin/` are never candidates.
- Candidates must be regular files whose basename ends in `.out`, `.test`, or `.tar.gz`.
- Deletion requires a resolvable git index. If git tracking cannot be read, the sweep is a no-op (fail closed).
- Git-tracked root matches are skipped and reported.
- Symlinks and other non-regular root nodes are skipped so active binaries remain intact.
- Dry-run mode lists would-remove paths without unlinking.

## Call sites

- `maintenance.SweepRootArtifacts` — core API in `pkg/maintenance`
- `resourcehygiene.ExecuteHygiene` when `SweepRootArtifacts` is enabled (default)
- Surfaces: `zqk system resource-hygiene` and `zqk system doctor --fix`

## Safety invariants

1. Never delete a git-tracked root file.
2. Never delete paths under `bin/`.
3. Never delete without verifiable tracking information.
