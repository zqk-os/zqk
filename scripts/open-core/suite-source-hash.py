#!/usr/bin/env python3
"""Hash the source a unit-test suite verifies.

The hash covers the suite's packages, their in-module dependencies, go.mod,
go.sum, and the CI workflow. Kernel process data under ``.zqk`` is excluded so
local agent/runtime churn cannot invalidate suite pass-receipt caches.
A matching hash means a later run can compile-smoke the suite and reuse the
coverage profile from the last full run.
"""

import hashlib
import subprocess
import sys
from pathlib import Path

SKIP_DIRS = {".git", "bin", "node_modules", ".zqk"}


def module_dirs(root, packages):
    listing = subprocess.run(
        ["go", "list", "-deps", "-f", "{{if not .Standard}}{{.Dir}}{{end}}", *packages],
        cwd=root,
        check=True,
        capture_output=True,
        text=True,
    )
    dirs = []
    for line in listing.stdout.splitlines():
        raw = line.strip()
        if not raw:
            continue
        path = Path(raw).resolve()
        try:
            path.relative_to(root)
        except ValueError:
            continue
        if any(part in SKIP_DIRS for part in path.parts):
            continue
        dirs.append(path)
    return dirs


def kept_roots(dirs):
    ordered = sorted(set(dirs), key=lambda path: (len(path.parts), path.as_posix()))
    kept = []
    for path in ordered:
        if any(path == earlier or earlier in path.parents for earlier in kept):
            continue
        kept.append(path)
    return kept


def files_under(root, directory):
    if directory == root:
        return [path for path in root.glob("*.go") if path.is_file()]
    found = []
    for path in directory.rglob("*"):
        if not path.is_file():
            continue
        if any(part in SKIP_DIRS for part in path.parts):
            continue
        found.append(path)
    return found


def source_hash(root, packages):
    root = root.resolve()
    files = []
    for directory in kept_roots(module_dirs(root, packages)):
        files.extend(files_under(root, directory))
    for name in ("go.mod", "go.sum", ".github/workflows/ci.yml"):
        path = root / name
        if path.is_file():
            files.append(path)
    digest = hashlib.sha256()
    seen = set()
    for path in sorted(set(files), key=lambda item: item.relative_to(root).as_posix()):
        rel = path.relative_to(root).as_posix()
        if rel in seen:
            continue
        seen.add(rel)
        digest.update(rel.encode())
        digest.update(b"\0")
        digest.update(path.read_bytes())
        digest.update(b"\0")
    return digest.hexdigest()


def main():
    packages = [arg for arg in sys.argv[1:] if arg.strip()]
    if not packages:
        sys.exit("suite-source-hash: no packages")
    sys.stdout.write(source_hash(Path("."), packages) + "\n")


if __name__ == "__main__":
    main()
