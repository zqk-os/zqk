// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package execwrap

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCaptureOutput_CapturesStdoutAndStderr(t *testing.T) {
	t.Parallel()

	cmd := Command("sh", "-c", "printf '%s\\n' 'captured-out' && printf '%s\\n' 'captured-err' >&2")
	stdout, stderr := CaptureOutput(cmd)
	if err := cmd.Run(); err != nil {
		t.Fatalf("cmd.Run failed: %v", err)
	}
	if strings.TrimSpace(stdout.String()) != "captured-out" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "captured-out")
	}
	if strings.TrimSpace(stderr.String()) != "captured-err" {
		t.Fatalf("stderr = %q, want %q", stderr.String(), "captured-err")
	}
}

func TestOutputInDir_AndOutputInDirContext_Boundaries(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	wantDir, err := filepath.EvalSymlinks(tmpDir)
	if err != nil {
		wantDir = tmpDir
	}

	out, err := OutputInDir(tmpDir, "pwd")
	if err != nil {
		t.Fatalf("OutputInDir(pwd) failed: %v", err)
	}
	gotDir := strings.TrimSpace(out)
	if resolved, evalErr := filepath.EvalSymlinks(gotDir); evalErr == nil {
		gotDir = resolved
	}
	if gotDir != wantDir {
		t.Fatalf("OutputInDir(pwd) = %q, want %q", gotDir, wantDir)
	}

	if _, err := OutputInDirContext(context.Background(), tmpDir, "false"); err == nil {
		t.Fatal("expected OutputInDirContext(false) to return an error")
	}

	missingDir := filepath.Join(tmpDir, "missing-subdir")
	if _, err := OutputInDirContext(context.Background(), missingDir, "pwd"); err == nil {
		t.Fatal("expected OutputInDirContext in missing dir to fail")
	}
}

func TestApplyTestBinarySpawnGuard_CustomEnvAndEnvIntBoundaries(t *testing.T) {
	// Guard nil cmd is a safe no-op.
	ApplyTestBinarySpawnGuard(nil, "/tmp/fake/pkg.test")

	// Custom cmd.Env without existing depth appends ZQK_TEST_SPAWN_DEPTH=1
	// and invalid EnvTestSpawnDepth falls back to 0.
	t.Setenv(EnvTestUnboundedResources, "")
	t.Setenv(EnvTestSpawnDepth, "not-a-number")
	t.Setenv(EnvTestMaxSpawnDepth, "3")

	cmdAppend := &exec.Cmd{
		Path: "/tmp/fake/pkg.test",
		Env:  []string{"CUSTOM_KEY=value"},
	}
	ApplyTestBinarySpawnGuard(cmdAppend, "/tmp/fake/pkg.test")
	if cmdAppend.Err != nil {
		t.Fatalf("unexpected cmdAppend.Err: %v", cmdAppend.Err)
	}
	assertEnvContains(t, cmdAppend.Env, "CUSTOM_KEY=value")
	assertEnvContains(t, cmdAppend.Env, EnvTestSpawnDepth+"=1")

	// Explicit positive maxDepth=3 allows depth=2 -> 3 and blocks depth=3.
	t.Setenv(EnvTestSpawnDepth, "2")
	cmdDepth2 := &exec.Cmd{
		Path: "/tmp/fake/pkg.test",
		Env:  []string{EnvTestSpawnDepth + "=2", EnvTestSpawnDepth + "=99", "KEEP=yes"},
	}
	ApplyTestBinarySpawnGuard(cmdDepth2, "/tmp/fake/pkg.test")
	if cmdDepth2.Err != nil {
		t.Fatalf("expected depth=2 < maxDepth=3 to be allowed, got: %v", cmdDepth2.Err)
	}
	assertEnvContains(t, cmdDepth2.Env, EnvTestSpawnDepth+"=3")
	assertEnvContains(t, cmdDepth2.Env, "KEEP=yes")

	t.Setenv(EnvTestSpawnDepth, "3")
	cmdBlocked := Command("/tmp/fake/pkg.test", "-test.run=TestThree")
	if !errors.Is(cmdBlocked.Err, ErrTestBinaryForkBombGuard) {
		t.Fatalf("expected ErrTestBinaryForkBombGuard at depth=3 limit=3, got: %v", cmdBlocked.Err)
	}

	// Negative EnvTestSpawnDepth falls back to 0; non-positive maxDepth falls back to default.
	if got := parseNonNegativeEnvInt("-5", 7); got != 7 {
		t.Fatalf("parseNonNegativeEnvInt(-5, 7) = %d, want 7", got)
	}
	if got := parsePositiveEnvInt("0", 4); got != 4 {
		t.Fatalf("parsePositiveEnvInt(0, 4) = %d, want 4", got)
	}
	if got := parsePositiveEnvInt("5", 4); got != 5 {
		t.Fatalf("parsePositiveEnvInt(5, 4) = %d, want 5", got)
	}
}

func assertEnvContains(t *testing.T, env []string, want string) {
	t.Helper()
	for _, kv := range env {
		if kv == want {
			return
		}
	}
	t.Fatalf("expected env %v to contain %q", env, want)
}
