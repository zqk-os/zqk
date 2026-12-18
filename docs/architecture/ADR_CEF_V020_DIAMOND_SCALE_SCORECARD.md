# ADR: CEF v0.2.0 Diamond Scale Scorecard Publication

- **Status:** Accepted
- **Date:** 2026-12-18
- **Policy:** Public documentation conciseness and kernel-ID sanitization
- **Framework:** Codebase Evaluation Framework (CEF) v0.2.0
- **Companion report:** [`docs/quality/CEF_V020_DIAMOND_SCALE_SCORECARD.md`](../quality/CEF_V020_DIAMOND_SCALE_SCORECARD.md)

## Context

CEF v0.1.0 published a truth-map baseline (`2026-12-16-HARDENING-AUDIT`) with Diamond Scale axes recorded at intake:

| Axis | Baseline |
| :--- | :---: |
| `SEC` | 1 |
| `MNT` | 2 |
| `TST` | 2 |
| `REL` | 2 |
| `OBS` | 2 |
| `RCV` | 2 |
| `ROB` | 2 |
| `RDB` | 3 |

After the hardening runway (security/telemetry/verification, concurrency supervision, recovery and boundary hygiene), operators need a **published, indexed** CEF v0.2.0 scorecard that:

1. Preserves the multidimensional radar (no single-number GPA).
2. Compares each axis against the v0.1.0 baseline with cited drivers.
3. Separates **durable public narrative** (this ADR + quality report) from **ephemeral eval run trees** (gitignored under `docs/quality/cef-runs/`).
4. Registers a Knowledge Kernel `doc_entry` so documentation discovery and drift verification stay fail-closed.

## Decision

### 1. Canonical publication surfaces

| Surface | Role |
| :--- | :--- |
| This ADR | Decision record: publication contract, baselines, fail-closed gates |
| [`CEF_V020_DIAMOND_SCALE_SCORECARD.md`](../quality/CEF_V020_DIAMOND_SCALE_SCORECARD.md) | Operator-facing scorecard report and baseline delta table |
| [`CEF_V0_2_0_POST_HARDENING_SCORECARD.json`](../quality/CEF_V0_2_0_POST_HARDENING_SCORECARD.json) | Machine-readable Diamond Scale companion (reproducible eval emission) |
| Framework specs | [`DIAMOND_SCALE.md`](../quality/codebase_evaluation/DIAMOND_SCALE.md), [`README.md`](../quality/codebase_evaluation/README.md), [`ADR_CEF_HARDENING_PROGRAM.md`](./ADR_CEF_HARDENING_PROGRAM.md) |

Ephemeral per-run narratives stay under `docs/quality/cef-runs/` (ignored) and are **not** the public scorecard of record.

### 2. Scorecard emission contract

1. Validate CEF eval templates (`zqk eval validate`) before scoring.
2. Run the post-hardening evaluation suite (`zqk eval`) against hardened packages.
3. Emit axis grades with confidence, top drivers, and baseline delta into the quality report and JSON companion.
4. Fail closed: unresolved P0 security or verification findings MUST abort scorecard certification (non-zero gate exit).
5. Register or refresh `doc_entry` objects via `zqk docman register --path …` and verify with `zqk docman verify`.

### 3. Documentation hygiene

- Keep the ADR and report within deep-guide character budgets.
- Do not embed project-specific kernel object IDs in public prose.
- Do not narrate sprint/cycle work logs; point to git history and release notes for chronology.

## Consequences

- Operators can discover the v0.2.0 scorecard from architecture INDEX/README and the quality tree without digging into ignored run folders.
- Evaluation seats can land machine-readable scores into the reserved JSON path without rewriting this ADR.
- Documentation portal gates remain fail-closed on kernel-ID leakage and character budgets.

## Related Documents

- [`ADR_CEF_HARDENING_PROGRAM.md`](./ADR_CEF_HARDENING_PROGRAM.md)
- [`DIAMOND_SCALE.md`](../quality/codebase_evaluation/DIAMOND_SCALE.md)
- [`CONTINUOUS_BENCHMARK_SCORECARD.md`](./CONTINUOUS_BENCHMARK_SCORECARD.md)
- [`VERIFIABLE_DECOMPOSITION_SPINE.md`](./VERIFIABLE_DECOMPOSITION_SPINE.md)
