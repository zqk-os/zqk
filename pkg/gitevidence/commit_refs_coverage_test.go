package gitevidence

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func runManagedGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitOutput(dir, args...)
	if err != nil {
		t.Fatalf("git %v failed: %v", args, err)
	}
	return strings.TrimSpace(out)
}

func initCoverageGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runManagedGit(t, dir, "init", "-b", "main")
	runManagedGit(t, dir, "config", "user.email", "cov@example.com")
	runManagedGit(t, dir, "config", "user.name", "Coverage Bot")
	runManagedGit(t, dir, "config", "commit.gpgsign", "false")
	return dir
}

func writeAndCommitFile(t *testing.T, dir, relPath, content, msg string) string {
	t.Helper()
	full := filepath.Join(dir, relPath)
	if err := fileutil.MkdirAll(filepath.Dir(full), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := fileutil.WriteFile(full, []byte(content), paths.FilePerm644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	runManagedGit(t, dir, "add", relPath)
	runManagedGit(t, dir, "commit", "-m", msg)
	return runManagedGit(t, dir, "rev-parse", "HEAD")
}

func TestValidateBacklogCommitHashes_InputGuardsAndBypass(t *testing.T) {
	// Bypass env var short-circuits both validators.
	t.Setenv(zqkenv.TestBypassGitevidence().Key, "1")
	if err := ValidateBacklogCommitHashes("", "", "", nil); err != nil {
		t.Fatalf("expected bypass nil error, got %v", err)
	}
	if err := ValidateBranchAncestorOfTrunk("", ""); err != nil {
		t.Fatalf("expected trunk bypass nil error, got %v", err)
	}

	// Disable bypass and test required-argument guards.
	t.Setenv(zqkenv.TestBypassGitevidence().Key, "")
	if err := ValidateBacklogCommitHashes("/tmp", "   ", "main", []string{"abc"}); err == nil {
		t.Fatal("expected error for empty backlog item id")
	}
	if err := ValidateBacklogCommitHashes("/tmp", "BLI-1", "main", nil); err == nil {
		t.Fatal("expected error for empty commit_hashes slice")
	}
	if err := ValidateBacklogCommitHashes("   ", "BLI-1", "main", []string{"abc"}); err == nil {
		t.Fatal("expected error for empty repo root")
	}

	dir := initCoverageGitRepo(t)
	sha := writeAndCommitFile(t, dir, "pkg/foo.go", "package foo\n", "feat: implement BLI-EMPTY-HASH-TEST")

	// Empty entry inside commit_hashes must fail even when another hash is valid.
	if err := ValidateBacklogCommitHashes(dir, "BLI-EMPTY-HASH-TEST", "main", []string{"   ", sha}); err == nil {
		t.Fatal("expected error for empty entry in commit_hashes")
	}

	// Unresolvable SHA must fail.
	if err := ValidateBacklogCommitHashes(dir, "BLI-EMPTY-HASH-TEST", "main", []string{"deadbeefdeadbeef"}); err == nil {
		t.Fatal("expected error for unresolvable commit hash")
	}
}

func TestValidateBacklogCommitHashesWithPlan_PlanIDCycleTokenAndFallbacks(t *testing.T) {
	t.Setenv(zqkenv.TestBypassGitevidence().Key, "")
	dir := initCoverageGitRepo(t)

	// Create priority_plans directory with a subdir, a non-yaml file, and a matching plan YAML.
	plansDir := filepath.Join(dir, paths.ProcessPriorityPlansDir)
	if err := fileutil.MkdirAll(filepath.Join(plansDir, "nested-dir"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(plansDir, "README.txt"), []byte("ignore me"), paths.FilePerm644); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	planYAML := "id: PRI-CYCLE-99\ntitle: \"Cycle 99: Deterministic Evidence\"\n"
	if err := fileutil.WriteFile(filepath.Join(plansDir, "PRI-CYCLE-99.yaml"), []byte(planYAML), paths.FilePerm644); err != nil {
		t.Fatalf("write plan yaml: %v", err)
	}
	noTokenYAML := "id: PRI-NO-CYCLE\ntitle: \"Plain Plan Title\"\n"
	if err := fileutil.WriteFile(filepath.Join(plansDir, "PRI-NO-CYCLE.yaml"), []byte(noTokenYAML), paths.FilePerm644); err != nil {
		t.Fatalf("write no-token yaml: %v", err)
	}

	// Commit mentioning only the cycle token ("cycle 99") should pass via resolveCycleToken.
	shaCycle := writeAndCommitFile(t, dir, "pkg/cycle.go", "package cycle\n", "feat(core): land cycle 99 hardening")
	if err := ValidateBacklogCommitHashesWithPlan(dir, "BLI-CYCLE-99", "PRI-CYCLE-99", "deleted-feature-branch", []string{shaCycle}); err != nil {
		t.Fatalf("expected cycle-token match + main fallback to succeed, got %v", err)
	}

	// Commit mentioning plan ID directly should also succeed.
	shaPlan := writeAndCommitFile(t, dir, "pkg/plan.go", "package plan\n", "feat(core): complete PRI-NO-CYCLE work")
	if err := ValidateBacklogCommitHashesWithPlan(dir, "BLI-OTHER", "PRI-NO-CYCLE", "main", []string{shaPlan}); err != nil {
		t.Fatalf("expected planID match to succeed, got %v", err)
	}

	// Commit on a non-main branch when main does not exist (HEAD fallback).
	dirNoMain := t.TempDir()
	runManagedGit(t, dirNoMain, "init", "-b", "trunk")
	runManagedGit(t, dirNoMain, "config", "user.email", "cov@example.com")
	runManagedGit(t, dirNoMain, "config", "user.name", "Coverage Bot")
	runManagedGit(t, dirNoMain, "config", "commit.gpgsign", "false")
	shaTrunk := writeAndCommitFile(t, dirNoMain, "pkg/trunk.go", "package trunk\n", "feat: BLI-TRUNK-1")
	if err := ValidateBacklogCommitHashes(dirNoMain, "BLI-TRUNK-1", "deleted-branch", []string{shaTrunk}); err != nil {
		t.Fatalf("expected HEAD fallback when main does not exist, got %v", err)
	}
}

func TestValidateBranchAncestorOfTrunk_AllPaths(t *testing.T) {
	t.Setenv(zqkenv.TestBypassGitevidence().Key, "")

	if err := ValidateBranchAncestorOfTrunk("/tmp", "   "); err == nil {
		t.Fatal("expected error for empty branchName")
	}
	if err := ValidateBranchAncestorOfTrunk("   ", "main"); err == nil {
		t.Fatal("expected error for empty repoRoot")
	}

	dir := initCoverageGitRepo(t)
	writeAndCommitFile(t, dir, "pkg/base.go", "package base\n", "chore: initial base")

	// Unresolvable branch fails.
	if err := ValidateBranchAncestorOfTrunk(dir, "no-such-branch"); err == nil {
		t.Fatal("expected error for unresolvable branch")
	}

	// main is an ancestor of main.
	if err := ValidateBranchAncestorOfTrunk(dir, "main"); err != nil {
		t.Fatalf("expected main to be ancestor of main, got %v", err)
	}

	// Unmerged feature branch fails ancestor check.
	runManagedGit(t, dir, "checkout", "-b", "feature/unmerged")
	writeAndCommitFile(t, dir, "pkg/feat.go", "package feat\n", "feat: unmerged work")
	if err := ValidateBranchAncestorOfTrunk(dir, "feature/unmerged"); err == nil {
		t.Fatal("expected error for unmerged feature branch")
	}
}

func TestHelpers_ShortProductPathAndCycleToken(t *testing.T) {
	if got := short("1234567890"); got != "1234567890" {
		t.Fatalf("expected unchanged 10-char hash, got %q", got)
	}
	if got := short("1234567890abcdef"); got != "1234567890" {
		t.Fatalf("expected truncated 10-char hash, got %q", got)
	}
	if isProductEvidencePath(paths.ProcessDir + "/backlog_items/BLI-1.yaml") {
		t.Fatal("process dir path should not count as product evidence")
	}
	if isProductEvidencePath(paths.ProcessInternalDir + "/specs/x.yaml") {
		t.Fatal("process internal dir path should not count as product evidence")
	}
	if !isProductEvidencePath("pkg/gitevidence/commit_refs.go") {
		t.Fatal("Go source path should count as product evidence")
	}
	if got := resolveCycleToken("", "PRI-1"); got != "" {
		t.Fatalf("expected empty cycle token for empty repoRoot, got %q", got)
	}
	if got := resolveCycleToken(t.TempDir(), "PRI-MISSING"); got != "" {
		t.Fatalf("expected empty cycle token for missing plans dir, got %q", got)
	}
}
