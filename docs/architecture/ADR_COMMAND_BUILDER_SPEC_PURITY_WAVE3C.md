# ADR: Command Builder Spec Purity — Wave 3C (`F-ARCH-004`)

- **Status:** Accepted
- **Date:** 2026-12-23
- **Scope:** `.zqk/cli/specs/`, `pkg/cli/bldr_cli_cmd_v1`, `pkg/cli`, `cmd/zqk/*`
- **CEF Finding:** `F-ARCH-004` (Make command specifications the single source of truth and partition generated builders)
- **Companion ADR:** [`ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md`](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md)
- **Companion Inventory:** [`docs/quality/cef-follow-up-v0.15.md`](../quality/cef-follow-up-v0.15.md)

---

## Context

Following Wave 1 (`ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md`), `pkg/cli/bldr_cli_cmd_v1` still contained 208 non-generated non-test Go files alongside 707 spec-generated builders:

- 32 `object_*` legacy builders (tracked separately in the object-command spec wave)
- 69 `system_*` legacy builders (tracked separately in the system-command spec wave)
- 2 `scheduler_*` legacy files (`scheduler_builders.go` and `scheduler_test_failures_aliases.go`, tracked separately in the scheduler wave)
- 1 thin `rules_generate_wire.go` delegation adapter (11 lines)
- **104 remaining miscellaneous legacy `*_command_builder.go` files** across `healthchk_*`, `utility_*`, `new_*`, `pre_commit_*`, `reports_*`, `tray_*`, `app_*`, `validate_*`, `workflow_*`, `feed` root aliases, `mcp_*`, and zero-caller retired stubs.

Auditing all 104 miscellaneous legacy files revealed three distinct buckets:

| Category | Count | Disposition |
| --- | ---: | --- |
| Active commands lacking canonical `.zqk/cli/specs/` YAML DNA (plus `steer_command.yaml` collision) | 27 | Backfill/sync YAML specs and regenerate in-place via `system generate-command-builders` (`healthchk*`: 6, `utility*`: 7, `new_*`: 3, `graph_query`: 1, `pre_commit*`: 9, `steer`: 1) |
| Active commands duplicating an already-generated canonical builder | 34 | Migrate callers in `cmd/zqk/*` to canonical generated builders (`feed_*`, `auth*`, `object_draft`, `graph_join`, `mcp_supervise`, `mcp_ide_adapter`, `system_*`, `system_reports*`, `service_tray*`, `system_validate*`, `workflow_vds`, and newly generated `validate_tree`) and delete superseded legacy files |
| Dead zero-production-caller legacy builders | 43 | Delete dead builder files and remove stale entries from builder smoke tests |
| **Total Retired Miscellaneous Legacy Files** | **104** | **`104 -> 0` non-generated misc builders (`208 -> 104` total non-generated files)** |

---

## Decision

### 1. Backfill Missing Declarative Command Specs & Regenerate Builders

1. **Backfill 27 New YAML Specs under `.zqk/cli/specs/`:**
   - **Admin-group registries:** `healthchk_command.yaml` plus `healthchk/{list,run,update,bulk}_command.yaml` and `healthchk/bulk/disable_command.yaml` (6 specs); `utility_command.yaml` plus `utility/{fix_hashes,fix_registration,migrate,scenario_builder,validate_yaml,version}_command.yaml` (7 specs).
   - **Draft & graph surfaces:** `new/{root,bundle,object_spec_kind}_command.yaml` (3 specs) and `graph/query_command.yaml` (1 spec).
   - **Top-level pre-commit & validate tree surfaces:** `pre_commit_command.yaml` plus `pre_commit/{aggregate,clear,integrity_report,lint_report,policy_report,status,write_result,write_result_from_last}_command.yaml` (9 specs) and `validate/tree_command.yaml` (1 spec, generating `validate_tree_command_builder.go` without touching `system_*` files).
2. **Sync Existing Specs & Eliminate Legacy Name Collisions:**
   - Synchronize `.zqk/cli/specs/mcp/ide_adapter_command.yaml` with the `--tcp` flag, `no_args`, `common_flags: true`, and `requires_session: false` contract from `mcp_svc_ide_adapter_command_builder.go`, regenerate `mcp_ide_adapter_command_builder.go`, and retire `mcp_svc_ide_adapter_command_builder.go`.
   - Remove the temporary `builder_name: kernel_steer` workaround from `.zqk/cli/specs/steer_command.yaml` once `cmd/zqk/feed/steer.go` migrates to `NewFeedSteerCommandBuilder()`, allowing `steer_command.yaml` to generate `steer_command_builder.go` directly and retiring `kernel_steer_command_builder.go`.
3. **Admin-Only Spec Coverage Parity (`pkg/cli/command_spec_coverage.go`):**
   - Add `AdminCommandGroup(id)` covering `healthchk` and `utility` so non-admin `zqk` and `zqk-vet` binaries do not falsely report admin-only specs as orphaned while `TestCommandSpecParity` continues to verify them against loaded admin commands.

```mermaid
flowchart LR
    Specs[".zqk/cli/specs/{healthchk,utility,new,graph,pre_commit,validate,mcp,steer}"] --> Codegen["zqk system generate-command-builders"]
    Codegen --> GenBldr["pkg/cli/bldr_cli_cmd_v1/*_command_builder.go (734 generated)"]
    GenBldr --> CmdCallers["cmd/zqk/{app,feed,graph,healthchk,mcp,new,object,precommit,reports,steer,system,tray,utility,validate,workflow}"]
    Purity["builder_purity_test.go (cap <= 104, 0 misc)"] -->|"AST + header guard"| GenBldr
```

### 2. Migrate Active Callers & Prune Dead Legacy Builders

- Re-wire 34 active `cmd/zqk/*` call sites (and their builder tests) from superseded unprefixed/legacy builders (`NewAckCommandBuilder`, `NewAppAuthCommandBuilder`, `NewTrayCommandBuilder`, `NewReportsCommandBuilder`, `NewKernelIntegrityCommandBuilder`, `NewWorkflowTreeCommandBuilder`, etc.) to their canonical spec-generated counterparts while preserving exact Cobra `Use`, `Short`, `Long`, flag sets, and golden help output.
- Delete all 78 retired legacy builder files (34 migrated + 43 zero-production-caller + `kernel_steer_command_builder.go`), keeping strict disjoint isolation from `object_*`, `system_*`, `scheduler_builders.go`, `scheduler_test_failures_aliases.go`, and `rules_generate_wire.go`.

### 3. Ratchet `builder_purity_test.go` Static Floor & Zero-Misc Guard

- Ratchet `builderPurityMaxNonGeneratedFiles` from `208` to `104` (exact branch static floor: 32 `object_*` + 69 `system_*` + 2 `scheduler_*` + 1 `rules_generate_wire.go`).
- Add `isReservedNonGeneratedBuilderFile` and `UnexpectedMiscNonGenerated` tracking in `auditBuilderPackagePurity`, enforced by `TestBuilderPurity_StaticFloor/zero_misc_legacy_builders_remain` and verified fail-closed by `TestBuilderPurity_NegativeAdversarialBoundary/detects_rogue_hand-written_misc_command_builder_outside_reserved_prefixes`.

---

## Verification Evidence (Three-Fold Proof)

| Proof Layer | Test / Check | Verified Invariant |
| --- | --- | --- |
| **Static Floor** | `builder_purity_test.go:TestBuilderPurity_StaticFloor` + shell census | `0` non-generated misc builders remain outside `object_*`, `system_*`, `scheduler_*`, and `rules_generate_wire.go`; generated builders increased `707 -> 734`; total non-generated files ratcheted `208 -> 104`. |
| **Operational Dynamic** | `go test -race ./pkg/cli/bldr_cli_cmd_v1/... ./pkg/cli/...`, `go test -short ./cmd/zqk ./cmd/zqk/app/...` (`TestHelpMenuParity`, `TestCommandSpecParity`), and `zqk-vet -suite hygiene,docs` | Full CLI help-menu golden parity, zero-drift command-spec coverage, zero `zqk-vet` hygiene/docs findings, and clean `-race` execution across all migrated command packages. |
| **Negative Boundary** | `TestBuilderPurity_NegativeAdversarialBoundary` | Proves introducing a rogue hand-written `pre_commit_rogue_command_builder.go` outside reserved prefixes is caught fail-closed by `UnexpectedMiscNonGenerated`, alongside file-cap overflow, `*_logic.go`, and I/O checks. |

---

## Consequences

- **Zero Miscellaneous Legacy Builders:** Every non-object, non-system, non-scheduler command builder in `pkg/cli/bldr_cli_cmd_v1` is now deterministically generated from `.zqk/cli/specs/`.
- **Clean Merge Integration:** Strictly disjoint file boundaries guarantee zero conflicts with parallel `object_*`, `system_*`, and `scheduler_*` spec-purity waves, after which the cumulative `builderPurityMaxNonGeneratedFiles` ceiling ratchets to `1` (the 11-line `rules_generate_wire.go` delegate).
- **Automated Regression Protection:** Any newly added hand-written miscellaneous builder fails `TestBuilderPurity_StaticFloor` immediately.

---

## Related Documents

- [`ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md`](./ADR_COMMAND_BUILDER_SPEC_PURITY_WAVE1.md)
- [`CLI_COMMAND_TAXONOMY_STANDARDS.md`](./CLI_COMMAND_TAXONOMY_STANDARDS.md)
- [`CEF Follow-up Inventory for v0.15`](../quality/cef-follow-up-v0.15.md)
