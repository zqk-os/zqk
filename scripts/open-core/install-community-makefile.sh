#!/bin/sh
# Install the community Makefile over dest/Makefile.
# Studio keeps its full Makefile; this SKU template is renamed only in exports.
set -eu

DEST=${1:-}
if [ -z "$DEST" ] || [ ! -d "$DEST" ]; then
  echo "usage: $0 <dest-root>" >&2
  exit 2
fi
DEST=$(CDPATH= cd -P -- "$DEST" && pwd)
HOME_REAL=""
if [ -n "${HOME:-}" ] && [ -d "$HOME" ]; then
  HOME_REAL=$(CDPATH= cd -P -- "$HOME" && pwd)
fi
if [ "$DEST" = "/" ] || { [ -n "$HOME_REAL" ] && [ "$DEST" = "$HOME_REAL" ]; }; then
  echo "REFUSE: refusing to install Makefile into protected directory: $DEST" >&2
  exit 2
fi
HERE=$(CDPATH= cd -P -- "$(dirname "$0")" && pwd)
SRC="$HERE/Makefile.community"
if [ ! -f "$SRC" ]; then
  echo "REFUSE: missing $SRC" >&2
  exit 2
fi
cp "$SRC" "$DEST/Makefile"
echo "Installed community Makefile from $SRC"
