# CEF v0.2.0 Post-Hardening Diamond Scale Remesure

| Field | Value |
| :--- | :--- |
| **CEF version** | `0.2.0` |
| **Run ID** | `2026-12-18-POST-HARDENING-V020` |
| **Baseline run** | `2026-12-16-HARDENING-AUDIT` (`cef_version` `0.1.0`) |
| **Baseline freeze** | `63787a6d0488f5225bad448231b73f0bbb806520` |
| **Remesure freeze** | `d22ec2d2ccb469121947dd303c1d87bfbca73719` |
| **Assessed at (UTC)** | `2026-12-18T04:43:16Z` |
| **BLI** | `BLI-1797566482697745000-62f66765` |
| **CRIT** | `CRIT-1797565605643200000-1e9d3369` |
| **Tracked scorecard** | [`CEF_V0_2_0_POST_HARDENING_SCORECARD.json`](./CEF_V0_2_0_POST_HARDENING_SCORECARD.json) |
| **Run package (gitignored)** | `docs/quality/cef-runs/2026-12-18-POST-HARDENING-V020/` |

## Axis delta vs 2026-12-16 baseline

| Axis | Baseline (v0.1.0) | Remesure (v0.2.0) | Δ | Primary evidence |
| :---: | :---: | :---: | :---: | :--- |
| `SEC` | 1 | 4 | +3 | Cycle 1 P0 trust boundaries (#3038) |
| `REL` | 2 | 4 | +2 | Cycle 2 concurrency/supervision (#3039–#3041) |
| `OBS` | 2 | 4 | +2 | Cycle 1 doctor/health-check + Cycle 3 TUI/TSDB (#3042/#3043) |
| `MNT` | 2 | 3 | +1 | Cycle 3 boundary hygiene (residuals remain) |
| `TST` | 2 | 3 | +1 | Cycle 1 CI/VDS unmask (race residuals remain) |
| `RCV` | 2 | 3 | +1 | Cycle 2–3 recovery fencing |
| `ROB` | 2 | 3 | +1 | Cycle 2 PGID/flock/CAS drain |
| `RDB` | 3 | 3 | 0 | No Cycle 1–3 RDB driver remediations |
| **envelope_min** | **1** | **3** | **+2** | Min across core eight |

Optional axes (`CMP`/`OPS`/`MOD`): baseline 2 → remesure 3.

## Reproducibility notes

1. **Parse/emit gate (deterministic):**
   ```bash
   go test ./pkg/cef -count=1 -timeout 60s -run 'DiamondScorecard'
   ```
2. **Reload published scorecard:**
   ```bash
   go test ./pkg/cef -count=1 -run 'TestDiamondScorecard_LoadPublishedV020Artifact' 
   # or programmatically:
   # LoadDiamondScorecardFile("docs/quality/CEF_V0_2_0_POST_HARDENING_SCORECARD.json")
   ```
3. **Baseline compare:** load
   `docs/quality/cef-runs/2026-12-16-HARDENING-AUDIT/scorecard.json` (CEF `0.1.0`)
   and compute per-axis deltas with `CompareDiamondScorecards`.
4. **Schema:** `docs/quality/codebase_evaluation/schemas/scorecard.schema.json` accepts
   `cef_version` enum `0.1.0` \| `0.2.0`.
5. **Matrix registry:** rows appended to
   `docs/quality/CEF_DIAMOND_SCORECARD_MATRIX.csv` with
   `package_complete=yes` and `scorecard_path` pointing at the tracked JSON.
6. **Eval surface:** CEF lens templates under `packs/code-eval/templates/` remain the
   swarm input; this remesure is an integrator truth-map over Cycle 1–3 landed PRs
   rather than a fresh multi-agent adversarial wave. Template validate health is
   owned by sibling BLI1 (`BLI-1797566437562882000-ebfbf7d5`).

## What this does *not* claim

- Envelope does **not** meet the historical launch floor of 4.5.
- Architecture discoverability (`RDB`) and several maintainability drivers remain open.
- Composite single-number GPA is forbidden by `DIAMOND_SCALE.md`.
