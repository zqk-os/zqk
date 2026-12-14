package validation

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/objects"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// TestNestedRepoCompleteGate_GH2880 mirrors the issue setup: kernel root is not a git
// repo, product work lives in a nested git repo, and a backlog_item cites that commit
// via commit_hashes + list-typed code_location. The complete-gate commit evidence
// check must honour code_location; <repo_path>:<sha> must also resolve.
func TestNestedRepoCompleteGate_GH2880(t *testing.T) {
	t.Parallel()

	kernelDir := t.TempDir()
	nestedDir := filepath.Join(kernelDir, "nested")
	if err := fileutil.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}

	runGit := func(dir string, args ...string) string {
		t.Helper()
		out, err := gitCmdOutput(dir, args...)
		if err != nil {
			t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, out)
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
	runGit(nestedDir, "commit", "-m", "[BLI-STARTER-COMMUNITY-001] nested work")
	sha := runGit(nestedDir, "rev-parse", "HEAD")
	branch := runGit(nestedDir, "rev-parse", "--abbrev-ref", "HEAD")

	gv := NewGoValidator()
	opts := &ValidationOptions{ProjectRoot: kernelDir, CurrentState: objects.ObjectStatusInProgress}

	t.Run("code_location_list_honoured", func(t *testing.T) {
		obj := map[string]any{
			objects.FieldKeyID:           "BLI-STARTER-COMMUNITY-001",
			objects.FieldKeyCommitHashes: []string{sha},
			objects.FieldKeyBranchName:   branch,
			objects.FieldKeyCodeLocation: []string{nestedDir},
		}
		if err := gv.commitHashesGitMutationEvidenceErr(obj, opts); err != nil {
			t.Fatalf("expected code_location list to resolve nested commit evidence, got: %v", err)
		}
		if got := resolveCommitEvidenceRepoRoot(kernelDir, obj); got != filepath.Clean(nestedDir) {
			t.Fatalf("resolveCommitEvidenceRepoRoot = %q, want %q", got, filepath.Clean(nestedDir))
		}
	})

	t.Run("code_location_relative_path", func(t *testing.T) {
		obj := map[string]any{
			objects.FieldKeyID:           "BLI-STARTER-COMMUNITY-001",
			objects.FieldKeyCommitHashes: []string{sha},
			objects.FieldKeyBranchName:   branch,
			objects.FieldKeyCodeLocation: []any{"nested"},
		}
		if err := gv.commitHashesGitMutationEvidenceErr(obj, opts); err != nil {
			t.Fatalf("expected relative code_location to resolve nested commit evidence, got: %v", err)
		}
	})

	t.Run("repo_path_sha_form", func(t *testing.T) {
		obj := map[string]any{
			objects.FieldKeyID:           "BLI-STARTER-COMMUNITY-001",
			objects.FieldKeyCommitHashes: []string{"nested:" + sha},
			objects.FieldKeyBranchName:   branch,
		}
		if err := gv.commitHashesGitMutationEvidenceErr(obj, opts); err != nil {
			t.Fatalf("expected <repo_path>:<sha> to resolve nested commit evidence, got: %v", err)
		}
	})

	t.Run("without_code_location_still_fails", func(t *testing.T) {
		obj := map[string]any{
			objects.FieldKeyID:           "BLI-STARTER-COMMUNITY-001",
			objects.FieldKeyCommitHashes: []string{sha},
			objects.FieldKeyBranchName:   branch,
		}
		err := gv.commitHashesGitMutationEvidenceErr(obj, opts)
		if err == nil {
			t.Fatal("expected failure when kernel root has no git and code_location is unset")
		}
		if !strings.Contains(err.Error(), "code_location") || !strings.Contains(err.Error(), "<repo_path>:<sha>") {
			t.Fatalf("expected actionable cross-repo guidance, got: %v", err)
		}
	})

	t.Run("promote_to_complete_commit_precondition_met", func(t *testing.T) {
		// Mirrors promote --to complete dry-run commit gate: transition into complete
		// must not report unmet git mutation evidence when code_location points at the
		// nested repository. Empty criteria_refs still fail their own gate; this asserts
		// the commit precondition specifically is satisfied.
		obj := map[string]any{
			objects.FieldKeyID:           "BLI-STARTER-COMMUNITY-001",
			objects.FieldKeyKind:         objects.KindBacklogItem,
			objects.FieldKeyStatus:       objects.ObjectStatusInProgress,
			objects.FieldKeyCommitHashes: []string{sha},
			objects.FieldKeyBranchName:   branch,
			objects.FieldKeyCodeLocation: []string{nestedDir},
			objects.FieldKeyCriteriaRefs: []string{"CRIT-NESTED-1"},
		}
		lifecycleOpts := &ValidationOptions{
			ProjectRoot:       kernelDir,
			CurrentState:      objects.ObjectStatusInProgress,
			ValidateLifecycle: true,
			ObjectStatusLookup: func(id string) (string, error) {
				if id == "CRIT-NESTED-1" {
					return objects.ObjectStatusValidated, nil
				}
				return objects.ObjectStatusInProgress, nil
			},
		}
		errs, _ := gv.validateLifecycleState(t.Context(), objects.KindBacklogItem, objects.ObjectStatusComplete, objects.ObjectStatusInProgress, obj, lifecycleOpts)
		for _, e := range errs {
			if strings.Contains(strings.ToLower(e.Message), "commit_hashes") || strings.Contains(strings.ToLower(e.Message), "git mutation evidence") {
				t.Fatalf("commit precondition still unmet with code_location set: %v", e.Message)
			}
		}
	})
}

func TestResolveCommitEvidenceRepoRoot_PrefersGitRepoInList(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	filePath := filepath.Join(root, "pkg", "foo.go")
	if err := fileutil.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := fileutil.WriteFile(filePath, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	repoDir := filepath.Join(root, "product")
	if err := fileutil.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir product: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}

	obj := map[string]any{
		objects.FieldKeyCodeLocation: []string{"pkg/foo.go", "product"},
	}
	got := resolveCommitEvidenceRepoRoot(root, obj)
	if got != filepath.Clean(repoDir) {
		t.Fatalf("got %q, want product git repo %q", got, filepath.Clean(repoDir))
	}
}

func gitCmdOutput(dir string, args ...string) (string, error) {
	cmd := execwrap.Command("git", args...)
	cmd.Dir = dir
	stdout, stderr, err := execwrap.RunWithBuffers(cmd)
	if err != nil {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s", msg)
	}
	return stdout, nil
}
