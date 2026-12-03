# Security Policy

## Reporting a vulnerability

Please report security issues privately to the maintainer via GitHub Security Advisories for this repository or by emailing [support@zqkos.com](mailto:support@zqkos.com). Do not open public issues for exploitable findings until a fix or coordinated disclosure plan exists.

## Vulnerability Triage and Response SLA Matrix

We commit to the following response SLAs based on CVSS severity classifications:

| Severity | CVSS v3.1 Range | Initial Triage Response | Remediation / Advisory Target |
| :--- | :--- | :--- | :--- |
| **Critical** | 9.0 – 10.0 | ≤ 24 hours | ≤ 72 hours (Hotfix release) |
| **High** | 7.0 – 8.9 | ≤ 48 hours | ≤ 7 calendar days |
| **Medium** | 4.0 – 6.9 | ≤ 5 business days | ≤ 30 calendar days (Next minor release) |
| **Low** | 0.1 – 3.9 | ≤ 10 business days | Next scheduled release cycle |

## Security Advisory Classifications

1. **Remote Code Execution (RCE) / Privilege Escalation:** Critical hotfix deployed immediately with patch releases and homebrew tap update.
2. **Unauthorized Kernel Access / Auth Bypass:** High priority resolution with CVE allocation via GitHub Security Advisories.
3. **Information Disclosure / PII Leakage:** Immediate patch ensuring local telemetry scrubbing and prompt notification.
4. **Denial of Service (DoS):** Medium/Low priority resolution with algorithmic or rate-limiting guards.

## Coordinated Disclosure Process

1. **Report:** Submit vulnerability report via GitHub Security Advisories or contact `support@zqkos.com`.
2. **Acknowledge:** The team acknowledges receipt within the specified SLA window above.
3. **Assessment:** Maintainers assess exploitability, draft reproduction scripts, and prepare confidential patch branches.
4. **Coordination:** Maintainers coordinate release dates, issue CVE IDs, and publish advisories alongside patched release binaries.

## Scope

- ZQK CLI, MCP daemon, scheduler, and privileged-writer local services
- Installer (`install.sh`) checksum verification and release artifacts
- Default network binds (loopback) and auth fail-closed behavior for local listeners

## Out of scope (typical)

- Misconfiguration of third-party IDE agents or vendor MCP clients
- Compromised host OS credentials outside ZQK’s keystore / process model

## Supply hygiene

- Release archives are verified against `checksums.txt` during `install.sh` (fail closed if verification cannot complete).
- Dependency and CI hygiene: see `.github/workflows/ci.yml` and `go.mod` / `toolchain` pins.
- Automated secret scanning: Gitleaks detection runs on all pull requests and branch pushes via `.github/workflows/secret-scan.yml` to prevent credential and private key leaks.
- Software Bill of Materials (SBOM): SPDX-formatted SBOM artifacts are generated in CI and releases via `.github/workflows/sbom.yml`.
- Automated Dependency Review: Dependabot checks for dependency security updates weekly via `.github/dependabot.yml`.

## Rotating the QA Auditor Signing Key (`.zqk/keystore/auditor.priv`)

`zqk system truth-sentinel` mints an ECDSA P-256 signing key at `.zqk/keystore/auditor.priv` on first run. This file is **local-only** and must never be committed to git (enforced by `.gitignore`, the built-in pre-commit keystore leak guard, and `zqk system check`).

If `.zqk/keystore/auditor.priv` was ever accidentally committed or exposed:

1. **Untrack and ignore the keystore immediately:**
   ```sh
   git rm --cached -r .zqk/keystore
   # Ensure `.zqk/keystore/` is present in .gitignore, then commit the removal
   git commit -m "chore(security): untrack .zqk/keystore"
   ```
2. **Purge the leaked key from git history** (if already pushed or shared) using `git filter-repo --path .zqk/keystore --invert-paths` (or BFG Repo-Cleaner) and force-push all affected refs.
3. **Delete the compromised local key material and regenerate:**
   ```sh
   rm -f .zqk/keystore/auditor.priv .zqk/keystore/auditor.pub
   zqk system truth-sentinel --once --id <ANY-OBJECT-ID>
   ```
   `NewAuditorSigner` automatically generates a fresh ECDSA P-256 keypair at `.zqk/keystore/auditor.priv` with `0600` permissions when the file is absent.
4. **Re-register the new public key in CAS (`KEY-AUDITOR-001`):**
   Update the `KEY-AUDITOR-001` object in CAS with the new public key hex and re-sign any active QA attestations or tray entries that relied on the compromised key.
5. **Verify the workspace is clean:**
   ```sh
   zqk system check --tier 1
   ```

## Related docs

- `README.md` — Security basics (alpha)
- `docs/onboarding/COMMUNITY_FIRST_RUN.md` — first-run seating without degraded theater
- `docs/architecture/KEYSTORE_SECURITY_AND_FALLBACK_SPECIFICATION.md` — keystore fallback & CAS provenance specification
- `docs/architecture/OPEN_CORE_PROPRIETARY_SPLIT.md` — open-core boundary
