# ADR: Fail-Closed Test Skips & AST Guardrail — Wave 4 (CEF `F-TST-008`)

**Status**: Accepted  
**Date**: 2026-12-22  
**Scope**: `pkg/community`, `pkg/scheduler`, `pkg/validation`, `pkg/coordination`, `pkg/objects`, `pkg/metrics`, `pkg/releasegate`, CEF `F-TST-008` (Wave 4)

---

## Context

Under CEF finding `F-TST-008`, error-conditioned `t.Skip`/`t.Skipf`/`t.SkipNow` calls across the Go test suite can silently mask broken test setups, missing repository fixtures, unbuilt binaries, or runtime assertion failures as green `SKIP` outcomes instead of failing closed.

Wave 4 targets seven core kernel, distribution, scheduling, validation, coordination, object-schema, metrics, and release-gate packages (`pkg/community`, `pkg/scheduler`, `pkg/validation`, `pkg/coordination`, `pkg/objects`, `pkg/metrics`, and `pkg/releasegate`), which collectively contained **17 AST-detectable error-conditioned skips** and **47 co-located assertion-masking / missing-fixture / unbuilt-binary skips** (**64 skips removed across 35 test files**, reducing total skips from `150` to `86` legitimate capability/mode gates):

1. **Unbuilt binary & missing studio-script skips (`pkg/community`, `pkg/scheduler`, `pkg/releasegate`)**: Integration and smoke tests skipped whenever `bin/zqk` was not prebuilt or when studio-only shell scripts (`generate-openapi-clients.sh`, `generate-client-sdk.sh`, `verify-devcontainer.sh`, `notarize-and-sign-darwin.sh`, `package-helm-chart.sh`, `test_package_community.sh`, `check-unreachable-commands.sh`) were absent from open-core checkouts.
2. **Error-branch and assertion-masking skips (`pkg/scheduler`, `pkg/validation`, `pkg/coordination`, `pkg/objects`, `pkg/metrics`)**: Tests skipped on lifecycle callback timeouts (`errors.Is(cbErr, context.DeadlineExceeded)`), failed one-time job auto-disable checks, spec/lifecycle `Stat` errors, empty `GOMOD` resolution, `CopyObjectSpecsFromProject` errors, or missing live `.zqk/process/` directories.

---

## Decision

All error-conditioned and assertion-masking `t.Skip`/`t.Skipf`/`t.SkipNow` calls across the seven Wave 4 packages MUST fail closed or execute hermetically against `t.TempDir()` fixtures, and a Go AST static-floor guard (`pkg/quality/error_skip_guard_wave4_test.go`) MUST prevent regression.

```mermaid
flowchart LR
    A["Wave 4 Test Files (7 Core Packages)"] --> B{"Skip Condition Audit"}
    B -->|"Error / Missing Fixture / Assertion Mask"| C["Fail-Closed t.Fatalf or Hermetic Fixture"]
    B -->|"Short Mode / OS Capability / Safety Gate"| D["Retained Capability Gate"]
    C --> E["TestErrorConditionedSkips_Wave4 (go/ast Guard)"]
    D --> E
    E -->|"0 Error-Conditioned Skips"| F["PASS (Static Floor + -race Dynamic Proof)"]
    E -->|">= 1 Error-Conditioned Skip"| G["FAIL CLOSED (file:line Diagnostics)"]
```

### 1. Fail-Closed Assertions & Hermetic Fixtures Across 7 Wave 4 Packages

- **`pkg/community` (17 files, 6 error-conditioned / 38 total skips removed; 22 legitimate gates retained)**:
  - `airgap_smoke_test.go`, `installer_completion_test.go`, `greenfield_quickstart_test.go`, `defect_remediation_cycle39_test.go`, `quickstart_smoke_test.go`: Replaced unbuilt `bin/zqk` / `bin/zqk-stable` skips with `testkit.EnsureZqkBinary` (preserving Go build caches before `testutil.IsolateHome`) and validated open-core `scripts/open-core/test-greenfield-walkthrough.sh` fail-closed.
  - `openapi_sdk_test.go`, `client_sdk_test.go`, `devcontainer_test.go`, `container_distribution_test.go`, `notarization_gate_test.go`: Converted `os.Stat`/`IsNotExist` skips to live-or-hermetic `t.TempDir()` contract fixtures (failing closed on non-`IsNotExist` errors) while enforcing live `Dockerfile.community`, `scripts/package-community.sh`, `.devcontainer/devcontainer.json`, and `.github/workflows/publish-containers.yml` invariants via `t.Fatalf`.
  - `release_dispatcher_test.go`, `contributing_guide_test.go`, `contributing_dco_test.go`, `export_gate_test.go`, `release_tag_dist_test.go`, `changelog_notes_test.go`, `airgap_repro_test.go`: Replaced studio-only skips with fail-closed assertions against open-core workflows, `CONTRIBUTING.md`, `tools/git-hooks/pre-commit`, quarantined legacy directories, and `scripts/package-community.sh --dry`.
  - Retained 19 `testing.Short()` gates and 3 external studio-export safety guards in `candidate_fixture_test.go`.
- **`pkg/scheduler` (4 files, 4 error-conditioned / 6 total skips removed; 30 legitimate gates retained)**:
  - `scheduler_test.go`: Removed the `errors.Is(cbErr, context.DeadlineExceeded)` timeout skip in `TestScheduler_TriggerJobByLifecycle` and converted the assertion-masking skip in `TestScheduler_OneTimeJob_AutoDisable` to `t.Fatalf`.
  - `scheduler_test_layout_helpers_test.go`: Converted empty `GOMOD` and object-spec copy skips to `t.Fatal`/`t.Fatalf`.
  - `scheduler_job_seed_data_test.go`, `handlers_cap_sentinel_local_test.go`: Replaced missing `bin/zqk` `IsNotExist`/`Stat` skips with `testkit.EnsureZqkBinary`.
- **`pkg/validation` (6 files, 2 error-conditioned / 7 total skips removed; 11 legitimate gates retained)**:
  - `id_validator_load_config_test.go`, `display_length_test.go`, `id_validator_test.go`, `id_validator_actual_project_test.go`: Converted project-root, `id_prefixes_config.yaml` stat, and `scheduler_job.yaml` load skips to `t.Fatal`/`t.Fatalf`.
  - `spec_field_diff_test.go`: Replaced missing `.zqk/process` skip with a hermetic `t.TempDir()` process fixture when live `.zqk/process` is absent.
  - `go_validator_custom_test.go`: Replaced the dead `TestGoValidator_ScopeIntegrity` skip with an explicit assertion verifying zero `scope_integrity` errors are emitted.
- **`pkg/coordination` (1 file, 1 error-conditioned / 2 total skips removed; 10 legitimate gates retained)**:
  - `coordination_test_layout_helpers_test.go`: Converted empty `GOMOD` and `CopyObjectSpecsFromProject` skips to `t.Fatal`/`t.Fatalf`.
- **`pkg/objects` (4 files, 2 error-conditioned / 7 total skips removed; 1 legitimate gate retained)**:
  - `status_role_correspondence_test.go`, `kind_mappings_test.go`, `kernel_critical_agreement_test.go`: Converted lifecycles dir `Stat`, missing `go.mod`, empty spec index, and nil global spec loader skips to `t.Fatal`/`t.Fatalf`.
  - `snap_remedy_test.go`: Replaced missing `.zqk/process/technical_debts` skips with a fail-closed hermetic `t.TempDir()` fixture verifying both resolved debts and negative unresolved-debt rejection.
- **`pkg/metrics` (1 file, 1 error-conditioned / 2 total skips removed; 7 legitimate gates retained)**:
  - `metrics_test_layout_helpers_test.go`: Converted empty `GOMOD` and `CopyObjectSpecsFromProject` skips to `t.Fatal`/`t.Fatalf`.
- **`pkg/releasegate` (2 files, 1 error-conditioned / 2 total skips removed; 5 legitimate gates retained)**:
  - `multiplatform_release_gate_test.go`: Replaced missing `scripts/check-unreachable-commands.sh` `Stat` skip with fail-closed in-process `vet.CheckCLIBuilders(root, nil, nil)` verification (preserving the upfront `testing.Short()` and remaining-deadline budget gates).
  - `release_notes_check_test.go`: Converted missing `docs/releases` skip to `t.Fatalf`.

### 2. Before / After Skip Census by Package

| Package | Files Modified | Error-Conditioned Skips (Before -> After) | Total Skips Removed | Remaining Legitimate Capability/Mode Gates |
| --- | ---: | :---: | ---: | --- |
| `pkg/community` | 17 | 6 -> 0 | 38 | 22 (`19` `testing.Short()`, `3` external export safety guards) |
| `pkg/scheduler` | 4 | 4 -> 0 | 6 | 30 (`23` `testing.Short()`, `7` `runtime.GOOS`) |
| `pkg/validation` | 6 | 2 -> 0 | 7 | 11 (`8` `testing.Short()`, `3` standalone unimplemented/known-issue) |
| `pkg/coordination` | 1 | 1 -> 0 | 2 | 10 (`testing.Short()`) |
| `pkg/objects` | 4 | 2 -> 0 | 7 | 1 (`testing.Short()`) |
| `pkg/metrics` | 1 | 1 -> 0 | 2 | 7 (`testing.Short()`) |
| `pkg/releasegate` | 2 | 1 -> 0 | 2 | 5 (`4` `testing.Short()`, `1` remaining-deadline gate) |
| **Total** | **35** | **17 -> 0** | **64** | **86** |

### 3. Three-Fold Proof Verification Matrix

| Proof Plane | Mechanism | Verification Command / Target |
| --- | --- | --- |
| **Static Floor Invariant** | `go/ast` scan of every `*_test.go` across all 7 Wave 4 packages asserting `0` error-conditioned `t.Skip`/`t.Skipf`/`t.SkipNow` calls | `go test -race -run TestErrorConditionedSkips_Wave4 ./pkg/quality/...` |
| **Operational Dynamic Proof** | Converted tests execute fail-closed with `-race` enabled and hermetic fixtures (no silent skips) | `go test -race` across all 7 Wave 4 packages + `go build ./...` + `zqk-vet -suite docs,tree,hygiene` |
| **Negative Adversarial Boundary** | Synthetic `t.TempDir()` Go test sources containing `if err != nil { t.Skipf(...) }`, `os.IsNotExist`, `errors.Is`, and `exec.LookPath` skips must be rejected fail-closed while `testing.Short()` and `runtime.GOOS` gates pass | `TestErrorConditionedSkips_Wave4/negative_boundary_rejects_error_conditioned_skip` |

---

## Consequences

- **Positive**: Setup failures, missing specifications, unbuilt binaries, and assertion failures across all seven Wave 4 core packages now fail closed deterministically under `-race`, and `TestErrorConditionedSkips_Wave4` prevents regression at test time.
- **Trade-off**: Future tests in these seven packages that rely on CLI binaries or optional studio scripts must use `testkit.EnsureZqkBinary` or hermetic `t.TempDir()` contract fixtures rather than `if err != nil { t.Skip(...) }`.

---

## Related

- [CEF Follow-Up Inventory for v0.15](../quality/cef-follow-up-v0.15.md)
- [ADR: Fail-Closed Test Skips & AST Guardrail — Wave 1](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE1.md)
- [ADR: Fail-Closed Test Skips & AST Guardrail — Wave 2](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE2.md)
- [Fail-Closed Error Propagation](./FAIL_CLOSED_ERROR_PROPAGATION.md)
