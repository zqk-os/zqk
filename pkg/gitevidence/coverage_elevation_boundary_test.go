package gitevidence

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestGitRefTokenAndSplitRepoCommitEntry_Boundaries(t *testing.T) {
	t.Parallel()

	if err := validateGitRefToken("branch_name", "   "); err == nil || !strings.Contains(err.Error(), "cannot be empty") {
		t.Fatalf("expected empty ref token error, got %v", err)
	}

	root := t.TempDir()
	filePath := filepath.Join(root, "not-a-dir")
	if err := fileutil.WriteFile(filePath, []byte("plain file"), paths.FilePerm644); err != nil {
		t.Fatalf("write regular file: %v", err)
	}

	fallbackCases := []string{
		"   :deadbeef",
		"subrepo:   ",
		"missing-subrepo:deadbeef",
		"not-a-dir:deadbeef",
	}
	for _, raw := range fallbackCases {
		gotRoot, gotSHA := splitRepoCommitEntry(root, raw)
		if gotRoot != root || gotSHA != raw {
			t.Fatalf("splitRepoCommitEntry(%q) = (%q, %q), want fallback (%q, %q)", raw, gotRoot, gotSHA, root, raw)
		}
	}
}

func TestValidateBacklogCommitHashes_NonAncestorAndProcessOnlyCAS(t *testing.T) {
	t.Setenv(zqkenv.TestBypassGitevidence().Key, "")
	dir := initCoverageGitRepo(t)

	writeAndCommitFile(t, dir, "pkg/base.go", "package base\n", "chore: initial main base")

	// Commit on unmerged feature branch is not an ancestor of main.
	runManagedGit(t, dir, "checkout", "-b", "feature/unmerged-302")
	unmergedSHA := writeAndCommitFile(t, dir, "pkg/feature.go", "package feature\n", "feat: implement BLI-UNMERGED-302")

	err := ValidateBacklogCommitHashes(dir, "BLI-UNMERGED-302", "main", []string{unmergedSHA})
	if err == nil || !strings.Contains(err.Error(), "not an ancestor of branch_name") {
		t.Fatalf("expected non-ancestor rejection, got %v", err)
	}

	// Process-only CAS commit mentioning the BLI ID must still fail product-path verification.
	runManagedGit(t, dir, "checkout", "main")
	casRel := filepath.Join(paths.ProcessBacklogDir, "BLI-CAS-ONLY-302.yaml")
	casSHA := writeAndCommitFile(t, dir, casRel, "id: BLI-CAS-ONLY-302\n", "chore: promote BLI-CAS-ONLY-302")

	err = ValidateBacklogCommitHashes(dir, "BLI-CAS-ONLY-302", "main", []string{casSHA})
	if err == nil || !strings.Contains(err.Error(), "no product-path changes") {
		t.Fatalf("expected process-only CAS rejection, got %v", err)
	}
}

func TestResolveCycleToken_SkipsDirsNonYAMLUnreadableAndMiss(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	plansDir := filepath.Join(root, paths.ProcessPriorityPlansDir)
	if err := fileutil.MkdirAll(filepath.Join(plansDir, "00-nested-dir"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir nested dir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(plansDir, "01-readme.txt"), []byte("ignore"), paths.FilePerm644); err != nil {
		t.Fatalf("write non-yaml file: %v", err)
	}
	brokenYAML := filepath.Join(plansDir, "02-broken.yaml")
	if err := fileutil.Symlink(filepath.Join(plansDir, "missing-target.yaml"), brokenYAML); err != nil {
		t.Fatalf("create dangling yaml symlink: %v", err)
	}
	noTitleYAML := filepath.Join(plansDir, "03-no-title.yaml")
	if err := fileutil.WriteFile(noTitleYAML, []byte("id: PRI-NO-TITLE-302\nstatus: draft\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write no-title yaml: %v", err)
	}

	if got := resolveCycleToken(root, "PRI-NO-TITLE-302"); got != "" {
		t.Fatalf("expected empty token when matching plan has no title line, got %q", got)
	}
	if got := resolveCycleToken(root, "PRI-UNKNOWN-302"); got != "" {
		t.Fatalf("expected empty token when no plan matches, got %q", got)
	}

	matchYAML := filepath.Join(plansDir, "04-cycle.yaml")
	if err := fileutil.WriteFile(matchYAML, []byte("id: PRI-FOUND-302\ntitle: \"Cycle 302: Coverage Elevation\"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write matching yaml: %v", err)
	}
	if got := resolveCycleToken(root, "PRI-FOUND-302"); got != "Cycle 302" {
		t.Fatalf("expected Cycle 302 after skipping non-matching entries, got %q", got)
	}
}
