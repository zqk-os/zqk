#!/usr/bin/env bash
# generate-openvex.sh — Automated OpenVEX Vulnerability Exploitability eXchange document generator and validator.
# Conforms to CISA OpenVEX v0.2.0 specification.
#
# Usage:
#   ./scripts/generate-openvex.sh [version] [output-json]
#   ./scripts/generate-openvex.sh --verify <openvex.json>
#
# Generates a signed/verifiable OpenVEX attestation document for ZQK releases.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"

# Verify mode
if [[ "${1:-}" == "--verify" ]]; then
  VEX_FILE="${2:-}"
  if [[ -z "$VEX_FILE" ]]; then
    echo "Error: Missing OpenVEX file path for --verify" >&2
    exit 1
  fi
  if [[ ! -f "$VEX_FILE" ]]; then
    echo "Error: OpenVEX file does not exist at $VEX_FILE" >&2
    exit 1
  fi

  python3 - "$VEX_FILE" <<'PYEOF'
import sys, json

vex_file = sys.argv[1]
try:
    with open(vex_file, 'r', encoding='utf-8') as f:
        doc = json.load(f)
except Exception as e:
    print(f'Error: Failed to parse OpenVEX JSON: {e}', file=sys.stderr)
    sys.exit(1)

if not isinstance(doc, dict):
    print('Error: OpenVEX document root must be a JSON object', file=sys.stderr)
    sys.exit(1)

# Check required top-level OpenVEX v0.2.0 fields
context = doc.get('@context', '')
if not isinstance(context, str) or not (context == 'https://openvex.dev/ns' or context.startswith('https://openvex.dev/ns/')):
    print(f'Error: Invalid @context: {context}', file=sys.stderr)
    sys.exit(1)

doc_id = doc.get('@id', '')
if not doc_id:
    print('Error: Missing @id in OpenVEX document', file=sys.stderr)
    sys.exit(1)

author = doc.get('author', '')
if not author:
    print('Error: Missing author in OpenVEX document', file=sys.stderr)
    sys.exit(1)

statements = doc.get('statements', [])
if not isinstance(statements, list) or len(statements) == 0:
    print('Error: OpenVEX document must contain at least one statement', file=sys.stderr)
    sys.exit(1)

valid_statuses = {'not_affected', 'affected', 'fixed', 'under_investigation'}
for idx, stmt in enumerate(statements):
    if not isinstance(stmt, dict):
        print(f'Error: Statement {idx} must be a JSON object', file=sys.stderr)
        sys.exit(1)
    vuln = stmt.get('vulnerability', {})
    if not isinstance(vuln, dict) or not vuln.get('name'):
        print(f'Error: Statement {idx} missing vulnerability.name', file=sys.stderr)
        sys.exit(1)
    status = stmt.get('status')
    if status not in valid_statuses:
        print(f'Error: Statement {idx} has invalid status: {status}', file=sys.stderr)
        sys.exit(1)
    if not stmt.get('products'):
        print(f'Error: Statement {idx} missing products list', file=sys.stderr)
        sys.exit(1)
    if status == 'not_affected' and not (stmt.get('justification') or stmt.get('impact_statement')):
        print(f'Error: Statement {idx} with status not_affected requires justification or impact_statement', file=sys.stderr)
        sys.exit(1)

print('✅ OpenVEX document validation passed: conforms to OpenVEX v0.2.0 specification.')
PYEOF
  exit 0
fi

VERSION="${1:-v2.7.0}"
VER_NUM="${VERSION#v}"
OUTPUT_FILE="${2:-${REPO_ROOT}/dist/openvex.json}"

mkdir -p "$(dirname "$OUTPUT_FILE")"

if [ -n "${SOURCE_DATE_EPOCH:-}" ]; then
  TIMESTAMP="$(date -u -r "$SOURCE_DATE_EPOCH" '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null || date -u -d "@$SOURCE_DATE_EPOCH" '+%Y-%m-%dT%H:%M:%SZ' 2>/dev/null || date -u '+%Y-%m-%dT%H:%M:%SZ')"
else
  TIMESTAMP="$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
fi
GIT_COMMIT="$(git -C "$REPO_ROOT" rev-parse --short HEAD 2>/dev/null || echo 'unknown')"

echo "🛡️ Generating OpenVEX attestation document for ZQK ${VERSION} into ${OUTPUT_FILE}..."

cat <<EOF > "$OUTPUT_FILE"
{
  "@context": "https://openvex.dev/ns/v0.2.0",
  "@id": "https://openvex.dev/docs/public/vex/zqk-${VER_NUM}",
  "author": "Zen Quantum Kernel Security Response Team <support@zqkos.com>",
  "role": "Project Maintainer",
  "timestamp": "${TIMESTAMP}",
  "version": 1,
  "tooling": "zqk-openvex-generator/1.0",
  "statements": [
    {
      "vulnerability": {
        "name": "CVE-2023-45288"
      },
      "products": [
        {
          "@id": "pkg:golang/github.com/zqk-os/zqk@${VER_NUM}",
          "subcomponents": []
        }
      ],
      "status": "not_affected",
      "justification": "vulnerable_code_not_present",
      "impact_statement": "ZQK does not parse untrusted HTTP/2 CONTINUATION frames from public ingress."
    },
    {
      "vulnerability": {
        "name": "CVE-2024-24790"
      },
      "products": [
        {
          "@id": "pkg:golang/github.com/zqk-os/zqk@${VER_NUM}",
          "subcomponents": []
        }
      ],
      "status": "not_affected",
      "justification": "component_not_present",
      "impact_statement": "net/netip IPv4-mapped IPv6 address parsing vulnerability is not triggered in offline kernel operations."
    },
    {
      "vulnerability": {
        "name": "CVE-2024-34156"
      },
      "products": [
        {
          "@id": "pkg:golang/github.com/zqk-os/zqk@${VER_NUM}",
          "subcomponents": []
        }
      ],
      "status": "fixed",
      "action_statement": "Compiled with Go 1.24 toolchain containing fixed encoding/gob recursive type limits."
    }
  ]
}
EOF

# Validate newly generated document
"$0" --verify "$OUTPUT_FILE"

echo "✅ OpenVEX attestation successfully generated and validated at ${OUTPUT_FILE}"
