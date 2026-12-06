#!/bin/sh
# Rewrite a bounded community export from Studio's private source module to the
# public module identity. This script refuses a tree that still contains Studio.
set -eu

DEST=${1:-}
if [ -z "$DEST" ] || [ ! -d "$DEST" ]; then
	echo "usage: $0 <community-export-root>" >&2
	exit 2
fi
DEST=$(CDPATH= cd -P -- "$DEST" && pwd)
HOME_REAL=""
if [ -n "${HOME:-}" ] && [ -d "$HOME" ]; then
	HOME_REAL=$(CDPATH= cd -P -- "$HOME" && pwd)
fi
if [ "$DEST" = "/" ] || { [ -n "$HOME_REAL" ] && [ "$DEST" = "$HOME_REAL" ]; }; then
	echo "REFUSE: refusing to rewrite module paths in protected directory: $DEST" >&2
	exit 2
fi

if [ -e "$DEST/cmd/zqk-admin" ]; then
	echo "REFUSE: destination still contains cmd/zqk-admin; not a bounded community export" >&2
	exit 2
fi

python3 - "$DEST" <<'PY'
import os
import pathlib
import sys

root = pathlib.Path(sys.argv[1])
old = "github.com/lanceman/zqk"
new = "github.com/zqk-os/zqk"
skip_dirs = {".git", "vendor"}

for dirpath, dirnames, filenames in os.walk(root, followlinks=False):
    current = pathlib.Path(dirpath)
    dirnames[:] = [
        name
        for name in dirnames
        if name not in skip_dirs
        and not current.joinpath(name).is_symlink()
        and current.joinpath(name) != root.joinpath(".zqk", "process")
    ]
    for name in filenames:
        if name.startswith("._"):
            continue
        path = current / name
        if path.is_symlink():
            continue
        if name != "go.mod" and path.suffix != ".go":
            continue
        data = path.read_text(encoding="utf-8")
        rewritten = data.replace(old, new)
        if rewritten != data:
            path.write_text(rewritten, encoding="utf-8")
PY

if ! grep -Fqx 'module github.com/zqk-os/zqk' "$DEST/go.mod"; then
	echo "community module rewrite did not produce github.com/zqk-os/zqk" >&2
	exit 1
fi
