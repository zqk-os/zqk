# ZQK SOC2 Trust Services Criteria & SOC3 Readiness Control Matrix

This document maps the automated Software Development Life Cycle (SDLC), supply-chain, and runtime security controls enforced in `zqk-os/zqk` to the **AICPA Trust Services Criteria (SOC2)** (**CC6**, **CC7**, **CC8**, **CC9**) and **SOC3 Public Attestation Readiness**.

Every control listed below is grounded in live repository configuration, CI/CD workflows, static analysis guards, and kernel primitives verifiable by an external auditor. Controls that are not yet implemented or require organizational governance outside the codebase are tracked explicitly in the [Gap & Roadmap Table](#gap-and-roadmap-table).

---

## Scope & Control Architecture

| Dimension | Scope in `zqk-os/zqk` |
| :--- | :--- |
| **In-Scope Systems** | ZQK Go CLI & Knowledge Kernel (`cmd/zqk`, `pkg/`), MCP local daemon, scheduler, privileged-writer membrane, CI/CD pipelines (`.github/workflows/`), release artifacts (`dist/`, `ghcr.io`), and documentation portal. |
| **Enforcement Model** | Fail-closed automated controls: GitHub Repository Ruleset `20160493`, 21 strict required status checks, CodeQL Medium+ alert blocking, pre-commit/CI `zqk-vet` guards, and cryptographic CAS/Cosign verification. |
| **Assurance Boundary** | This matrix documents **technical SDLC and runtime controls** (SOC2 Type I design readiness). Formal SOC2 Type II / SOC3 attestation requires an observation period, organizational policies, and an independent CPA examination. |

---

## CC6: Logical & Physical Access Controls

| TSC | Control Objective | ZQK Implemented Control | Enforcement & Evidence Source | Status |
| :--- | :--- | :--- | :--- | :--- |
| **CC6.1** | Logical access security over code & protected branches | GitHub Repository Ruleset `20160493` (`All Branches`, targeting `~ALL` and `~DEFAULT_BRANCH`) enforces pull-request-only merges, blocks force pushes (`non_fast_forward`), blocks branch deletion (`deletion`) and unauthorized creation (`creation`), and restricts review dismissal to repository admins (`RepositoryRole` 5). | GitHub Ruleset `20160493`; [Main Branch Protection ADR](../architecture/ADR_MAIN_BRANCH_PROTECTION_AND_MULTI_SURFACE_RELEASE_PARITY.md) | Active |
| **CC6.1** | Cryptographic key protection & fail-closed verification | QA auditor signing keys (`KEY-AUDITOR-001`) are verified from Content-Addressed Storage (CAS) with strict fail-closed mode (`WithStrictFallback(true)`), refusing unauthenticated local disk fallback. `.zqk/keystore/` is gitignored, blocked by pre-commit hooks, and flagged by `config/gates.yaml` payload rules. | [Keystore Security Spec](../architecture/KEYSTORE_SECURITY_AND_FALLBACK_SPECIFICATION.md); [SECURITY.md](../../SECURITY.md); [config/gates.yaml](../../config/gates.yaml) | Active |
| **CC6.2** | Least-privilege CI workflow tokens | Workflows declare minimal explicit `permissions:` blocks (`contents: read` by default; `security-events: write` only in CodeQL analysis; `packages: write` only in container publishing; `contents: write` + `id-token: write` only in tagged releases) and set `persist-credentials: false` on security-sensitive checkouts. | [ci.yml](../../.github/workflows/ci.yml); [codeql.yml](../../.github/workflows/codeql.yml); [secret-scan.yml](../../.github/workflows/secret-scan.yml); [release.yml](../../.github/workflows/release.yml) | Active |
| **CC6.6** | Boundary protection & local runtime isolation | Local listeners default to loopback binds with fail-closed authentication; Cellular Membrane Mode B isolates privileged writes; `pkg/security/path_traversal.go` prevents symlink and path-traversal escapes; `zqk-vet` enforces strict file/directory permissions (`0600`/`0700`). | [Cellular Membrane Mode B](../architecture/CELLULAR_MEMBRANE_MODE_B_CONFIGURATION.md); [check_security_guards.go](../../pkg/vet/check_security_guards.go); [SECURITY.md](../../SECURITY.md) | Active |
| **CC6.7** | Secret & credential leak prevention | Gitleaks (`gitleaks/gitleaks-action@v3.0.0`) with fail-closed native regex fallback (`scripts/scan-secrets.sh`) runs on every push and PR to `main` as a required check (`Gitleaks Secret Scan`). `config/gates.yaml` blocks private keys (`*.pem`, `*.key`, `*.p12`, `*.pfx`) and credential markers (`AKIA...`, `ghp_...`, `github_pat_...`). | [secret-scan.yml](../../.github/workflows/secret-scan.yml); [scan-secrets.sh](../../scripts/scan-secrets.sh); [config/gates.yaml](../../config/gates.yaml) | Active |

---

## CC7: System Operations & Monitoring

| TSC | Control Objective | ZQK Implemented Control | Enforcement & Evidence Source | Status |
| :--- | :--- | :--- | :--- | :--- |
| **CC7.1** | Static application security testing (SAST) | CodeQL (`github/codeql-action@v4.39.6`) runs the `security-extended` query suite with the `remote` threat model across Go, GitHub Actions, Python, Ruby, and JavaScript/TypeScript on pushes, PRs, and a weekly schedule (`0 6 * * 1`), with content-addressed PR SARIF caching and unconditional fresh scans on `main`/schedule. Ruleset `20160493` blocks merges on any **Medium or higher** security alert or error/warning. | [codeql.yml](../../.github/workflows/codeql.yml); [CodeQL Threat Model ADR](../architecture/ADR_CODEQL_THREAT_MODEL_AND_SARIF_CACHE_GOVERNANCE.md); GitHub Ruleset `20160493` (`code_scanning`) | Active |
| **CC7.1** | Deterministic local & CI security linters | `golangci-lint` (v2.11.4) runs `gosec`, `govet`, `forbidigo`, and `errcheck` in CI. `zqk-vet` (`pkg/vet/check_security_guards.go`) blocks overly permissive Python `os.chmod` modes (`mode & 0o077 != 0`), world-writable Go `Chmod` literals (`0666`/`0777`), and weak crypto hash imports (`crypto/md5`, `crypto/sha1`). | [.golangci.yml](../../.golangci.yml); [check_security_guards.go](../../pkg/vet/check_security_guards.go); [ci.yml](../../.github/workflows/ci.yml) | Active |
| **CC7.1** | Dependency vulnerability & concurrency detection | `govulncheck ./...` scans reachable Go vulnerabilities on every CI run. `.github/dependabot.yml` checks `gomod` and `github-actions` weekly. `Race (hot packages)` runs `go test -race` against `pkg/concurrency`, `pkg/circuitbreaker`, and `pkg/mcp` as a required check. | [ci.yml](../../.github/workflows/ci.yml); [dependabot.yml](../../.github/dependabot.yml) | Active |
| **CC7.2** | Runtime audit logging & anomaly diagnostics | Tamper-evident audit streams (`pkg/audit/stream.go`), append-only JSON-line Write-Ahead Logs (`pkg/walutil/json_line_wal.go`) with deterministic replay cursors, and operator diagnostics (`zqk system doctor`, `zqk system check`, `zqk daemon top`) provide continuous health and integrity visibility. | [Operator Diagnostics ADR](../architecture/ADR_OPERATOR_DIAGNOSTICS_AND_SELF_HEALING.md); [RB-WAL-001](../runbooks/RB-WAL-001-WAL-COMPACTION-FAILURES.md); [RB-CAS-001](../runbooks/RB-CAS-001-CAS-CORRUPTION-RECOVERY.md) | Active |
| **CC7.3** | Vulnerability triage & incident response SLAs | `SECURITY.md` defines CVSS v3.1 response SLAs (Critical ≤ 24h triage / ≤ 72h hotfix; High ≤ 48h / ≤ 7d; Medium ≤ 5bd / ≤ 30d; Low ≤ 10bd), coordinated disclosure via GitHub Security Advisories, and key-rotation procedures. Operational runbooks cover CAS corruption, deadlocks, scheduler cascades, and WAL failures. | [SECURITY.md](../../SECURITY.md); [Incident Runbooks](../runbooks/README.md) | Active |

---

## CC8: Change Management

| TSC | Control Objective | ZQK Implemented Control | Enforcement & Evidence Source | Status |
| :--- | :--- | :--- | :--- | :--- |
| **CC8.1** | Authorized, tested, linear code changes | Ruleset `20160493` mandates `pull_request` merges, `required_linear_history`, `dismiss_stale_reviews_on_push: true`, `strict_required_status_checks_policy: true`, `code_quality` (`warnings`), `code_coverage` (≥ 85% minimum, ≤ 5% max drop), and **21 required status checks** before merge. | GitHub Ruleset `20160493`; [ci.yml](../../.github/workflows/ci.yml) | Active |
| **CC8.1** | Full-matrix test & coverage verification | CI executes 8 partitioned unit-test shards (`core-kernel`, `storage`, `cli-commands`, `cli-commands-core`, `objects-and-specs`, `agent-and-orchestration`, `validation-and-tpm`, `scheduler`), merges coverage profiles (`Consolidate Matrix Coverage & Rollup` with SHA-256 checksummed rollup), builds the binary, and runs built-asset integration tests. | [ci.yml](../../.github/workflows/ci.yml) | Active |
| **CC8.1** | End-to-end requirements & audit traceability | Every engineering change traces through the ZQK Knowledge Kernel VDS hierarchy (`PRI → MIL → REQ → BLI`), immutable git commit history with `[BLI-...]` references, append-only WAL change records, and CAS content-addressed provenance. | [Kernel Object Usage Guide](../guides/KERNEL_OBJECT_USAGE_GUIDE.md); [Quality & Verification Gates](../quality/README.md) | Active |
| **CC8.1** | Release governance & multi-surface parity | Tagged releases (`v*`) require verified human-readable release notes (`docs/releases/vX.Y.Z.md`), `zqk ci release-preflight`, keyless Sigstore Cosign signing (`cosign sign-blob`), and synchronized publishing across GitHub Releases, Homebrew Tap, and `docs.zqk.dev`. | [release.yml](../../.github/workflows/release.yml); [.goreleaser.yaml](../../.goreleaser.yaml); [Release Operations Runbook](../guides/RELEASE_OPERATIONS.md) | Active |

---

## CC9: Risk Mitigation & Supply-Chain Integrity

| TSC | Control Objective | ZQK Implemented Control | Enforcement & Evidence Source | Status |
| :--- | :--- | :--- | :--- | :--- |
| **CC9.1** | Third-party CI action pinning | `.github/workflows/actions.lock` (generated by `gh actions-lock`) pins all 14 GitHub Actions dependencies across every workflow to immutable commit SHAs, owner IDs, and repository IDs to mitigate tag-hijacking attacks. | [actions.lock](../../.github/workflows/actions.lock) | Active |
| **CC9.1** | Software Bill of Materials (SBOM) & VEX | `.github/workflows/sbom.yml` generates SPDX JSON SBOMs (`sbom.spdx.json`) via `anchore/sbom-action@v0.24.4` on pushes and PRs to `main`. GoReleaser emits per-archive Syft SPDX SBOMs (`${artifact}.spdx.json`) on releases, and `scripts/generate-openvex.sh` generates and validates CISA OpenVEX v0.2.0 attestations. | [sbom.yml](../../.github/workflows/sbom.yml); [.goreleaser.yaml](../../.goreleaser.yaml); [generate-openvex.sh](../../scripts/generate-openvex.sh) | Active |
| **CC9.1** | Build & dependency checksum integrity | `go mod verify` validates Go module cryptographic checksums against `go.sum` on every CI run. Release binaries are built with `CGO_ENABLED=0` and `-trimpath`, signed with keyless Cosign, and verified fail-closed against `checksums.txt` by `install.sh`. | [ci.yml](../../.github/workflows/ci.yml); [.goreleaser.yaml](../../.goreleaser.yaml); [SECURITY.md](../../SECURITY.md) | Active |
| **CC9.2** | Multi-arch container image integrity | `.github/workflows/publish-containers.yml` builds and publishes multi-arch (`linux/amd64`, `linux/arm64`) open-core (`Dockerfile.community`) and standalone appliance (`Dockerfile.standalone`) images to `ghcr.io`, assembling standalone manifests strictly by immutable SHA-256 digest (`docker buildx imagetools create`). | [publish-containers.yml](../../.github/workflows/publish-containers.yml) | Active |
| **CC9.2** | Open-core release boundary & leakage prevention | Automated CI gates (`check-public-release-payload.sh`, `check-ee-packaging-boundary.sh`, `police-community-tree.sh`, `check-g15-studio-id-scrub.sh`, `check-bootstrap-seed-impermeability.sh`) block proprietary modules, private identifiers, and internal metadata from public releases. | [ci.yml](../../.github/workflows/ci.yml); [config/gates.yaml](../../config/gates.yaml) | Active |

---

## SOC3 Public Attestation Readiness

SOC3 is a general-use public summary report based on the same AICPA Trust Services Criteria as SOC2 Type II. ZQK's public repository architecture supports transparent, self-verifiable technical readiness:

- **Publicly Inspectable Controls**: Ruleset `20160493`, all CI/security workflows (`.github/workflows/`), `config/gates.yaml`, `pkg/vet/check_security_guards.go`, and `SECURITY.md` are open for independent inspection.
- **Reproducible Verification**: Any stakeholder or auditor can independently validate branch protection, CodeQL status, SBOM artifacts, Cosign signatures, and `zqk-vet` security guards using the commands below.
- **Public Disclosure Posture**: `SECURITY.md` publishes CVSS triage SLAs, coordinated disclosure channels, and key-rotation procedures.
- **Attestation Prerequisite**: Issuing a formal SOC3 seal requires completing the remaining technical and organizational roadmap items below and undergoing an independent AICPA-licensed CPA examination over a Type II observation window (typically 3–12 months).

---

## Gap and Roadmap Table

The following items represent the remaining technical and organizational gaps between ZQK's current automated control baseline and formal **SOC2 Type II / SOC3** certification:

| Area | Gap Description | Target TSC | Current State | Planned Remediation |
| :--- | :--- | :--- | :--- | :--- |
| **Supply-Chain Provenance** | Signed SLSA v1.0 build provenance attestations (`actions/attest-build-provenance`) for release binaries and container images | CC8.1, CC9.1 | Cosign blob signatures and SPDX SBOMs exist; SLSA provenance attestations not yet emitted | Add `actions/attest-build-provenance` to `release.yml` and `publish-containers.yml` and document `gh attestation verify` |
| **SBOM Format Coverage** | CycloneDX SBOM emission alongside SPDX JSON | CC9.1 | `sbom.yml` and `.goreleaser.yaml` emit `spdx-json` | Add optional `cyclonedx-json` output alongside `spdx-json` for enterprise procurement compatibility |
| **Threat-Model Governance** | Formal ADR documenting CodeQL local vs. remote threat-model boundaries and pass-receipt caching trust assumptions | CC7.1, CC8.1 | **Closed** — codified in [CodeQL Threat Model & SARIF Cache Governance ADR](../architecture/ADR_CODEQL_THREAT_MODEL_AND_SARIF_CACHE_GOVERNANCE.md) (`remote` blocking default + compensating controls + PR SARIF cache invariants) | Maintain quarterly non-blocking `--threat-models=local` security audits and bump `codeql-sarif-v1` cache prefix on query-suite changes |
| **Peer Review Quorum** | `required_approving_review_count` is currently `0` in Ruleset `20160493` (relies on 21 automated checks + linear history) | CC6.1, CC8.1 | Automated gates enforce quality; human peer-review quorum not yet mandated | Increase `required_approving_review_count` to `>= 1` and enable `CODEOWNERS` enforcement as maintainer headcount scales |
| **Organizational Policies** | Formal HR onboarding/offboarding, background checks, access-review cadence, formal incident-response tabletops, and vendor risk assessments | CC1–CC5, CC6.2, CC9.2 | Technical security policy (`SECURITY.md`) and runbooks exist; corporate GRC policies are external to the OSS repo | Establish organizational GRC policy suite, quarterly access reviews, and annual IR tabletop exercises |
| **Independent CPA Audit** | External SOC2 Type I readiness assessment, 6–12 month Type II observation window, and SOC3 general-use report | All (SOC2/SOC3) | Pre-audit technical control baseline | Engage AICPA-licensed CPA firm after closing technical and organizational gaps |

---

## Verifiable Evidence Collection Commands

An external auditor or security reviewer can collect point-in-time evidence directly from GitHub and a local checkout using the following read-only commands:

```bash
# 1. Inspect active GitHub Repository Ruleset 20160493 (branch protection, 21 required checks, CodeQL threshold)
gh api repos/zqk-os/zqk/rulesets/20160493 | jq '{id, name, enforcement, rules}'

# 2. Verify all 21 required status check contexts on main
gh api repos/zqk-os/zqk/rulesets/20160493 \
  --jq '.rules[] | select(.type=="required_status_checks") | .parameters.required_status_checks[].context'

# 3. Inspect recent CodeQL, Secret Scanning, SBOM, and CI workflow runs
gh run list --repo zqk-os/zqk --workflow codeql.yml --limit 5
gh run list --repo zqk-os/zqk --workflow secret-scan.yml --limit 5
gh run list --repo zqk-os/zqk --workflow sbom.yml --limit 5
gh run list --repo zqk-os/zqk --workflow ci.yml --limit 5

# 4. Verify zero open Medium+ CodeQL security alerts on main
gh api repos/zqk-os/zqk/code-scanning/alerts?state=open&ref=refs/heads/main \
  --jq 'map({number, severity: .rule.security_severity_level, rule: .rule.id, state})'

# 5. Run local deterministic security guards, module checksum verification, and link-rot check
go mod verify
make vet
bash scripts/open-core/check-doc-links.sh

# 6. Verify ZQK kernel workspace integrity and release preflight health
zqk system check --tier 1
zqk system doctor
```
