#!/bin/bash
set -euo pipefail

REPO_ROOT="$(cd -P "$(dirname "$0")/../.." && pwd)"
ZQK_BIN="${ZQK_BIN:-$REPO_ROOT/bin/zqk}"
if [ ! -x "$ZQK_BIN" ]; then
    echo "Error: executable ZQK binary not found at $ZQK_BIN" >&2
    exit 1
fi

MANIFEST_DIR="${REPO_ROOT}/scripts/open-core/sku-overlay/config"
MANIFEST_FILE="${MANIFEST_DIR}/community-capabilities.yaml"

mkdir -p "$MANIFEST_DIR"
TMP_FILE="$(mktemp "${MANIFEST_DIR}/.community-capabilities.yaml.tmp.XXXXXX")"
trap 'rm -f "$TMP_FILE"' EXIT HUP INT TERM

cat <<INNEREOF > "$TMP_FILE"
# Auto-generated from binary introspection. Do not edit manually.
# Regenerate: ./scripts/open-core/generate-sku-manifest.sh
sku: community
generated_at: $(date -u +"%Y-%m-%dT%H:%M:%SZ")
top_level_commands:
INNEREOF

"$ZQK_BIN" --help | awk '
/^Getting Started:/, /^Additional Commands:/ {
    if ($0 ~ /^  [a-z-]/) {
        cmd = $1
        sub(/^  [^ ]+ +/, "")
        print cmd "|" $0
    }
}' | while IFS='|' read -r cmd desc; do
    escaped_desc="${desc//\\/\\\\}"
    escaped_desc="${escaped_desc//\"/\\\"}"
    printf '  - name: %s\n' "$cmd" >> "$TMP_FILE"
    printf '    description: "%s"\n' "$escaped_desc" >> "$TMP_FILE"
    if [[ "$cmd" == "auth" || "$cmd" == "system" || "$cmd" == "agent" || "$cmd" == "mcp" ]]; then
        printf '    subcommands:\n' >> "$TMP_FILE"
        "$ZQK_BIN" "$cmd" --help | awk '
        /^Available Commands:/, /^(Global )?Flags:/ {
            if ($0 ~ /^  [a-z-]/) {
                print "      - " $1
            }
        }' >> "$TMP_FILE"
    fi
done

chmod 0644 "$TMP_FILE"
mv -f "$TMP_FILE" "$MANIFEST_FILE"
echo "Generated $MANIFEST_FILE"
