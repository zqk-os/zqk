# ADR: Duplicated Helper Consolidation and `dup_exemptions` Burn-Down

- **Status:** Accepted
- **Date:** 2026-12-22
- **Policy:** `POL-DOC-001`
- **Finding:** CEF `F-CQ-007`
- **Implementation Baseline:** commit `3a7161d6a` (`34 files changed, +986 / -1600`, net `-614` LOC)

---

## Context

The Codebase Excellence Framework (CEF) audit identified `F-CQ-007` (duplicated helper implementations across command, broker, MCP, logging, CLI, and storage packages) alongside 29 `hygiene.dup_exemptions` entries in `config/gates.yaml`. Over time, parallel copies had accumulated for:

- Broker and container argument/constraint parsing (`pkg/broker/constraints.go`, `pkg/broker/container/policy.go`, `pkg/broker/container/isolation.go`, `pkg/broker/container/adapter.go`).
- LLM provider preset lookup, structured output rendering, and rune-safe string truncation (`cmd/zqk/llm/llm.go`, `cmd/zqk/llm/huggingface.go`, `cmd/zqk/system/metrics.go`, `cmd/zqk/system/check_impl_helpers.go`, `pkg/cli/table_formatter.go`, `cmd/zqk/object/inspect.go`).
- CLI shell completions, JSON-or-string field value parsing, sparkline rendering, and object-kind discovery (`cmd/zqk/object/kind.go`, `pkg/zqkcli/kind.go`, `cmd/zqk/state/stream.go`, `pkg/tui/views.go`, `pkg/cli/update_data_loader.go`, `pkg/cliapp/field_parser.go`, `pkg/objectidcache/discover.go`).
- Size-based rolling file rotation (`pkg/mcp/rolling_trace_writer.go` duplicating `pkg/logging/rolling_writer.go`) and repeated sorting, lock cleanup, and Cypher query boilerplate across `pkg/storage/`.

Broad `dup_exemptions` entries masked clone regressions from `zqk-vet`, allowing behavioral drift (such as inconsistent nil handling, byte-vs-rune slicing, or diverging error formats) between copies.

---

## Decision

Consolidate duplicated utility helpers into single canonical owners, delete clone implementations, and shrink `config/gates.yaml` `hygiene.dup_exemptions` to structural/generated boundaries only.

### 1. Shared Collection, Parsing, and Formatting Primitives (`pkg/strutil/collections.go`)

Centralize domain-neutral parsing and formatting helpers in `pkg/strutil/collections.go` (covered by `pkg/strutil/collections_test.go`):

- `StringFromMap`, `BoolFromMap`, `StringSliceFromAny`, `StringSliceFromMap`, `ContainsFold`, and `IntFromAny` (alongside existing `SortedStringKeys`, `IsHexDigits`, and `ContainsTraversalSegment`) are adopted across `pkg/broker/constraints.go`, `pkg/broker/container/policy.go`, `pkg/broker/container/isolation.go`, and `pkg/broker/container/adapter.go`.
- `ParseJSONOrString` unifies `--field` value parsing across `pkg/cli/update_data_loader.go` and `pkg/cliapp/field_parser.go`.
- `GenerateSparkline` unifies 8-column Unicode sparkline rendering across `cmd/zqk/state/stream.go` and `pkg/tui/views.go`.

### 2. Rune-Safe Truncation and LLM CLI Helpers

- `cmd/zqk/llm/llm.go` introduces shared `renderLLMOutput` (adopted by `cmd/zqk/llm/llm.go` and `cmd/zqk/llm/huggingface.go`) and `lookupProviderPreset`, and replaces ad-hoc response truncation with `strutil.TruncateRunes`.
- `cmd/zqk/system/metrics.go` replaces custom substring helpers with standard-library `strings.Contains` and delegates truncation to `strutil.TruncateRunes`.
- `cmd/zqk/system/check_impl_helpers.go` delegates UTF-8 preview truncation to `strutil.TruncateRunesWithSuffix` and kind discovery to `objectidcache.DiscoverObjectKinds` / `DiscoverObjectKindsWithContext`.
- `pkg/cli/table_formatter.go` and `cmd/zqk/object/inspect.go` share `strutil.TruncateRunes` so multibyte UTF-8 strings are never split mid-rune.

### 3. CLI Completions, Rolling Writers, and Storage Deduplication

- **Kind & Field Completions (`pkg/cli/completions.go`):** Consolidated Cobra kind/field/filter/project completion helpers (`CompleteObjectKinds`, `CompleteFieldsForKind`, `CompleteFilterFieldForKind`, `CompleteProjectFieldsForKind`, `ResolveKindForCompletion`) are shared by `cmd/zqk/object/kind.go` and `pkg/zqkcli/kind.go`.
- **Rolling Trace Writer (`pkg/mcp/rolling_trace_writer.go`):** `RollingTraceWriter` delegates size-based log rotation and retention pruning directly to `pkg/logging.SizeBasedRollingWriter`, removing ~200 lines of duplicated file rotation logic while preserving `RollingTraceConfig` defaults and interface contracts.
- **Storage & CLI Internals:** Extracted shared helpers in `pkg/storage/crud/file_list_sorting.go` (`compareOrderedValues`, `GroupObjectsWithOptions`), `pkg/storage/file/file_lock_strategy.go` (`cleanupStaleLockFile`, `determineLockResourceType`, `acquireLockWithStrategy`), `pkg/storage/object_storage_graph_list.go` (`runReadQuery`, `initEntityCypherQuery`), `pkg/storage/object_storage_graph_aggregate.go`, `pkg/storage/object_storage_mesh.go`, `pkg/cli/command_spec_semantic.go`, `pkg/objectidcache/discover.go`, and `pkg/zqkdev/generate_lifecycle_id_list.go`.

### 4. `config/gates.yaml` `dup_exemptions` Burn-Down (29 -> 7, -76%)

Removed **22** obsolete production file exemptions from `config/gates.yaml`, leaving only **7** narrowly justified structural or generated exemptions:

| Retained Exemption | Rationale |
| --- | --- |
| `*_test.go` | Test fixtures and table-driven test cases intentionally repeat setup scaffolding for readability and isolation. |
| `vendor/*` | Third-party vendored source tree outside repository ownership. |
| `*/testdata/*` | Static test fixtures and golden snapshots. |
| `cmd/zqk/validate/*` | Parallel validation subcommand wrappers bound to distinct CLI command specs. |
| `cmd/zqk/system/verify_completion.go` | Shell-specific completion verification templates with intentional structural symmetry across shells. |
| `pkg/testing/*` | Test harness builders and shared verification fixture templates. |
| `pkg/specbuilder/*` | Spec-driven code generation templates and generated boilerplate helpers. |

New production packages MUST NOT be added to `dup_exemptions` without an explicit architectural exception.

---

## Verification

All gates pass cleanly after consolidation (`34 files changed, +986 / -1600`, net `-614` LOC):

- **`go test -race`:** Passed across all touched packages (`pkg/strutil`, `pkg/broker`, `pkg/broker/container`, `pkg/cli`, `pkg/cliapp`, `pkg/logging`, `pkg/mcp`, `pkg/objectidcache`, `pkg/storage`, `pkg/storage/crud`, `pkg/storage/file`, `pkg/tui`, `pkg/zqkcli`, `pkg/zqkdev`, `cmd/zqk/llm`, `cmd/zqk/object`, `cmd/zqk/state`, `cmd/zqk/system`).
- **`golangci-lint`:** 0 issues across the repository under `.golangci.yml`.
- **`zqk-vet -suite all`:** 0 errors and 0 warnings with the tightened 7-entry `dup_exemptions` list enforced.
- **Public release payload check (`scripts/open-core/check-public-release-payload.sh`):** `RESULT=PASS`.

---

## Consequences

- Duplicated parsing, truncation, completion, and rolling-writer bugs are fixed once in canonical helpers (`pkg/strutil`, `pkg/cli`, `pkg/logging`, `pkg/objectidcache`).
- Clone detection in `zqk-vet` now actively guards 22 previously exempt production paths against future copy-paste regressions.
- CEF finding `F-CQ-007` transitions from `Intentionally deferred` to `Applied` in [CEF follow-up inventory for v0.15](../quality/cef-follow-up-v0.15.md).

---

## Related Documents

- [CEF follow-up inventory for v0.15](../quality/cef-follow-up-v0.15.md)
- [ADR: CEF Hardening Program](./ADR_CEF_HARDENING_PROGRAM.md)
- [ADR: CEF v0.2.0 Diamond Scale Scorecard](./ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md)
- [Package Consolidation Governance](./PACKAGE_CONSOLIDATION_GOVERNANCE.md)
