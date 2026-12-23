package fileutil

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveModuleRootWith_ThreeFoldProof(t *testing.T) {
	t.Parallel()

	// Operational Dynamic Proof: locates repo root from relative, nested, and default cwd paths.
	root, err := ResolveModuleRootWith(".", "github.com/zqk-os/zqk", nil, nil)
	if err != nil {
		t.Fatalf("ResolveModuleRootWith(\".\") failed: %v", err)
	}
	if !filepath.IsAbs(root) {
		t.Fatalf("expected absolute module root, got %q", root)
	}

	fromCwd, err := ResolveModuleRootWith("", "github.com/zqk-os/zqk", nil, nil)
	if err != nil {
		t.Fatalf("ResolveModuleRootWith(\"\") failed: %v", err)
	}
	if fromCwd != root {
		t.Fatalf("expected cwd root %q to match %q", fromCwd, root)
	}

	// Synthetic nested workspace with matching go.mod header.
	fakeRoot := t.TempDir()
	nested := filepath.Join(fakeRoot, "a", "b", "c")
	if mkErr := MkdirAll(nested, 0o755); mkErr != nil {
		t.Fatalf("MkdirAll: %v", mkErr)
	}
	if wErr := WriteFile(filepath.Join(fakeRoot, "go.mod"), []byte("module example.com/testmod\n\ngo 1.24\n"), 0o600); wErr != nil {
		t.Fatalf("WriteFile go.mod: %v", wErr)
	}
	resolved, err := ResolveModuleRootWith(nested, "example.com/testmod", nil, nil)
	if err != nil {
		t.Fatalf("expected synthetic root resolution, got %v", err)
	}
	if resolved != filepath.Clean(fakeRoot) {
		t.Fatalf("expected %q, got %q", filepath.Clean(fakeRoot), resolved)
	}

	// Negative Adversarial Boundaries.
	if _, err := ResolveModuleRootWith(".", "   ", nil, nil); err == nil {
		t.Fatal("expected error for blank modulePath")
	}

	getwdSentinel := errors.New("injected getwd failure")
	_, err = ResolveModuleRootWith("", "github.com/zqk-os/zqk", func() (string, error) {
		return "", getwdSentinel
	}, nil)
	if !errors.Is(err, getwdSentinel) {
		t.Fatalf("expected wrapped getwd error, got %v", err)
	}

	absSentinel := errors.New("injected abs failure")
	_, err = ResolveModuleRootWith("relative/path", "github.com/zqk-os/zqk", nil, func(string) (string, error) {
		return "", absSentinel
	})
	if !errors.Is(err, absSentinel) {
		t.Fatalf("expected wrapped abs error, got %v", err)
	}

	// Wrong module header in go.mod fails closed after traversing to filesystem root.
	_, err = ResolveModuleRootWith(nested, "example.com/other-module", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected not-found error for mismatched module header, got %v", err)
	}
}
