#!/usr/bin/env python3
"""Compute deterministic SHA-256 input hashes for CI stages.

Each stage hashes the exact set of repository files and directories that affect
its verification outcome. Matching hashes allow pull-request CI runs to reuse
pass receipts from prior verified runs unless force_run is requested.
"""

import argparse
import hashlib
import os
import sys
from pathlib import Path

SKIP_DIRS = frozenset({".git", "bin", "node_modules", "__pycache__"})

BUILD_AND_INTEGRATION_INPUTS = (
    ".github/workflows/ci.yml",
    "go.mod",
    "go.sum",
    "Makefile",
    "cmd",
    "pkg",
    "internal",
    "config",
    "scripts/build-bootstrap-archive.sh",
    "scripts/open-core/brand-env-prefix.sh",
    "scripts/open-core/verify-bootstrap-portable.sh",
    "scripts/open-core/test-public-release-gates.sh",
)

STAGE_INPUTS = {
    "lint-and-format": (
        ".github/workflows/ci.yml",
        "go.mod",
        "go.sum",
        ".golangci.yml",
        "Makefile",
        "config/gates.yaml",
        "cmd",
        "pkg",
        "internal",
        "scripts",
        "docs",
    ),
    "race-hot-packages": (
        ".github/workflows/ci.yml",
        "go.mod",
        "go.sum",
        "cmd/zqk/callback",
        "pkg/concurrency",
        "pkg/circuitbreaker",
        "pkg/mcp",
        "pkg",
        "internal",
    ),
    "build": BUILD_AND_INTEGRATION_INPUTS,
    "integration-tests": BUILD_AND_INTEGRATION_INPUTS,
}


def collect_paths(root: Path, inputs: tuple[str, ...]) -> list[Path]:
    """Collect all regular files and symlinks under the given relative inputs."""
    root = root.resolve()
    collected: dict[str, Path] = {}
    for rel_input in inputs:
        target = root / rel_input
        if not target.exists() and not target.is_symlink():
            continue
        if target.is_symlink() or target.is_file():
            rel = target.relative_to(root).as_posix()
            collected[rel] = target
            continue
        if target.is_dir():
            for dirpath, dirnames, filenames in os.walk(target):
                dirnames[:] = sorted(d for d in dirnames if d not in SKIP_DIRS)
                base = Path(dirpath)
                for name in sorted(filenames):
                    entry = base / name
                    rel = entry.relative_to(root).as_posix()
                    collected[rel] = entry
    return [collected[key] for key in sorted(collected)]


def stage_hash(root: Path, stage: str) -> str:
    """Return the hex SHA-256 digest for the given stage under root."""
    if stage not in STAGE_INPUTS:
        valid = ", ".join(sorted(STAGE_INPUTS))
        raise ValueError(f"unknown stage {stage!r}; expected one of: {valid}")
    root = root.resolve()
    digest = hashlib.sha256()
    for entry in collect_paths(root, STAGE_INPUTS[stage]):
        rel = entry.relative_to(root).as_posix()
        digest.update(rel.encode("utf-8"))
        digest.update(b"\0")
        if entry.is_symlink():
            digest.update(b"symlink\0")
            digest.update(os.readlink(entry).encode("utf-8"))
        else:
            digest.update(b"file\0")
            digest.update(entry.read_bytes())
        digest.update(b"\0")
    return digest.hexdigest()


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Compute deterministic SHA-256 input hash for a CI stage."
    )
    parser.add_argument(
        "stage",
        choices=sorted(STAGE_INPUTS),
        help="CI stage name to hash.",
    )
    parser.add_argument(
        "--root",
        default=".",
        help="Repository root directory (default: current working directory).",
    )
    args = parser.parse_args(argv)
    sys.stdout.write(stage_hash(Path(args.root), args.stage) + "\n")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
