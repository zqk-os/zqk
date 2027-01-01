# Release Operations & Automated Pipeline Runbook

Canonical operator runbook for cutting formal `vX.Y.Z` releases of the **ZQK Knowledge Kernel**.

**Zero-manual-intervention policy:** The GitHub Actions release pipeline (`.github/workflows/release.yml`) owns releases end-to-end. Operators do **not** author manual pre-release notes PRs, tag `main` locally, or run manual publication scripts. The sole human action is specifying that a release is being cut off `main`.

> **Workflow Lockfile Invariant:** GitHub Actions on this repository enforces `.github/workflows/actions.lock`. Whenever any `.github/workflows/*.yml` file changes `uses:` references, run `gh actions-lock` in the same commit.

---

## 1. Cut a Release Off `main` (Canonical Automated Flow)

Trigger the **Release** workflow directly off `main` via CLI or the GitHub Actions UI (**Actions -> Release -> Run workflow -> Branch: `main`**):

```bash
# Auto-compute next minor release off main (e.g. v0.14.0 -> v0.15.0)
gh workflow run release.yml --ref main -f bump=minor

# Auto-compute next patch release off main (e.g. v0.14.0 -> v0.14.1)
gh workflow run release.yml --ref main -f bump=patch

# Optional: dry-run to preview computed SemVer tag and synthesized release notes
gh workflow run release.yml --ref main -f bump=minor -f dry_run=true

# Optional: explicit SemVer tag override
gh workflow run release.yml --ref main -f version=v0.15.0

# Recovery: resume or re-run the latest release tag (see section 4)
gh workflow run release.yml --ref main -f rerun_latest=true
```

Monitor the single pipeline run end-to-end:

```bash
gh run list --workflow=release.yml --limit 3
```

### What `.github/workflows/release.yml` Automates End-to-End

1. **Enforces `refs/heads/main` & computes next SemVer tag (`prepare`)**:
   - Rejects any dispatch off a non-`main` branch.
   - Computes the next `vMAJOR.MINOR.PATCH` tag from the latest stable tag on `main` (or validates the explicit `version` override) and refuses duplicate tags or zero-commit ranges, unless `rerun_latest` resumes the latest existing release tag.
2. **Synthesizes sanitized release notes automatically (`prepare`)**:
   - Uses `docs/releases/vX.Y.Z.md` if already committed, otherwise builds `zqk` from `main` and runs `zqk ci release-notes --version vX.Y.Z --to <sha> --strip-internal-ids` (zero manual release-notes PR required).
3. **Requires the cross-repository docs deploy token (`prepare`)**:
   - Fails closed before tagging or publishing when `RELEASE_PUBLISH_TOKEN` and legacy `DOCS_DEPLOY_TOKEN` are both unset.
   - `GITHUB_TOKEN` cannot push `zqk-os/zqk-docs`, so a missing token must stop the release before `docs.zqk.dev` can drift from the published version.
4. **Cuts the annotated Git tag on `main` & dispatches the tag-pinned run (`prepare`)**:
   - Creates `refs/tags/vX.Y.Z` on `main`'s commit SHA and dispatches `release.yml` on `refs/tags/vX.Y.Z` so downstream jobs run with `github.ref == refs/tags/vX.Y.Z`.
5. **Builds, verifies & deploys the Documentation Portal (`docs-portal`)**:
   - Runs on `refs/tags/vX.Y.Z` only; stages `docs/releases/vX.Y.Z.md`, builds/verifies `dist-docs.tar.gz`, and deploys to `https://docs.zqk.dev` before release publication.
6. **Builds, signs, attests & publishes GitHub Release + Homebrew Tap (`goreleaser`)**:
   - Runs on `refs/tags/vX.Y.Z` only after `docs-portal` succeeds, ensuring the Cosign OIDC identity is `https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/vX.Y.Z`.
   - Cross-compiles archives (`tar.gz`), signs checksums with keyless Cosign (OIDC), generates SPDX SBOMs via Syft, attaches build provenance, publishes the GitHub Release, and updates `zqk-os/homebrew-tap/Formula/zqk.rb`.
7. **Publishes multi-arch container images (`publish-containers`)**:
   - Calls `.github/workflows/publish-containers.yml` with `release_tag: vX.Y.Z` to build/push `linux/amd64` + `linux/arm64` images for `ghcr.io/zqk-os/zqk` and `ghcr.io/zqk-os/zqk-standalone` with provenance.

---

## 2. One-Time Cross-Repository Secret Configuration

GitHub's default `GITHUB_TOKEN` covers tagging `zqk-os/zqk`, publishing GitHub Releases, Cosign/OIDC attestations, and pushing GHCR container packages. To allow the same release pipeline to push to external org repositories (`zqk-os/homebrew-tap` and `zqk-os/zqk-docs`) with zero manual follow-up, configure a single fine-grained PAT or GitHub App token secret on `zqk-os/zqk`:

- **`RELEASE_PUBLISH_TOKEN`** (recommended single secret; falls back to legacy `HOMEBREW_TAP_GITHUB_TOKEN` / `DOCS_DEPLOY_TOKEN`):
  - Repository access: `zqk-os/homebrew-tap` (`contents: write`), `zqk-os/zqk-docs` (`contents: write`).

---

## 3. Optional Pre-Flight & Local Verification Commands

Before dispatching a release off `main`, operators or CI can optionally run local diagnostics:

```bash
# Verify daemon health and kernel integrity
./bin/zqk system doctor
./bin/zqk system check

# Preview synthesized release notes locally without writing files
./bin/zqk ci release-notes --version vX.Y.Z --strip-internal-ids --dry-run

# Verify releasegate invariants and release-gate suites
go test -count=1 ./pkg/releasegate/... ./pkg/supply/... ./pkg/community -run 'TestGoreleaser|TestSupplyChain|TestContainerPackaging'

# Verify tag-pinned cosign signature on published release checksums
cosign verify-blob \
  --certificate "zqk_<version>_checksums.txt.pem" \
  --signature "zqk_<version>_checksums.txt.sig" \
  --certificate-identity "https://github.com/zqk-os/zqk/.github/workflows/release.yml@refs/tags/v<version>" \
  --certificate-oidc-issuer "https://token.actions.githubusercontent.com" \
  "zqk_<version>_checksums.txt"
```

## 4. Resume or Re-run the Latest Release

When the latest release tag was cut but `docs.zqk.dev` was not refreshed (for example a transient failure in **Deploy Canonical Documentation Portal to docs.zqk.dev**), dispatch off `main` with `-f rerun_latest=true` after fixing the cause, such as a missing `RELEASE_PUBLISH_TOKEN`:

- `prepare` on `main` resolves the latest stable tag (an explicit `-f version=` must equal it), skips tag creation, and dispatches `release.yml` on `refs/tags/vX.Y.Z` with `-f rerun_latest=true`.
- `docs-portal` checks out the existing tag and rebuilds, verifies, and deploys the portal from it.
- If the tag has no GitHub Release yet (the docs failure stopped the run before publication), `goreleaser` and `publish-containers` then publish it from the same tag, with notes from `docs/releases/vX.Y.Z.md` or synthesized up to the tag's commit.
- If the GitHub Release already exists, its published notes are reused and `goreleaser` and `publish-containers` are skipped, so no asset, Homebrew formula, or image is rewritten.

Older releases cannot be re-run; a normal dispatch still fails closed when the computed or explicit tag already exists.
