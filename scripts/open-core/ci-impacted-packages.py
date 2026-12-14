#!/usr/bin/env python3
"""Select whether a unit-test suite must run for a pull-request diff.

Uses ``go list -deps -test`` (import graph) over the suite package patterns so
only suites whose packages or dependencies changed execute a full/smoke run.
Non-impacted suites should be marked as explicit success skips in CI.

Fail-closed: missing base SHA, git/go failures, or changes to go.mod / go.sum /
ci.yml / this selector force ``impacted=true``.
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
from pathlib import Path

# Paths that invalidate every unit suite when touched.
FORCE_ALL_PREFIXES = (
    "go.mod",
    "go.sum",
    ".github/workflows/ci.yml",
    "scripts/open-core/suite-source-hash.py",
    "scripts/open-core/ci-impacted-packages.py",
)

SKIP_DIR_NAMES = frozenset({".git", "bin", "node_modules", "__pycache__"})


def _run(cmd: list[str], cwd: Path) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        cmd,
        cwd=cwd,
        check=False,
        capture_output=True,
        text=True,
    )


def changed_files(root: Path, base_sha: str) -> list[str] | None:
    """Return paths changed between base_sha and HEAD, or None on failure."""
    if not base_sha.strip():
        return None
    probe = _run(["git", "cat-file", "-e", f"{base_sha}^{{commit}}"], root)
    if probe.returncode != 0:
        _run(["git", "fetch", "--no-tags", "origin", base_sha], root)
    diff = _run(
        ["git", "-c", "core.quotepath=false", "diff", "--name-only", base_sha, "HEAD"],
        root,
    )
    if diff.returncode != 0:
        return None
    return [line.strip() for line in diff.stdout.splitlines() if line.strip()]


def forces_all_suites(files: list[str]) -> bool:
    for rel in files:
        for prefix in FORCE_ALL_PREFIXES:
            if rel == prefix or rel.startswith(prefix + "/"):
                return True
    return False


def suite_dep_dirs(root: Path, packages: list[str]) -> list[Path] | None:
    """Directories covering suite packages and their test-aware deps."""
    if not packages:
        return None
    listing = _run(
        [
            "go",
            "list",
            "-deps",
            "-test",
            "-f",
            "{{if not .Standard}}{{.Dir}}{{end}}",
            *packages,
        ],
        root,
    )
    if listing.returncode != 0:
        return None
    root = root.resolve()
    dirs: list[Path] = []
    for line in listing.stdout.splitlines():
        raw = line.strip()
        if not raw:
            continue
        path = Path(raw).resolve()
        try:
            path.relative_to(root)
        except ValueError:
            continue
        if any(part in SKIP_DIR_NAMES for part in path.parts):
            continue
        dirs.append(path)
    return dirs


def path_under_any(root: Path, rel: str, dirs: list[Path]) -> bool:
    candidate = (root / rel).resolve()
    for directory in dirs:
        try:
            candidate.relative_to(directory)
            return True
        except ValueError:
            continue
        # Also treat exact directory match (unlikely for files).
    return False


def evaluate_impact(
    root: Path,
    packages: list[str],
    *,
    base_sha: str = "",
    force: bool = False,
    files: list[str] | None = None,
) -> tuple[bool, str]:
    """Return (impacted, reason)."""
    if force:
        return True, "force=true"
    if files is None:
        if not base_sha.strip():
            return True, "missing base SHA; failing safe to full suite"
        files = changed_files(root, base_sha)
        if files is None:
            return True, "git diff failed; failing safe to full suite"
    if not files:
        return True, "empty changed-file set; failing safe to full suite"
    if forces_all_suites(files):
        return True, "go.mod/go.sum/ci.yml/impact scripts changed"
    deps = suite_dep_dirs(root, packages)
    if deps is None:
        return True, "go list -deps -test failed; failing safe to full suite"
    if not deps:
        return True, "suite resolved zero dependency dirs; failing safe"
    root = root.resolve()
    hits = [rel for rel in files if path_under_any(root, rel, deps)]
    if hits:
        sample = ", ".join(hits[:5])
        more = "" if len(hits) <= 5 else f" (+{len(hits) - 5} more)"
        return True, f"suite import graph intersects changed paths: {sample}{more}"
    return False, "no changed paths under suite packages or their test deps"


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Decide whether a CI unit-test suite is impacted by a diff."
    )
    parser.add_argument(
        "--root",
        default=".",
        help="Repository root (default: cwd).",
    )
    parser.add_argument(
        "--base-sha",
        default="",
        help="Git SHA to diff against HEAD (pull_request base).",
    )
    parser.add_argument(
        "--suite",
        default="",
        help="Suite name (for logs / JSON only).",
    )
    parser.add_argument(
        "--force",
        action="store_true",
        help="Always report impacted=true.",
    )
    parser.add_argument(
        "--format",
        choices=("github-output", "json", "text"),
        default="github-output",
        help="Output format (default: github-output).",
    )
    parser.add_argument(
        "packages",
        nargs="*",
        help="Suite package patterns (same args as go test / suite-source-hash).",
    )
    args = parser.parse_args(argv)
    packages = [pkg for pkg in args.packages if pkg.strip() and pkg.strip() != "--"]
    if not packages:
        print("ci-impacted-packages: no packages", file=sys.stderr)
        return 2

    impacted, reason = evaluate_impact(
        Path(args.root),
        packages,
        base_sha=args.base_sha,
        force=args.force,
    )
    payload = {
        "suite": args.suite,
        "impacted": impacted,
        "reason": reason,
        "packages": packages,
    }
    if args.format == "json":
        json.dump(payload, sys.stdout, indent=2, sort_keys=True)
        sys.stdout.write("\n")
    elif args.format == "text":
        flag = "true" if impacted else "false"
        sys.stdout.write(f"{args.suite or 'suite'}: impacted={flag} ({reason})\n")
    else:
        # github-output
        sys.stdout.write(f"impacted={'true' if impacted else 'false'}\n")
        # Multiline-safe reason for step summaries / debugging.
        sys.stdout.write(f"reason={reason}\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
