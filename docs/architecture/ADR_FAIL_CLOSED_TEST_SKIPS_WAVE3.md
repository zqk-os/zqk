# ADR: Fail-Closed Test Skips & AST Guardrail — Wave 3 (CEF `F-TST-008`)

**Status**: Accepted  
**Date**: 2026-12-22  
**Scope**: `pkg/storage`, `pkg/storage/cas`, `cmd/zqk/object`, `cmd/zqk/automation`, `pkg/zqkcli`, `pkg/zqktime`, CEF `F-TST-008` (Wave 3)

---

## Context

Under CEF finding `F-TST-008`, error-conditioned `t.Skip`/`t.Skipf` calls across the Go test suite can silently convert setup failures, missing fixtures, or unexpected command errors into green `SKIP` outcomes instead of failing closed.

Wave 3 targets six storage, CAS, CLI command, automation, and time-formatting packages (`pkg/storage`, `pkg/storage/cas`, `cmd/zqk/object`, `cmd/zqk/automation`, `pkg/zqkcli`, and `pkg/zqktime`), which collectively contained **43 error-conditioned skips** plus **13 co-located assertion-masking skips** across 34 test files (**53 net skips removed** and **3 error branches cleanly separated into upfront non-error capability predicates**):

1. **Storage & CAS setup/error skips (`pkg/storage`, `pkg/storage/cas`)**: Tests skipped on `CreateChangeJournalEntryWithBuilder`, `NewFileObjectStorageForTest`, `NewStorageFactory`, `GetFieldsForKind`, `LoadSpecWithInheritance`, `Create`, `exec.LookPath("git")`, `runGit`, `GetContentAddressableStorageForTest`, missing `cliBinary` / `scenarioDir` / `projectRoot`, `ensureObjectDeleted` timeouts, `StreamStorageEnabledForKind`, and `WaitGroupManager` flakiness guards.
2. **CLI & automation error/fixture skips (`cmd/zqk/object`, `cmd/zqk/automation`, `pkg/zqkcli`, `pkg/zqktime`)**: Tests skipped on `docman-sync` missing CLI binary (masking missing schema seeding and harness auth isolation), `git init` errors, `object list`/`--filterable` command errors, `Move` ID-pattern validation errors, live-checkout `projectRoot` lookups, `copySpecsToInternalTestRoot` errors, graph milestone/pool errors, and `time.LoadLocation` errors.

---

## Decision

All error-conditioned and co-located assertion-masking `t.Skip`/`t.Skipf` calls across the six Wave 3 packages MUST fail closed, and an AST static-floor guard MUST prevent regression.

### 1. Package-by-Package Remediation (34 Test Files)

- **`pkg/storage` (12 files; 11 error-conditioned -> 0; 18 net skips removed)**:
  - Converted `change_journal_aggregation_test.go`, `criteria_helpers_test.go` (splitting `NewStorageFactory` error from the optional graph-backend check), `object_storage_crud_pagination_test.go`, `object_storage_dynamic_test.go`, `scenario_population_test.go`, and `worktree_resolution_test.go` error-conditioned skips to `t.Fatalf`.
  - Converted assertion-masking skips in `audit_aggregation_list_cleanup_test.go`, `audit_id_generator_cas_test.go`, `core_hard_delete_intent_test.go`, `object_storage_file_test.go`, `stream_list_live_registry_test.go`, and `waitgroup_manager_test.go` to fail-closed `t.Fatalf`/`t.Fatal`.
- **`pkg/storage/cas` (5 files; 9 error-conditioned -> 0; 11 net skips removed)**:
  - Converted `cas_cli_operations_test.go` (`cliBinary` stat), `cas_extended_coverage_test.go` (`runGit` ×3), `cas_index_write_queue_on_demand_test.go` (`GetContentAddressableStorageForTest` ×5), `cas_lifecycle_policy_test.go`, and `cas_relationship_validation_test.go` (`projectRoot == ""`) to `t.Fatalf`.
- **`cmd/zqk/object` (9 files; 11 error-conditioned -> 0; 12 net skips removed)**:
  - Converted `comprehensive_bulk_test.go`, `comprehensive_crud_test.go`, `comprehensive_filter_test.go` (`GetFieldsForKind`), `fields_test.go` (timeout/killed & `--filterable`), `cli_dynamic_crud_test.go` (`len(objectList) == 0`), and `lifecycle_matrix_integration_test.go` (`KEY-` parse) to `t.Fatalf`.
  - Converted `move_test.go` (4 ID-pattern skip branches) into fail-closed negative-boundary assertions verifying rejected cross-kind `Move` preserves source kind, provenance, and references.
  - Replaced `mcp_context_json_regression_test.go` live-checkout `projectRoot` skip with an isolated `setupCompleteTestEnvironmentObject` root.
  - Refactored `migrate_vetting_matrix_cli_integration_test.go` optional `python3`/`PyYAML` probes into upfront boolean capability predicates (`hasPython3OnPath`, `hasPythonPyYAML`).
- **`cmd/zqk/automation` (2 files; 5 error-conditioned -> 0; 5 net skips removed)**:
  - Replaced `docman_sync_integration_test.go` missing-binary skips with a hermetic `go build` helper, `SeedSchemaPlane: true`, and `testkit.SubprocessEnvWithHarnessKey` auth isolation; converted `docman_sync_test.go` `git init` skips to `t.Fatalf`.
- **`pkg/zqkcli` (3 files; 4 error-conditioned -> 0; 4 net skips removed)**:
  - Converted `crud_baseline_test.go` (`copySpecsToInternalTestRoot`), `graph_lifecycle_hooks_test.go` (milestone creation errors ×2), and `performance_test.go` (`graphManager.GetPool`) to `t.Fatalf`.
- **`pkg/zqktime` (3 files; 3 error-conditioned -> 0; 3 net skips removed)**:
  - Converted `time.LoadLocation` skips in `zqktime_test.go`, `zqktime_gate_test.go`, and `extra_coverage_test.go` to `t.Fatalf`.

## Before / After Package Summary

| Package | Files Modified | Error-Conditioned Skips (Before -> After) | Net Skips Removed | Remaining Legitimate Mode/Opt-In/Capability Gates |
| --- | ---: | :---: | ---: | --- |
| `pkg/storage` | 12 | 11 -> 0 | 18 | 61 (`testing.Short()`, opt-in env flags, `runtime.GOOS`, graph backend, suite/kind matrix skips) |
| `pkg/storage/cas` | 5 | 9 -> 0 | 11 | 4 (`testing.Short()`) |
| `cmd/zqk/object` | 9 | 11 -> 0 | 12 | 33 (`testing.Short()`, race-detector gates, `python3`/`PyYAML`, kind-capability matrix skips) |
| `cmd/zqk/automation` | 2 | 5 -> 0 | 5 | 3 (`testing.Short()`) |
| `pkg/zqkcli` | 3 | 4 -> 0 | 4 | 24 (`testing.Short()`, opt-in/deadline, graph backend, checkout/auth gates) |
| `pkg/zqktime` | 3 | 3 -> 0 | 3 | 0 |
| **Total** | **34** | **43 -> 0** | **53** | **125** |

## AST Static-Floor & Negative-Boundary Guard (`pkg/quality/error_skip_guard_wave3_test.go`)

- **`TestErrorConditionedSkips_Wave3`**:
  - `static_floor_zero_error_conditioned_skips`: Parses every `*_test.go` file across all six Wave 3 package directories using `go/ast` and fails closed with exact `file:line` diagnostics if any `t.Skip`, `t.Skipf`, or `t.SkipNow` call appears inside an `if` statement whose initializer or condition references an error identifier or error predicate (`IsNotExist`, `IsExist`, `IsPermission`, `IsTimeout`, `errors.Is`, `errors.As`, `exec.LookPath`).
  - `negative_boundary_rejects_synthetic_error_skips`: Synthetic `t.TempDir()` adversarial test proving all four error-conditioned skip shapes fail closed.
  - `allows_upfront_capability_and_mode_gates`: Confirms upfront `testing.Short()`, `runtime.GOOS`, and boolean capability predicates remain allowed.

---

## Verification

- `go test -race -count=1 ./pkg/quality -run TestErrorConditionedSkips_Wave3`: PASS (static floor + negative boundary + capability gate).
- `go test -race -count=1 ./pkg/zqktime ./pkg/zqkcli ./cmd/zqk/automation`: PASS (0 failures, 0 data races).
- `go test -count=1 ./pkg/storage/cas`, `go test -short -count=1 ./cmd/zqk/object`, and targeted `-race` tests for all modified `cmd/zqk/object` and `pkg/storage` test files: PASS.
- `go vet ./pkg/storage ./pkg/storage/cas ./cmd/zqk/object ./cmd/zqk/automation ./pkg/zqkcli ./pkg/zqktime ./pkg/quality`: PASS (0 issues).
- `go run ./cmd/zqk-vet -suite docs,tree,hygiene`: PASS (0 findings, 0 errors, including `pkg/README.md` catalog sync).

---

## Consequences

- **Positive**: Setup failures, broken isolated fixtures, and masked command or validation errors in all six Wave 3 packages now fail deterministically instead of silently passing as `SKIP`, and `TestErrorConditionedSkips_Wave3` blocks re-introduction at test time.
- **Trade-off**: Optional external-tool or backend tests in Wave 3 packages must separate upfront boolean capability predicates from runtime error checks rather than placing `t.Skip` inside `if err != nil` branches.

---

## Related

- [CEF Follow-Up Inventory for v0.15](../quality/cef-follow-up-v0.15.md)
- [Fail-Closed Test Skips Wave 1 (`F-TST-008`)](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE1.md)
- [Fail-Closed Test Skips Wave 2 (`F-TST-008`)](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE2.md)
