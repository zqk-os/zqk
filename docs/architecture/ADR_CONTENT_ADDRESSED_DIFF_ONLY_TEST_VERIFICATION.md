# ADR: Content-Addressed Diff-Only Test Verification

**Status:** Accepted (`pkg/testdiscovery` impact resolver landed; CLI `zqk test impacted` lands with sibling work)  
**Date:** December 2026  
**Scope:** Test impact selection (`pkg/testdiscovery`), CLI surface (`cmd/zqk/test`), verification receipts under `.zqk/cache/`  
**Domain:** Local/CI verification turnaround without silent under-testing

---

## Context

Full-suite `go test ./...` (and polyglot mirrors) is correct but slow for agents iterating on narrow diffs. Textual path heuristics under-select when a shared package changes and over-select when unrelated files share a directory prefix. The existing CI helper `scripts/open-core/ci-impacted-packages.py` already fail-opens on missing base SHAs and module/CI config churn; the kernel needs a first-class CLI that reuses that discipline for developers and seats.

## Decision

Introduce `zqk test impacted` as the canonical diff-scoped verification entry point:

```bash
zqk test impacted --diff <git-ref> [--dry-run] [--force]
```

### Library contract (`pkg/testdiscovery`)

| Symbol | Role |
|--------|------|
| `ResolveImpactedTestPackages(ctx, ImpactOptions)` | Map `ChangedFiles` → test packages via reverse import DAG |
| `ImpactResult.ImpactedPackages` | Deterministic package list to execute |
| `ImpactResult.ExpandedFailOpen` / `FailOpenReason` | True when selection widened under uncertainty |
| `BuildPackageDAG` / `TransitiveImporters` | Cycle-safe reverse traversal for Go and polyglot graphs |

Empty `ChangedFiles` yields an empty impacted set (no fail-open). The CLI layer resolves `--diff` to a file list before calling the library; a missing/unknown ref never reaches an empty skip.

### Impact selection

1. Resolve the changed file set with `git diff --name-only <ref>...HEAD` (fail-open if the ref is missing or unresolvable).
2. Map changed paths through the package import DAG (Go AST imports; polyglot via Python/TS/Rust extractors) to **transitive importers**, then keep packages that contain tests.
3. Emit the selected package list; with `--dry-run`, stop after selection and print the plan (no subprocess execution, no receipt writes).
4. Without `--dry-run`, execute the selected packages through the managed test runner (same isolation and teardown contracts as `zqk test stream` / `go test`).

### Content-addressed receipt cache

On a clean pass, write a receipt under `.zqk/cache/test_impacted_receipts/` keyed by a content address of:

- normalized selected package set
- HEAD tree identity (or equivalent content digest of the exercised inputs)
- runner identity (binary/version stamp when available)

A subsequent identical selection may short-circuit as a cached pass. `--force` bypasses the cache and always re-runs. Cache hits never apply when `ExpandedFailOpen` is true.

### Fail-open (never silent skip)

Widen to all discovered test packages (never “no packages” under uncertainty) when any of:

| Trigger | Behavior |
|---------|----------|
| Missing / unknown `--diff` ref (CLI) | Full suite (`ExpandedFailOpen`) |
| Unparseable changed source seeds | Full suite |
| Cross-cutting manifests/locks (`go.mod` / `go.sum`, `Cargo.toml` / `Cargo.lock`, `package.json` / lockfiles, `pyproject.toml` / Pipfile / poetry / requirements) | Full suite |
| Resolver or VCS probe errors | Full suite |

Fail-open is the negative boundary: uncertainty must increase coverage, never shrink it. Adversarial cases (dirty cross-package config, missing base ref, unparseable seeds) must never skip required checks.

## Non-goals

- Replacing `zqk test run` kernel `test_case` / criteria shockwaves (impacted is a package-scoped accelerator; lineage binding remains separate).
- Guaranteeing zero false positives in selection (over-selection is acceptable; under-selection is not).

## Consequences

- Agents and CI share one command contract with explicit dry-run and force semantics.
- Receipts make repeated identical diffs cheap without inventing a separate attest channel.
- Docs and command specs must stay synchronized as the CLI lands; this ADR is the API contract for those surfaces.
- Related: [CLI Test Subsystem Guide](../guides/CLI_TEST_SUBSYSTEM_GUIDE.md), [Native AST Refactor & Impact Engine](./ADR_NATIVE_AST_REFACTOR_AND_IMPACT_ENGINE.md), [Polyglot Call-Graph Impact](./ADR_POLYGLOT_AST_CALLGRAPH_AND_IMPACT_ENGINE.md).
