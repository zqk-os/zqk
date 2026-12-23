# ADR: Fail-Closed Test Skips & AST Guardrail — Wave 5 Final (CEF `F-TST-008`)

**Status**: Accepted  
**Date**: 2026-12-23  
**Scope**: `cmd/zqk/system`, `pkg/mcp`, `pkg/mcp/testing`, and 38 remaining long-tail `cmd/zqk/*` and `pkg/*` packages (41 packages total), CEF `F-TST-008` (Wave 5 Final)

---

## Context

Under CEF finding `F-TST-008`, error-conditioned `t.Skip`/`t.Skipf`/`t.SkipNow` calls convert test setup failures, broken fixtures, missing binaries, and unexpected runtime errors into silent green `SKIP` outcomes instead of failing closed.

Waves 1–4 closed the core kernel, storage, CAS, scheduler, community, coordination, metrics, objects, releasegate, and validation suites. Wave 5 Final sweeps **every remaining `*_test.go` package outside Waves 1–4** — **41 packages** and **71 test files** — which collectively contained **113 AST error-conditioned skips** plus **3 co-located assertion-masking skips** (**89 net skips removed**, **24 error branches separated into upfront non-error capability/platform/presence predicates**, and **0 remaining error-conditioned skips**):

1. **System diagnostics, CAS, init & template suites (`cmd/zqk/system` — 23 files; 47 error-conditioned -> 0)**: Tests skipped on `cas.GetHashForID`, `object template`/`create`/`internal create`, `object-id-cache.json`/`reverse-reference-index.json` stats, `fileutil.ReadDir`, JSONL output file creation, `fieldRegistry.LoadFields`, `PreloadAllKinds`/`GetAllKinds`, `Init` execution and directory stats, `findObjectFilePathByID`, cross-kind `Move` ID-pattern rejection, `exec.LookPath("git")`, `findModuleRoot`, `storage.NewStorageFactory`/`store.List`, and `GetFilePathForObject`.
2. **MCP server & scenario harness suites (`pkg/mcp`, `pkg/mcp/testing` — 5 files; 15 error-conditioned -> 0)**: Integration tests skipped on missing `bin/zqk`/`bin/zqk-mcp` or 30s init timeout, `git init` errors in `TestMCPAuthentication_GitClean_GH966`, and missing deleted `test-scenarios/` YAML files in `pkg/mcp/testing`.
3. **Remaining CLI & library long-tail packages (38 packages, 43 files; 51 error-conditioned -> 0)**: Tests skipped on `go build`, `exec.LookPath("git")`, `net.Listen("tcp", ...)` loopback binds, `fileutil.Stat`, `os.Symlink`, `os.FindProcess`/`syscall.SIGINT`, `filepath.Abs`, `ValidateFilterFields`, `rsvg-convert`, MemGraph pool/transaction calls, `BinaryDetector`, `VerifyCompatibility`, `NewFileObjectStorageForTest`, `GetProcessFDUsage`, `os.Chmod(0)` root checks, `specorigination` fixture resolution, and `SetupTestServices` Docker errors.

---

## Decision

All error-conditioned `t.Skip`/`t.Skipf`/`t.SkipNow` calls across the 41 Wave 5 packages MUST fail closed, broken fixtures masked by skips MUST be repaired, and a dedicated Wave 5 AST static-floor guard MUST enforce zero regressions.

### 1. Masked Fixture & Behavior Repairs Uncovered by Wave 5

- **`cmd/zqk/system/validate_test.go`**: `TestValidate_OperationalProof_AgainstRepoObjects` previously called `store.List` with an empty `ListFilter.Kind`, causing `unknown object kind` and silently skipping every run. Converted to an isolated `testkit.PrepareIsolatedTempProject` fixture seeded with a valid `policy` object so all 6 `validate` CLI assertions execute fail-closed.
- **`cmd/zqk/system/integrity_check_file_movement_test.go`**: Converted the cross-kind `BLI-104 -> goal` `Move` skip into a fail-closed negative-boundary assertion confirming ID-pattern rejection leaves the source file and hash registry intact.
- **`pkg/mcp/testing/scenario_builder_integration_test.go` & `scenario_test.go`**: Replaced skips on the absent `test-scenarios/` directory with hermetic `t.TempDir()` YAML materialization using `NewScenarioWriter` and `elicitation_to_success`, turning all 3 permanently skipped tests into live passing round-trip and execution proofs.
- **`pkg/specorigination/pipeline_test.go`**: Seeded an isolated temp root from `.zqk/specs/objects/kernel/{auditable,base_object}.yaml` so `TestRun_auditable_dryRun_softFinalize` runs fail-closed.
- **`pkg/migration/detector/detector_test.go` & `pkg/pm/migrate_test.go` & `pkg/specbuilder/integration_test.go`**: Replaced host-PATH and deleted-fixture skips with isolated `t.TempDir()` fixtures (mock executable, legacy CAS backlog YAML, and `scenarios.yaml`).
- **`cmd/zqk/swarm/run_test.go`**: Isolated `$HOME` with `t.Setenv("HOME", t.TempDir())` so `TestSwarmRunCommand_CachedRemoteSwarm` never touches the host home directory and fails closed on `UserHomeDir` errors.

### 2. Clean Separation of Upfront Capability & Platform Gates

Optional environment/platform/artifact checks were separated from runtime error handling into explicit non-error boolean predicates (e.g., `runtime.GOOS == "windows"`, `os.Geteuid() == 0`, `hasRsvgConvertOnPath()`, `isMemGraphReachable()`, `isMemGraphListening()`, and `fileutil.Exists()`), ensuring that once a capability or optional fixture is present, any subsequent runtime or parse error fails closed.

## Summary Table

| Group | Packages | Files Modified | Error-Conditioned Skips (Before -> After) | Net Skips Removed | Remaining Non-Error Gates |
| --- | ---: | ---: | :---: | ---: | ---: |
| `cmd/zqk/system` | 1 | 23 | 47 -> 0 | 43 | 80 |
| `pkg/mcp` & `pkg/mcp/testing` | 2 | 5 | 15 -> 0 | 16 | 27 |
| Other `cmd/zqk/*` (`app`, `ci`, `feed`, `keystore`, `mcp`, `organizational`, `swarm`, `ui`, `utility`) | 9 | 10 | 11 -> 0 | 10 | 28 |
| Long-tail `pkg/*` (29 packages) | 29 | 33 | 40 -> 0 | 20 | 50 |
| **Total (Wave 5 Final)** | **41** | **71** | **113 -> 0** | **89** | **185** |

## AST Static-Floor & Negative-Boundary Guard (`pkg/quality/error_skip_guard_wave5_test.go`)

- **`TestErrorConditionedSkips_Wave5`**:
  - `static_floor_zero_error_conditioned_skips`: Scans every `*_test.go` file across all 41 Wave 5 package directories via `scanErrorConditionedSkipsInPackageDir` and fails closed with exact `file:line` diagnostics on any error-conditioned `t.Skip`/`t.Skipf`/`t.SkipNow`.
  - `negative_boundary_rejects_synthetic_error_skips`: Synthetic `t.TempDir()` fixture proving `os.Stat`, `net.Listen`, nested error `if`, and `exec.LookPath` skips are all rejected.
  - `allows_upfront_capability_and_mode_gates`: Confirms `testing.Short()`, `runtime.GOOS`/`os.Geteuid()`, and upfront boolean capability predicates remain allowed.

---

## Verification

- `go test -race -count=1 ./pkg/quality/...`: PASS (all Wave 2, Wave 3, and Wave 5 AST guards green).
- `go test -short -count=1` across all 40 non-system Wave 5 packages, `-race` on modified `cmd/zqk/mcp` and `pkg/mcp/testing`, targeted tests across all 23 modified `cmd/zqk/system` files, `go test -tags=integration -c -o /dev/null ./pkg/mcp`, `go vet` across all 41 packages, and `go build ./...`: PASS.
- `go run ./cmd/zqk-vet -suite docs`: PASS (`0 findings`).

---

## Consequences

- **Positive**: Completes repository-wide fail-closed error-skip remediation for CEF `F-TST-008` outside Waves 1–4, unmasks and repairs permanently skipped fixtures, and locks zero regressions across all 41 Wave 5 packages via `TestErrorConditionedSkips_Wave5`.
- **Trade-off**: Any new optional-tool or platform-specific test in Wave 5 packages must express its skip as an upfront non-error predicate rather than inside an `if err != nil` branch.

---

## Related

- [CEF Follow-Up Inventory for v0.15](../quality/cef-follow-up-v0.15.md)
- [Fail-Closed Test Skips Wave 1 (`F-TST-008`)](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE1.md)
- [Fail-Closed Test Skips Wave 2 (`F-TST-008`)](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE2.md)
- [Fail-Closed Test Skips Wave 3 (`F-TST-008`)](./ADR_FAIL_CLOSED_TEST_SKIPS_WAVE3.md)
