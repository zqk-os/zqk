# ADR: Fail-Closed Test Skips Wave 1 (`F-TST-008`)

- **Status:** Accepted
- **Date:** 2026-12-22
- **Scope:** `pkg/objects/lifecycle_loader_test.go`, `pkg/operational/congruence_test.go`, `pkg/zqkcli/help_output_format_test.go`, `pkg/zqkcli/graph_output_format_test.go`, `pkg/skills/mutation/*_test.go`, `pkg/testkit/error_skip_guard_wave1_test.go`
- **Finding:** CEF `F-TST-008` (`docs/quality/cef-follow-up-v0.15.md`) — Wave 1 of multi-wave remediation

---

## Context

CEF finding `F-TST-008` identified widespread `t.Skip` and `t.Skipf` calls across the repository's test suites, including error-conditioned branches such as:

```go
if err != nil {
    t.Skipf("setup failed: %v", err)
}
```

Error-conditioned skips violate fail-closed verification discipline:

1. **Silent regression masking:** When a contract or fixture breaks, the test suite reports `PASS` with hidden `SKIP` subtests instead of failing CI. During Wave 1 execution, removing error-conditioned skips in `pkg/zqkcli/help_output_format_test.go` immediately exposed three silently dead subtests (`ListJSONValidity`, `ObjectGetYAMLDocumentStyle`, and `TestCommandOutputJSONYAML/object_count`) whose create fixtures still passed a manual `status` field prohibited by lifecycle-origin governance.
2. **Wasted CI latency:** `pkg/skills/mutation/engine_test.go` lacked an upfront optional-backend capability check and unconditionally attempted a 10-second `localhost:7687` MemGraph dial before silently skipping on `CreateNode` errors.
3. **False confidence in storage and schema loading:** Missing lifecycle YAML files (`pkg/objects/lifecycle_loader_test.go`) or failed isolated file-storage initialization (`pkg/operational/congruence_test.go`) would silently skip instead of failing the build.

---

## Decision

### 1. Distinguish Capability Gates from Error-Conditioned Skips

```mermaid
flowchart TD
    TestStart["Test Entry"] --> GateCheck{"Explicit Capability or -short Gate?"}
    GateCheck -->|"Yes (testing.Short(), !StorageGraphEnabled, !isGraphBackendAvailable)"| CapSkip["Permitted t.Skip (Upfront Gate)"]
    GateCheck -->|"No (Execution Path)"| OpCall["Fixture Setup / Storage Init / CLI Exec"]
    OpCall --> ErrCheck{"err != nil or IsNotExist(err)?"}
    ErrCheck -->|"Yes"| FailClosed["Mandatory t.Fatalf / require.NoError (Fail Closed)"]
    ErrCheck -->|"No"| Assert["Contract Assertions"]
```

- **Permitted upfront gates:** Explicit `testing.Short()` gates, explicit optional-backend capability gates (`!isGraphBackendAvailable()`, `!config.StorageGraphEnabled().Safe()`), and documented standalone harness skips remain allowed when they do not inspect runtime errors.
- **Prohibited error-conditioned skips:** Any `t.Skip`, `t.Skipf`, or `t.SkipNow` inside an error-conditioned `if` branch (`err != nil`, `createErr != nil`, `fileutil.IsNotExist(err)`, etc.) MUST be replaced with fail-closed `t.Fatalf` or `require.NoError` assertions, and any broken fixture setup exposed by the conversion MUST be fixed properly rather than weakened.

### 2. Wave 1 Before/After Inventory

| Target Test File | Error-Conditioned Skips Before | Error-Conditioned Skips After | Notes |
| :--- | ---: | ---: | :--- |
| `pkg/objects/lifecycle_loader_test.go` | 6 | 0 | Removed all 6 `fileutil.IsNotExist(err)` skip branches; missing lifecycle specs now fail closed via `t.Fatalf`. |
| `pkg/operational/congruence_test.go` | 5 | 0 | Converted all 5 `storage.NewFileObjectStorageForTest` init skips to `t.Fatalf`. |
| `pkg/zqkcli/help_output_format_test.go` | 10 | 0 | Converted all 10 error-conditioned skips (plus 2 unexpected help-text fallback skips) to `t.Fatalf`; fixed `object create` fixtures to omit prohibited manual `status` so all subtests run and pass. Preserved `testing.Short()` gates and the documented auth-middleware skip. |
| `pkg/zqkcli/graph_output_format_test.go` | 8 | 0 | Converted all 8 error-conditioned skips (fixture write, `object create`, graph `object get`, and `getStorageProviderForTest`) to `t.Fatalf`; fixed `object create` fixtures to omit prohibited manual `status`. Preserved top-level `!isGraphBackendAvailable()` gates. |
| `pkg/skills/mutation/engine_test.go` (`pkg/skills/mutation/*_test.go`) | 4 | 0 | Added upfront `!config.StorageGraphEnabled().Safe()` capability gate and converted all 4 MemGraph pool/connection/node error skips to `t.Fatalf`. |
| **Wave 1 Total** | **33** | **0** | **33 error-conditioned skips (35 total silent skips including 2 help-fallback skips) converted to fail-closed assertions.** |

### 3. AST Static-Floor Regression Guard

`pkg/testkit/error_skip_guard_wave1_test.go` enforces the Wave 1 static floor with `go/parser` and `go/ast`:

1. **Static Floor (`TestWave1ErrorConditionedSkipGuard`):** Parses every Wave 1 target file and fails if any `t.Skip`, `t.Skipf`, or `t.SkipNow` call appears inside an error-conditioned `if` statement (`!= nil` or error predicate calls such as `IsNotExist`, `IsPermission`, `errors.Is`, `errors.As`).
2. **Negative Adversarial Boundary (`TestWave1ErrorConditionedSkipGuard_RejectsErrorSkip`):** Parses synthetic Go test source containing direct, nested, and `os.IsNotExist` error-conditioned skips and verifies all three are rejected, while confirming legitimate `testing.Short()`, optional-backend capability, and standalone skips are permitted.

---

## Verification Evidence (Three-Fold Proof)

1. **Static Floor Invariant:**
   - `go test -race -count=1 -run TestWave1ErrorConditionedSkipGuard ./pkg/testkit` confirms 0 error-conditioned skips across all Wave 1 files.
2. **Operational Dynamic Proof:**
   - `go test -race -short -count=1 ./pkg/objects/... ./pkg/operational/... ./pkg/skills/mutation/... ./pkg/testkit/...` passes with fail-closed assertions and zero races.
   - `go test -race -count=1 -run 'TestHelpOutputFormats|TestCommandOutputJSONYAML|TestGraphBackend' ./pkg/zqkcli` executes `ListJSONValidity`, `ObjectGetYAMLDocumentStyle`, `object count`, and `TestGraphBackendStorageProvider` end-to-end with zero silent skips.
3. **Negative Adversarial Boundary & Hygiene:**
   - `TestWave1ErrorConditionedSkipGuard_RejectsErrorSkip` rejects synthetic error-conditioned skip patterns.
   - `golangci-lint` reports 0 issues across all Wave 1 packages.
   - `zqk-vet --suite hygiene,tree_police,docs` reports 0 errors and 0 warnings.

---

## Consequences

- **No silent regressions in Wave 1 packages:** Broken lifecycle YAML files, storage init errors, CLI subprocess failures, or graph operation errors now fail immediately with diagnostic output.
- **Faster default test execution:** `pkg/skills/mutation` no longer waits 10 seconds timing out on an unconfigured local MemGraph port.
- **Incremental CEF runway:** `F-TST-008` remains `Intentionally deferred` in [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md) until subsequent waves eliminate error-conditioned skips across the remaining repository test files, while Wave 1 progress is recorded with full traceability.

---

## Related Documents

- [`FAIL_CLOSED_ERROR_PROPAGATION.md`](./FAIL_CLOSED_ERROR_PROPAGATION.md)
- [`ADR_DETERMINISTIC_TEST_ISOLATION_AND_TEARDOWN.md`](./ADR_DETERMINISTIC_TEST_ISOLATION_AND_TEARDOWN.md)
- [`VERIFIABLE_DECOMPOSITION_SPINE.md`](./VERIFIABLE_DECOMPOSITION_SPINE.md)
- [`CEF follow-up inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
