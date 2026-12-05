package grep

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestGrepCLI_IncludeFlag(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"pkg/mod.go":      "package pkg\nfunc IncludeNeedle() {}\n",
		"pkg/mod_test.go": "package pkg\nfunc TestIncludeNeedle() {}\n",
		"docs/note.md":    "IncludeNeedle doc\n",
	}
	for rel, body := range files {
		abs := filepath.Join(root, filepath.FromSlash(rel))
		if err := fileutil.EnsureDir(filepath.Dir(abs)); err != nil {
			t.Fatalf("EnsureDir: %v", err)
		}
		if err := fileutil.WriteFile(abs, []byte(body), 0o600); err != nil {
			t.Fatalf("WriteFile(%s): %v", rel, err)
		}
	}

	t.Run("include restricts matches to test files", func(t *testing.T) {
		cmd := NewGrepCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"IncludeNeedle", root, "--include", "*_test.go", "-l"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute failed: %v\nout=%s", err, out.String())
		}
		got := strings.TrimSpace(out.String())
		if !strings.Contains(got, "mod_test.go") || strings.Contains(got, "mod.go") || strings.Contains(got, "note.md") {
			t.Fatalf("unexpected -l output with --include '*_test.go': %q", got)
		}
	})

	t.Run("comma-separated include with exclude precedence", func(t *testing.T) {
		cmd := NewGrepCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"IncludeNeedle", root, "--include", "*.go,*.md", "--exclude", "*_test.go", "-l"})
		if err := cmd.Execute(); err != nil {
			t.Fatalf("Execute failed: %v\nout=%s", err, out.String())
		}
		got := out.String()
		if !strings.Contains(got, "mod.go") || !strings.Contains(got, "note.md") || strings.Contains(got, "mod_test.go") {
			t.Fatalf("unexpected output for --include '*.go,*.md' --exclude '*_test.go': %q", got)
		}
	})

	t.Run("malformed include glob fails closed", func(t *testing.T) {
		cmd := NewGrepCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs([]string{"IncludeNeedle", root, "--include", "[invalid"})
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "invalid include glob pattern") {
			t.Fatalf("expected invalid include glob error, got: %v", err)
		}
	})
}
