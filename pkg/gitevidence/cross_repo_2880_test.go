package gitevidence

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// commitHashesPattern mirrors packs/work backlog_item commit_hashes validation.pattern
// after #2880 (plain SHA or optional <repo_path>:<sha>).
var commitHashesPattern2880 = regexp.MustCompile(`^(?:/?[A-Za-z0-9_./~-]+:)?[A-Za-z0-9_-]{1,40}$`)

func TestCommitHashesPattern_AcceptsRepoPathSHA_GH2880(t *testing.T) {
	t.Parallel()
	sha := "0123456789abcdef0123456789abcdef01234567"
	cases := []struct {
		value string
		want  bool
	}{
		{sha, true},
		{"abc1234", true},
		{"nested:" + sha, true},
		{"product/repo:" + sha[:12], true},
		{"/tmp/nested:" + sha, true},
		{"nested:" + sha + ":extra", false},
		{"nested/" + sha, false}, // slash without colon is not a bare SHA
		{"", false},
	}
	for _, tc := range cases {
		got := commitHashesPattern2880.MatchString(tc.value)
		if got != tc.want {
			t.Fatalf("pattern.MatchString(%q)=%v, want %v", tc.value, got, tc.want)
		}
	}
}

func TestValidateBacklogCommitHashes_NestedRelativeRepoPath_GH2880(t *testing.T) {
	t.Parallel()

	kernelDir := t.TempDir()
	nestedDir := filepath.Join(kernelDir, "nested")
	if err := fileutil.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}

	runGit := func(dir string, args ...string) string {
		t.Helper()
		out, err := gitOutput(dir, args...)
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(out)
	}

	runGit(nestedDir, "init")
	runGit(nestedDir, "config", "user.email", "test@zqk.local")
	runGit(nestedDir, "config", "user.name", "ZQK Test")
	if err := fileutil.WriteFile(filepath.Join(nestedDir, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatalf("write app.go: %v", err)
	}
	runGit(nestedDir, "add", "app.go")
	runGit(nestedDir, "commit", "-m", "[BLI-NESTED-2880] nested work")
	sha := runGit(nestedDir, "rev-parse", "HEAD")

	entry := "nested:" + sha
	if !commitHashesPattern2880.MatchString(entry) {
		t.Fatalf("schema pattern must accept %q", entry)
	}
	if err := ValidateBacklogCommitHashesWithPlan(kernelDir, "BLI-NESTED-2880", "", "", []string{entry}); err != nil {
		t.Fatalf("expected relative <repo_path>:<sha> to pass, got: %v", err)
	}
}
