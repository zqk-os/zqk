#!/usr/bin/env python3
"""Fail-closed parity guard for sharded CI Race (hot packages) workflow jobs.

Verifies that .github/workflows/ci.yml:
  1. Preserves the required status check aggregator job named "Race (hot packages)"
     depending on both `changes` and `race-hot-packages-shard`.
  2. Covers every required hot package root across the parallel matrix shards.
  3. Maps every Go package under ./pkg/storage/... to exactly one shard with
     zero omissions, zero duplicate coverage, and zero stale storage patterns.
"""

from __future__ import annotations

import argparse
import re
import subprocess
import sys
from collections.abc import Iterable
from pathlib import Path

MODULE_PREFIX = "github.com/zqk-os/zqk/"
REQUIRED_AGGREGATOR_NAME = "Race (hot packages)"
REQUIRED_HOT_ROOTS: tuple[str, ...] = (
    "pkg/observer",
    "pkg/daemon",
    "pkg/agentfeed",
    "pkg/storage",
    "pkg/scheduler",
    "cmd/zqk/callback",
    "pkg/broker",
    "pkg/coordination",
    "pkg/mcp",
    "pkg/concurrency",
    "pkg/circuitbreaker",
    "pkg/validation",
)


def _extract_job_block(ci_text: str, job_id: str) -> str | None:
    pattern = rf"(?m)^  {re.escape(job_id)}:\n(.*?)(?=^  [a-zA-Z0-9_-]+:|\Z)"
    match = re.search(pattern, ci_text, re.S)
    return match.group(1) if match else None


def parse_race_workflow(ci_text: str) -> dict[str, object]:
    """Parse race-hot-packages-shard matrix and race-hot-packages aggregator."""
    shard_block = _extract_job_block(ci_text, "race-hot-packages-shard")
    if shard_block is None:
        raise ValueError(
            "race-hot-packages-shard job not found in .github/workflows/ci.yml"
        )

    agg_block = _extract_job_block(ci_text, "race-hot-packages")
    if agg_block is None:
        raise ValueError(
            "race-hot-packages aggregator job not found in .github/workflows/ci.yml"
        )

    shards: dict[str, list[str]] = {}
    current_shard: str | None = None
    for raw_line in shard_block.splitlines():
        m_shard = re.match(r"^\s*-\s*shard:\s*([a-zA-Z0-9_.-]+)\s*$", raw_line)
        if m_shard:
            current_shard = m_shard.group(1)
            if current_shard in shards:
                raise ValueError(
                    f"duplicate shard name {current_shard!r} in race-hot-packages-shard"
                )
            shards[current_shard] = []
            continue
        m_pkgs = re.match(
            r'^\s*packages:\s*["\']?([^"\']+)["\']?\s*$', raw_line
        )
        if m_pkgs and current_shard is not None:
            shards[current_shard] = m_pkgs.group(1).split()
            current_shard = None

    if not shards:
        raise ValueError(
            "no matrix shards parsed from race-hot-packages-shard job"
        )

    m_name = re.search(r"(?m)^\s{4}name:\s*(.+?)\s*$", agg_block)
    agg_name = m_name.group(1).strip("'\"") if m_name else ""

    m_needs = re.search(r"(?m)^\s{4}needs:\s*\[([^\]]+)\]\s*$", agg_block)
    agg_needs = (
        [item.strip() for item in m_needs.group(1).split(",") if item.strip()]
        if m_needs
        else []
    )

    return {
        "shards": shards,
        "aggregator_name": agg_name,
        "aggregator_needs": agg_needs,
    }


def _pattern_matches_package(pattern: str, pkg_rel: str) -> bool:
    norm = pattern.removeprefix("./")
    if norm.endswith("/..."):
        prefix = norm.removesuffix("/...")
        return pkg_rel == prefix or pkg_rel.startswith(prefix + "/")
    return pkg_rel == norm


def _pattern_covers_root(pattern: str, root_rel: str) -> bool:
    norm = pattern.removeprefix("./")
    if norm.endswith("/..."):
        prefix = norm.removesuffix("/...")
        return prefix == root_rel or root_rel.startswith(prefix + "/")
    return norm == root_rel


def list_storage_packages(root: Path) -> list[str]:
    """Return sorted repo-relative Go package paths under ./pkg/storage/..."""
    raw = subprocess.check_output(
        ["go", "list", "./pkg/storage/..."],
        cwd=root,
        text=True,
    )
    packages: list[str] = []
    for line in raw.splitlines():
        pkg = line.strip()
        if not pkg:
            continue
        if pkg.startswith(MODULE_PREFIX):
            packages.append(pkg.removeprefix(MODULE_PREFIX))
        else:
            packages.append(pkg)
    return sorted(packages)


def verify_race_shards(
    ci_text: str, storage_packages: Iterable[str]
) -> list[str]:
    """Verify CI race shard structure and fail-closed storage package parity."""
    errors: list[str] = []
    try:
        parsed = parse_race_workflow(ci_text)
    except ValueError as exc:
        return [str(exc)]

    agg_name = parsed["aggregator_name"]
    if agg_name != REQUIRED_AGGREGATOR_NAME:
        errors.append(
            f"race-hot-packages aggregator name is {agg_name!r}, "
            f"expected {REQUIRED_AGGREGATOR_NAME!r}"
        )

    agg_needs = parsed["aggregator_needs"]
    for req_need in ("changes", "race-hot-packages-shard"):
        if req_need not in agg_needs:
            errors.append(
                f"race-hot-packages aggregator missing required dependency {req_need!r} "
                f"(found: {agg_needs})"
            )

    shards: dict[str, list[str]] = parsed["shards"]  # type: ignore[assignment]
    all_patterns: list[tuple[str, str]] = []
    for shard_name, patterns in shards.items():
        if not patterns:
            errors.append(f"race shard {shard_name!r} defines zero packages")
        for pat in patterns:
            all_patterns.append((shard_name, pat))

    for hot_root in REQUIRED_HOT_ROOTS:
        if hot_root == "pkg/storage":
            has_storage = any(
                pat.removeprefix("./") == "pkg/storage"
                or pat.removeprefix("./").startswith("pkg/storage/")
                for _, pat in all_patterns
            )
            if not has_storage:
                errors.append(
                    "race-hot-packages-shard omits hot package root 'pkg/storage'"
                )
            continue
        if not any(_pattern_covers_root(pat, hot_root) for _, pat in all_patterns):
            errors.append(
                f"race-hot-packages-shard omits required hot package root {hot_root!r}"
            )

    storage_list = sorted(set(storage_packages))
    storage_patterns = [
        (shard_name, pat)
        for shard_name, pat in all_patterns
        if pat.removeprefix("./") == "pkg/storage"
        or pat.removeprefix("./").startswith("pkg/storage/")
    ]

    for pkg_rel in storage_list:
        matched_shards = [
            f"{shard_name}:{pat}"
            for shard_name, pat in storage_patterns
            if _pattern_matches_package(pat, pkg_rel)
        ]
        if not matched_shards:
            errors.append(
                f"unmapped pkg/storage package missing from race-hot-packages-shard: {pkg_rel}"
            )
        elif len(matched_shards) > 1:
            errors.append(
                f"duplicate pkg/storage package coverage for {pkg_rel}: {', '.join(matched_shards)}"
            )

    for shard_name, pat in storage_patterns:
        if not any(_pattern_matches_package(pat, pkg_rel) for pkg_rel in storage_list):
            errors.append(
                f"stale storage pattern in shard {shard_name!r} matches no pkg/storage package: {pat}"
            )

    return errors


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description="Verify sharded CI Race (hot packages) parity and fail-closed storage coverage."
    )
    parser.add_argument(
        "--root",
        default=".",
        help="Repository root directory (default: current working directory).",
    )
    args = parser.parse_args(argv)
    root = Path(args.root).resolve()
    ci_path = root / ".github" / "workflows" / "ci.yml"
    if not ci_path.is_file():
        print(f"FAIL: missing workflow file at {ci_path}", file=sys.stderr)
        return 1

    ci_text = ci_path.read_text(encoding="utf-8")
    storage_pkgs = list_storage_packages(root)
    errors = verify_race_shards(ci_text, storage_pkgs)
    if errors:
        print("FAIL: CI race-hot-packages shard parity check failed:", file=sys.stderr)
        for err in errors:
            print(f"  - {err}", file=sys.stderr)
        return 1

    parsed = parse_race_workflow(ci_text)
    shards: dict[str, list[str]] = parsed["shards"]  # type: ignore[assignment]
    print(
        f"OK: verified {len(shards)} race shards covering {len(REQUIRED_HOT_ROOTS)} hot roots "
        f"and all {len(storage_pkgs)} pkg/storage packages under aggregator "
        f"{REQUIRED_AGGREGATOR_NAME!r}."
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
