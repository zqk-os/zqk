package system

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

// stubZqkVetScript records each requested suite and fails the docs suite when
// ZQK_TEST_DOCS_DRIFT=1, mimicking a stale pkg/README.md catalog.
const stubZqkVetScript = `#!/bin/sh
printf '%s\n' "$2" >> "$ZQK_TEST_VET_LOG"
if [ "$2" = "docs" ] && [ "${ZQK_TEST_DOCS_DRIFT:-}" = "1" ]; then
	echo "[ERROR] pkg/README.md:1: stale package catalog (doc/package_readme_catalog_drift)"
	exit 1
fi
exit 0
`

func preCommitHookVariants(t *testing.T) []hookVariant {
	t.Helper()
	repoRoot := testRepoRootFromCaller(t)
	variants := []hookVariant{{name: "builtin_defaultPreCommitHookScript", bytes: []byte(defaultPreCommitHookScript)}}
	for _, rel := range []string{"tools/git-hooks/pre-commit", "scripts/git-hooks/pre-commit"} {
		data, err := fileutil.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(rel)))
		require.NoError(t, err)
		variants = append(variants, hookVariant{name: strings.ReplaceAll(rel, "/", "_"), bytes: data})
	}
	return variants
}

func TestPreCommitHooks_PkgCatalogGateWiredInAllCopies(t *testing.T) {
	t.Parallel()
	for _, hv := range preCommitHookVariants(t) {
		script := string(hv.bytes)
		vetIdx := strings.Index(script, `"$ZQK_VET_BIN" --suite "$VET_SUITES"`)
		docsIdx := strings.Index(script, `"$ZQK_VET_BIN" --suite docs`)
		require.GreaterOrEqual(t, vetIdx, 0, hv.name)
		require.Greater(t, docsIdx, vetIdx, "%s must run the docs suite after hygiene/tree_police", hv.name)
		assert.Contains(t, script, `grep -E '^pkg/(.*\.go|README\.md)$'`, hv.name)
		assert.Contains(t, script, "system sync-package-readme-index --target pkg", hv.name)
		assert.Contains(t, script, "git add pkg/README.md", hv.name)
	}
}

// setupPkgCatalogRepo creates an engine-shaped repo (cmd/zqk-vet/main.go present)
// on a feature branch with stub bin/zqk and bin/zqk-vet, so the hook reaches step 5.
func setupPkgCatalogRepo(t *testing.T) (repoDir, vetLog string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git not available: %v", err)
	}
	repoDir = t.TempDir()
	vetLog = filepath.Join(t.TempDir(), "vet-suites.log")
	runGitStrict(t, repoDir, "init", "--quiet", "--initial-branch=main")
	configurePrePushIdentity(t, repoDir)
	writeAndCommitFile(t, repoDir, "base.txt", "base\n", "base commit")
	runGitStrict(t, repoDir, "checkout", "--quiet", "-b", "feature/pkg-catalog")

	require.NoError(t, fileutil.EnsureDir(filepath.Join(repoDir, paths.ProjectDataDir)))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(repoDir, "cmd", "zqk-vet")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(repoDir, "cmd", "zqk-vet", "main.go"), []byte("package main\n")))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(repoDir, "bin")))
	require.NoError(t, fileutil.WriteFile(filepath.Join(repoDir, "bin", "zqk"), []byte("#!/bin/sh\nexit 0\n"), paths.DirPerm755))
	stubVet := filepath.Join(repoDir, "bin", "zqk-vet")
	require.NoError(t, fileutil.WriteFile(stubVet, []byte(stubZqkVetScript), paths.DirPerm755))
	future := time.Now().Add(time.Hour)
	require.NoError(t, fileutil.Chtimes(stubVet, future, future))
	return repoDir, vetLog
}

func stageFile(t *testing.T, repoDir, relPath, content string) {
	t.Helper()
	full := filepath.Join(repoDir, filepath.FromSlash(relPath))
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(full)))
	require.NoError(t, fileutil.WriteStandardFile(full, []byte(content)))
	runGitStrict(t, repoDir, "add", relPath)
}

func runPreCommitWithStubVet(t *testing.T, repoDir, vetLog string, hookBytes []byte, docsDrift bool) (string, []string, error) {
	t.Helper()
	hookPath := filepath.Join(t.TempDir(), preCommitHookName)
	require.NoError(t, fileutil.WriteFile(hookPath, hookBytes, paths.DirPerm755))
	cmd := execwrap.Command("/bin/sh", hookPath)
	cmd.Dir = repoDir
	cmd.Env = append(cleanHookEnv(), "ZQK_TEST_VET_LOG="+vetLog, "ZQK_VET_SUITE=hygiene,tree_police")
	if docsDrift {
		cmd.Env = append(cmd.Env, "ZQK_TEST_DOCS_DRIFT=1")
	}
	out, err := cmd.CombinedOutput()
	logBytes, readErr := fileutil.ReadFile(vetLog)
	require.NoError(t, readErr, "stub zqk-vet never ran; hook output:\n%s", string(out))
	return string(out), strings.Fields(string(logBytes)), err
}

func TestPreCommitHook_PkgCatalogDriftBlocksStagedPkgChange(t *testing.T) {
	t.Parallel()
	for _, hv := range preCommitHookVariants(t) {
		t.Run(hv.name, func(t *testing.T) {
			t.Parallel()
			repoDir, vetLog := setupPkgCatalogRepo(t)
			stageFile(t, repoDir, "pkg/demo/doc.go", "// Package demo is a fixture.\npackage demo\n")

			out, suites, err := runPreCommitWithStubVet(t, repoDir, vetLog, hv.bytes, true)
			require.Error(t, err, "stale pkg/README.md catalog must block the commit; output:\n%s", out)
			assert.Equal(t, []string{"hygiene,tree_police", "docs"}, suites)
			assert.Contains(t, out, "PACKAGE README CATALOG DRIFT GATE FAILED")
			assert.Contains(t, out, "system sync-package-readme-index --target pkg")
			assert.Contains(t, out, "git add pkg/README.md")
		})
	}
}

func TestPreCommitHook_PkgCatalogCleanDocsSuitePasses(t *testing.T) {
	t.Parallel()
	for _, hv := range preCommitHookVariants(t) {
		t.Run(hv.name, func(t *testing.T) {
			t.Parallel()
			repoDir, vetLog := setupPkgCatalogRepo(t)
			stageFile(t, repoDir, "pkg/README.md", "# Packages\n")

			out, suites, err := runPreCommitWithStubVet(t, repoDir, vetLog, hv.bytes, false)
			require.NoError(t, err, "clean docs suite must allow the commit; output:\n%s", out)
			assert.Equal(t, []string{"hygiene,tree_police", "docs"}, suites)
		})
	}
}

func TestPreCommitHook_PkgCatalogGateSkipsNonPkgChanges(t *testing.T) {
	t.Parallel()
	for _, hv := range preCommitHookVariants(t) {
		t.Run(hv.name, func(t *testing.T) {
			t.Parallel()
			repoDir, vetLog := setupPkgCatalogRepo(t)
			stageFile(t, repoDir, "docs/notes.md", "# Notes\n")

			out, suites, err := runPreCommitWithStubVet(t, repoDir, vetLog, hv.bytes, true)
			require.NoError(t, err, "docs suite must not run without staged pkg/ files; output:\n%s", out)
			assert.Equal(t, []string{"hygiene,tree_police"}, suites)
		})
	}
}

func TestPreCommitPkgCatalogGateTest_ASTAuditorClean(t *testing.T) {
	t.Parallel()
	target := filepath.Join(testRepoRootFromCaller(t), "cmd", "zqk", "system", "precommit_pkg_catalog_gate_test.go")
	violations, err := qa.NewASTAuditor().AuditFile(target)
	require.NoError(t, err)
	for _, v := range violations {
		sev := strings.ToLower(v.Severity)
		if sev == "high" || sev == "medium" || sev == "error" {
			t.Errorf("ASTAuditor violation at %s:%d [%s/%s]: %s", target, v.Pos.Line, v.Severity, v.Type, v.Message)
		}
	}
}
