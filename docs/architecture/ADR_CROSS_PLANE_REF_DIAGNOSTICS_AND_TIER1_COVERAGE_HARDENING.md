# ADR: Complete First-Promotion & Cross-Plane Refusal Diagnostics (`#3379`) and Tier-0/Tier-1 Governance/CLI Coverage Hardening

- **Status:** Accepted
- **Date:** 2026-12-25
- **Scope:** `cmd/zqk/new/new_helpers.go`, `cmd/zqk/new/first_promotion_readiness_hint_test.go`, `cmd/zqk/object/ref.go`, `cmd/zqk/object/ref_cross_plane_hint.go`, `cmd/zqk/object/ref_cross_plane_hint_test.go`, `pkg/zqkenv/coverage_elevation_boundary_test.go`, `pkg/validation/qa/coverage_elevation_boundary_test.go`, `pkg/vet/coverage_elevation_boundary_test.go`, `pkg/cli/coverage_elevation_boundary_test.go`, `pkg/cliapp/coverage_elevation_boundary_test.go`, `pkg/resourcehygiene/coverage_elevation_boundary_test.go`
- **Related ADRs:** [ADR_TRUTH_SENTINEL_STRUCTURED_VERDICTS_AND_FULLPATH_PROMOTE_DIAGNOSTICS.md](./ADR_TRUTH_SENTINEL_STRUCTURED_VERDICTS_AND_FULLPATH_PROMOTE_DIAGNOSTICS.md), [ADR_REPO_WIDE_ZERO_QA_AST_DEBT_AND_TIMEOUT_MUTEX_BUDGET_GOVERNANCE.md](./ADR_REPO_WIDE_ZERO_QA_AST_DEBT_AND_TIMEOUT_MUTEX_BUDGET_GOVERNANCE.md)

---

## Context

Two high-leverage Day-1 operator usability and kernel reliability gaps were closed during the final `v0.15.5` hardening sweep:

1. **Incomplete First-Promotion Hints and Opaque Cross-Plane Refusals (GitHub `#3379`):**
   - Initial `zqk new` readiness hints covered `goal`, `requirement`, `backlog_item`, `milestone`, `priority_plan`, and `criteria`, but omitted `question` (which blocks first promotion on `question_text` and `description`), `technical_debt` (`description`, `debt_type`, `impact_assessment`, `target_resolution_date`), and `decision`/`epic`/`roadmap`/`test_case` (`description`).
   - When an operator linked a CAS object to a draft-plane object (`zqk object ref add <BLI> <Q>` or inverted `draft -> CAS`), `cmd/zqk/object/ref.go` returned only `"cross-plane references prohibited"` without naming the missing required fields preventing the draft object from promoting to CAS.
2. **Tier-0/Tier-1 Governance, CLI, and Hygiene Statement Coverage Headroom:**
   - Six foundational packages (`pkg/zqkenv`, `pkg/validation/qa`, `pkg/vet`, `pkg/cli`, `pkg/cliapp`, `pkg/resourcehygiene`) sat between `85.2%` and `90.5%` statement coverage, leaving security-critical env scrubbing, auditor key migration, HITL disparity resolution, CLI timeout/spec-coverage helpers, format handlers, and stream-compaction fallback paths under-exercised under `-race`.

---

## Decision

Codify two permanent ergonomics and quality-engineering contracts:

1. **Full-Kind First-Promotion Readiness & Read-Only Cross-Plane Refusal Hints (`cmd/zqk/new`, `cmd/zqk/object`):**
   - `firstPromotionMissingGuidance` in `cmd/zqk/new/new_helpers.go` covers all 12 everyday `zqk new` object kinds (`goal`, `requirement`, `backlog_item`, `milestone`, `priority_plan`, `criteria`, `question`, `technical_debt`, `decision`, `epic`, `roadmap`, `test_case`), emitting copy-pasteable `zqk object update <id> --field ...` and `zqk object promote <id>` remediation commands to stderr while remaining silent in `--cas`, `--quiet`, and structured (`-f json|yaml|jsonl`) modes.
   - `formatCrossPlaneRefError` in `cmd/zqk/object/ref_cross_plane_hint.go` is wired into both direct (`applyDirectRefTarget`) and inverted (`tryAddInvertedRef`) cross-plane refusal sites in `cmd/zqk/object/ref.go`:
     - Preserves the exact legacy prefix (`association denied: CAS object <id> (<kind>) cannot reference draft-plane object <id> (<kind>); cross-plane references prohibited`).
     - Inspects the in-memory draft snapshot against `loadSpecForKind(draftKind).ResolvedFields` via `validation.ExtractValidationRules` and `validation.ValidateRequiredField` (zero storage writes) to list missing required fields (e.g., `question_text`) alongside exact `zqk object update ... && zqk object promote ...` commands, or a direct `zqk object promote <id>` hint when zero fields are missing.
2. **Tier-0/Tier-1 Statement Coverage Floor (`>= 92.0%`) with Strict Test Hygiene:**
   - Elevate all six foundational governance, CLI, and workspace-hygiene packages past `92.0%` under `go test -race -cover -count=1`:
     - `pkg/zqkenv`: `90.2% -> 98.2%`
     - `pkg/validation/qa`: `90.0% -> 93.4%`
     - `pkg/vet`: `90.5% -> 93.2%`
     - `pkg/cli`: `85.9% -> 92.3%`
     - `pkg/cliapp`: `87.8% -> 92.4%`
     - `pkg/resourcehygiene`: `85.2% -> 92.4%`
   - All new boundary tests MUST enforce zero `time.Sleep`, zero `t.Skip`, zero `qa_ast` findings, and `pkg/utils/fileutil` filesystem abstraction compliance (`0` direct `os.WriteFile`/`os.ReadFile`/`os.MkdirAll`/`os.Stat` calls).

```mermaid
flowchart LR
    RefAdd["zqk object ref add <CAS> <Draft>"] --> CrossCheck{"Cross-plane?"}
    CrossCheck -- "No" --> ApplyRef["Persist edge"]
    CrossCheck -- "Yes (direct or inverted)" --> Inspect["formatCrossPlaneRefError (read-only spec check)"]
    Inspect --> Missing{"Missing required fields?"}
    Missing -- "Yes" --> HintUpdate["Append missing fields + zqk object update && zqk object promote"]
    Missing -- "No / nil / unknown" --> HintPromote["Append direct zqk object promote <draftID>"]
```

---

## Invariants & Fail-Closed Boundaries

1. **Zero Mutation on Cross-Plane Refusal:** `formatCrossPlaneRefError` MUST operate strictly on the already-loaded draft object map and MUST NEVER write to CAS or draft-plane storage.
2. **Graceful Nil/Unknown Degradation:** Nil draft maps, unknown kinds, or uninitialized spec loaders MUST NEVER panic and MUST degrade cleanly to the base cross-plane refusal plus `zqk object promote <draftID>`.
3. **Structured Output Purity on `zqk new`:** First-promotion readiness hints MUST remain suppressed when `--cas`, `--quiet`, or structured output formats (`json`, `yaml`, `jsonl`) are active.
4. **Zero Hygiene Regression in Coverage Tests:** Coverage elevation suites MUST pass `zqk-vet -suite qa_ast,config_sync,docs,hygiene,tree_police` (`0 errors, 0 warnings`) and `go test -race -count=1`.

---

## Consequences

- **Positive:** Resolves 100% of GitHub `#3379` (including the `question` and cross-plane `object ref add` follow-up) and closes all open user-reported `v0.15.4` issues ahead of `v0.15.5`.
- **Positive:** Six critical Tier-0/Tier-1 kernel packages now carry `92.3%–98.2%` `-race` statement coverage, preventing regressions across env guards, QA verification, `zqk-vet`, CLI parsing, and disk-budget hygiene.
- **Trade-off:** Adding new required fields to object specs automatically surfaces in cross-plane refusal diagnostics via `loadSpecForKind`, while `firstPromotionMissingGuidance` in `cmd/zqk/new` maintains explicit kind-specific placeholder templates for human ergonomics.

---

## Verification

- `go test -race -count=1 ./cmd/zqk/new -run 'TestFirstPromotionReadinessHint_'` & `./cmd/zqk/object -run 'TestRefCrossPlaneHint_|TestWave4|TestCrossPlaneGuard_'`: **PASS**.
- `go test -race -cover -count=1 ./pkg/zqkenv ./pkg/validation/qa ./pkg/vet ./pkg/cli ./pkg/cliapp ./pkg/resourcehygiene`: **PASS** (`98.2%`, `93.4%`, `93.2%`, `92.3%`, `92.4%`, `92.4%`).
- `zqk-vet -suite qa_ast,config_sync,docs,hygiene,tree_police`: **PASS (`0 errors, 0 warnings`)**.
