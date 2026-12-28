#!/usr/bin/env python3
"""Unit tests for capture_terminal.py."""

import os
import sys
import tempfile
import unittest

SCRIPT_DIR = os.path.dirname(os.path.abspath(__file__))
if SCRIPT_DIR not in sys.path:
    sys.path.insert(0, SCRIPT_DIR)

import capture_terminal as mod


class CaptureTerminalTests(unittest.TestCase):
    def test_normalize_command_strips_leading_double_dash(self):
        self.assertEqual(mod.normalize_command(["--", "echo", "hi"]), ["echo", "hi"])
        self.assertEqual(mod.normalize_command(["echo", "--", "hi"]), ["echo", "--", "hi"])
        self.assertEqual(mod.normalize_command(["--"]), [])

    def test_run_and_capture_preserves_multibyte_utf8_and_writes_atomically(self):
        with tempfile.TemporaryDirectory() as tmp:
            out_svg = os.path.join(tmp, "out.svg")
            # Emit > 4096 bytes of 3-byte UTF-8 box-drawing chars so a chunk boundary splits a rune
            py_code = 'print("═" * 2000 + "✔")'
            rc = mod.run_and_capture(["--", sys.executable, "-c", py_code], out_svg, "UTF-8 Test")
            self.assertEqual(rc, 0)
            self.assertTrue(mod.validate_svg_file(out_svg))
            with open(out_svg, "r", encoding="utf-8") as f:
                svg = f.read()
            self.assertIn("═", svg)
            self.assertIn("✔", svg)
            self.assertNotIn("\ufffd", svg)
            leftovers = [n for n in os.listdir(tmp) if n.endswith(".tmp")]
            self.assertEqual(leftovers, [])

    def test_sanitize_paths_strips_cwd_and_home_prefixes(self):
        cwd = os.path.abspath(os.getcwd())
        home_like = os.path.join(os.sep, "Users", "example", "secret")
        text = cwd + "/pkg/studio/assets/app.js and " + home_like
        sanitized = mod.sanitize_paths(text)
        self.assertNotIn(cwd, sanitized)
        self.assertIn("pkg/studio/assets/app.js", sanitized)
        self.assertIn("~/secret", sanitized)

    def test_run_and_capture_closes_fds_on_missing_binary(self):
        with tempfile.TemporaryDirectory() as tmp:
            out_svg = os.path.join(tmp, "out.svg")
            with self.assertRaises(FileNotFoundError):
                mod.run_and_capture(["/nonexistent/zqk-missing-binary-xyz"], out_svg, "Missing")
            self.assertFalse(os.path.exists(out_svg))


if __name__ == "__main__":
    unittest.main()
