# Release Operations & Multi-Surface Synchronization Runbook

Canonical operator runbook for cutting formal `v0.x.y` releases of the **ZQK Knowledge Kernel** and keeping all **4 public release surfaces** strictly synchronized with zero version drift:

1. **GitHub Releases + Cosign/Syft** (`https://github.com/zqk-os/zqk/releases/tag/vX.Y.Z`)
2. **Homebrew Tap** (`zqk-os/homebrew-tap/Formula/zqk.rb`)
3. **Documentation Portal** (`https://docs.zqk.dev`)
4. **Marketing Website** (`https://zqk.dev`)

GitHub Actions on this repository enforces a workflow lockfile. Every file under `.github/workflows` must appear in `.github/workflows/actions.lock`. Generate or refresh that file with `gh actions-lock` (extension `github/gh-actions-lock`) in the same commit as any workflow `uses:` change. A workflow missing from the lockfile fails at startup before any job is created.

---

## 1. Pre-Flight Verification Checklist

Before tagging a release on `main`, confirm the local trunk and workspace are clean and verified:

```bash
# 1. Fast-forward local main to origin/main
git fetch origin && git checkout main && git merge --ff-only origin/main

# 2. Rebuild both CLI and static verification binaries
go build -o bin/zqk ./cmd/zqk
go build -o bin/zqk-vet ./cmd/zqk-vet

# 3. Recycle supervised daemons and confirm all 5 doctor checks pass
./bin/zqk daemon recycle --timeout 30s
./bin/zqk system doctor

# 4. Run automated release pre-flight verification across all 4 public release surfaces
./bin/zqk ci release-preflight \
  --version vX.Y.Z \
  --allow-untracked-runtime \
  --check-docs-parity \
  --website-root <path-to-website-checkout> \
  --homebrew-formula <path-to-homebrew-tap>/Formula/zqk.rb
```

Key `zqk ci release-preflight` flags:

- `--version vX.Y.Z`: Target semantic version tag; verifies SemVer format, release notes presence (`docs/releases/vX.Y.Z.md`), public docs hygiene, and zero leaked internal IDs.
- `--allow-untracked-runtime` (PR #1634): Permits live untracked `.zqk/` runtime state and IDE onboarding files during clean-worktree verification while still **failing closed** on any tracked modifications or non-runtime untracked source/docs files.
- `--check-docs-parity`: Verifies release docs, Documentation Portal HTML, Marketing Website version badge, and Homebrew Tap formula version/checksum parity (auto-enabled whenever `--docs-portal-root`, `--website-root`, or `--homebrew-formula` is provided).
- `--docs-portal-root <path>`: Optional static docs-portal checkout root path for HTML release-page parity.
- `--website-root <path>`: Optional Marketing Website checkout root path for displayed version badge parity.
- `--homebrew-formula <path>`: Optional `Formula/zqk.rb` path for Homebrew Tap version and `sha256` parity.

> **Important:** Always rebuild `bin/zqk-vet` alongside `bin/zqk` whenever CLI commands or `.zqk/cli/specs/` files have changed on `main`. The pre-push hook validates CLI specs against the compiled `bin/zqk-vet` binary.

---

## 2. Author & Verify Release Notes (`docs/releases/vX.Y.Z.md`)

1. Create `docs/releases/vX.Y.Z.md` summarizing:
   - Highlights and strategic capabilities (grouped by theme with PR numbers)
   - Community issue burndown and bug fixes
   - Upgrade guide (Homebrew, `install.sh`, SHA-256 + keyless Cosign verification commands)
2. Ensure **zero internal nanos-hex object IDs** appear in public release notes.
3. Validate with the repository release-notes test suite:

```bash
go test -count=1 ./pkg/releasegate/... -run TestReleaseNotesChecker_RepoReleases
```

4. Merge the release-notes PR onto `main` via squash merge before tagging.

---

## 3. Cut Annotated Tag & Publish GitHub Release + Homebrew Tap

Once the release-notes PR is merged on `origin/main`:

```bash
git fetch origin && git checkout main && git merge --ff-only origin/main
git tag -a vX.Y.Z -m "Release vX.Y.Z"
git push origin vX.Y.Z
```

Pushing `vX.Y.Z` triggers `.github/workflows/release.yml` and `.github/workflows/publish-containers.yml`, which:
- Cross-compiles all release archives via GoReleaser (keep `.goreleaser.yaml` deprecation-free under GoReleaser v2 — e.g. `archives.formats: [tar.gz]` rather than deprecated `archives.format`, verified via `goreleaser check` and `go test ./pkg/releasegate/...`)
- Signs checksums with keyless Cosign (OIDC) and generates SPDX/CycloneDX SBOMs via Syft
- Publishes the GitHub Release at `https://github.com/zqk-os/zqk/releases/tag/vX.Y.Z`
- Updates the Homebrew formula in `zqk-os/homebrew-tap` (`Formula/zqk.rb`)
- Runs the Docs Portal verification job
- Builds and pushes multi-arch (`linux/amd64`, `linux/arm64`) container images to GHCR (`ghcr.io/zqk-os/zqk` and `ghcr.io/zqk-os/zqk-standalone` with `X.Y.Z`, `X.Y`, and `latest` tags for stable releases)

### Verifying & Manually Syncing Homebrew Tap (`zqk-os/homebrew-tap/Formula/zqk.rb`)

If `HOMEBREW_TAP_GITHUB_TOKEN` is not configured in GitHub Actions secrets, `release.yml` logs a warning and skips updating `Formula/zqk.rb`. Always verify the tap formula version and synchronize directly from the official GoReleaser checksums using `scripts/open-core/update-homebrew-formula.sh vX.Y.Z <checksums.txt>`:

```bash
# Verify current Homebrew formula version and checksums
gh api repos/zqk-os/homebrew-tap/contents/Formula/zqk.rb --jq '.content' | base64 -d | grep -E "version|sha256"

# Download the official GitHub Release checksums file
gh release download vX.Y.Z --pattern '*checksums.txt' --dir /tmp

# Optional: preview rendered Formula/zqk.rb without pushing to GitHub
scripts/open-core/update-homebrew-formula.sh vX.Y.Z /tmp/zqk_X.Y.Z_checksums.txt --dry-run

# Sync Formula/zqk.rb atomically across macOS/Linux (arm64/amd64) via GitHub API
scripts/open-core/update-homebrew-formula.sh vX.Y.Z /tmp/zqk_X.Y.Z_checksums.txt
```

> **Note:** `scripts/open-core/update-homebrew-formula.sh` extracts `darwin_arm64`, `darwin_amd64`, `linux_arm64`, and `linux_amd64` SHA-256 digests from `<checksums.txt>` and commits the updated `Formula/zqk.rb` to `zqk-os/homebrew-tap` (override target repo with `HOMEBREW_TAP`; requires `GH_TOKEN` / authenticated `gh` with `contents:write` unless `--dry-run` is passed).

Monitor completion:

```bash
gh run list --workflow=release.yml --limit 3
```

---

## 4. Synchronize Documentation Portal (`https://docs.zqk.dev`)

After the release tag is pushed, regenerate and deploy the static documentation portal (`zqk-os/zqk-docs`) so the new `docs/releases/vX.Y.Z.html` page and all newly merged guides/ADRs are live immediately:

```bash
scripts/open-core/docs-portal/deploy-docs-portal.sh

# Restore any generated package README diffs in the primary checkout
git checkout -- pkg/README.md internal/README.md

# Verify HTTP 200 on the published release notes page
curl -sI "https://docs.zqk.dev/docs/releases/vX.Y.Z.html" | head -n 5
```

---

## 5. Synchronize Marketing Website (`https://zqk.dev`)

In the `zqk-os/zqkos-website` checkout:

1. Bump the displayed release version badge and test assertions (`src/App.tsx`, `src/App.test.tsx`) to `vX.Y.Z`.
2. Run lint, unit tests, and production build:

```bash
npm run lint
npm test -- --run
npm run build
```

3. Commit (`chore(site): bump displayed release version to vX.Y.Z`) and push to `main`.
4. Confirm the GitHub Pages deployment workflow succeeds and verify `https://zqk.dev` returns `HTTP/2 200`.

---

## 6. Post-Release Verification & Hygiene

- Verify all **5 public release surfaces** match `vX.Y.Z`:
  1. **GitHub Releases + Cosign/Syft**: `https://github.com/zqk-os/zqk/releases/tag/vX.Y.Z` (release archives, `checksums.txt`, keyless Cosign signatures, and Syft SBOMs)
  2. **GHCR Container Images**: `ghcr.io/zqk-os/zqk:X.Y.Z` and `ghcr.io/zqk-os/zqk-standalone:X.Y.Z` (plus `latest` on non-prerelease tags, `linux/amd64` + `linux/arm64`)
  3. **Homebrew Tap**: `zqk-os/homebrew-tap/Formula/zqk.rb` (`version` and all 4 platform `sha256` digests match `checksums.txt`)
  4. **Documentation Portal**: `https://docs.zqk.dev/docs/releases/vX.Y.Z.html`
  5. **Marketing Website**: `https://zqk.dev`
- Re-run `zqk ci release-preflight` with full multi-surface parity flags to confirm zero version drift across local checkouts:

```bash
./bin/zqk ci release-preflight \
  --version vX.Y.Z \
  --allow-untracked-runtime \
  --check-docs-parity \
  --website-root <path-to-website-checkout> \
  --homebrew-formula <path-to-homebrew-tap>/Formula/zqk.rb
```

- Run `./bin/zqk docman register` so `docs/releases/vX.Y.Z.md` is indexed in the Knowledge Kernel CAS.
- Archive completed priority plans via `./bin/zqk object park <PRI-ID> --to archived` while maintaining the 3-plan runway.
