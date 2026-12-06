package testrunner_test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testrunner"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestStreamTests_EmptyOrSinglePkg verifies BLI-SCRIPT-PROD-TESTING-002 test progress streaming.
func TestStreamTests_EmptyOrSinglePkg(t *testing.T) {
	projectRoot := t.TempDir()
	pkgDir := filepath.Join(projectRoot, "pkg", "sample")
	if err := fileutil.MkdirAll(pkgDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir sample pkg: %v", err)
	}
	if err := fileutil.WriteFile(
		filepath.Join(projectRoot, "go.mod"),
		[]byte("module github.com/zqk-os/zqk\n\ngo 1.24\n"),
		paths.FilePerm644,
	); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := fileutil.WriteFile(
		filepath.Join(pkgDir, "sample_test.go"),
		[]byte("package sample_test\n\nimport \"testing\"\n\nfunc TestSamplePass(t *testing.T) {}\n"),
		paths.FilePerm644,
	); err != nil {
		t.Fatalf("write sample_test.go: %v", err)
	}

	var buf bytes.Buffer
	opts := testrunner.StreamOptions{
		ProjectRoot: projectRoot,
		Pkg:         "./pkg/sample",
		Parallel:    2,
		Timeout:     30 * time.Second,
	}

	summary, err := testrunner.StreamTests(context.Background(), opts, &buf)
	if err != nil {
		t.Fatalf("stream tests failed: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "ZQK Test Runner (Progress Streaming)") {
		t.Errorf("expected header in stream output, got: %s", out)
	}
	if !strings.Contains(out, "PASS: pkg/sample") {
		t.Errorf("expected pass notification for pkg/sample, got: %s", out)
	}
	if summary.Passed != 1 {
		t.Errorf("expected 1 passed package, got %d", summary.Passed)
	}
}
