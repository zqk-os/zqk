#!/usr/bin/env bash
set -euo pipefail

# Atomically updates zqk-os/homebrew-tap Formula/zqk.rb from a GoReleaser checksums file.
# Usage:
#   scripts/update-homebrew-formula.sh <tag> <checksums_file> [--dry-run]
#
# Environment:
#   GH_TOKEN        GitHub token with contents:write on zqk-os/homebrew-tap (required unless --dry-run)
#   HOMEBREW_TAP    Target repo slug (default: zqk-os/homebrew-tap)

if [ "$#" -lt 2 ]; then
  echo "Usage: $0 <tag> <checksums_file> [--dry-run]" >&2
  exit 1
fi

TAG="$1"
CHECKSUMS_FILE="$2"
DRY_RUN="false"
if [ "${3:-}" = "--dry-run" ]; then
  DRY_RUN="true"
fi

VERSION="${TAG#v}"
if [[ ! "${VERSION}" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "ERROR: invalid semver tag: ${TAG}" >&2
  exit 1
fi
TAP_REPO="${HOMEBREW_TAP:-zqk-os/homebrew-tap}"

if [ ! -f "${CHECKSUMS_FILE}" ]; then
  echo "ERROR: checksums file not found: ${CHECKSUMS_FILE}" >&2
  exit 1
fi

extract_sha() {
  local target_suffix="$1"
  local exact="zqk_${VERSION}_${target_suffix}"
  local sha
  sha=$(awk -v exact="${exact}" '$2 == exact || $2 ~ ("/" exact "$") {print $1; exit}' "${CHECKSUMS_FILE}")
  if [ -z "${sha}" ]; then
    sha=$(awk -v suf="${target_suffix}" '$2 ~ (suf "$") {print $1; exit}' "${CHECKSUMS_FILE}")
  fi
  printf '%s' "${sha}"
}

SHA_DARWIN_ARM64=$(extract_sha "darwin_arm64.tar.gz")
SHA_DARWIN_AMD64=$(extract_sha "darwin_amd64.tar.gz")
SHA_LINUX_ARM64=$(extract_sha "linux_arm64.tar.gz")
SHA_LINUX_AMD64=$(extract_sha "linux_amd64.tar.gz")

for name in SHA_DARWIN_ARM64 SHA_DARWIN_AMD64 SHA_LINUX_ARM64 SHA_LINUX_AMD64; do
  val="${!name}"
  if [ -z "${val}" ]; then
    echo "ERROR: missing ${name} in ${CHECKSUMS_FILE}" >&2
    exit 1
  fi
  if [[ ! "${val}" =~ ^[0-9a-fA-F]{64}$ ]]; then
    echo "ERROR: invalid SHA256 for ${name}: ${val}" >&2
    exit 1
  fi
done

FORMULA=$(cat <<EOF
class Zqk < Formula
  desc "Kernel and orchestration CLI for AI-human hybrid software engineering"
  homepage "https://zqk.dev"
  version "${VERSION}"
  license "Apache-2.0"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/zqk-os/zqk/releases/download/v#{version}/zqk_#{version}_darwin_arm64.tar.gz"
      sha256 "${SHA_DARWIN_ARM64}"
    else
      url "https://github.com/zqk-os/zqk/releases/download/v#{version}/zqk_#{version}_darwin_amd64.tar.gz"
      sha256 "${SHA_DARWIN_AMD64}"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/zqk-os/zqk/releases/download/v#{version}/zqk_#{version}_linux_arm64.tar.gz"
      sha256 "${SHA_LINUX_ARM64}"
    else
      url "https://github.com/zqk-os/zqk/releases/download/v#{version}/zqk_#{version}_linux_amd64.tar.gz"
      sha256 "${SHA_LINUX_AMD64}"
    end
  end

  def install
    bin.install "zqk"
  end

  test do
    system "#{bin}/zqk", "--help"
  end
end
EOF
)

if [ "${DRY_RUN}" = "true" ]; then
  printf '%s\n' "${FORMULA}"
  exit 0
fi

CURRENT_SHA=$(gh api "repos/${TAP_REPO}/contents/Formula/zqk.rb" --jq '.sha')
ENCODED=$(printf '%s\n' "${FORMULA}" | base64 | tr -d '\n')

gh api -X PUT "repos/${TAP_REPO}/contents/Formula/zqk.rb" \
  -f message="chore(formula): bump zqk to ${TAG}" \
  -f content="${ENCODED}" \
  -f sha="${CURRENT_SHA}" \
  --jq '{commit: .commit.sha, path: .content.path}'
