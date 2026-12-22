# ADR: Fail-Closed Test Skips & AST Guardrail — Wave 2 (CEF `F-TST-008`)

**Status**: Accepted  
**Date**: 2026-12-22  
**Scope**: `pkg/agentrules`, `pkg/quality`, `cmd/zqk/scheduler`, `pkg/git`, `pkg/bootstrap`, `pkg/zqkdev`, CEF `F-TST-008` (Wave 2)

---

## Context

Under CEF finding `F-TST-008`, error-conditioned `t.Skip`/`t.Skipf` calls across the Go test suite can silently convert setup failures, missing repository fixtures, or unexpected command errors into green `SKIP` results rather than failing closed.

Wave 2 targets six zero-conflict governance, quality, scheduler CLI, git, bootstrap, and developer-tooling packages (`pkg/agentrules`, `pkg/quality`, `cmd/zqk/scheduler`, `pkg/git`, `pkg/bootstrap`, and `pkg/zqkdev`), which collectively contained **39 error-conditioned skips** (plus **12 co-located assertion-masking skips** across the same 21 test files — **51 skips total**):

1. **Missing-fixture and Studio-script skips (`pkg/agentrules`, `pkg/quality`, `cmd/zqk/scheduler`)**: Several tests skipped whenever repository assets were missing (`go.mod`, `packs/code-eval`, `docs/quality/codebase_evaluation`, `.zqk/specs/objects`), or remained permanently skipped because Studio-only shell scripts and untracked `docs/quality/cef-runs/` artifacts are intentionally excluded from open-core.
2. **Error-branch and assertion-masking skips (`cmd/zqk/scheduler`, `pkg/git`, `pkg/bootstrap`, `pkg/zqkdev`)**: Tests masked `triggerJob` errors, missing audit/job query results, `exec.LookPath("git")` failures, `os.Symlink` errors, and `fileutil.Stat` errors on required repo scripts with `t.Skip`/`t.Skipf`.

---

## Decision

All error-conditioned and assertion-masking `t.Skip`/`t.Skipf` calls across the six Wave 2 packages MUST fail closed, and an AST static-floor guard MUST prevent regression:

### 1. Fail-Closed Assertions & Hermetic Fixtures Across 6 Wave 2 Packages

- **`pkg/agentrules` (3 files, 12 skips removed -> 0 remaining)**:
  - `gate_correspondence_test.go`: Converted `go.mod` stat, pre-commit hook chain (`tools/git-hooks/pre-commit`, `scripts/git-hooks/pre-commit`), production Go script reference, `.agents/AGENTS.md` script reference, and `LoadManifest`/`ResolveRulesDir`/`Validate` checks to fail-closed `t.Fatalf` assertions.
  - `forbid_process_git_test.go`: Replaced dead Studio-script skips with hermetic `t.TempDir()` tests executing the canonical `tools/git-hooks/pre-commit` CAS membrane integrity check on tampered `.zqk/process/` fixtures and clean topic-branch repos.
  - `orphan_cleanup_scope_test.go`: Replaced Studio-script `t.Skipf` branches with hermetic contract verification (exercising the live script if present or the pinned shell contract fixture in `t.TempDir()`, failing closed on unexpected stat/parse errors).
- **`pkg/quality` (5 files, 9 skips removed -> 0 remaining)**:
  - `cef_convergence_e2e_test.go`, `cef_pack_builder_test.go`, `cef_regression_integrity_test.go` (`TestCEFCycle3_PackBuilderPromptTemplates`): Converted `packs/code-eval` and `docs/quality/codebase_evaluation` stat checks to `t.Fatalf`.
  - `cef_regression_integrity_test.go` & `cef_standalone_verification_test.go`: Replaced untracked `docs/quality/cef-runs/` skips with fail-closed validation of the committed `docs/quality/CEF_V0_2_0_POST_HARDENING_SCORECARD.json` and hermetic `t.TempDir()` `findings.jsonl` remediation-proof verification.
  - `matrix_validate_test.go`: Replaced missing `docs/quality/features_traceability.csv` skip with a hermetic `t.TempDir()` CSV traceability fixture exercising the exact header, delivery, and 64-hex SHA-256 verification assertions.
- **`cmd/zqk/scheduler` (5 files, 16 skips removed; 8 legitimate mode/OS gates retained)**:
  - `scheduler_test.go`, `scheduler_history_test.go`, `scheduler_activity_test.go`: Converted all global-scheduler mismatch, out-of-process status, `triggerErr`, empty query result, and partial-fixture skips to `t.Fatalf`.
  - `attention_mode_chat_matrix_integration_test.go`: Replaced missing external `integration/fixtures/...` read skip with an inline hermetic `convergence_session` YAML template (preserving the upfront `testing.Short()` gate).
  - `test_failures_walk_error_test.go`: Replaced `os.Geteuid() == 0` skip with a root-safe `.log` directory unreadable target when running as UID 0, retaining `chmod 0` for non-root runs.
- **`pkg/git` (3 files, 6 skips removed; 4 `testing.Short()` gates retained)**:
  - `facade_ahead_test.go`, `extra_coverage_test.go`, `git_test_layout_helpers_test.go`: Converted all `exec.LookPath("git")`, empty `GOMOD`, and object-spec copy skips to `t.Fatalf`.
- **`pkg/bootstrap` (2 files, 4 skips removed; 10 mode/embedded-build gates retained)**:
  - `archive_test.go`, `polyglot_greenfield_test.go`: Converted `findModuleRoot`, `scripts/build-bootstrap-archive.sh`, and `scripts/open-core/verify-bootstrap-portable.sh` stat skips to `t.Fatalf`.
- **`pkg/zqkdev` (3 files, 4 skips removed; 3 `testing.Short()` gates retained)**:
  - `generate_builders_hang_test.go`, `safety_test.go`, `zqkdev_generate_builders_test.go`: Converted `.zqk/specs/objects` stat skips and `os.Symlink` error skip to `t.Fatalf`.

### 2. Before / After Package Summary

| Package | Files Modified | Error-Conditioned Skips (Before -> After) | Total Skips Removed | Remaining Legitimate Capability/Mode Gates |
| --- | ---: | :---: | ---: | --- |
| `pkg/agentrules` | 3 | 9 -> 0 | 12 | 0 |
| `pkg/quality` | 5 | 9 -> 0 | 9 | 0 |
| `cmd/zqk/scheduler` | 5 | 8 -> 0 | 16 | 8 (`7` `testing.Short()`, `1` `runtime.GOOS == "windows"`) |
| `pkg/git` | 3 | 5 -> 0 | 6 | 4 (`testing.Short()`) |
| `pkg/bootstrap` | 2 | 4 -> 0 | 4 | 10 (`2` `testing.Short()`, `8` embedded/source build gates) |
| `pkg/zqkdev` | 3 | 4 -> 0 | 4 | 3 (`testing.Short()`) |
| **Total** | **21** | **39 -> 0** | **51** | **25** |

### 3. AST Static-Floor & Negative-Boundary Guard (`pkg/quality/error_skip_guard_wave2_test.go`)

- **`TestWave2ErrorConditionedSkipGuard`**: Parses every `*_test.go` file across all six Wave 2 packages with `go/ast` and fails closed with exact `file:line` diagnostics if any `t.Skip`, `t.Skipf`, or `t.SkipNow` call appears inside an `if` statement whose initializer or condition references an error identifier or error predicate (`IsNotExist`, `IsExist`, `IsPermission`, `IsTimeout`, `errors.Is`, `errors.As`, `exec.LookPath`).
- **`TestWave2ErrorConditionedSkipGuard_RejectsErrorSkip`**: Negative adversarial boundary test on synthetic `t.TempDir()` fixtures proving error-conditioned skips are rejected fail-closed while upfront `testing.Short()` and `runtime.GOOS == "windows"` capability gates are permitted.

---

## Verification

- `go test -race -short -count=1 ./pkg/agentrules/... ./pkg/quality/... ./cmd/zqk/scheduler/... ./pkg/git/... ./pkg/bootstrap/... ./pkg/zqkdev/...`: PASS (0 failures, 0 data races).
- `go test -race -count=1 -v -run TestWave2ErrorConditionedSkipGuard ./pkg/quality`: PASS (static floor + negative boundary).
- `golangci-lint run --allow-parallel-runners --config=.golangci.yml` across all 6 Wave 2 packages: 0 issues.
- `zqk-vet --suite hygiene,tree_police,docs`: 0 errors (including `pkg/README.md` catalog sync).
- `scripts/open-core/check-public-release-payload.sh`: PASS.

---

## Consequences

- **Positive**: Missing repository fixtures, broken test setups, or masked runtime errors in all six Wave 2 packages now fail deterministically instead of silently passing as `SKIP`, and `TestWave2ErrorConditionedSkipGuard` blocks re-introduction at test time.
- **Trade-off**: Adding new external-tool or fixture-dependent tests in Wave 2 packages requires hermetic fixtures (`t.TempDir()`) or upfront non-error capability checks (`testing.Short()`, `runtime.GOOS`) rather than `if err != nil { t.Skip(...) }`.

---

## Related

- [CEF Follow-Up Inventory for v0.15](../quality/cef-follow-up-v0.15.md)
- [ADR: Fail-Closed Test Binary Stubs & MCP PermissionCache Nil-Guard Hardening](./ADR_FAIL_CLOSED_TEST_STUBS.md)
- [Fail-Closed Error Propagation](./FAIL_CLOSED_ERROR_PROPAGATION.md)
