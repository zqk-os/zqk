package object

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestBuildInteractiveEditorShellArgs_PreservesMetacharactersWithoutInjection(t *testing.T) {
	// Path with single quotes, spaces, and command-substitution metacharacters.
	trickyPath := filepath.Join(t.TempDir(), "it's $(echo injected) file.yaml")

	args := buildInteractiveEditorShellArgs("printf '%s'", trickyPath)
	cmd := testkit.ManagedCommand(t, context.Background(), "sh", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sh failed: %v (out=%q)", err, string(out))
	}
	if string(out) != trickyPath {
		t.Fatalf("expected verbatim path %q, got %q", trickyPath, string(out))
	}

	// Default editor fallback when empty/whitespace.
	defaultArgs := buildInteractiveEditorShellArgs("   ", trickyPath)
	if len(defaultArgs) != 4 || !strings.HasPrefix(defaultArgs[1], "vi ") || defaultArgs[3] != trickyPath {
		t.Fatalf("unexpected default args: %#v", defaultArgs)
	}
}
