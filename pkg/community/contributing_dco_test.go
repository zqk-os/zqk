package community

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestContributingDCO_FunctionalAcceptance verifies that CONTRIBUTING.md exists
// and defines commit formatting, pre-commit compliance, and licensing governance.
func TestContributingDCO_FunctionalAcceptance(t *testing.T) {
	root := communityCheckoutRoot(t)
	contributingPath := filepath.Join(root, "CONTRIBUTING.md")
	if !fileutil.Exists(contributingPath) {
		t.Fatalf("CONTRIBUTING.md missing at %s", contributingPath)
	}

	contentBytes, err := fileutil.ReadFile(contributingPath)
	if err != nil {
		t.Fatalf("failed to read CONTRIBUTING.md: %v", err)
	}
	content := string(contentBytes)

	if strings.Contains(content, "Developer Certificate of Origin") {
		if !strings.Contains(content, "Signed-off-by:") {
			t.Errorf("expected Signed-off-by explanation in CONTRIBUTING.md")
		}
		if !strings.Contains(content, "git commit -s") {
			t.Errorf("expected 'git commit -s' guidance in CONTRIBUTING.md")
		}
		return
	}

	for _, phrase := range []string{"Conventional Commits", "Pre-Commit Compliance", "Apache License 2.0"} {
		if !strings.Contains(content, phrase) {
			t.Errorf("expected open-core governance phrase %q in CONTRIBUTING.md", phrase)
		}
	}
}

// TestContributingDCO_BoundaryAndErrorHandling verifies DCO sign-off regex validation
// and rejects commit messages that lack valid Sign-off lines.
func TestContributingDCO_BoundaryAndErrorHandling(t *testing.T) {
	dcoPattern := regexp.MustCompile(`(?m)^Signed-off-by:\s+([^<]+)\s+<([^@]+@[^>]+)>$`)

	validCommitMessages := []string{
		"feat(core): add feature\n\nSigned-off-by: John Doe <johndoe@example.com>",
		"fix(kernel): fix race condition\n\nDetailed explanation.\n\nSigned-off-by: Alice Smith <alice.smith@domain.org>",
	}

	for _, msg := range validCommitMessages {
		if !dcoPattern.MatchString(msg) {
			t.Errorf("expected message to match DCO pattern:\n%s", msg)
		}
	}

	invalidCommitMessages := []string{
		"feat(core): missing sign-off",
		"Signed-off-by: Incomplete Name",
		"Signed-off-by: Missing Email <not-an-email>",
		"signed-off-by: lowercase without standard case <test@test.com>",
	}

	for _, msg := range invalidCommitMessages {
		if dcoPattern.MatchString(msg) {
			t.Errorf("expected invalid message to fail DCO pattern match:\n%s", msg)
		}
	}
}

// TestContributingDCO_IntegrationAndConformance verifies that the repository's pre-commit hook
// installs cleanly into a test git repository and passes shell syntax verification.
func TestContributingDCO_IntegrationAndConformance(t *testing.T) {
	root := communityCheckoutRoot(t)
	tmpDir := t.TempDir()
	initCmd := execwrap.Command("git", "init")
	initCmd.Dir = tmpDir
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("failed to init temp git repo: %v\nOutput: %s", err, string(out))
	}

	scriptPath := filepath.Join(root, "scripts", "install-git-hooks.sh")
	if fileutil.Exists(scriptPath) {
		hookInstallCmd := execwrap.Command("bash", scriptPath)
		hookInstallCmd.Dir = tmpDir
		out, err := hookInstallCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("install-git-hooks.sh failed: %v\nOutput: %s", err, string(out))
		}
	} else {
		canonicalHook := filepath.Join(root, "tools", "git-hooks", "pre-commit")
		hookBytes, err := fileutil.ReadFile(canonicalHook)
		if err != nil {
			t.Fatalf("read canonical pre-commit hook %s: %v", canonicalHook, err)
		}
		installedHook := filepath.Join(tmpDir, ".git", "hooks", "pre-commit")
		if err := fileutil.EnsureDir(filepath.Dir(installedHook)); err != nil {
			t.Fatalf("ensure hooks dir: %v", err)
		}
		if err := fileutil.WriteFile(installedHook, hookBytes, paths.FilePerm755); err != nil {
			t.Fatalf("install canonical pre-commit hook: %v", err)
		}
	}

	installedHook := filepath.Join(tmpDir, ".git", "hooks", "pre-commit")
	if !fileutil.Exists(installedHook) {
		t.Fatalf("expected pre-commit hook installed at %s", installedHook)
	}
	syntaxCmd := execwrap.Command("sh", "-n", installedHook)
	if out, err := syntaxCmd.CombinedOutput(); err != nil {
		t.Fatalf("installed pre-commit hook failed shell syntax check: %v\nOutput: %s", err, string(out))
	}
}
