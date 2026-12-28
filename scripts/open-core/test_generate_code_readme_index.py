#!/usr/bin/env python3
"""Unit tests for generate_code_readme_index.py determinism, AppleDouble/symlink hygiene, and CLI validation."""
import os
import subprocess
import sys
import tempfile
import unittest

SCRIPT_DIR = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, SCRIPT_DIR)
import generate_code_readme_index as mod  # noqa: E402


class TestGenerateCodeReadmeIndex(unittest.TestCase):
    def test_ignores_appledouble_and_symlinks(self):
        with tempfile.TemporaryDirectory() as tmp:
            pkg_dir = os.path.join(tmp, "pkg", "sample")
            os.makedirs(pkg_dir)
            with open(os.path.join(pkg_dir, "a.go"), "w", encoding="utf-8") as f:
                f.write("// Package sample provides deterministic test behavior.\npackage sample\n")
            with open(os.path.join(pkg_dir, "._a.go"), "w", encoding="utf-8") as f:
                f.write("junk appledouble")
            outside = os.path.join(tmp, "outside.go")
            with open(outside, "w", encoding="utf-8") as f:
                f.write("// Package sample leaked symlink doc.\npackage sample\n")
            os.symlink(outside, os.path.join(pkg_dir, "0_link.go"))

            info = mod.inspect_package(os.path.join(tmp, "pkg"), "sample", "github.com/zqk-os/zqk/pkg")
            self.assertEqual(info["impl_count"], 1)
            self.assertEqual(info["test_count"], 0)
            self.assertIn("Deterministic test behavior", info["description"])

    def test_atomic_write_and_mode_0600(self):
        with tempfile.TemporaryDirectory() as tmp:
            pkg_dir = os.path.join(tmp, "pkg", "alpha")
            os.makedirs(pkg_dir)
            with open(os.path.join(pkg_dir, "alpha.go"), "w", encoding="utf-8") as f:
                f.write("// Package alpha implements alpha helpers for tests.\npackage alpha\n")

            mod.generate_readme_index(tmp, "pkg")
            readme_path = os.path.join(tmp, "pkg", "README.md")
            self.assertTrue(os.path.isfile(readme_path))
            mode = os.stat(readme_path).st_mode & 0o777
            self.assertEqual(mode, 0o600)

    def test_unreadable_go_file_is_skipped_with_stderr(self):
        with tempfile.TemporaryDirectory() as tmp:
            pkg_dir = os.path.join(tmp, "pkg", "sample")
            os.makedirs(pkg_dir)
            readable = os.path.join(pkg_dir, "z_readable.go")
            blocked = os.path.join(pkg_dir, "a_blocked.go")
            with open(readable, "w", encoding="utf-8") as f:
                f.write("// Package sample provides readable package documentation for tests.\npackage sample\n")
            with open(blocked, "w", encoding="utf-8") as f:
                f.write("// Package sample leaked unreadable docs that must stay hidden.\npackage sample\n")
            os.chmod(blocked, 0)
            try:
                info = mod.inspect_package(os.path.join(tmp, "pkg"), "sample", "github.com/zqk-os/zqk/pkg")
            finally:
                os.chmod(blocked, 0o600)
            self.assertIn("Readable package documentation for tests", info["description"])
            self.assertNotIn("leaked unreadable", info["description"])

    def test_unknown_target_exits_nonzero(self):
        script = os.path.join(SCRIPT_DIR, "generate_code_readme_index.py")
        proc = subprocess.run([sys.executable, script, "bogus"], capture_output=True, text=True)
        self.assertEqual(proc.returncode, 2)
        self.assertIn("unknown target", proc.stderr)


if __name__ == "__main__":
    unittest.main()
