#!/usr/bin/env python3
"""Unit tests for scripts/open-core/ci-impacted-packages.py."""

from __future__ import annotations

import importlib.util
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPT_PATH = Path(__file__).resolve().parent / "ci-impacted-packages.py"
SPEC = importlib.util.spec_from_file_location("ci_impacted_packages", SCRIPT_PATH)
assert SPEC is not None and SPEC.loader is not None
impact = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(impact)


class TestCIImpactedPackages(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.root = Path(self._tmp.name)
        self._write("go.mod", "module example.com/zqk\n\ngo 1.22\n")
        self._write("pkg/alpha/alpha.go", "package alpha\n\nfunc A() int { return 1 }\n")
        self._write(
            "pkg/beta/beta.go",
            "package beta\n\nimport \"example.com/zqk/pkg/alpha\"\n\nfunc B() int { return alpha.A() }\n",
        )
        self._write("pkg/gamma/gamma.go", "package gamma\n\nfunc G() int { return 3 }\n")
        self._git_init()

    def tearDown(self) -> None:
        self._tmp.cleanup()

    def _write(self, rel: str, content: str) -> None:
        path = self.root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")

    def _git_init(self) -> None:
        subprocess.run(["git", "init"], cwd=self.root, check=True, capture_output=True)
        subprocess.run(
            ["git", "config", "user.email", "ci@example.com"],
            cwd=self.root,
            check=True,
            capture_output=True,
        )
        subprocess.run(
            ["git", "config", "user.name", "ci"],
            cwd=self.root,
            check=True,
            capture_output=True,
        )
        subprocess.run(["git", "add", "-A"], cwd=self.root, check=True, capture_output=True)
        subprocess.run(
            ["git", "commit", "-m", "base"],
            cwd=self.root,
            check=True,
            capture_output=True,
        )
        self.base_sha = subprocess.run(
            ["git", "rev-parse", "HEAD"],
            cwd=self.root,
            check=True,
            capture_output=True,
            text=True,
        ).stdout.strip()

    def _commit(self, message: str) -> None:
        subprocess.run(["git", "add", "-A"], cwd=self.root, check=True, capture_output=True)
        subprocess.run(
            ["git", "commit", "-m", message],
            cwd=self.root,
            check=True,
            capture_output=True,
        )

    def test_force_and_missing_base(self) -> None:
        ok, reason = impact.evaluate_impact(
            self.root, ["./pkg/beta/..."], force=True
        )
        self.assertTrue(ok)
        self.assertIn("force", reason)

        ok, reason = impact.evaluate_impact(self.root, ["./pkg/beta/..."], base_sha="")
        self.assertTrue(ok)
        self.assertIn("base SHA", reason)

    def test_go_mod_forces_all(self) -> None:
        self._write("go.mod", "module example.com/zqk\n\ngo 1.22\n// bump\n")
        self._commit("mod")
        ok, reason = impact.evaluate_impact(
            self.root, ["./pkg/gamma/..."], base_sha=self.base_sha
        )
        self.assertTrue(ok)
        self.assertIn("go.mod", reason)

    def test_dependency_change_impacts_importer_suite(self) -> None:
        self._write("pkg/alpha/alpha.go", "package alpha\n\nfunc A() int { return 2 }\n")
        self._commit("alpha")
        ok, reason = impact.evaluate_impact(
            self.root, ["./pkg/beta/..."], base_sha=self.base_sha
        )
        self.assertTrue(ok, reason)
        self.assertIn("intersects", reason)

        ok, reason = impact.evaluate_impact(
            self.root, ["./pkg/gamma/..."], base_sha=self.base_sha
        )
        self.assertFalse(ok, reason)

    def test_unrelated_docs_do_not_impact_when_passed_explicitly(self) -> None:
        # Simulate a filtered file list (docs-only) without touching go.mod.
        ok, reason = impact.evaluate_impact(
            self.root,
            ["./pkg/beta/..."],
            files=["docs/README.md"],
        )
        self.assertFalse(ok, reason)

    def test_forces_all_prefixes(self) -> None:
        self.assertTrue(impact.forces_all_suites(["go.sum"]))
        self.assertTrue(
            impact.forces_all_suites(["scripts/open-core/ci-impacted-packages.py"])
        )
        self.assertFalse(impact.forces_all_suites(["pkg/alpha/alpha.go"]))


if __name__ == "__main__":
    unittest.main()
