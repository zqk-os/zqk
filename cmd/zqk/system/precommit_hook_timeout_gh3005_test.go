package system

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/configsync"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func setupHookTimeoutTestRepo(t *testing.T, hookBytes []byte, zqkStubScript string) (repoRoot string, hookPath string) {
	t.Helper()
	root := initTempGitRepo(t)

	processDir := filepath.Join(root, paths.ProjectDataDir, "process", "test_cases")
	binDir := filepath.Join(root, "bin")
	for _, d := range []string{processDir, binDir} {
		require.NoError(t, fileutil.EnsureDir(d))
	}

	zqkBin := filepath.Join(binDir, "zqk")
	require.NoError(t, fileutil.WriteFile(zqkBin, []byte(zqkStubScript), paths.DirPerm755))

	hookPath = filepath.Join(root, ".git", "hooks", preCommitHookName)
	require.NoError(t, fileutil.WriteFile(hookPath, hookBytes, paths.DirPerm755))
	return root, hookPath
}

func runHookInRepo(t *testing.T, root, hookPath string) (string, error) {
	t.Helper()
	cmd := execwrap.Command("/bin/sh", hookPath)
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func runPreCommitHookCase(t *testing.T, hookBytes []byte, stub string, wants, forbids []string) {
	t.Helper()
	root, hookPath := setupHookTimeoutTestRepo(t, hookBytes, stub)
	out, runErr := runHookInRepo(t, root, hookPath)
	require.Error(t, runErr, "hook must fail closed")
	for _, want := range wants {
		assert.Contains(t, out, want)
	}
	for _, forbid := range forbids {
		assert.NotContains(t, out, forbid)
	}
}

func runPreCommitDoDHookCases(t *testing.T, hookBytes []byte) {
	t.Run("dod_timeout_after_satisfied_does_not_claim_broken_lineage", func(t *testing.T) {
		t.Parallel()
		stub := `#!/bin/sh
if [ "$1" = "system" ] && [ "$2" = "check" ]; then
	exit 0
fi
if [ "$1" = "test" ] && [ "$2" = "dashboard" ]; then
	echo "Definition of Done SATISFIED"
	echo "Error: command timed out after 10s: zqk test dashboard --check-dod (source: fallback automatic default)" >&2
	exit 124
fi
exit 0
`
		runPreCommitHookCase(t, hookBytes, stub,
			[]string{
				"Definition of Done SATISFIED",
				"Check timed out!",
				"Definition of Done check timed out after reporting 'Definition of Done SATISFIED'",
				"command_timeouts.yaml",
			},
			[]string{"Broken lineage detected", "Definition of Done validation failed!"},
		)
	})

	t.Run("dod_context_deadline_exceeded_exit1_distinguished_from_broken_lineage", func(t *testing.T) {
		t.Parallel()
		stub := `#!/bin/sh
if [ "$1" = "system" ] && [ "$2" = "check" ]; then
	exit 0
fi
if [ "$1" = "test" ] && [ "$2" = "dashboard" ]; then
	echo "context deadline exceeded while checking dashboard" >&2
	exit 1
fi
exit 0
`
		runPreCommitHookCase(t, hookBytes, stub,
			[]string{"Check timed out!", "Definition of Done check timed out"},
			[]string{"Broken lineage detected"},
		)
	})

	t.Run("dod_real_broken_lineage_still_reports_broken_lineage", func(t *testing.T) {
		t.Parallel()
		stub := `#!/bin/sh
if [ "$1" = "system" ] && [ "$2" = "check" ]; then
	exit 0
fi
if [ "$1" = "test" ] && [ "$2" = "dashboard" ]; then
	echo "Broken lineage: TST-001 (Verify timed out error) -> REQ-001 missing criteria" >&2
	exit 1
fi
exit 0
`
		runPreCommitHookCase(t, hookBytes, stub,
			[]string{"Definition of Done validation failed! Broken lineage detected."},
			[]string{"Check timed out!"},
		)
	})
}

func runPreCommitSystemCheckHookCases(t *testing.T, hookBytes []byte) {
	t.Run("system_check_timeout_distinguished_from_graph_violation", func(t *testing.T) {
		t.Parallel()
		stub := `#!/bin/sh
if [ "$1" = "system" ] && [ "$2" = "check" ]; then
	echo "Error: command timed out after 120s: zqk system check --tier 1" >&2
	exit 124
fi
exit 0
`
		runPreCommitHookCase(t, hookBytes, stub,
			[]string{"Check timed out! System check exceeded", "ZQK_SYSTEM_CHECK_TIMEOUT"},
			[]string{"Blocking violations found in kernel graph"},
		)
	})

	t.Run("system_check_real_violation_reports_graph_failure", func(t *testing.T) {
		t.Parallel()
		stub := `#!/bin/sh
if [ "$1" = "system" ] && [ "$2" = "check" ]; then
	echo "Tier 1 violation: broken ref" >&2
	exit 1
fi
exit 0
`
		runPreCommitHookCase(t, hookBytes, stub,
			[]string{"System check failed! Blocking violations found in kernel graph."},
			[]string{"System check timed out"},
		)
	})
}

func testRepoRootFromCaller(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))
}

func TestPreCommitHooks_DistinguishTimeoutFromBrokenLineageAndSystemFailure(t *testing.T) {
	t.Parallel()

	repoRoot := testRepoRootFromCaller(t)

	toolsHook, err := fileutil.ReadFile(filepath.Join(repoRoot, "tools", "git-hooks", "pre-commit"))
	require.NoError(t, err)
	scriptsHook, err := fileutil.ReadFile(filepath.Join(repoRoot, "scripts", "git-hooks", "pre-commit"))
	require.NoError(t, err)

	hookVariants := []struct {
		name  string
		bytes []byte
	}{
		{name: "builtin_defaultPreCommitHookScript", bytes: []byte(defaultPreCommitHookScript)},
		{name: "tools_git_hooks_pre_commit", bytes: toolsHook},
		{name: "scripts_git_hooks_pre_commit", bytes: scriptsHook},
	}

	for _, hv := range hookVariants {
		hv := hv
		t.Run(hv.name, func(t *testing.T) {
			t.Parallel()
			runPreCommitDoDHookCases(t, hv.bytes)
			runPreCommitSystemCheckHookCases(t, hv.bytes)
		})
	}
}

func TestDefaultInitCommandTimeoutsYAML_IncludesShortWriteAndDashboardRules(t *testing.T) {
	t.Parallel()

	for _, pat := range []string{
		`pattern: "object create"`,
		`pattern: "object update"`,
		`pattern: "object promote"`,
		`pattern: "object ref"`,
		`pattern: "test dashboard"`,
	} {
		assert.Contains(t, defaultInitCommandTimeoutsYAML, pat)
	}

	// Ensure fallback template alone passes CommandTimeoutsValidator with 0 errors.
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, paths.ConfigDir, paths.CommandTimeoutsConfigFile)
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(cfgPath)))
	require.NoError(t, fileutil.WriteStandardFile(cfgPath, []byte(defaultInitCommandTimeoutsYAML)))

	v := configsync.NewCommandTimeoutsValidator(buildScratchInitRootCommand(), nil, true)
	findings, err := v.Validate(context.Background(), tmp)
	require.NoError(t, err)
	assert.False(t, configsync.HasErrors(findings), "unexpected configsync findings: %+v", findings)
}

func TestPreCommitHookTimeout_ASTAuditorZeroHighMediumViolations(t *testing.T) {
	t.Parallel()

	repoRoot := testRepoRootFromCaller(t)

	files := []string{
		filepath.Join(repoRoot, "cmd", "zqk", "system", "init_gut_check.go"),
		filepath.Join(repoRoot, "cmd", "zqk", "system", "precommit_hook_timeout_gh3005_test.go"),
	}

	auditor := qa.NewASTAuditor()
	for _, f := range files {
		violations, err := auditor.AuditFile(f)
		require.NoError(t, err, "AuditFile(%s)", f)
		for _, v := range violations {
			sev := strings.ToLower(v.Severity)
			if sev == "high" || sev == "medium" || sev == "error" {
				t.Errorf("ASTAuditor violation in %s:%d [%s/%s]: %s", f, v.Pos.Line, v.Severity, v.Type, v.Message)
			}
		}
	}
}
