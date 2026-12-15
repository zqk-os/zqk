package testrunner_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/testrunner"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestStreamTests_SafetyGuards(t *testing.T) {
	t.Parallel()

	// Cancelled context returns immediately before spawning go test.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := testrunner.StreamTests(ctx, testrunner.StreamOptions{ProjectRoot: t.TempDir()}, nil); err == nil {
		t.Fatalf("expected error for cancelled context")
	}

	// Blank project root is rejected even with nil ctx and nil writer.
	//nolint:staticcheck // Intentionally testing nil context guard.
	if _, err := testrunner.StreamTests(nil, testrunner.StreamOptions{ProjectRoot: "   "}, nil); err == nil {
		t.Fatalf("expected error for blank project root")
	}

	// Nil writer does not panic when log directory creation fails.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if _, err := testrunner.StreamTests(context.Background(), testrunner.StreamOptions{ProjectRoot: blocker}, nil); err == nil {
		t.Fatalf("expected error when project root is a regular file")
	}

	// Flag-injected or control-char package paths are rejected before creating logs or invoking go test.
	for _, badPkg := range []string{"-exec=/bin/sh", "--toolexec=/bin/sh", "./pkg\x00evil", "./pkg\n-exec=/bin/sh"} {
		if _, err := testrunner.StreamTests(context.Background(), testrunner.StreamOptions{
			ProjectRoot: t.TempDir(),
			Pkg:         badPkg,
		}, nil); err == nil {
			t.Fatalf("expected StreamTests to reject dangerous pkg %q", badPkg)
		}
	}
}
