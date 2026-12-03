package system

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func runGitForKeystoreTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := execwrap.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed in %s: %v\noutput: %s", args, dir, err, string(out))
	}
	return string(out)
}

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	runGitForKeystoreTest(t, root, "init")
	runGitForKeystoreTest(t, root, "config", "user.email", "security-test@example.com")
	runGitForKeystoreTest(t, root, "config", "user.name", "Security Test")
	runGitForKeystoreTest(t, root, "checkout", "-b", "feat/security-test")
	runGitForKeystoreTest(t, root, "commit", "--allow-empty", "-m", "initial commit")
	return root
}

func TestGitignoreIgnoresKeystoreAndRuntimeLogs(t *testing.T) {
	t.Parallel()

	root := initTempGitRepo(t)
	gitignorePath := filepath.Join(root, ".gitignore")
	if err := updateGitignore(gitignorePath); err != nil {
		t.Fatalf("updateGitignore failed: %v", err)
	}

	ignoredTargets := []string{
		filepath.ToSlash(filepath.Join(paths.ProjectDataDir, "keystore", "auditor.priv")),
		filepath.ToSlash(filepath.Join(paths.ProjectDataDir, "mcp", "logs", "test.log")),
		filepath.ToSlash(filepath.Join(paths.ProjectDataDir, "daemon_crash.log")),
	}
	for _, target := range ignoredTargets {
		cmd := execwrap.Command("git", "check-ignore", "-q", target)
		cmd.Dir = root
		if err := cmd.Run(); err != nil {
			t.Errorf("expected git check-ignore to ignore %s, got err: %v", target, err)
		}
	}
}

func TestPreCommitHook_BlocksStagedKeystoreWithoutScanSecretsScript(t *testing.T) {
	t.Parallel()

	root := initTempGitRepo(t)

	// Create .zqk directory and a stub bin/zqk so the hook runs all gates cleanly
	// without requiring a full kernel graph, while scripts/scan-secrets.sh is ABSENT.
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	keystoreDir := filepath.Join(zqkDir, "keystore")
	binDir := filepath.Join(root, "bin")
	if err := fileutil.EnsureDir(keystoreDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.EnsureDir(binDir); err != nil {
		t.Fatal(err)
	}
	stubBin := filepath.Join(binDir, "zqk")
	if err := fileutil.WriteFile(stubBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := EnsureGitHooks(root, nil); err != nil {
		t.Fatalf("EnsureGitHooks failed: %v", err)
	}
	preCommitHook := filepath.Join(root, ".git", "hooks", "pre-commit")

	// Confirm scripts/scan-secrets.sh does NOT exist.
	if fileutil.Exists(filepath.Join(root, "scripts", "scan-secrets.sh")) {
		t.Fatal("test precondition violated: scripts/scan-secrets.sh should not exist")
	}

	// Stage .zqk/keystore/auditor.priv (force-add in case global gitignore exists).
	privPath := filepath.Join(keystoreDir, "auditor.priv")
	if err := fileutil.WriteSecureFile(privPath, []byte("test-auditor-private-key-material\n")); err != nil {
		t.Fatal(err)
	}
	runGitForKeystoreTest(t, root, "add", "-f", privPath)

	// Execute the generated pre-commit hook: MUST fail closed (exit 1).
	hookCmd := execwrap.Command("/bin/sh", preCommitHook)
	hookCmd.Dir = root
	out, err := hookCmd.CombinedOutput()
	if err == nil {
		t.Fatalf("expected pre-commit hook to block staged auditor.priv, but it succeeded:\n%s", string(out))
	}
	outStr := string(out)
	for _, want := range []string{
		"FAIL-CLOSED KEYSTORE PRIVATE KEY LEAK VIOLATION",
		"auditor.priv",
		"git reset HEAD",
		"SECURITY.md",
	} {
		if !strings.Contains(outStr, want) {
			t.Errorf("expected pre-commit failure output to contain %q, got:\n%s", want, outStr)
		}
	}

	// Unstage the private key and stage a clean file: hook MUST succeed and emit
	// the explicit informational notice when scripts/scan-secrets.sh is absent.
	runGitForKeystoreTest(t, root, "reset", "HEAD", privPath)
	cleanFile := filepath.Join(root, "README.txt")
	if err := fileutil.WriteStandardFile(cleanFile, []byte("clean\n")); err != nil {
		t.Fatal(err)
	}
	runGitForKeystoreTest(t, root, "add", cleanFile)

	cleanCmd := execwrap.Command("/bin/sh", preCommitHook)
	cleanCmd.Dir = root
	cleanOut, cleanErr := cleanCmd.CombinedOutput()
	if cleanErr != nil {
		t.Fatalf("expected pre-commit hook to pass for clean file, got %v:\n%s", cleanErr, string(cleanOut))
	}
	if !strings.Contains(string(cleanOut), "[info] Optional scripts/scan-secrets.sh not present; built-in keystore leak guard active.") {
		t.Errorf("expected informational notice when scripts/scan-secrets.sh is absent, got:\n%s", string(cleanOut))
	}
}

func TestCheckTrackedKeystoreSecurity_FlagsTrackedAndPassesWhenUntrackedOrNonGit(t *testing.T) {
	t.Parallel()

	t.Run("non-git directory passes with zero violations", func(t *testing.T) {
		t.Parallel()
		nonGitDir := t.TempDir()
		keystoreDir := filepath.Join(nonGitDir, paths.ProjectDataDir, "keystore")
		if err := fileutil.EnsureDir(keystoreDir); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteSecureFile(filepath.Join(keystoreDir, "auditor.priv"), []byte("key")); err != nil {
			t.Fatal(err)
		}

		res := checkTrackedKeystoreSecurity(nonGitDir)
		if len(res) != 0 {
			t.Fatalf("expected 0 violations in non-git dir, got %+v", res)
		}
	})

	t.Run("untracked and gitignored keystore passes", func(t *testing.T) {
		t.Parallel()
		root := initTempGitRepo(t)
		if err := updateGitignore(filepath.Join(root, ".gitignore")); err != nil {
			t.Fatal(err)
		}
		keystoreDir := filepath.Join(root, paths.ProjectDataDir, "keystore")
		if err := fileutil.EnsureDir(keystoreDir); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteSecureFile(filepath.Join(keystoreDir, "auditor.priv"), []byte("key")); err != nil {
			t.Fatal(err)
		}

		res := checkTrackedKeystoreSecurity(root)
		if len(res) != 0 {
			t.Fatalf("expected 0 violations when auditor.priv is untracked/ignored, got %+v", res)
		}
	})

	t.Run("git-tracked auditor.priv triggers Layer-0 security violation", func(t *testing.T) {
		t.Parallel()
		root := initTempGitRepo(t)
		keystoreDir := filepath.Join(root, paths.ProjectDataDir, "keystore")
		if err := fileutil.EnsureDir(keystoreDir); err != nil {
			t.Fatal(err)
		}
		privPath := filepath.Join(keystoreDir, "auditor.priv")
		if err := fileutil.WriteSecureFile(privPath, []byte("key")); err != nil {
			t.Fatal(err)
		}
		runGitForKeystoreTest(t, root, "add", "-f", privPath)

		res := appendTrackedKeystoreResults(nil, root, nil)
		if len(res) != 1 {
			t.Fatalf("expected 1 security CheckResult for tracked auditor.priv, got %d: %+v", len(res), res)
		}
		if res[0].ObjectID != keystoreTrackedSecurityObjID {
			t.Errorf("expected ObjectID %q, got %q", keystoreTrackedSecurityObjID, res[0].ObjectID)
		}
		if len(res[0].Issues) != 1 {
			t.Fatalf("expected 1 issue, got %d", len(res[0].Issues))
		}
		iss := res[0].Issues[0]
		if iss.Tier != 1 || iss.Category != categoryIntegrity {
			t.Errorf("expected Layer-0 integrity issue (Tier=1, Category=%q), got Tier=%d Category=%q", categoryIntegrity, iss.Tier, iss.Category)
		}
		if !strings.Contains(iss.Message, "git rm --cached") || !strings.Contains(iss.Message, "auditor.priv") {
			t.Errorf("expected remediation and auditor.priv in message, got: %s", iss.Message)
		}

		// Verify evaluateSystemCheckPristine treats it as a fail-closed Layer-0 blocker (exit code 2).
		evalErr := evaluateSystemCheckPristine(res, nil, root)
		var scErr *SystemCheckError
		if !errors.As(evalErr, &scErr) || scErr.ExitCodeVal != 2 {
			t.Fatalf("expected Layer-0 SystemCheckError with exit code 2, got %v", evalErr)
		}
	})
}
