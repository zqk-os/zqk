# ADR: Brownfield Onboard-Repo Fail-Closed Guards

**Status**: Accepted  
**Date**: 2026-12-17  
**Scope**: `zqk system onboard-repo` (`cmd/zqk/system`), credential path helpers (`pkg/paths`), prime cache plane (`pkg/prime`)

---

## Context

Brownfield repositories already carry operator credentials, README surfaces, and git history. A turnkey onboard command that provisioned seats and search caches could otherwise:

1. Overwrite `.zqk` project credentials while seating agents.
2. Follow a symlinked `README.md` and mutate an unexpected file.
3. Claim `--dry-run` safety while still writing caches or tracked files.
4. Seed greenfield starter-spine objects that confuse existing project graphs.

These failure modes conflict with existing fail-closed boundary hardening and credential integrity expectations.

## Decision

`zqk system onboard-repo` is **starterless** and **fail-closed**:

1. **Guards first.** Before seating, priming, or tracker work, validate the planned write set. Refuse any target equal to the project credentials path. Refuse README-related paths that are symlinks.
2. **Narrow write set.** Planned mutations are limited to prime cache artifacts under `.zqk/cache` and seating state under `.zqk` — never credentials, never README content.
3. **Dry-run is plan-only.** Stages report `planned` / readiness warnings; no AST cache files, seat mutations, or tracker side effects.
4. **`--force` does not mean credential overwrite.** Force only rebuilds AST/trigram caches through the prime engine.
5. **No starter spine.** Seat provisioning uses scoped non-admin per-seat accounts only.

Optional GitHub/Linear flags validate token presence and sync readiness; full ingest remains on dedicated sync commands.

## Consequences

- Operators can preview brownfield onboarding in CI with `--dry-run --format json` without dirtying the tree.
- Credential clobber and symlink-README attacks fail closed with status `blocked`.
- Search priming stays aligned with `zqk prime`; host/vendor projection remains `zqk system agent-onboard`.
- Negative tests cover credential refusal, symlink README refusal, and dry-run mutation freedom.

## Related

- [Brownfield Onboard-Repo & Credential Safety Guide](../guides/BROWNFIELD_ONBOARD_REPO_AND_CREDENTIAL_SAFETY_GUIDE.md)
- [ADR: Package README Catalog Drift Detection](./ADR_PACKAGE_README_CATALOG_DRIFT_DETECTION.md)
- [ADR: Defensive Boundary Hardening & Fail-Closed Invariants](./ADR_DEFENSIVE_BOUNDARY_HARDENING_AND_FAIL_CLOSED_INVARIANTS.md)
- [ADR: Authenticated Credentials Hardening](./ADR_AUTHENTICATED_CREDENTIALS_HARDENING.md)
