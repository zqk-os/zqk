# Release Operations & Multi-Surface Synchronization Runbook

Canonical operator runbook for cutting formal `v0.x.y` releases of the **ZQK Knowledge Kernel** and keeping all three public surfaces — **GitHub Releases + Homebrew Tap**, **Documentation Portal (`https://docs.zqk.dev`)**, and **Marketing Website (`https://zqk.dev`)** — strictly synchronized with zero version drift.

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

# 4. Run automated release pre-flight verification (SemVer, git cleanliness, release notes, zero leaked internal IDs)
./bin/zqk ci release-preflight --version vX.Y.Z
```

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

Pushing `vX.Y.Z` triggers `.github/workflows/release.yml`, which:
- Cross-compiles all release archives via GoReleaser
- Signs checksums with keyless Cosign (OIDC)
- Publishes the GitHub Release at `https://github.com/zqk-os/zqk/releases/tag/vX.Y.Z`
- Updates the Homebrew formula in `zqk-os/homebrew-tap`
- Runs the Docs Portal verification job

### Verifying & Manually Syncing Homebrew Tap (`zqk-os/homebrew-tap`)

If `HOMEBREW_TAP_GITHUB_TOKEN` is not configured in GitHub Actions secrets, `release.yml` logs a warning and skips updating `Formula/zqk.rb`. Always verify the tap formula version and sync directly from the published checksums if needed:

```bash
# Verify current Homebrew formula version
gh api repos/zqk-os/homebrew-tap/contents/Formula/zqk.rb --jq '.content' | base64 -d | grep -E "version|sha256"

# Sync Formula/zqk.rb atomically from official GitHub Release checksums
gh release download vX.Y.Z --pattern '*checksums.txt' --dir /tmp
bash scripts/open-core/update-homebrew-formula.sh vX.Y.Z /tmp/zqk_X.Y.Z_checksums.txt
```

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
curl -sI "https://docs.zqk.dev/releases/vX.Y.Z.html" | head -n 5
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

- Verify all three surfaces match `vX.Y.Z`:
  - `https://github.com/zqk-os/zqk/releases/tag/vX.Y.Z`
  - `https://docs.zqk.dev/releases/vX.Y.Z.html`
  - `https://zqk.dev`
- Run `./bin/zqk docman register` so `docs/releases/vX.Y.Z.md` is indexed in the Knowledge Kernel CAS.
- Archive completed priority plans via `./bin/zqk object park <PRI-ID> --to archived` while maintaining the 3-plan runway.
