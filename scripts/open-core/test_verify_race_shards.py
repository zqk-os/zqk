#!/usr/bin/env python3
"""Unit tests for scripts/open-core/verify-race-shards.py."""

from __future__ import annotations

import importlib.util
import unittest
from pathlib import Path

SCRIPT_PATH = Path(__file__).resolve().parent / "verify-race-shards.py"
REPO_ROOT = Path(__file__).resolve().parent.parent.parent
CI_YML_PATH = REPO_ROOT / ".github" / "workflows" / "ci.yml"

SPEC = importlib.util.spec_from_file_location("verify_race_shards", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
verifier = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(verifier)


class TestVerifyRaceShards(unittest.TestCase):
    def setUp(self) -> None:
        self.ci_text = CI_YML_PATH.read_text(encoding="utf-8")
        self.storage_packages = verifier.list_storage_packages(REPO_ROOT)

    def test_static_floor_aggregator_and_matrix_structure(self) -> None:
        parsed = verifier.parse_race_workflow(self.ci_text)
        self.assertEqual(parsed["aggregator_name"], "Race (hot packages)")
        self.assertIn("changes", parsed["aggregator_needs"])
        self.assertIn("race-hot-packages-shard", parsed["aggregator_needs"])

        shards = parsed["shards"]
        self.assertEqual(
            sorted(shards.keys()),
            ["runtime", "scheduler", "storage-cas", "storage-core"],
        )

    def test_operational_dynamic_proof_live_repo_parity(self) -> None:
        self.assertGreaterEqual(len(self.storage_packages), 10)
        errors = verifier.verify_race_shards(self.ci_text, self.storage_packages)
        self.assertEqual(errors, [], f"unexpected race shard parity errors: {errors}")

    def test_negative_boundary_unmapped_storage_subpackage_fails_closed(self) -> None:
        mutated_storage = [*self.storage_packages, "pkg/storage/unmapped_pkg"]
        errors = verifier.verify_race_shards(self.ci_text, mutated_storage)
        self.assertTrue(
            any("pkg/storage/unmapped_pkg" in err for err in errors),
            f"expected unmapped pkg/storage diagnostic, got: {errors}",
        )

    def test_negative_boundary_duplicate_storage_package_fails_closed(self) -> None:
        mutated_ci = self.ci_text.replace(
            "./pkg/storage/audit/...",
            "./pkg/storage/audit/... ./pkg/storage/cas/...",
            1,
        )
        errors = verifier.verify_race_shards(mutated_ci, self.storage_packages)
        self.assertTrue(
            any("duplicate pkg/storage" in err and "pkg/storage/cas" in err for err in errors),
            f"expected duplicate storage coverage diagnostic, got: {errors}",
        )

    def test_negative_boundary_missing_hot_root_fails_closed(self) -> None:
        mutated_ci = self.ci_text.replace(" ./cmd/zqk/callback/...", "", 1)
        errors = verifier.verify_race_shards(mutated_ci, self.storage_packages)
        self.assertTrue(
            any("cmd/zqk/callback" in err for err in errors),
            f"expected missing hot root diagnostic, got: {errors}",
        )

    def test_negative_boundary_renamed_aggregator_fails_closed(self) -> None:
        mutated_ci = self.ci_text.replace(
            "name: Race (hot packages)",
            "name: Race (renamed)",
            1,
        )
        errors = verifier.verify_race_shards(mutated_ci, self.storage_packages)
        self.assertTrue(
            any("Race (hot packages)" in err for err in errors),
            f"expected aggregator name diagnostic, got: {errors}",
        )


if __name__ == "__main__":
    unittest.main()
