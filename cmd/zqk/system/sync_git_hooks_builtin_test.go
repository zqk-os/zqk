package system

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const legacyV092PreCommitHook = `#!/bin/sh
#
# Pre-commit hook for ZQK
# Fail-closed enforcement for projects initialized with ZQK (v0.9.2 legacy template):
# 4. Secret & Credential Leak Scanning Gate (scripts/scan-secrets.sh)

set -e

REPO_ROOT="$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
cd "$REPO_ROOT" || exit 1
export ZQK_PROJECT_ROOT="$REPO_ROOT"

if [ ! -d "$REPO_ROOT/.zqk" ]; then
	exit 0
fi

if [ -f "$REPO_ROOT/scripts/scan-secrets.sh" ]; then
	/bin/sh "$REPO_ROOT/scripts/scan-secrets.sh" "$REPO_ROOT"
fi
`

func TestSyncGitHooks_UpgradesLegacyPreCommitTemplateAndBlocksStagedKeystore(t *testing.T) {
	// Not parallel because we set ZQK_PROJECT_ROOT to exercise the default
	// zero-flag `zqk system sync-git-hooks` invocation (no --source/--target).
	root := initTempGitRepo(t)
	t.Setenv("ZQK_PROJECT_ROOT", root)

	// Prepare .zqk/keystore and a stub bin/zqk (no scripts/scan-secrets.sh).
	zqkDir := filepath.Join(root, paths.ProjectDataDir)
	keystoreDir := filepath.Join(zqkDir, keystoreSubdirName)
	binDir := filepath.Join(root, "bin")
	toolsDir := filepath.Join(root, "tools", "git-hooks")
	gitHooksDir := filepath.Join(root, ".git", "hooks")
	for _, dir := range []string{keystoreDir, binDir, toolsDir, gitHooksDir} {
		if err := fileutil.EnsureDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := fileutil.WriteFile(filepath.Join(binDir, "zqk"), []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	toolsPreCommit := filepath.Join(toolsDir, preCommitHookName)
	installedPreCommit := filepath.Join(gitHooksDir, preCommitHookName)
	if err := fileutil.WriteFile(toolsPreCommit, []byte(legacyV092PreCommitHook), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(installedPreCommit, []byte(legacyV092PreCommitHook), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	// 1. --dry-run must detect stale zqk-managed template and MUST NOT report "All git hooks are up to date."
	dryCmd := NewSyncGitHooksCmd()
	dryBuf := new(bytes.Buffer)
	dryCmd.SetOut(dryBuf)
	dryCmd.SetErr(dryBuf)
	dryCmd.SetArgs([]string{"--dry-run"})
	if err := dryCmd.Execute(); err == nil {
		t.Fatalf("expected --dry-run on legacy pre-commit template to fail out-of-sync, got nil (output: %s)", dryBuf.String())
	}
	dryOut := dryBuf.String()
	if strings.Contains(dryOut, "All git hooks are up to date.") {
		t.Fatalf("--dry-run must NOT report 'All git hooks are up to date.' for legacy template; output:\n%s", dryOut)
	}
	for _, want := range []string{
		"pre-commit template is older than this zqk version",
		".zqk/keystore",
		"would refresh tools/git-hooks/pre-commit",
	} {
		if !strings.Contains(dryOut, want) {
			t.Errorf("expected --dry-run output to contain %q, got:\n%s", want, dryOut)
		}
	}

	// Verify --dry-run left both files untouched.
	afterDryTools, err := fileutil.ReadFile(toolsPreCommit)
	if err != nil {
		t.Fatal(err)
	}
	if string(afterDryTools) != legacyV092PreCommitHook {
		t.Fatalf("--dry-run modified tools/git-hooks/pre-commit")
	}

	// 2. Defense-in-depth check in system check flags the legacy hook before refresh.
	preGuardResults := checkPreCommitKeystoreGuard(root)
	if len(preGuardResults) != 1 {
		t.Fatalf("expected 1 KEYSTORE-HOOK-GUARD-MISSING result before refresh, got %d: %+v", len(preGuardResults), preGuardResults)
	}
	if preGuardResults[0].ObjectID != keystoreHookGuardMissingObjID {
		t.Errorf("expected ObjectID %q, got %q", keystoreHookGuardMissingObjID, preGuardResults[0].ObjectID)
	}
	if !strings.Contains(preGuardResults[0].Issues[0].Message, "sync-git-hooks") {
		t.Errorf("expected remediation to mention sync-git-hooks, got: %s", preGuardResults[0].Issues[0].Message)
	}

	// 3. Running sync-git-hooks refreshes tools/git-hooks/pre-commit AND syncs .git/hooks/pre-commit.
	syncCmd := NewSyncGitHooksCmd()
	syncBuf := new(bytes.Buffer)
	syncCmd.SetOut(syncBuf)
	syncCmd.SetErr(syncBuf)
	// A nil argument slice makes Cobra fall back to os.Args, which contains the
	// test runner flags when this command runs inside a test binary.
	syncCmd.SetArgs([]string{})
	if err := syncCmd.Execute(); err != nil {
		t.Fatalf("sync-git-hooks failed: %v\noutput:\n%s", err, syncBuf.String())
	}
	syncOut := syncBuf.String()
	if !strings.Contains(syncOut, "Refreshed pre-commit template") {
		t.Errorf("expected refresh receipt in output, got:\n%s", syncOut)
	}
	if !strings.Contains(syncOut, "Updated pre-commit hook from template") {
		t.Errorf("expected .git/hooks/pre-commit update receipt in output, got:\n%s", syncOut)
	}

	assertExecutableHook(t, toolsPreCommit)
	assertExecutableHook(t, installedPreCommit)

	refreshedTools, err := fileutil.ReadFile(toolsPreCommit)
	if err != nil {
		t.Fatal(err)
	}
	if !matchesBuiltinTemplate(refreshedTools, defaultPreCommitHookScript) {
		t.Fatalf("tools/git-hooks/pre-commit was not refreshed to defaultPreCommitHookScript")
	}
	if !hasKeystoreLeakGuard(refreshedTools) {
		t.Fatalf("refreshed tools/git-hooks/pre-commit missing keystore leak guard")
	}

	refreshedInstalled, err := fileutil.ReadFile(installedPreCommit)
	if err != nil {
		t.Fatal(err)
	}
	if !matchesBuiltinTemplate(refreshedInstalled, defaultPreCommitHookScript) {
		t.Fatalf(".git/hooks/pre-commit was not synced with refreshed defaultPreCommitHookScript")
	}

	// 4. Subsequent --dry-run reports "All git hooks are up to date."
	dryAfterCmd := NewSyncGitHooksCmd()
	dryAfterBuf := new(bytes.Buffer)
	dryAfterCmd.SetOut(dryAfterBuf)
	dryAfterCmd.SetErr(dryAfterBuf)
	dryAfterCmd.SetArgs([]string{"--dry-run"})
	if err := dryAfterCmd.Execute(); err != nil {
		t.Fatalf("expected subsequent --dry-run to succeed, got %v\noutput:\n%s", err, dryAfterBuf.String())
	}
	if !strings.Contains(dryAfterBuf.String(), "All git hooks are up to date.") {
		t.Errorf("expected 'All git hooks are up to date.', got:\n%s", dryAfterBuf.String())
	}

	// 5. Defense-in-depth check in system check now passes cleanly.
	postGuardResults := checkPreCommitKeystoreGuard(root)
	if len(postGuardResults) != 0 {
		t.Fatalf("expected 0 hook guard warnings after refresh, got %+v", postGuardResults)
	}

	// 6. Executing the refreshed .git/hooks/pre-commit blocks a staged .zqk/keystore/auditor.priv.
	privPath := filepath.Join(keystoreDir, keystoreAuditorPrivFileName)
	if err := fileutil.WriteSecureFile(privPath, []byte("secret-auditor-key\n")); err != nil {
		t.Fatal(err)
	}
	runGitForKeystoreTest(t, root, "add", "-f", privPath)

	hookExec := execwrap.Command("/bin/sh", installedPreCommit)
	hookExec.Dir = root
	hookOut, hookErr := hookExec.CombinedOutput()
	if hookErr == nil {
		t.Fatalf("expected refreshed pre-commit hook to block staged auditor.priv, but it succeeded:\n%s", string(hookOut))
	}
	if !strings.Contains(string(hookOut), "FAIL-CLOSED KEYSTORE PRIVATE KEY LEAK VIOLATION") {
		t.Errorf("expected keystore leak violation message, got:\n%s", string(hookOut))
	}
}

func TestSyncGitHooks_CustomHandEditedHookPreservedWithoutForceAndOverwrittenWithForce(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	srcDir := filepath.Join(root, "tools", "git-hooks")
	tgtDir := filepath.Join(root, ".git", "hooks")
	if err := fileutil.EnsureDir(srcDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.EnsureDir(tgtDir); err != nil {
		t.Fatal(err)
	}

	customHook := "#!/bin/sh\n# My custom team linter\necho custom-check\nexit 0\n"
	srcPreCommit := filepath.Join(srcDir, preCommitHookName)
	tgtPreCommit := filepath.Join(tgtDir, preCommitHookName)
	if err := fileutil.WriteFile(srcPreCommit, []byte(customHook), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(tgtPreCommit, []byte(customHook), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}

	// Without --force: custom hook is preserved, warning emitted about missing .zqk/keystore guard.
	cmd := NewSyncGitHooksCmd()
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetArgs([]string{"--from-builtin", "--source", srcDir, "--target", tgtDir})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("sync-git-hooks without --force failed: %v\noutput:\n%s", err, buf.String())
	}
	out := buf.String()
	for _, want := range []string{
		"preserving hand-edited hook",
		".zqk/keystore",
		"--force",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("expected warning output to contain %q, got:\n%s", want, out)
		}
	}

	preserved, err := fileutil.ReadFile(srcPreCommit)
	if err != nil {
		t.Fatal(err)
	}
	if string(preserved) != customHook {
		t.Fatalf("custom hook was clobbered without --force: got %q", string(preserved))
	}

	// With --force: custom hook is overwritten with built-in template and synced to target.
	forceCmd := NewSyncGitHooksCmd()
	forceBuf := new(bytes.Buffer)
	forceCmd.SetOut(forceBuf)
	forceCmd.SetErr(forceBuf)
	forceCmd.SetArgs([]string{"--from-builtin", "--force", "--source", srcDir, "--target", tgtDir})
	if err := forceCmd.Execute(); err != nil {
		t.Fatalf("sync-git-hooks with --force failed: %v\noutput:\n%s", err, forceBuf.String())
	}
	if !strings.Contains(forceBuf.String(), "Overwrote custom pre-commit template") {
		t.Errorf("expected overwrite receipt, got:\n%s", forceBuf.String())
	}

	overwrittenSrc, err := fileutil.ReadFile(srcPreCommit)
	if err != nil {
		t.Fatal(err)
	}
	if !matchesBuiltinTemplate(overwrittenSrc, defaultPreCommitHookScript) {
		t.Fatalf("source pre-commit was not overwritten with built-in template under --force")
	}

	overwrittenTgt, err := fileutil.ReadFile(tgtPreCommit)
	if err != nil {
		t.Fatal(err)
	}
	if !matchesBuiltinTemplate(overwrittenTgt, defaultPreCommitHookScript) {
		t.Fatalf("target pre-commit was not synced with built-in template under --force")
	}
	assertExecutableHook(t, tgtPreCommit)
}

func TestCheckPreCommitKeystoreGuard_EdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("non-git directory returns zero findings", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		toolsDir := filepath.Join(dir, "tools", "git-hooks")
		if err := fileutil.EnsureDir(toolsDir); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(filepath.Join(toolsDir, preCommitHookName), []byte(legacyV092PreCommitHook), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}
		if res := checkPreCommitKeystoreGuard(dir); len(res) != 0 {
			t.Fatalf("expected 0 findings in non-git dir, got %+v", res)
		}
	})

	t.Run("git repo without any pre-commit hook returns zero findings", func(t *testing.T) {
		t.Parallel()
		root := initTempGitRepo(t)
		if res := checkPreCommitKeystoreGuard(root); len(res) != 0 {
			t.Fatalf("expected 0 findings in repo without pre-commit hooks, got %+v", res)
		}
	})

	t.Run("git repo with legacy hook triggers warning via appendTrackedKeystoreResults", func(t *testing.T) {
		t.Parallel()
		root := initTempGitRepo(t)
		gitHook := filepath.Join(root, ".git", "hooks", preCommitHookName)
		if err := fileutil.EnsureDir(filepath.Dir(gitHook)); err != nil {
			t.Fatal(err)
		}
		if err := fileutil.WriteFile(gitHook, []byte(legacyV092PreCommitHook), paths.DirPerm755); err != nil {
			t.Fatal(err)
		}

		res := appendTrackedKeystoreResults(nil, root, nil)
		if len(res) != 1 || res[0].ObjectID != keystoreHookGuardMissingObjID {
			t.Fatalf("expected 1 %s result, got %+v", keystoreHookGuardMissingObjID, res)
		}
		if res[0].Issues[0].Tier != 2 || res[0].Issues[0].Category != categorySecurity {
			t.Errorf("expected Tier=2 Category=%q, got Tier=%d Category=%q",
				categorySecurity, res[0].Issues[0].Tier, res[0].Issues[0].Category)
		}
	})
}
