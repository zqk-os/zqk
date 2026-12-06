package ci

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateTargetSecurity_InternalSymlinkAndDotDotPrefixFilename(t *testing.T) {
	repoRoot := t.TempDir()

	// A legitimate filename prefixed with ".." inside repoRoot must not be falsely rejected.
	got, err := ValidateTargetSecurity(repoRoot, "..audit.yml")
	if err != nil {
		t.Fatalf("expected ..audit.yml inside repoRoot to be allowed, got: %v", err)
	}
	if filepath.Base(got) != "..audit.yml" {
		t.Fatalf("unexpected resolved path: %s", got)
	}

	// An internal symlink pointing inside repoRoot must succeed even on symlinked tempdirs (/var -> /private/var).
	realFile := filepath.Join(repoRoot, "real.yml")
	if err := fileutil.WriteFileAtomic(realFile, []byte("ok: true\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFileAtomic failed: %v", err)
	}
	internalLink := filepath.Join(repoRoot, "link.yml")
	if err := fileutil.Symlink(realFile, internalLink); err != nil {
		t.Fatalf("Symlink failed: %v", err)
	}
	if _, err := ValidateTargetSecurity(repoRoot, internalLink); err != nil {
		t.Fatalf("expected internal symlink inside repoRoot to be allowed, got: %v", err)
	}

	// Whitespace-only repoRoot is rejected.
	if _, err := ValidateTargetSecurity("   ", "a.yml"); err == nil {
		t.Fatal("expected error for whitespace-only repoRoot")
	}
}

func TestInitCIAndDispatchSwarmRunner_CanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := InitCI(ctx, InitOptions{RepoRoot: t.TempDir()}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from InitCI, got %v", err)
	}
	if _, err := DispatchSwarmRunner(ctx, SwarmRunnerOptions{RepoRoot: t.TempDir(), TokenBudget: DefaultTokenBudget}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from DispatchSwarmRunner, got %v", err)
	}
}
