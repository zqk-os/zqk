package gitevidence

import (
	"path/filepath"
	"strings"
	"testing"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestValidateBacklogCommitHashes_CrossRepo_GH2804(t *testing.T) {
	// Separate kernel dir (no .git) and product repo dir (with .git).
	kernelDir := t.TempDir()
	productDir := t.TempDir()

	runGit := func(dir string, args ...string) string {
		t.Helper()
		out, err := gitOutput(dir, args...)
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(out)
	}

	runGit(productDir, "init")
	runGit(productDir, "config", "user.email", "test@zqk.local")
	runGit(productDir, "config", "user.name", "ZQK Test")
	if err := fileutil.WriteFile(filepath.Join(productDir, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatalf("write app.go: %v", err)
	}
	runGit(productDir, "add", "app.go")
	runGit(productDir, "commit", "-m", "[BLI-CROSS-2804] feat: cross-repo change")
	sha := runGit(productDir, "rev-parse", "HEAD")

	// Without repo prefix in non-git kernelDir: error must name code_location and <repo_path>:<sha>.
	err := ValidateBacklogCommitHashesWithPlan(kernelDir, "BLI-CROSS-2804", "", "", []string{sha})
	if err == nil {
		t.Fatalf("expected error resolving sha in non-git kernelDir")
	}
	if !strings.Contains(err.Error(), "code_location") || !strings.Contains(err.Error(), "<repo_path>:<sha>") {
		t.Fatalf("expected actionable cross-repo guidance in error, got: %v", err)
	}

	// With "<productDir>:<sha>" entry: validates cleanly even when kernelDir has no .git.
	if err := ValidateBacklogCommitHashesWithPlan(kernelDir, "BLI-CROSS-2804", "", "", []string{productDir + ":" + sha}); err != nil {
		t.Fatalf("expected cross-repo <repo_path>:<sha> entry to pass, got: %v", err)
	}
}
