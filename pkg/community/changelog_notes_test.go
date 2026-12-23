package community

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestChangeLogReleaseNotes_FunctionalAcceptance verifies that CHANGELOG.md and RELEASE_NOTES.md
// are synthesized during packaging and contain release highlights.
func TestChangeLogReleaseNotes_FunctionalAcceptance(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in -short mode")
	}
	root := communityCheckoutRoot(t)
	scriptPath := filepath.Join(root, "scripts", "package-community.sh")
	if !fileutil.Exists(scriptPath) {
		t.Fatalf("package-community.sh missing at %s", scriptPath)
	}

	distDir := filepath.Join(t.TempDir(), "dist-community")
	testVersion := "v0.0.0-test"

	cmd := execwrap.Command("bash", scriptPath, testVersion, "--dry")
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "ZQK_DIST_DIR="+distDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("package-community.sh --dry failed: %v\nOutput:\n%s", err, string(out))
	}

	// 1. Verify CHANGELOG.md exists and contains version and highlights
	changelogPath := filepath.Join(distDir, "CHANGELOG.md")
	if !fileutil.Exists(changelogPath) {
		t.Fatalf("CHANGELOG.md missing in %s", distDir)
	}
	changelogBytes, err := fileutil.ReadFile(changelogPath)
	if err != nil {
		t.Fatalf("failed to read CHANGELOG.md: %v", err)
	}
	changelogContent := string(changelogBytes)
	if !strings.Contains(changelogContent, "v0.0.0-test") {
		t.Errorf("expected version v0.0.0-test in CHANGELOG.md, got:\n%s", changelogContent)
	}
	if !strings.Contains(changelogContent, "Highlights") {
		t.Errorf("expected Highlights section in CHANGELOG.md")
	}

	// 2. Verify RELEASE_NOTES.md exists and contains installation instructions
	notesPath := filepath.Join(distDir, "RELEASE_NOTES.md")
	if !fileutil.Exists(notesPath) {
		t.Fatalf("RELEASE_NOTES.md missing in %s", distDir)
	}
	notesBytes, err := fileutil.ReadFile(notesPath)
	if err != nil {
		t.Fatalf("failed to read RELEASE_NOTES.md: %v", err)
	}
	notesContent := string(notesBytes)
	if !strings.Contains(notesContent, "brew install zqk-os/tap/zqk") && !strings.Contains(notesContent, "brew tap zqk-os/tap") {
		t.Errorf("expected brew install/tap instructions in RELEASE_NOTES.md")
	}
	if !strings.Contains(notesContent, "checksums.txt") {
		t.Errorf("expected checksums.txt instructions in RELEASE_NOTES.md")
	}
}

// TestChangeLogReleaseNotes_BoundaryAndErrorHandling verifies that packaging fails-closed
// if required environment or arguments are invalid.
func TestChangeLogReleaseNotes_BoundaryAndErrorHandling(t *testing.T) {
	root := communityCheckoutRoot(t)
	scriptPath := filepath.Join(root, "scripts", "package-community.sh")
	if !fileutil.Exists(scriptPath) {
		t.Fatalf("package-community.sh missing at %s", scriptPath)
	}

	// Test with invalid version string
	cmd := execwrap.Command("bash", scriptPath, "invalid-semver", "--dry")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Errorf("expected packaging to fail with invalid-semver, but succeeded:\n%s", string(out))
	}
}

// TestChangeLogReleaseNotes_IntegrationAndConformance verifies that tarball checksums
// and release notes match artifact outputs.
func TestChangeLogReleaseNotes_IntegrationAndConformance(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping in -short mode")
	}
	root := communityCheckoutRoot(t)
	testScript := filepath.Join(root, "scripts", "test_package_community.sh")
	if fileutil.Exists(testScript) {
		cmd := execwrap.Command("bash", testScript)
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("test_package_community.sh failed: %v\nOutput:\n%s", err, string(out))
		}
		if !strings.Contains(string(out), "All expected artifacts and formula were successfully generated and verified") {
			t.Errorf("expected success verification in packaging output, got:\n%s", string(out))
		}
		return
	}

	pkgScript := filepath.Join(root, "scripts", "package-community.sh")
	if !fileutil.Exists(pkgScript) {
		t.Fatalf("package-community.sh missing at %s", pkgScript)
	}
	distDir := filepath.Join(t.TempDir(), "dist-notes-conformance")
	cmd := execwrap.Command("bash", pkgScript, "v0.0.0-test", "--dry")
	cmd.Dir = root
	cmd.Env = append(cmd.Environ(), "ZQK_DIST_DIR="+distDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("package-community.sh --dry failed: %v\nOutput:\n%s", err, string(out))
	}
	for _, artifact := range []string{"checksums.txt", "CHANGELOG.md", "RELEASE_NOTES.md"} {
		if !fileutil.Exists(filepath.Join(distDir, artifact)) {
			t.Errorf("expected generated release artifact %s in %s", artifact, distDir)
		}
	}
}
