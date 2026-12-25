# ADR: `zqk object park` Dry-Run/Reason Symmetry and Fail-Closed Embedded Bootstrap CLI-Spec Byte Parity

- **Status:** Accepted
- **Date:** 2026-12-25
- **Scope:** `.zqk/cli/specs/object/park_command.yaml`, `pkg/cli/bldr_cli_cmd_v1/object_park_command_builder.go`, `cmd/zqk/object/park.go`, `cmd/zqk/object/park_dryrun_reason_test.go`, `pkg/bootstrap/archive/bootstrap.tar.gz`, `pkg/bootstrap/cli_spec_parity_test.go`
- **Related ADRs:** [ADR_BULK_SEEDING_DEFER_FLUSH_AND_WORK_DONE_LIFECYCLE_CONTRACT.md](./ADR_BULK_SEEDING_DEFER_FLUSH_AND_WORK_DONE_LIFECYCLE_CONTRACT.md), [ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE3A.md](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE3A.md)

---

## Context

Two complementary CLI-lifecycle and greenfield distribution gaps surfaced during `v0.15.5` hardening:

1. **Asymmetric Mutating Ergonomics on `zqk object park`:**
   - Every other mutating `object` command (`promote`, `demote`, `delete`, `import`, `bulk create`, `bulk update`, `draft promote`) already exposed `--dry-run`, and `object demote` / `object delete` exposed `--reason`.
   - `zqk object park` cascades across entire `CRIT<->BLI<->REQ<->PRI` clusters (`shockwave_mode: cluster`), yet lacked both `--dry-run` preview and `--reason` audit provenance.
2. **Silent Content Drift in Embedded `pkg/bootstrap/archive/bootstrap.tar.gz`:**
   - `pkg/bootstrap/archive_test.go` previously verified only filename presence in `pkg/bootstrap/archive/manifest.txt`, not byte-level content equality inside `bootstrap.tar.gz`.
   - Whenever an existing CLI spec under `.zqk/cli/specs/` (such as `object/park_command.yaml`) was modified without running `scripts/build-bootstrap-archive.sh`, CI stayed green while greenfield `zqk init` silently extracted stale YAML specs.

---

## Decision

Codify two permanent CLI and bootstrap distribution invariants:

1. **`zqk object park --dry-run` and `--reason` CLI DNA Symmetry (`cmd/zqk/object/park.go`):**
   - Declare optional `--dry-run` (`bool`, default `false`) and `--reason` (`string`, default `""`) in `.zqk/cli/specs/object/park_command.yaml`, regenerate `pkg/cli/bldr_cli_cmd_v1/object_park_command_builder.go`, and synchronize `cmd/zqk/testdata/help_golden/`.
   - Validate arguments fail-closed before storage warmup: explicitly passing an empty/whitespace-only `--reason` returns an error without mutating storage.
   - Always run full `lifecycle.PlanStageMembraneHop(...)` validation in both apply and `--dry-run` modes so invalid targets or blocked cluster edges fail closed.
   - In `--dry-run` mode, skip `lifecycle.ApplyStageMembraneHop` and `flushObjectMutationVisibility`, and return `"dry_run": true` alongside the exact planned cluster members, skipped IDs, shockwave mode, lineage parents, and optional `"reason"`.
   - In apply mode, record trimmed non-empty `"reason"` in structured `FluentEvent` logs and response output while omitting `"reason"` and `"dry_run"` when unset to preserve backwards compatibility.
2. **Fail-Closed Embedded Bootstrap CLI-Spec Byte Parity (`pkg/bootstrap/cli_spec_parity_test.go`):**
   - Regenerate `pkg/bootstrap/archive/bootstrap.tar.gz` via `scripts/build-bootstrap-archive.sh` whenever `.zqk/cli/specs/` changes (`SEED IMPERMEABILITY: PASS`).
   - Lock byte-level parity across every non-denied community CLI spec (`cli_specs/**/*.yaml`) in a single tar pass inside `pkg/bootstrap/cli_spec_parity_test.go`, failing closed with exact SHA-256 drift diagnostics and remediation (`make bootstrap-archive`) if any spec drifts or is missing.

```mermaid
flowchart TD
    ParkCLI["zqk object park <ids> --to <target> [--dry-run] [--reason]"] --> Parse["Fail-closed arg & blank --reason check"]
    Parse --> Plan["lifecycle.PlanStageMembraneHop (full cluster validation)"]
    Plan --> Mode{"--dry-run?"}
    Mode -- "Yes" --> Preview["Return dry_run=true + planned cluster (0 writes)"]
    Mode -- "No" --> Apply["ApplyStageMembraneHop + flush + audit log reason"]
    SpecEdit["Edit .zqk/cli/specs/**/*.yaml"] --> Build["scripts/build-bootstrap-archive.sh"]
    Build --> Parity["TestBootstrapCLISpecParity (SHA-256 byte equality)"]
    Parity -- "Drift detected" --> FailCI["Fail Closed (run make bootstrap-archive)"]
    Parity -- "Exact match" --> Init["Greenfield zqk init extracts current CLI specs"]
```

---

## Invariants & Fail-Closed Boundaries

1. **Zero-Mutation Dry-Run:** `zqk object park --dry-run` MUST NEVER mutate CAS state or trigger visibility flushes, even when the planned cluster spans multiple dependent kinds.
2. **No Blank Explicit Reasons:** Passing `--reason "   "` MUST fail closed before planning or mutating any object.
3. **Zero Silent Spec Drift:** Every non-denied `.zqk/cli/specs/**/*.yaml` file on disk MUST match its embedded entry in `pkg/bootstrap/archive/bootstrap.tar.gz` byte-for-byte; denylisted studio specs MUST remain excluded (`SEED IMPERMEABILITY: PASS`).

---

## Consequences

- **Positive:** Operators and autonomous agents can safely preview shockwaved cluster parks with `--dry-run` and attach structured `--reason` provenance.
- **Positive:** Greenfield `zqk init` installations are guaranteed by CI to ship byte-identical community CLI specs matching the binary's compiled command builders.
- **Trade-off:** Any PR modifying a tracked file under `.zqk/cli/specs/` MUST run `make bootstrap-archive` (`scripts/build-bootstrap-archive.sh`) before merge so the byte-parity test passes.

---

## Verification

- `go test -race -count=1 ./cmd/zqk/object -run 'TestParkDryRunReason|TestObjectPark'`: **PASS**.
- `go test -race -count=1 ./pkg/bootstrap/...`: **PASS** (byte-level parity across all community CLI specs + `ExtractTo` proof + adversarial drift/missing/denylist checks).
- `zqk-vet -suite config_sync,docs,hygiene,tree_police`: **PASS (`0 errors, 0 warnings`)**.
