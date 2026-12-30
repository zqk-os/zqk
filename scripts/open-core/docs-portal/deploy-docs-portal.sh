#!/usr/bin/env bash
# deploy-docs-portal.sh — Compile and deploy static documentation portal from ZQK Core to zqk-os/zqk-docs (docs.zqk.dev)
#
# Usage:
#   ./scripts/deploy-docs-portal.sh [--dry-run]
#

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
DRY_RUN=0
PORTAL_MODE="--public-curated"
for arg in "$@"; do
  case "${arg}" in
    --dry-run)
      DRY_RUN=1
      echo "🔍 [DRY RUN] Will generate and verify portal without pushing to remote."
      ;;
    --full-internal)
      PORTAL_MODE="--full-internal"
      ;;
    --public-curated)
      PORTAL_MODE="--public-curated"
      ;;
  esac
done

if [[ "${DRY_RUN}" -eq 0 && "${GITHUB_ACTIONS:-}" == "true" && -z "${DOCS_PAT:-}" ]]; then
  echo "ERROR: DOCS_PAT is required to publish docs.zqk.dev from GitHub Actions. GITHUB_TOKEN cannot write zqk-os/zqk-docs. Configure RELEASE_PUBLISH_TOKEN or DOCS_DEPLOY_TOKEN." >&2
  exit 1
fi

AUTO_BUILD_DIR=0
if [[ -z "${BUILD_DIR:-}" ]]; then
  BUILD_DIR="$(mktemp -d "${TMPDIR:-/tmp}/zqk-docs-build.XXXXXX")"
  AUTO_BUILD_DIR=1
fi
cleanup_build_dir() {
  if [[ "${AUTO_BUILD_DIR}" -eq 1 && "${DRY_RUN}" -eq 0 && -n "${BUILD_DIR:-}" ]]; then
    rm -rf "${BUILD_DIR}"
  fi
}
trap cleanup_build_dir EXIT

DOCS_REPO="${DOCS_REPO:-git@github.com:zqk-os/zqk-docs.git}"
AUTH_TOKEN=""
if [[ -n "${DOCS_PAT:-}" ]]; then
  AUTH_TOKEN="${DOCS_PAT}"
  DOCS_REPO="https://github.com/zqk-os/zqk-docs.git"
fi
DOCS_REPO_DISPLAY="$(printf '%s' "${DOCS_REPO}" | sed -E 's#(https?://)[^/@]+@#\1***@#g')"
CUSTOM_DOMAIN="docs.zqk.dev"

validate_build_dir() {
  local target="$1"
  if [[ -z "${target}" ]]; then
    echo "ERROR: BUILD_DIR must not be empty" >&2
    exit 1
  fi
  local norm="${target%/}"
  [[ -z "${norm}" ]] && norm="/"
  local home_norm="${HOME%/}"
  local repo_norm="${REPO_ROOT%/}"
  if [[ "${norm}" == "/" || "${norm}" == "${home_norm}" || "${norm}" == "${repo_norm}" ]]; then
    echo "ERROR: refusing destructive rm -rf on protected path: ${target}" >&2
    exit 1
  fi
  case "${repo_norm}/" in
    "${norm}/"*)
      echo "ERROR: refusing destructive rm -rf on repository ancestor: ${target}" >&2
      exit 1
      ;;
  esac
}

echo "🛡️ [0/4] Executing zqk-vet documentation scrutiny & quality gate..."
if [[ -x "${REPO_ROOT}/bin/zqk-vet" ]]; then
  "${REPO_ROOT}/bin/zqk-vet" -suite docs
fi

echo "🚀 [1/4] Generating static documentation portal into ${BUILD_DIR} from ZQK Core..."
validate_build_dir "${BUILD_DIR}"
rm -rf "${BUILD_DIR}"
python3 "${SCRIPT_DIR}/generate_docs_portal.py" "${PORTAL_MODE}" "${BUILD_DIR}"

echo "⚙️ [2/4] Injecting GitHub Pages CNAME and .nojekyll markers..."
echo "${CUSTOM_DOMAIN}" > "${BUILD_DIR}/CNAME"
touch "${BUILD_DIR}/.nojekyll"

DOC_COUNT=$(find "${BUILD_DIR}" -name "*.html" | wc -l | tr -d ' ')
echo "✅ Compiled ${DOC_COUNT} HTML documentation pages."

if [[ "${DRY_RUN}" -eq 1 ]]; then
  echo "🏁 [DRY RUN COMPLETE] Portal verified at ${BUILD_DIR}."
  exit 0
fi

echo "📦 [3/4] Preparing Git deployment to ${DOCS_REPO_DISPLAY} (main)..."
cd "${BUILD_DIR}"
BUILD_DIR="$(pwd -P)"
cd "${BUILD_DIR}"
git init -b main
git config user.name "zqk-bot"
git config user.email "support@zqkos.com"
git add -A

COMMIT_SHA=$(git -C "${REPO_ROOT}" rev-parse --short HEAD 2>/dev/null || echo "core")
git commit -m "docs: publish canonical open-core documentation portal [commit ${COMMIT_SHA}]"

git remote add origin "${DOCS_REPO}"

echo "📡 [4/4] Pushing to ${DOCS_REPO_DISPLAY}..."
if [[ -n "${AUTH_TOKEN}" ]]; then
  AUTH_HEADER="AUTHORIZATION: basic $(printf 'x-access-token:%s' "${AUTH_TOKEN}" | base64 | tr -d '\r\n')"
  git -c "http.extraheader=${AUTH_HEADER}" push --force origin main
else
  git push --force origin main
fi

echo "✨ Open-Core Documentation portal successfully published to https://${CUSTOM_DOMAIN}"
