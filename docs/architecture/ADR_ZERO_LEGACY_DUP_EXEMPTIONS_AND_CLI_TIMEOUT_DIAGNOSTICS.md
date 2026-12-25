# ADR: Zero Legacy Hand-Written Duplication Exemptions and Explicit CLI Read Timeout Governance

- **Status:** Accepted
- **Date:** 2026-12-25
- **Scope:** `config/gates.yaml`, `config/command_timeouts.yaml`, `.github/workflows/release.yml`, `pkg/vet/`, `pkg/verification/`, `pkg/workflow/`, `pkg/safepath/`, `pkg/storagetesting/`, `cmd/zqk/validate/`, `cmd/zqk/system/verify_completion.go`
- **Related ADRs:** [ADR_REPO_WIDE_ZERO_QA_AST_DEBT_AND_TIMEOUT_MUTEX_BUDGET_GOVERNANCE.md](./ADR_REPO_WIDE_ZERO_QA_AST_DEBT_AND_TIMEOUT_MUTEX_BUDGET_GOVERNANCE.md), [ADR_BULK_SEEDING_DEFER_FLUSH_AND_WORK_DONE_LIFECYCLE_CONTRACT.md](./ADR_BULK_SEEDING_DEFER_FLUSH_AND_WORK_DONE_LIFECYCLE_CONTRACT.md)

---

## Context

Following completion of 100.0% repo-wide zero production `qa_ast` debt and zero `zqk-vet -suite hygiene` warnings on `v0.15.4`, three residual operational and hygiene gaps surfaced during early `v0.15.5` hardening:

1. **Three Legacy Hand-Written Production `dup_exemptions` in `config/gates.yaml`:**
   - `config/gates.yaml` still exempted `cmd/zqk/validate/*`, `cmd/zqk/system/verify_completion.go`, and `pkg/testing/*` from `hygiene/duplication`.
   - Probing without those three exemptions exposed **40 verbatim copy-pasted production duplications**: `cmd/zqk/validate/completion.go` duplicated `cmd/zqk/system/verify_completion.go` and `pkg/testkit/verification.go`; `cmd/zqk/validate/workflow.go` and `tree.go` duplicated `cmd/zqk/workflow/check.go` and `tree.go`; and `pkg/testing/` duplicated `pkg/storage/` directory-copy, module-root, and callback-waiter helpers.
2. **CLI Object Read Commands Clamped to 10s Baseline Floor:**
   - `object get`, `object show`, and `object list` lacked explicit entries in `config/command_timeouts.yaml` (unlike `object count` and `object create`). Because nominal reads finish in ~150ms, the automatic 3x baseline fallback clamped them to 10s, causing spurious cancellations under cold cache or concurrent host load.
3. **Opaque Release Docs Deploy Failure When Secrets Are Unset:**
   - `.github/workflows/release.yml` fell back from `RELEASE_PUBLISH_TOKEN`/`DOCS_DEPLOY_TOKEN` to `GITHUB_TOKEN`, causing `docs.zqk.dev` cross-repo pushes to fail with a cryptic `github-actions[bot]` HTTP 403 rather than an actionable secret-provisioning error.

---

## Decision

Codify three permanent governance invariants:

1. **Zero Legacy Hand-Written Production `dup_exemptions` (`config/gates.yaml`):**
   - Permanently retire `cmd/zqk/validate/*`, `cmd/zqk/system/verify_completion.go`, and `pkg/testing/*` from `hygiene.dup_exemptions`, leaving only non-handwritten/generated scopes (`*_test.go`, `vendor/*`, `*/testdata/*`, `pkg/specbuilder/*`).
   - Consolidate shared abstractions into single-owner packages (`pkg/verification/completion.go`, `pkg/workflow/{check,tree}.go`, `pkg/safepath/copy_dir.go`, `pkg/storagetesting/{module_root,waiters}.go`), eliminating 882 net lines of duplicated code.
   - Lock the ratchet fail-closed in `pkg/vet/hygiene_zero_duplication_regression_test.go`, which fails if any retired exemption reappears in `config/gates.yaml`.
   - Every newly extracted shared package MUST maintain `>= 88%` statement coverage (`>= 92%` for Tier-0 `pkg/safepath`) with zero `qa_ast`, zero `//nolint`, and zero `time.Sleep` test debt.
2. **Explicit 60s Timeout Budgets for Core Object Read Commands:**
   - Declare explicit `60s` `timeout` and `idle_shutdown_duration` rules for `object get`, `object show`, and `object list` in `config/command_timeouts.yaml` (verified by `pkg/cli/command_timeouts_config_test.go` and `cmd/zqk/system/init_gut_check_test.go`).
3. **Fail-Fast Actionable Secret Diagnostics in Release Workflows:**
   - Remove the `GITHUB_TOKEN` fallback from cross-repo documentation portal deploys in `.github/workflows/release.yml` and exit `1` immediately with an explicit `::error::` citing `RELEASE_PUBLISH_TOKEN` / `DOCS_DEPLOY_TOKEN` and `docs/guides/RELEASE_OPERATIONS.md` (verified by `pkg/releasegate/goreleaser_cosign_test.go`).

```mermaid
flowchart TD
    Gates["config/gates.yaml (0 hand-written dup_exemptions)"] --> Shared["Shared Packages: verification, workflow, safepath, storagetesting"]
    Shared --> Guard["Three-Fold Proof Ratchet: hygiene_zero_duplication_regression_test.go"]
    Shared --> Cov["Coverage Floor: >= 92% Statement Coverage (0 qa_ast, 0 sleep)"]
    Timeouts["config/command_timeouts.yaml (60s object get/show/list)"] --> GutCheck["init_gut_check_test.go + command_timeouts_config_test.go"]
    Release["release.yml Docs Deploy"] --> SecretCheck{"RELEASE_PUBLISH_TOKEN or DOCS_DEPLOY_TOKEN?"}
    SecretCheck -- "Present" --> Deploy["Publish docs.zqk.dev"]
    SecretCheck -- "Missing" --> FailFast["Fail Closed (exit 1) + Actionable RELEASE_OPERATIONS.md Error"]
```

---

## Invariants & Fail-Closed Boundaries

1. **No Exemption Backsliding:** `config/gates.yaml` MUST NOT re-introduce `cmd/zqk/validate/*`, `cmd/zqk/system/verify_completion.go`, or `pkg/testing/*` under `hygiene.dup_exemptions`.
2. **Deterministic Async Test Synchronization:** Async wait tests (such as `pkg/validation/async_validator_lifecycle_semaphore_test.go`) MUST prove ordering via channel/atomic barriers rather than fragile wall-clock `time.Since(start) < 20ms` thresholds.
3. **No Silent Cross-Repo Token Fallbacks:** Release workflows targeting external repositories (`zqk-os/zqk-docs`, `zqk-os/homebrew-tap`) MUST fail closed before attempting git push when dedicated publish tokens are absent.

---

## Consequences

- **Positive:** Retired all 3 legacy hand-written `dup_exemptions` (`-882` net lines across 37 files), preserving `0 errors, 0 warnings` across all 5 `zqk-vet` suites (`config_sync`, `docs`, `hygiene`, `tree_police`, `qa_ast`).
- **Positive:** Eliminated 10s fallback read timeouts on `object get`/`show`/`list` under host contention and replaced cryptic HTTP 403 docs-deploy failures with immediate remediation instructions.
- **Trade-off:** Extracting shared CLI helpers into new `pkg/*` packages requires immediate companion unit tests and `pkg/README.md` catalog updates to uphold coverage and documentation gates.

---

## Verification

- `zqk-vet -suite config_sync,docs,hygiene,tree_police`: **PASS (`0 errors, 0 warnings`)**.
- `zqk-vet -suite qa_ast $(find pkg internal cmd -name '*.go' ! -name '*_test.go')`: **PASS (`0` findings)**.
- `go test -race -count=1 ./pkg/vet -run '^TestRepoHygieneZeroDuplication'`: **PASS** (including `retired_exemptions_detected_by_repo_config`).
- `go test -race -count=1 ./pkg/cli ./pkg/releasegate ./pkg/validation`: **PASS**.
