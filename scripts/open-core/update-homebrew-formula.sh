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
TAP_REPO="${HOMEBREW_TAP:-zqk-os/homebrew-tap}"

if ! [[ "${VERSION}" =~ ^[0-9]+\.[0-9]+\.[0-9]+([.-][0-9A-Za-z.-]+)?$ ]]; then
  echo "ERROR: invalid semver tag/version: ${TAG}" >&2
  exit 1
fi

if ! [[ "${TAP_REPO}" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$ ]] || [[ "${TAP_REPO}" == *".."* ]]; then
  echo "ERROR: invalid HOMEBREW_TAP repo slug: ${TAP_REPO}" >&2
  exit 1
fi

if [ ! -f "${CHECKSUMS_FILE}" ]; then
  echo "ERROR: checksums file not found: ${CHECKSUMS_FILE}" >&2
  exit 1
fi

extract_unique_sha() {
  local suffix="$1"
  local matches
  matches=$(awk -v sfx="${suffix}" '
    {
      fname = $2
      sub(/^\*/, "", fname)
      if (fname ~ ("^zqk_" sfx "$") || fname ~ ("_" sfx "$")) {
        print $1
      }
    }
  ' "${CHECKSUMS_FILE}")
  local count
  count=$(printf '%s\n' "${matches}" | sed '/^$/d' | wc -l | tr -d ' ')
  if [ "${count}" -ne 1 ]; then
    echo "ERROR: expected exactly 1 checksum entry matching *_${suffix} in ${CHECKSUMS_FILE}, found ${count}" >&2
    exit 1
  fi
  printf '%s' "${matches}"
}

SHA_DARWIN_ARM64=$(extract_unique_sha "darwin_arm64\\.tar\\.gz")
SHA_DARWIN_AMD64=$(extract_unique_sha "darwin_amd64\\.tar\\.gz")
SHA_LINUX_ARM64=$(extract_unique_sha "linux_arm64\\.tar\\.gz")
SHA_LINUX_AMD64=$(extract_unique_sha "linux_amd64\\.tar\\.gz")

for name in SHA_DARWIN_ARM64 SHA_DARWIN_AMD64 SHA_LINUX_ARM64 SHA_LINUX_AMD64; do
  val="${!name}"
  if ! [[ "${val}" =~ ^[0-9a-fA-F]{64}$ ]]; then
    echo "ERROR: invalid SHA-256 digest for ${name} in ${CHECKSUMS_FILE}: ${val}" >&2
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
    bin.install_symlink "zqk" => "zgrep"
  end

  def caveats
    <<~EOS
      To initialize the OS/arch-scoped binary store (~/.zqk/<os>-<arch>/bin)
      and active ~/.zqk/bin symlink, run:
        zqk system upgrade

      Add ~/.zqk/bin to your PATH to use the active OS/arch binary store:
        export PATH="\$HOME/.zqk/bin:\$PATH"
    EOS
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
