#!/bin/bash
# package-community.sh — Build cross-platform release binaries and create a GitHub release for Community Edition.
#
# Usage:
#   ./scripts/package-community.sh v2.7.0         # build + create GitHub release
#   ./scripts/package-community.sh v2.7.0 --dry   # build only, don't push to GitHub

set -euo pipefail

VERSION="${1:?Usage: $0 <version-tag> [--dry]}"
DRY_RUN="${2:-}"

# Validate semver tag format (e.g., v1.2.3, v0.1.0-alpha.1, v0.0.0-test)
if [[ ! "$VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "Error: Invalid version tag format '$VERSION'. Expected semver format 'vX.Y.Z' (e.g. v2.7.0, v0.0.0-test)" >&2
  exit 1
fi

# Strip leading 'v' for archive names
VER_NUM="${VERSION#v}"

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"

# EE packaging boundary — fail closed before any community binary/archive build.
# TRACK: OPEN_CORE_PUBLIC_RELEASE_HYGIENE — package-community EE exclude
if [ -f "${REPO_ROOT}/scripts/open-core/check-ee-packaging-boundary.sh" ]; then
  sh "${REPO_ROOT}/scripts/open-core/check-ee-packaging-boundary.sh" "${REPO_ROOT}" packaging
fi
DIST_DIR="${ZQK_DIST_DIR:-${REPO_ROOT}/dist-community}"
GIT_COMMIT="$(git -C "$REPO_ROOT" rev-parse --short HEAD)"
export SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(git -C "$REPO_ROOT" log -1 --pretty=%ct 2>/dev/null || date +%s)}"
export TOUCH_TS="$(date -u -r "$SOURCE_DATE_EPOCH" '+%Y%m%d%H%M.%S' 2>/dev/null || date -u '+%Y%m%d%H%M.%S')"
BUILD_DATE="$(date -u -r "$SOURCE_DATE_EPOCH" '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null || date -u '+%Y-%m-%dT%H:%M:%SZ')"

# Public module is github.com/zqk-os/zqk; the community SKU ships ./cmd/zqk.
# Archive/binary name stays zqk-community so Homebrew formula + dist tests stay stable.
# private identity must not appear in packaging.
LDFLAGS="-s -w -buildid= \
  -X github.com/zqk-os/zqk/cmd/zqk/app.version=${VERSION} \
  -X github.com/zqk-os/zqk/cmd/zqk/app.buildDate=${BUILD_DATE} \
  -X github.com/zqk-os/zqk/cmd/zqk/app.gitCommit=${GIT_COMMIT}"

PLATFORMS=(
  "darwin/amd64"
  "darwin/arm64"
  "linux/amd64"
  "linux/arm64"
)

BINARIES=(
  "zqk-community:./cmd/zqk"
)

echo "🔨 Building ZQK Community Edition ${VERSION} (commit ${GIT_COMMIT})"
echo ""

# Ensure bootstrap archive is built if script exists (unless explicitly skipped in hermetic tests)
if [ "${ZQK_SKIP_BOOTSTRAP_ARCHIVE:-0}" = "1" ]; then
  if [ ! -f "${REPO_ROOT}/pkg/bootstrap/archive/bootstrap.tar.gz" ]; then
    echo "Error: ZQK_SKIP_BOOTSTRAP_ARCHIVE=1 requires existing ${REPO_ROOT}/pkg/bootstrap/archive/bootstrap.tar.gz" >&2
    exit 1
  fi
  echo "  📦 Skipping bootstrap archive rebuild (ZQK_SKIP_BOOTSTRAP_ARCHIVE=1; using existing archive)"
elif [ -f "${REPO_ROOT}/scripts/build-bootstrap-archive.sh" ]; then
  echo "  📦 Generating bootstrap archive..."
  bash "${REPO_ROOT}/scripts/build-bootstrap-archive.sh" "${REPO_ROOT}"
fi

export GH_TOKEN="${GH_TOKEN:-${GITHUB_TOKEN:-}}"

# Guard against destructive rm -rf on /, HOME, REPO_ROOT, or relative dot paths
DIST_DIR_CLEAN="${DIST_DIR%/}"
case "$DIST_DIR_CLEAN" in
  ""|"/"|"."|".."|"${HOME%/}"|"${REPO_ROOT%/}")
    echo "Error: Refusing to delete unsafe DIST_DIR '${DIST_DIR}'." >&2
    exit 1
    ;;
esac

rm -rf "$DIST_DIR"
mkdir -p "$DIST_DIR"

for platform in "${PLATFORMS[@]}"; do
  GOOS="${platform%/*}"
  GOARCH="${platform#*/}"
  ARCHIVE_NAME="zqk-community_${VER_NUM}_${GOOS}_${GOARCH}"
  STAGE_DIR="${DIST_DIR}/${ARCHIVE_NAME}"
  mkdir -p "$STAGE_DIR"

  echo "  📦 ${GOOS}/${GOARCH}"

  for entry in "${BINARIES[@]}"; do
    BIN_NAME="${entry%:*}"
    BIN_PATH="${entry#*:}"
    CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" \
      go build -trimpath -ldflags "$LDFLAGS" -o "${STAGE_DIR}/${BIN_NAME}" "$BIN_PATH"
  done

  # Also provide "zqk" alias alongside "zqk-community" so unpacked archives have ./zqk immediately
  if [ -f "${STAGE_DIR}/zqk-community" ] && [ ! -f "${STAGE_DIR}/zqk" ]; then
    cp "${STAGE_DIR}/zqk-community" "${STAGE_DIR}/zqk"
  fi

  # Include essential files
  [ -f "${REPO_ROOT}/LICENSE" ] && cp "${REPO_ROOT}/LICENSE" "$STAGE_DIR/"
  [ -f "${REPO_ROOT}/README.md" ] && cp "${REPO_ROOT}/README.md" "$STAGE_DIR/"

  # Normalize file timestamps for reproducible builds
  TOUCH_TS="$(date -u -r "$SOURCE_DATE_EPOCH" '+%Y%m%d%H%M.%S' 2>/dev/null || date -u '+%Y%m%d%H%M.%S')"
  find "$STAGE_DIR" -exec touch -h -t "$TOUCH_TS" {} + 2>/dev/null || true

  # macOS Code Signing & Notarization Gate
  if [[ "$GOOS" == "darwin" && -f "${REPO_ROOT}/scripts/notarize-and-sign-darwin.sh" ]]; then
    echo "  🔏 Signing Darwin binaries in stage..."
    for entry in "${BINARIES[@]}"; do
      BIN_NAME="${entry%:*}"
      bash "${REPO_ROOT}/scripts/notarize-and-sign-darwin.sh" "${STAGE_DIR}/${BIN_NAME}"
    done
    find "$STAGE_DIR" -exec touch -h -t "$TOUCH_TS" {} + 2>/dev/null || true
  fi

  # Create archive
  (cd "$DIST_DIR" && find "$ARCHIVE_NAME" | sort | tar --no-recursion -cf - -T - | gzip -n > "${ARCHIVE_NAME}.tar.gz")
  # Also create standard zqk_ archive alias for installer and release parity
  (cd "$DIST_DIR" && cp "${ARCHIVE_NAME}.tar.gz" "zqk_${VER_NUM}_${GOOS}_${GOARCH}.tar.gz")
  if [[ "$GOOS" == "darwin" && -f "${REPO_ROOT}/scripts/notarize-and-sign-darwin.sh" ]]; then
    bash "${REPO_ROOT}/scripts/notarize-and-sign-darwin.sh" "${DIST_DIR}/${ARCHIVE_NAME}.tar.gz"
    bash "${REPO_ROOT}/scripts/notarize-and-sign-darwin.sh" --verify "${DIST_DIR}/${ARCHIVE_NAME}.tar.gz"
  fi
  rm -rf "$STAGE_DIR"
done

# Packaging Static Documentation Portal
DOCS_PORTAL_SCRIPT=""
if [ -f "${REPO_ROOT}/scripts/open-core/docs-portal/generate-docs-portal.sh" ]; then
  DOCS_PORTAL_SCRIPT="${REPO_ROOT}/scripts/open-core/docs-portal/generate-docs-portal.sh"
elif [ -f "${REPO_ROOT}/scripts/generate-docs-portal.sh" ]; then
  DOCS_PORTAL_SCRIPT="${REPO_ROOT}/scripts/generate-docs-portal.sh"
fi

if [ -n "$DOCS_PORTAL_SCRIPT" ]; then
  echo ""
  echo "  📚 Packaging static documentation portal..."
  bash "$DOCS_PORTAL_SCRIPT" "${DIST_DIR}/docs-portal"
  bash "$DOCS_PORTAL_SCRIPT" --verify "${DIST_DIR}/docs-portal.tar.gz"
fi

# Packaging Community Helm Chart
if [ -f "${REPO_ROOT}/scripts/package-helm-chart.sh" ]; then
  echo ""
  echo "  ☸️ Packaging Community Helm chart..."
  bash "${REPO_ROOT}/scripts/package-helm-chart.sh" "${VERSION}" "${DIST_DIR}"
  bash "${REPO_ROOT}/scripts/package-helm-chart.sh" --verify "${DIST_DIR}/zqk-community-${VER_NUM}.tgz"
fi

# Generating OpenVEX Security Attestation
if [ -f "${REPO_ROOT}/scripts/generate-openvex.sh" ]; then
  echo ""
  echo "  🛡️ Generating OpenVEX security attestation..."
  bash "${REPO_ROOT}/scripts/generate-openvex.sh" "${VERSION}" "${DIST_DIR}/openvex.json"
  bash "${REPO_ROOT}/scripts/generate-openvex.sh" --verify "${DIST_DIR}/openvex.json"
fi

# Packaging Multi-Language OpenAPI Client SDKs
if [ -f "${REPO_ROOT}/scripts/generate-openapi-clients.sh" ]; then
  echo ""
  echo "  📦 Generating multi-language OpenAPI client SDKs..."
  bash "${REPO_ROOT}/scripts/generate-openapi-clients.sh" "${DIST_DIR}/sdk"
  bash "${REPO_ROOT}/scripts/generate-openapi-clients.sh" --verify "${DIST_DIR}/sdk"
  if [ -n "${SOURCE_DATE_EPOCH:-}" ]; then
    find "${DIST_DIR}/sdk" -exec touch -h -t "$TOUCH_TS" {} + 2>/dev/null || true
  fi
  (cd "$DIST_DIR" && find sdk | sort | tar --no-recursion -cf - -T - | gzip -n > "zqk-client-sdks.tar.gz")
fi


# Generate checksums
echo ""
echo "  🔒 Generating checksums"
(cd "$DIST_DIR" && (shasum -a 256 *.tar.gz *.tgz openvex.json 2>/dev/null || shasum -a 256 *.tar.gz) > checksums.txt)

echo "  🔍 Verifying checksum manifest integrity"
(cd "$DIST_DIR" && shasum -a 256 -c checksums.txt)

# Sign release manifest with Cosign (F-SUPPLY-002)
if command -v cosign >/dev/null 2>&1; then
  echo ""
  echo "  🔒 Signing release manifest with cosign"
  if [ -n "${COSIGN_KEY:-}" ] || [ -f "${COSIGN_KEY_FILE:-}" ]; then
    cosign_args=(sign-blob --yes --new-bundle-format=false --use-signing-config=false --output-signature checksums.txt.sig --output-certificate checksums.txt.pem)
    if [ -n "${COSIGN_KEY_FILE:-}" ]; then
      cosign_args+=(--key "${COSIGN_KEY_FILE}")
    fi
    cosign_args+=(checksums.txt)
    (cd "$DIST_DIR" && cosign "${cosign_args[@]}")
  elif [ "${COSIGN_REQUIRED:-0}" = "1" ] || [ "${ZQK_REQUIRE_COSIGN:-0}" = "1" ]; then
    (cd "$DIST_DIR" && cosign sign-blob --yes --new-bundle-format=false --use-signing-config=false --output-signature checksums.txt.sig --output-certificate checksums.txt.pem checksums.txt)
  else
    (cd "$DIST_DIR" && cosign sign-blob --yes --new-bundle-format=false --use-signing-config=false --output-signature checksums.txt.sig --output-certificate checksums.txt.pem checksums.txt 2>/dev/null || true)
  fi
elif [ "${COSIGN_REQUIRED:-0}" = "1" ] || [ "${ZQK_REQUIRE_COSIGN:-0}" = "1" ]; then
  echo "Error: cosign command required for release signing but cosign is not installed" >&2
  exit 1
fi

extract_sha256() {
  local target="$1"
  local sha
  sha="$(awk -v n="$target" '{ f=$NF; sub(/^\*/, "", f); if (f == n && $1 ~ /^[0-9a-fA-F]{64}$/) { print $1; found=1; exit } } END { if (!found) exit 1 }' "${DIST_DIR}/checksums.txt")" || {
    echo "Error: valid SHA256 not found for ${target} in ${DIST_DIR}/checksums.txt" >&2
    exit 1
  }
  printf '%s' "$sha"
}

# Generate Homebrew tap formula
echo ""
echo "  🍺 Generating Homebrew formula"
DARWIN_ARM64_SHA="$(extract_sha256 "zqk_${VER_NUM}_darwin_arm64.tar.gz")"
DARWIN_AMD64_SHA="$(extract_sha256 "zqk_${VER_NUM}_darwin_amd64.tar.gz")"
LINUX_ARM64_SHA="$(extract_sha256 "zqk_${VER_NUM}_linux_arm64.tar.gz")"
LINUX_AMD64_SHA="$(extract_sha256 "zqk_${VER_NUM}_linux_amd64.tar.gz")"

for sha_val in "$DARWIN_ARM64_SHA" "$DARWIN_AMD64_SHA" "$LINUX_ARM64_SHA" "$LINUX_AMD64_SHA"; do
  if [[ ! "$sha_val" =~ ^[0-9a-fA-F]{64}$ ]]; then
    echo "Error: Invalid or missing SHA256 digest '${sha_val}' when generating Formula/zqk.rb." >&2
    exit 1
  fi
done

mkdir -p "${DIST_DIR}/Formula"
cat <<EOF > "${DIST_DIR}/Formula/zqk.rb"
class Zqk < Formula
  desc "Kernel and orchestration CLI for AI-human hybrid software engineering"
  homepage "https://github.com/zqk-os/zqk"
  version "${VER_NUM}"
  license "Apache-2.0"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/zqk-os/zqk/releases/download/v#{version}/zqk_#{version}_darwin_arm64.tar.gz"
      sha256 "${DARWIN_ARM64_SHA}"
    else
      url "https://github.com/zqk-os/zqk/releases/download/v#{version}/zqk_#{version}_darwin_amd64.tar.gz"
      sha256 "${DARWIN_AMD64_SHA}"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/zqk-os/zqk/releases/download/v#{version}/zqk_#{version}_linux_arm64.tar.gz"
      sha256 "${LINUX_ARM64_SHA}"
    else
      url "https://github.com/zqk-os/zqk/releases/download/v#{version}/zqk_#{version}_linux_amd64.tar.gz"
      sha256 "${LINUX_AMD64_SHA}"
    end
  end

  def install
    if File.exist?("zqk")
      bin.install "zqk"
    else
      bin.install "zqk-community" => "zqk"
    end
  end

  test do
    system "#{bin}/zqk", "--help"
  end
end
EOF


# Synthesize release notes and changelog
echo ""
echo "  📝 Synthesizing release notes and changelog..."
CHANGELOG_FILE="${DIST_DIR}/CHANGELOG.md"
RELEASE_NOTES_FILE="${DIST_DIR}/RELEASE_NOTES.md"

cat <<EOF > "$CHANGELOG_FILE"
# ZQK Community Edition ${VERSION} ChangeLog

Release Date: ${BUILD_DATE}
Commit: ${GIT_COMMIT}

## Highlights
- Standalone clean-tree offline bootstrap and airgap operation
- Automated cross-platform binary distribution and SHA256 checksum manifests
- Strict local token masking and privacy-preserving zero-PII telemetry sanitization
- Developer Certificate of Origin (DCO) sign-off compliance and pre-commit linting gates
- Automated conventional changelog generation and artifact verification
EOF

cat <<EOF > "$RELEASE_NOTES_FILE"
## ZQK Community Edition ${VERSION}

The Zen Quantum Kernel Community Edition.

### Highlights
- Automated release artifact distribution and SHA256 checksum verification
- Multi-arch platform support (macOS Darwin arm64/amd64, Linux arm64/amd64)
- Zero-PII privacy-preserving telemetry guard
- Developer DCO sign-off compliance

### Install

**Homebrew (Recommended):**
\`\`\`bash
brew install zqk-os/tap/zqk
\`\`\`

**Manual Checksum Verification:**
\`\`\`bash
curl -fsSL https://github.com/zqk-os/zqk/releases/download/${VERSION}/checksums.txt | sha256sum -c
\`\`\`
EOF

# Update repo-level Formula if in standard repository tree (and not a dry run)
if [ -d "${REPO_ROOT}/Formula" ] && [ "$DRY_RUN" != "--dry" ]; then
  cp "${DIST_DIR}/Formula/zqk.rb" "${REPO_ROOT}/Formula/zqk.rb"
fi

echo ""
echo "✅ Release artifacts in ${DIST_DIR}/"
ls -lh "$DIST_DIR/"
echo ""
cat "$DIST_DIR/checksums.txt"

# Create GitHub release (unless --dry)
if [ "$DRY_RUN" = "--dry" ]; then
  echo ""
  echo "🏁 Dry run complete. To create the release:"
  echo "   git tag ${VERSION} && git push origin ${VERSION}"
  echo "   gh release create ${VERSION} dist-community/*.tar.gz dist-community/checksums.txt dist-community/Formula/zqk.rb --title 'ZQK Core ${VERSION}' --notes-file -"
  exit 0
fi

HOLD_FILE="${REPO_ROOT}/.zqk/state/remote_hold.json"
if [ -f "$HOLD_FILE" ] && grep -Eq '"hold"[[:space:]]*:[[:space:]]*true' "$HOLD_FILE"; then
  echo "BLOCK: remote_hold=true; refusing GitHub publish. Artifacts are in ${DIST_DIR}." >&2
  echo "Re-run with --dry, or wait for a human-written public_push_ack.json." >&2
  exit 1
fi

echo ""
echo "🚀 Creating GitHub release ${VERSION}..."

# Tag if not already tagged
TAG_NAME="${VERSION}"
if ! git -C "$REPO_ROOT" rev-parse "$TAG_NAME" &>/dev/null; then
  git -C "$REPO_ROOT" tag "$TAG_NAME"
  git -C "$REPO_ROOT" push origin "$TAG_NAME"
fi

RELEASE_ASSETS=(
  "${DIST_DIR}"/*.tar.gz
  "${DIST_DIR}/checksums.txt"
  "${DIST_DIR}/Formula/zqk.rb"
)
[ -f "${DIST_DIR}/checksums.txt.sig" ] && RELEASE_ASSETS+=("${DIST_DIR}/checksums.txt.sig")
[ -f "${DIST_DIR}/checksums.txt.pem" ] && RELEASE_ASSETS+=("${DIST_DIR}/checksums.txt.pem")
[ -f "${DIST_DIR}/openvex.json" ] && RELEASE_ASSETS+=("${DIST_DIR}/openvex.json")
for tgz in "${DIST_DIR}"/*.tgz; do
  [ -f "$tgz" ] && RELEASE_ASSETS+=("$tgz")
done

# Create release with gh CLI
gh release create "$TAG_NAME" \
  "${RELEASE_ASSETS[@]}" \
  --title "ZQK Core ${VERSION}" \
  --notes "## ZQK Core ${VERSION}

The Cellular Knowledge Operating System for autonomous agent swarms.

### Install

**Homebrew (Recommended):**
\`\`\`bash
brew install zqk-os/tap/zqk
\`\`\`

**Manual:** Download the archive for your platform below and verify checksums:
\`\`\`bash
curl -fsSL https://github.com/zqk-os/zqk/releases/download/${TAG_NAME}/checksums.txt | sha256sum -c
\`\`\`

**Build from source:**
\`\`\`bash
git clone https://github.com/zqk-os/zqk && cd zqk && make
\`\`\`
"

echo ""
echo "✅ Release ${VERSION} published: https://github.com/zqk-os/zqk/releases/tag/${TAG_NAME}"

# Deploy static documentation portal to docs.zqk.dev with every release
DEPLOY_DOCS_SCRIPT="${REPO_ROOT}/scripts/open-core/docs-portal/deploy-docs-portal.sh"
if [ -f "$DEPLOY_DOCS_SCRIPT" ]; then
  echo ""
  echo "🌐 [Docs Site] Deploying updated documentation portal to docs.zqk.dev..."
  bash "$DEPLOY_DOCS_SCRIPT"
fi

