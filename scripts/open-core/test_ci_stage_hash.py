#!/usr/bin/env python3
"""Unit tests for scripts/open-core/ci-stage-hash.py."""

import importlib.util
import tempfile
import unittest
from pathlib import Path

SCRIPT_PATH = Path(__file__).resolve().parent / "ci-stage-hash.py"
SPEC = importlib.util.spec_from_file_location("ci_stage_hash", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
ci_stage_hash = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(ci_stage_hash)


class TestCIStageHash(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.root = Path(self._tmp.name)
        self._write("go.mod", "module example.com/zqk\n")
        self._write("go.sum", "sum1\n")
        self._write("Makefile", "all:\n\t@true\n")
        self._write(".golangci.yml", "version: 2\n")
        self._write("config/gates.yaml", "gates: []\n")
        self._write("cmd/zqk/main.go", "package main\n")
        self._write("pkg/concurrency/lock.go", "package concurrency\n")
        self._write("pkg/circuitbreaker/cb.go", "package circuitbreaker\n")
        self._write("pkg/mcp/server.go", "package mcp\n")
        self._write("internal/stamping/stamp.go", "package stamping\n")
        self._write("scripts/build-bootstrap-archive.sh", "#!/bin/sh\n")
        self._write("docs/INDEX.md", "# Index\n")

    def tearDown(self) -> None:
        self._tmp.cleanup()

    def _write(self, rel: str, content: str) -> None:
        path = self.root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")

    def test_deterministic_hash(self) -> None:
        for stage in ci_stage_hash.STAGE_INPUTS:
            h1 = ci_stage_hash.stage_hash(self.root, stage)
            h2 = ci_stage_hash.stage_hash(self.root, stage)
            self.assertEqual(h1, h2)
            self.assertEqual(len(h1), 64)

    def test_unrelated_file_does_not_invalidate_race_or_build(self) -> None:
        race_before = ci_stage_hash.stage_hash(self.root, "race-hot-packages")
        build_before = ci_stage_hash.stage_hash(self.root, "build")
        lint_before = ci_stage_hash.stage_hash(self.root, "lint-and-format")

        self._write("docs/INDEX.md", "# Updated Index\n")

        self.assertEqual(
            race_before, ci_stage_hash.stage_hash(self.root, "race-hot-packages")
        )
        self.assertEqual(build_before, ci_stage_hash.stage_hash(self.root, "build"))
        self.assertNotEqual(
            lint_before, ci_stage_hash.stage_hash(self.root, "lint-and-format")
        )

    def test_cmd_change_invalidates_build_not_race(self) -> None:
        race_before = ci_stage_hash.stage_hash(self.root, "race-hot-packages")
        build_before = ci_stage_hash.stage_hash(self.root, "build")
        integ_before = ci_stage_hash.stage_hash(self.root, "integration-tests")

        self._write("cmd/zqk/main.go", "package main\n// changed\n")

        self.assertEqual(
            race_before, ci_stage_hash.stage_hash(self.root, "race-hot-packages")
        )
        self.assertNotEqual(build_before, ci_stage_hash.stage_hash(self.root, "build"))
        self.assertNotEqual(
            integ_before, ci_stage_hash.stage_hash(self.root, "integration-tests")
        )

    def test_cmd_callback_change_invalidates_race(self) -> None:
        self._write("cmd/zqk/callback/callback.go", "package callback\n")
        race_before = ci_stage_hash.stage_hash(self.root, "race-hot-packages")
        self._write("cmd/zqk/callback/callback.go", "package callback\n// updated\n")
        self.assertNotEqual(
            race_before, ci_stage_hash.stage_hash(self.root, "race-hot-packages")
        )

    def test_pkg_change_invalidates_all_stages(self) -> None:
        before = {
            stage: ci_stage_hash.stage_hash(self.root, stage)
            for stage in ci_stage_hash.STAGE_INPUTS
        }
        self._write("pkg/mcp/server.go", "package mcp\n// updated\n")
        for stage, prev in before.items():
            self.assertNotEqual(prev, ci_stage_hash.stage_hash(self.root, stage))

    def test_skipped_dirs_ignored(self) -> None:
        before = ci_stage_hash.stage_hash(self.root, "lint-and-format")
        self._write("pkg/__pycache__/ignored.pyc", "binary")
        self._write("scripts/node_modules/pkg/index.js", "ignored")
        self.assertEqual(before, ci_stage_hash.stage_hash(self.root, "lint-and-format"))

    def test_build_and_integration_share_hash(self) -> None:
        self.assertEqual(
            ci_stage_hash.stage_hash(self.root, "build"),
            ci_stage_hash.stage_hash(self.root, "integration-tests"),
        )

    def test_unknown_stage_raises(self) -> None:
        with self.assertRaises(ValueError):
            ci_stage_hash.stage_hash(self.root, "nonexistent-stage")


if __name__ == "__main__":
    unittest.main()
