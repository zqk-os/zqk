# ADR: Full-Matrix Main Branch Protection & Multi-Surface Release Parity

- **Status**: Accepted
- **Date**: 2026-12-05
- **Area**: CI/CD Governance, Supply-Chain Security & Release Engineering (`pkg/releasegate`, `cmd/zqk/ci`, `.github/workflows/`)

---

## 1. Context & Problem Statement

In an autonomous multi-agent delivery pipeline with GitHub squash auto-merge enabled, two failure modes threaten release integrity:

1. **Premature Auto-Merge on Partial Check Sets**:
   When `main` branch protection enforces only a small subset of CI jobs (e.g. lint + two unit shards), GitHub auto-merge fires as soon as that subset turns green—even while other unit test shards, built-binary integration tests, coverage rollups, secret scanning, SBOM generation, or CodeQL security analyses are still pending or failing.
2. **Distribution Surface Drift Across Releases**:
   A public ZQK release spans four independently deployed distribution surfaces:
   - **GitHub Releases** (compiled cross-platform binaries, checksums, keyless Cosign signatures)
   - **Homebrew Tap** (`zqk-os/homebrew-tap` `Formula/zqk.rb` version & platform SHA-256 checksums)
   - **Documentation Portal** (`https://docs.zqk.dev/docs/releases/vX.Y.Z.html`)
   - **Marketing Website** (`https://zqk.dev` displayed release version and install pointers)

   If any surface lags behind the tagged version, operators experience broken install commands, stale release notes, or checksum mismatches.

---

## 2. Decision

### 2.1 Fail-Closed 19-Gate `main` Branch Protection
Both GitHub classic branch protection and the repository ruleset for `main` MUST require all **19** GitHub Actions checks before any pull request can merge (manually or via auto-merge):

| Category | Required Checks |
| :--- | :--- |
| **Static Hygiene** | `Lint & Format` |
| **Unit Test Matrix (8 Shards)** | `Unit Tests (agent-and-orchestration)`, `Unit Tests (cli-commands)`, `Unit Tests (cli-commands-core)`, `Unit Tests (core-kernel)`, `Unit Tests (objects-and-specs)`, `Unit Tests (scheduler)`, `Unit Tests (storage)`, `Unit Tests (validation-and-tpm)` |
| **Build, Coverage & Integration** | `Consolidate Matrix Coverage & Rollup`, `Build Binary & Assets`, `Integration Tests (Built Asset)` |
| **Security & Supply Chain** | `Gitleaks Secret Scan`, `Generate SBOM`, `Analyze (actions)`, `Analyze (go)`, `Analyze (javascript-typescript)`, `Analyze (python)`, `Analyze (ruby)` |

No change may reach `main` while any unit shard, integration suite, build artifact check, secret scan, SBOM job, or CodeQL analyzer is pending or failing.

### 2.2 Automated Multi-Surface Release Parity (`pkg/releasegate`)
Every formal release cut MUST be validated end-to-end via `zqk ci release-preflight` and verified post-publish across all four surfaces:

```mermaid
flowchart LR
    PR["Pull Request"] --> G19["19 Required CI & Security Gates"]
    G19 --> Main["main Branch"]
    Main --> Pre["zqk ci release-preflight"]
    Pre --> Tag["Git Tag vX.Y.Z"]
    Tag --> GHR["GitHub Releases + Cosign"]
    Tag --> Brew["Homebrew Tap Formula"]
    Tag --> Docs["docs.zqk.dev Portal"]
    Tag --> Web["zqk.dev Website"]
```

- **Pre-Tag Verification (`zqk ci release-preflight`)**:
  Validates SemVer format, `docs/releases/vX.Y.Z.md` presence and public-hygiene rules (zero internal IDs), workspace skill seals, clean worktree state, and optional docs-portal / website / Homebrew formula parity.
- **Post-Tag Verification**:
  Confirms `release.yml` completion and Cosign signatures, `Formula/zqk.rb` version and 4-platform SHA-256 alignment, `HTTP 200` on `https://docs.zqk.dev/docs/releases/vX.Y.Z.html`, and `HTTP 200` on `https://zqk.dev`.

---

## 3. Consequences

- **Positive**:
  - Eliminates premature auto-merge regressions on `main` across all 8 unit shards, built-asset integration tests, and 7 security/supply-chain gates.
  - Guarantees operators never encounter version drift between Homebrew, GitHub Releases, `docs.zqk.dev`, and `zqk.dev`.
  - Automates release hygiene checks inside the kernel binary (`pkg/releasegate`) rather than relying on manual operator checklists.
- **Trade-offs**:
  - PRs wait for the full CI + CodeQL + integration test matrix (~6–10 minutes) before auto-merging. This is an intentional fail-closed trade-off to keep `main` strictly releasable at every commit.

---

## 4. Three-Fold Verification Strategy

1. **Static Floor Invariant**:
   `zqk-vet -suite docs` verifies zero broken links or formatting defects; `pkg/releasegate` unit tests enforce strict SemVer and public-hygiene invariants on every release note under `docs/releases/`.
2. **Operational Dynamic Proof**:
   `zqk ci release-preflight --version vX.Y.Z` executes deterministically against repository, docs-portal, website, and Homebrew formula artifacts and reports structured pass/fail telemetry (`table`, `json`, `yaml`).
3. **Negative Adversarial Boundary**:
   PRs with a single failing unit shard, integration failure, secret-scan hit, or pending CodeQL check are blocked from merging onto `main` even when squash auto-merge is armed. Mismatched versions or missing platform SHA-256 checksums fail `pkg/releasegate` with non-zero exit codes.

---

## 5. References

- [Release Operations & Multi-Surface Synchronization Runbook](../guides/RELEASE_OPERATIONS.md)
- [Unified Operator Diagnostics & Post-Upgrade Self-Healing ADR](./ADR_OPERATOR_DIAGNOSTICS_AND_SELF_HEALING.md)
