# CEF v0.2.0 Diamond Scale Scorecard

> **Purpose:** Published Diamond Scale scorecard for the post-hardening CEF v0.2.0 evaluation, including baseline delta against the v0.1.0 truth map.

| Metadata | Value |
| :--- | :--- |
| **Framework Version** | CEF v0.2.0 |
| **Baseline Audit** | `2026-12-16-HARDENING-AUDIT` (CEF v0.1.0) |
| **Baseline Freeze** | `63787a6d0488f5225bad448231b73f0bbb806520` |
| **Remeasure Freeze** | `d22ec2d2ccb469121947dd303c1d87bfbca73719` |
| **Assessed At (UTC)** | `2026-12-18T04:43:16Z` |
| **Grading Model** | [`DIAMOND_SCALE.md`](./codebase_evaluation/DIAMOND_SCALE.md) |
| **Decision Record** | [`ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md`](../architecture/ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md) |
| **Machine-Readable Companion** | [`CEF_V0_2_0_POST_HARDENING_SCORECARD.json`](./CEF_V0_2_0_POST_HARDENING_SCORECARD.json) |

---

## 1. Axis Delta vs Baseline

Composite GPA summaries are disallowed; treat the table as an eight-axis radar only. Envelope minimum rose from **1** to **3**.

| Axis | Dimension | Baseline | v0.2.0 | Δ | Confidence | Top Drivers |
| :---: | :--- | :---: | :---: | :---: | :---: | :--- |
| `SEC` | Security | 1 | 4 | +3 | 0.9 | `F-SEC-001`, `F-SEC-003`, `F-SEC-004`, `F-SEC-005`, `F-SEC-007` |
| `REL` | Reliability | 2 | 4 | +2 | 0.9 | `F-CONC-001`, `F-CONC-002`, `F-CONC-004`, `F-CONC-010`, `F-CONC-012` |
| `OBS` | Observability | 2 | 4 | +2 | 0.9 | `F-OBS-001`, `F-OBS-002`, `F-OBS-003`, `F-OBS-009`, `F-OBS-010` |
| `MNT` | Maintainability | 2 | 3 | +1 | 0.85 | `F-ARCH-001`, `F-ARCH-002`, `F-ARCH-003`, `F-ARCH-004`, `F-ARCH-005` |
| `TST` | Testability | 2 | 3 | +1 | 0.9 | `F-TST-001`, `F-TST-002`, `F-TST-004`, `F-TST-006`, `F-CONC-009` |
| `RCV` | Recoverability | 2 | 3 | +1 | 0.85 | `F-REL-006`, `F-REL-005`, `F-CONC-004`, `F-CONC-003`, `F-REL-008` |
| `ROB` | Robustness | 2 | 3 | +1 | 0.85 | `F-CONC-011`, `F-CONC-012`, `F-CONC-001`, `F-CONC-005`, `F-REL-010` |
| `RDB` | Readability | 3 | 3 | 0 | 0.85 | `F-ARCH-005`, `F-ARCH-006`, `F-UX-005`, `F-UX-007`, `F-DOC-006` |

### Optional axes

| Axis | Baseline | v0.2.0 | Δ |
| :---: | :---: | :---: | :---: |
| `CMP` | 2 | 3 | +1 |
| `OPS` | 2 | 3 | +1 |
| `MOD` | 2 | 3 | +1 |

---

## 2. Certification Gate

Scorecard certification fails closed when any P0 security or verification finding remains open. Template validation (`zqk eval validate`) MUST pass before axis grades are published. Reload the companion JSON via the package parser under `pkg/cef` when present.

---

## 3. Related Framework Docs

- [`codebase_evaluation/README.md`](./codebase_evaluation/README.md) — CEF overview
- [`codebase_evaluation/DIAMOND_SCALE.md`](./codebase_evaluation/DIAMOND_SCALE.md) — axis definitions
- [`ADR_CEF_HARDENING_PROGRAM.md`](../architecture/ADR_CEF_HARDENING_PROGRAM.md) — hardening runway context
- [`ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md`](../architecture/ADR_CEF_V020_DIAMOND_SCALE_SCORECARD.md) — publication contract
