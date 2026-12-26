# ADR: Structured `truth-sentinel --once` Verdicts and Full-Path `zqk object promote --to` Refusal Diagnostics

- **Status:** Accepted
- **Date:** 2026-12-25
- **Scope:** `cmd/zqk/system/truth_sentinel.go`, `cmd/zqk/system/truth_sentinel_constants.go`, `cmd/zqk/system/truth_sentinel_verdict_test.go`, `cmd/zqk/object/promote.go`, `cmd/zqk/object/promote_dryrun.go`, `cmd/zqk/object/promote_fullpath_diag.go`, `cmd/zqk/object/promote_fullpath_diag_test.go`
- **Related ADRs:** [ADR_ACTIONABLE_TRUTH_SENTINEL_DIAGNOSTICS_AND_DIRECTORY_QA_AST.md](./ADR_ACTIONABLE_TRUTH_SENTINEL_DIAGNOSTICS_AND_DIRECTORY_QA_AST.md), [ADR_OBJECT_PARK_DRYRUN_REASON_AND_BOOTSTRAP_SPEC_PARITY.md](./ADR_OBJECT_PARK_DRYRUN_REASON_AND_BOOTSTRAP_SPEC_PARITY.md)

---

## Context

Two high-frequency operator and autonomous-agent CLI friction points remained in `v0.15.5` pre-release verification:

1. **Unstructured Plain-Text Output on `zqk system truth-sentinel --once`:**
   - Although `zqk` accepts global `--format` / `-f` flags (`json`, `yaml`, `jsonl`), `zqk system truth-sentinel --once` unconditionally wrote plain text lines (`truth-sentinel: <id>: QASuccess issued|withheld (...)`) directly to stdout.
   - Autonomous TPM loops and CI scripts could not parse audit verdicts deterministically without brittle regex scraping.
2. **Single-Hop Blindness on `zqk object promote <id> --to <target>` Refusals (GitHub `#3379`):**
   - When an operator attempted a multi-hop promotion such as `zqk object promote BLI-1 --to in_progress` or `zqk object promote REQ-1 --to approved`, `promote` previously stopped at the first blocked hop and reported only that hop's unmet conditions.
   - Fixing the first hop and retrying revealed another missing field or gate on a later hop, creating a frustrating fix-and-retry discovery loop.

---

## Decision

Codify two permanent CLI diagnostics and machine-readability contracts:

1. **Structured Verdict Parity for `zqk system truth-sentinel --once` (`cmd/zqk/system/truth_sentinel.go`):**
   - Inspect the resolved global `--format` / `-f` flag (`json`, `yaml`, `jsonl`).
   - When a structured format is requested, emit a typed verdict payload:
     ```json
     {
       "audited": 2,
       "issued": 1,
       "withheld": 1,
       "verdicts": [
         {"id": "BLI-1", "status": "issued"},
         {"id": "BLI-2", "status": "withheld", "reason": "AST disparity: ..."}
       ]
     }
     ```
   - Preserve exact legacy plain-text output when `--format` is unset or `table`, maintaining 100% backwards compatibility with existing scripts and terminal operators.
2. **Bounded Non-Mutating Full-Path Lookahead on `zqk object promote --to <target>` (`cmd/zqk/object/promote_fullpath_diag.go`):**
   - When a targeted promotion (`--to <target>`) is blocked before reaching `<target>` and `<target>` was not already rejected in one-hop probing:
     - Compute the shortest forward promote-eligible lifecycle path `[from, hop1, ..., to]` via bounded BFS (`visited` set + `promoteDryRunMaxHops = 8`, deterministic percent/name ordering, permitting terminal-to-`archived` only when `to == archived`).
     - Walk remaining hops `hop1 -> ... -> to` on cloned candidate objects (clearing transition-cleared fields and stamping provisional timestamps), running non-mutating `GoValidator.Validate`, blocking-config checks, and `AuditorGate.VerifyComplete` on work-done hops when schema validation passes.
     - Deduplicate unmet reasons against both one-hop rejections and earlier lookahead hops.
   - Surface remaining-path blockers in both live refusals (`Additional unmet conditions along path to '<target>' (<path>):`) and `--dry-run` (`[<status>] <reason>` in `step.Blockers`).
   - Align `newPromoteValidationOptions` with `buildDryRunValidationOptions` (`ProjectRoot` and `IsDraftPlaneOnly`) so cross-plane membrane blocks are caught during non-mutating probing before any storage write is attempted.
   - Keep bare `zqk object promote <id>` and single-hop `--to` refusal messages byte-identical.

```mermaid
flowchart TD
    Promote["zqk object promote <id> --to <target>"] --> OneHop["Probe 1-hop forward candidates (non-mutating)"]
    OneHop -- "Reached <target>" --> Apply["Apply transition / report ready"]
    OneHop -- "Blocked before <target>" --> CheckTarget{"Target already rejected at hop 1?"}
    CheckTarget -- "Yes / bare promote" --> LegacyFmt["Format 1-hop refusal (byte-identical)"]
    CheckTarget -- "No" --> BFS["shortestForwardPromotePath (bounded BFS, max 8 hops)"]
    BFS --> Probe["Clone candidate per remaining hop -> Validate + AuditorGate"]
    Probe --> Dedup["Deduplicate reasons across hops"]
    Dedup --> FullFmt["Append Additional unmet conditions along path (0 storage writes)"]
```

---

## Invariants & Fail-Closed Boundaries

1. **Zero Storage Mutation During Lookahead:** `probeRemainingPathBlockers` and `probeRemainingPathBlockersDryRun` MUST operate exclusively on cloned object snapshots and MUST NEVER mutate CAS state or emit storage writes.
2. **Bounded Cyclic Graph Termination:** `shortestForwardPromotePath` MUST maintain a visited set and hard hop bound (`promoteDryRunMaxHops = 8`) so cyclic or unreachable lifecycle graphs terminate deterministically and return `nil`.
3. **Structured Output Purity:** In `json`, `yaml`, and `jsonl` modes, `zqk system truth-sentinel --once` MUST emit strictly valid structured output on stdout without interleaved plain-text banner lines, while preserving legacy plain text when unset.
4. **Backwards-Compatible Single-Hop Formatting:** Bare `zqk object promote` and single-hop `--to` refusals MUST NOT emit the multi-hop appendix.

---

## Consequences

- **Positive:** Autonomous agents and CI checks can parse `zqk system truth-sentinel --once -f json` directly without fragile regexes, receiving exact `audited`/`issued`/`withheld` counts and per-BLI AST disparity reasons.
- **Positive:** Operators running `zqk object promote <id> --to <target>` (live or `--dry-run`) see every unmet condition across the full path to `<target>` in one invocation, eliminating multi-round fix-and-retry loops.
- **Trade-off:** Blocked multi-hop `--to` refusals execute bounded in-memory validation for each remaining hop (capped at 8 hops) on the error path only; successful promotions incur zero additional overhead.

---

## Verification

- `go test -race -count=1 ./cmd/zqk/system -run 'TestTruthSentinel'`: **PASS** (JSON, YAML, JSONL, legacy plain-text parity, and invalid-format negative boundaries).
- `go test -race -count=1 ./cmd/zqk/object -run 'TestPromote|TestStuckPromote|TestFormatStuckPromote'`: **PASS** (bounded BFS static floor, live multi-hop refusal & `--dry-run --format json` operational proof with zero storage mutation, and cyclic/dedup/single-hop/bare negative boundaries).
- `zqk-vet -suite qa_ast,docs,hygiene,tree_police`: **PASS (`0 errors, 0 warnings`)**.
