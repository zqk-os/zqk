# QA Pack and Quality Assurance Rules Operational Architecture Guide

## Overview

The `pkg/qapack` package provides composition metadata, object kind bindings, specification directory bindings, and lifecycle definitions for the quality assurance (QA) domain pack within the ZQK Knowledge Kernel. It formalizes code quality metrics, validation rules, process hygiene invariants, test audit aggregation, verification matrices, and scenario specifications as first-class, content-addressed kernel entities.

## Architectural Placement & Pack Model

In the ZQK open-core architecture, domain capabilities are decomposed into modular packs (`packs/<pack-name>`). The Go package `pkg/qapack` acts as the compile-time composition root for the QA pack:

```
┌─────────────────────────────────────────────────────────────┐
│                    ZQK Composition Root                     │
└──────────────────────────────┬──────────────────────────────┘
                               │
            ┌──────────────────┴──────────────────┐
            ▼                                     ▼
┌─────────────────────────────┐     ┌─────────────────────────────┐
│         pkg/qapack          │     │        packs/qa/...         │
│  - Name: "qa"               │     │  - bldr_v2                  │
│  - SpecDir: specs           │     │  - bldr_lifecycle_v1        │
│  - LifecycleDir: lifecycles │     │  - bldr_instance_v1         │
│  - Kinds: 10 QA entities    │     │                             │
└─────────────────────────────┘     └─────────────────────────────┘
```

## Core Architectural Invariants

1. **Pack Identification Contract:**
   - `Name`: Declares the canonical pack identifier (`"qa"`).
   - `SpecDir`: Establishes the relative path to versioned object schemas (`"packs/qa/specs"`).
   - `LifecycleDir`: Defines the relative path to state machine definitions (`"packs/qa/lifecycles"`).

2. **Omission Build Tag Support:**
   - `OmitBuildTag`: Exposes `"zqk_omit_qapack"`, enabling builds to selectively drop the QA pack from lightweight or production-stripped kernel binaries without source-level patching.

3. **Governed Kind Bindings:**
   The `Kinds()` function enumerates the canonical set of object kinds governed by this pack:
   - `code_quality_metric`: Measurable source code quality dimensions, complexity metrics, and lint results.
   - `code_reference`: Concrete AST anchor points, file references, line ranges, and symbol pointers.
   - `maturation_report`: Rollup reports tracking object and test maturation progress across cycles.
   - `process_hygiene_rule`: Invariant rules governing development process hygiene, git discipline, and branch isolation.
   - `qa_success`: Verified quality attestations certifying readiness for release or promotion.
   - `scenario`: Multi-step functional verification scenarios and behavior-driven test cases.
   - `test_audit_aggregation_metric`: Aggregated metrics summarizing test execution logs, durations, and pass/fail distributions.
   - `test_command_rule`: Execution rules defining how automated tests are invoked, isolated, and bounded.
   - `validation_rule`: Semantic schema validation predicates ensuring object graph consistency.
   - `verification_matrix`: Full traceability matrix linking requirements, criteria, test cases, and verification proofs.

4. **Zero-Side-Effect Initialization:**
   Blank imports (`_`) wire up code-generated builders, instance schemas, and lifecycle handlers at package initialization time, ensuring that importing `pkg/qapack` fully populates the kernel reflection registry without manual runtime wiring.

## Verification & Testing Standards

- **Coverage Floor:** Statement coverage must be strictly maintained at 100.0%.
- **Constant Immutability:** Constant paths and naming conventions must be asserted against the physical repository topology.
- **Kind Exhaustiveness:** All registered kind strings must validate against the global kind taxonomy registry.

## Change-Scoped AST Auditing & Truth Sentinel Verdicts

1. **Diff-Scoped Baseline Subtraction (`pkg/validation/qa`):**
   When auditing deliverable-bearing objects (such as backlog items) that declare `commit_hashes`, `ASTAuditor` baselines violations introduced before those commits and scopes failure blocking to newly introduced or unsubtracted AST disparities, failing closed to a whole-file audit when git baseline diffs are unavailable.
2. **Per-ID Verdict Reporting & `QASuccess` Issuance (`zqk system truth-sentinel --once`):**
   Ensure deliverable-bearing items declare existing files in `artifacts` (`zqk object update <id> --field 'artifacts=["path/to/deliverable"]'`). Running `zqk system truth-sentinel --once --ids <id>` emits a structured verdict per audited ID: either `QASuccess issued` when structural and verification preconditions pass, or `QASuccess withheld: <reason>` surfacing the exact AST disparity, missing `artifacts`, or missing test proof. The scheduler daemon (`zqk scheduler start` / `zqk daemon recycle`) also runs the Truth Sentinel (`qa.AuditorService`) in-process unless `--minimal` is passed.
3. **Commit Evidence Hygiene:**
   Delivered backlog items must cite non-merge commits reachable from the target integration branch that modify artifacts outside the process store so automated QA attestation and closure remain deterministic.
   `pkg/gitevidence` also accepts a merged pull request when the cited merge or squash is on the default branch's first-parent history, its merged side changes a file outside `.zqk/process/`, and local git data ties it to the item:
   - `merge_names_item`: the merge message names the item or its `priority_plan_ref`.
   - `merge_head_branch`: the merged head was the item or plan `branch_name`, read from the merge subject, a `Head-Branch:` trailer, or a surviving local or `origin/` ref.
   - `merge_closes_recorded_issue`: the merge message closes (`Fixes #N`) an issue recorded in the item's text.
   - `squash_head_branch`: a `(#N)` squash carries a matching `Head-Branch:` trailer, or a surviving `branch_name` tip has the squash's tree.
   - `merge_pr_recorded_on_item` / `squash_pr_recorded_on_item`: the item records the pull request as `PR #N`, `pull request #N`, or a `/pull/N` URL.
   Validation never calls GitHub. Rejections are typed (`gitevidence.RejectionError.Reason`), and the matched rule is printed by `zqk object requirements --to complete` and `zqk object promote`.
   When the item sets `branch_name`, any other commit on any ref whose message names the item must be an ancestor of `branch_name` (or `main`/`HEAD` when it does not resolve), or be covered by a squash or merge for the item on the default branch's first-parent history (a commit naming the item, or a cited merge or squash accepted above). A pre-squash pull request commit counts as covered while its branch or a stale `origin/` ref survives when its subject equals the squash subject without ` (#N)`, it is listed as a `* <subject>` line in a multi-commit squash body, or its `git patch-id --stable` equals the squash's; commits on a merge's second-parent side are covered by that merge. Anything else is rejected as `duplicate_implementation`, naming the commit and the refs that contain it. The scan is bounded to 200 commits naming the item and 50 mainline candidates.

## Backlog Completion Evidence Forms

A project chooses which objective evidence completes a backlog item with `validation.backlog_completion_evidence` in its committed `config/zqk.yaml`. The gate stays mandatory under every form; a form only selects which evidence satisfies it:

```yaml
validation:
  backlog_completion_evidence: pull_request
```

| Form | Accepts |
|------|---------|
| `commit_or_pull_request` (default) | Every commit evidence rule above: a commit or merge naming the item or plan, or a mainline pull request merge or squash tied to the item. |
| `commit_message` | Only `commit_names_item` and `merge_names_item`: the commit or merge message names the item or its `priority_plan_ref`. |
| `pull_request` | Only the pull request ties that need no id in a message: `merge_head_branch`, `merge_closes_recorded_issue`, `merge_pr_recorded_on_item`, `squash_head_branch`, `squash_pr_recorded_on_item`. A plain commit is rejected as `not_pull_request`. |
| `criteria_and_qa` | For projects without a git repository: at least one `criteria_ref` is validated or complete, no other non-rejected `criteria_ref` is unverified (archived is not verification), and a signed QA success exists (`zqk system truth-sentinel --once --ids <id>`). `commit_hashes` are not consulted. Reported as `criteria_and_qa_verified`. |

- Every git form keeps the merge theater and process-only guards: cited merges must be on the default branch's first-parent history, and the change must touch a file outside `.zqk/process/`.
- A missing key or file selects the default. An unknown form (`unknown_evidence_form`) or an unreadable or malformed setting (`evidence_form_config_invalid`) fails closed.
- The setting is read only from the committed project file; it has no environment override, and `config/zqk-local.yaml` does not change it.
- `zqk object requirements <id> --to complete` prints `Completion evidence form: <form>` and the accepting rule, `zqk object promote` prints the same lines when a backlog item completes, and an unmet precondition names the form and what it accepts.
