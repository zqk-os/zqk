package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	pkgskill "github.com/zqk-os/zqk/pkg/skill"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupInitializedDoctorProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))
	return root
}

func runDoctorCmdForTest(t *testing.T, root string, deps doctorDeps, flags map[string]string) (string, error) {
	t.Helper()
	cmd := newDoctorCmdWithDeps(deps)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	baseCtx := cmd.Context()
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	cmd.SetContext(pkgctx.WithCommandOutputWriter(baseCtx, &out))
	for k, v := range flags {
		require.NoError(t, cmd.Flags().Set(k, v))
	}
	err := cmd.RunE(cmd, nil)
	return out.String(), err
}

func allPassDoctorDeps() doctorDeps {
	return doctorDeps{
		checkDaemons: func(_ context.Context, _ string) DoctorCheck {
			return DoctorCheck{Name: doctorCheckDaemons, Status: DoctorStatusPass, Detail: "all daemons running"}
		},
		checkMCP: func(_ context.Context, _ string) DoctorCheck {
			return DoctorCheck{Name: doctorCheckMCP, Status: DoctorStatusPass, Detail: "MCP config healthy"}
		},
		checkSkills: func(_ context.Context, _ string) DoctorCheck {
			return DoctorCheck{Name: doctorCheckSkills, Status: DoctorStatusPass, Detail: "all 4 workspace skill(s) verified"}
		},
		checkAlignment: func(_ context.Context, _ string) DoctorCheck {
			return DoctorCheck{Name: doctorCheckAlignment, Status: DoctorStatusPass, Detail: "alignment score 100.0% (fresh)"}
		},
		checkHygiene: func(_ context.Context, _ string) DoctorCheck {
			return DoctorCheck{Name: doctorCheckHygiene, Status: DoctorStatusPass, Detail: "no stale locks or orphaned temp files"}
		},
	}
}

func TestSystemDoctor_AllChecksPass(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	// Table format
	tableOut, err := runDoctorCmdForTest(t, root, allPassDoctorDeps(), nil)
	require.NoError(t, err)
	assert.Contains(t, tableOut, "System Doctor Diagnostics (PASS)")
	assert.Contains(t, tableOut, "daemons")
	assert.Contains(t, tableOut, "mcp")
	assert.Contains(t, tableOut, "skills")
	assert.Contains(t, tableOut, "alignment")
	assert.Contains(t, tableOut, "hygiene")
	assert.Contains(t, tableOut, "Summary: 5 passed, 0 warned, 0 failed")

	// JSON format
	jsonOut, err := runDoctorCmdForTest(t, root, allPassDoctorDeps(), map[string]string{"format": "json"})
	require.NoError(t, err)

	var report DoctorReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.Equal(t, DoctorStatusPass, report.OverallStatus)
	assert.Equal(t, 5, report.Passed)
	assert.Equal(t, 0, report.Warned)
	assert.Equal(t, 0, report.Failed)
	require.Len(t, report.Checks, 5)
	for _, chk := range report.Checks {
		assert.Equal(t, DoctorStatusPass, chk.Status)
		assert.NotEmpty(t, chk.Name)
		assert.NotEmpty(t, chk.Detail)
	}

	// YAML format
	yamlOut, err := runDoctorCmdForTest(t, root, allPassDoctorDeps(), map[string]string{"format": "yaml"})
	require.NoError(t, err)

	var yamlReport DoctorReport
	require.NoError(t, yaml.Unmarshal([]byte(yamlOut), &yamlReport))
	assert.Equal(t, DoctorStatusPass, yamlReport.OverallStatus)
	assert.Equal(t, 5, yamlReport.Passed)
}

func TestSystemDoctor_WarningDefaultAndStrict(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	deps := allPassDoctorDeps()
	deps.checkAlignment = func(_ context.Context, _ string) DoctorCheck {
		return DoctorCheck{
			Name:        doctorCheckAlignment,
			Status:      DoctorStatusWarn,
			Detail:      "alignment cache is stale (2h0m old; score 95.0%)",
			Remediation: paths.CLIUsage("system", "align"),
		}
	}

	// Default mode: warn exits 0
	rawOut, err := runDoctorCmdForTest(t, root, deps, map[string]string{"format": "json"})
	require.NoError(t, err, "default mode must exit 0 when only warnings are present")

	var report DoctorReport
	require.NoError(t, json.Unmarshal([]byte(rawOut), &report))
	assert.Equal(t, DoctorStatusWarn, report.OverallStatus)
	assert.Equal(t, 4, report.Passed)
	assert.Equal(t, 1, report.Warned)
	assert.Equal(t, 0, report.Failed)

	// Strict mode: warn exits non-zero
	strictOut, strictErr := runDoctorCmdForTest(t, root, deps, map[string]string{
		doctorFlagStrict: "true",
		"format":         "json",
	})
	require.Error(t, strictErr, "--strict mode must exit non-zero on warnings")
	assert.Contains(t, strictErr.Error(), "strict mode")

	var strictReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(strictOut), &strictReport))
	assert.Equal(t, DoctorStatusWarn, strictReport.OverallStatus)
}

func TestSystemDoctor_FailureExitsNonZeroWithRemediation(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	deps := allPassDoctorDeps()
	deps.checkDaemons = func(_ context.Context, _ string) DoctorCheck {
		return DoctorCheck{
			Name:        doctorCheckDaemons,
			Status:      DoctorStatusFail,
			Detail:      "1 daemon(s) running on stale binary: scheduler",
			Remediation: paths.CLIUsage("daemon", "recycle"),
		}
	}
	deps.checkSkills = func(_ context.Context, _ string) DoctorCheck {
		return DoctorCheck{
			Name:        doctorCheckSkills,
			Status:      DoctorStatusFail,
			Detail:      "1 of 3 skill(s) failed seal verification: broken-skill",
			Remediation: paths.CLIUsage("skill", "verify", "--all"),
		}
	}

	rawOut, err := runDoctorCmdForTest(t, root, deps, map[string]string{"format": "json"})
	require.Error(t, err, "failures must exit non-zero")
	assert.Contains(t, err.Error(), "2 failed")

	var report DoctorReport
	require.NoError(t, json.Unmarshal([]byte(rawOut), &report))
	assert.Equal(t, DoctorStatusFail, report.OverallStatus)
	assert.Equal(t, 3, report.Passed)
	assert.Equal(t, 0, report.Warned)
	assert.Equal(t, 2, report.Failed)

	byName := make(map[string]DoctorCheck, len(report.Checks))
	for _, chk := range report.Checks {
		byName[chk.Name] = chk
	}
	assert.Equal(t, DoctorStatusFail, byName[doctorCheckDaemons].Status)
	assert.Contains(t, byName[doctorCheckDaemons].Remediation, "daemon recycle")
	assert.Equal(t, DoctorStatusFail, byName[doctorCheckSkills].Status)
	assert.Contains(t, byName[doctorCheckSkills].Remediation, "skill verify --all")
}

func TestSystemDoctor_JSONOutputSchema(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	rawOut, err := runDoctorCmdForTest(t, root, allPassDoctorDeps(), map[string]string{"format": "json"})
	require.NoError(t, err)

	var rawMap map[string]any
	require.NoError(t, json.Unmarshal([]byte(rawOut), &rawMap))
	assert.Contains(t, rawMap, "project_root")
	assert.Contains(t, rawMap, "overall_status")
	assert.Contains(t, rawMap, "passed")
	assert.Contains(t, rawMap, "warned")
	assert.Contains(t, rawMap, "failed")
	checksRaw, ok := rawMap["checks"].([]any)
	require.True(t, ok, "checks must be a JSON array")
	require.Len(t, checksRaw, 5)
	firstCheck, ok := checksRaw[0].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, firstCheck, "name")
	assert.Contains(t, firstCheck, "status")
	assert.Contains(t, firstCheck, "detail")
}

func TestSystemDoctor_RealAlignmentCheck(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)
	ctx := context.Background()

	// Missing cache -> warn
	chk := checkDoctorAlignment(ctx, root)
	assert.Equal(t, DoctorStatusWarn, chk.Status)
	assert.Contains(t, chk.Remediation, "system align")

	// Fresh cache with score >= 90 -> pass
	ambientDir := filepath.Join(root, paths.ProjectDataDir, "state", "ambient")
	require.NoError(t, fileutil.MkdirAll(ambientDir, paths.DirPerm755))
	cachePath := filepath.Join(ambientDir, "align-latest.json")
	require.NoError(t, fileutil.WriteFile(cachePath, []byte(`{"alignment_score": 98.5}`), paths.FilePerm644))

	chk = checkDoctorAlignment(ctx, root)
	assert.Equal(t, DoctorStatusPass, chk.Status)
	assert.Contains(t, chk.Detail, "98.5%")

	// Fresh cache with score < 90 -> warn
	require.NoError(t, fileutil.WriteFile(cachePath, []byte(`{"alignment_score": 72.0}`), paths.FilePerm644))
	chk = checkDoctorAlignment(ctx, root)
	assert.Equal(t, DoctorStatusWarn, chk.Status)
	assert.Contains(t, chk.Detail, "below 90%")

	// Stale cache (>30m old) -> warn even with 100% score
	require.NoError(t, fileutil.WriteFile(cachePath, []byte(`{"alignment_score": 100}`), paths.FilePerm644))
	oldTime := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(cachePath, oldTime, oldTime))
	chk = checkDoctorAlignment(ctx, root)
	assert.Equal(t, DoctorStatusWarn, chk.Status)
	assert.Contains(t, chk.Detail, "stale")
}

func TestSystemDoctor_RealSkillsCheck(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)
	ctx := context.Background()

	skillDir := filepath.Join(root, paths.ProjectDataDir, paths.SkillsSubdir, "sample-skill")
	require.NoError(t, fileutil.MkdirAll(skillDir, paths.DirPerm755))

	rawSkill := "---\nname: sample-skill\ndescription: Test skill\n---\n# Sample Skill\nBody text.\n"
	sealed, _ := pkgskill.SealContent(rawSkill, "1.0.0", "test:doctor", time.Now().Truncate(time.Second))
	skillPath := filepath.Join(skillDir, "SKILL.md")
	require.NoError(t, fileutil.WriteFile(skillPath, []byte(sealed), paths.FilePerm644))

	chk := checkDoctorSkills(ctx, root)
	assert.Equal(t, DoctorStatusPass, chk.Status)
	assert.Contains(t, chk.Detail, "1 workspace skill(s) verified")

	// Tamper with skill -> fail with remediation
	require.NoError(t, fileutil.WriteFile(skillPath, []byte(sealed+"\ntampered line\n"), paths.FilePerm644))
	chk = checkDoctorSkills(ctx, root)
	assert.Equal(t, DoctorStatusFail, chk.Status)
	assert.Contains(t, chk.Detail, "sample-skill")
	assert.Contains(t, chk.Remediation, "skill verify --all")
}

func TestSystemDoctor_RealHygieneCheckCleanProject(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	chk := checkDoctorHygiene(context.Background(), root)
	assert.Equal(t, DoctorStatusPass, chk.Status)
}

func TestSystemDoctor_UninitializedDirectoryFailsClosed(t *testing.T) {
	t.Parallel()
	uninitDir := t.TempDir()

	_, err := runDoctorCmdForTest(t, uninitDir, allPassDoctorDeps(), nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not an initialized project")
}

func TestSystemDoctor_RegisteredAndVisibleOnSystemCmd(t *testing.T) {
	t.Parallel()

	sysCmd := NewSystemCmd()
	var found bool
	for _, sub := range sysCmd.Commands() {
		if sub.Name() == "doctor" {
			found = true
			assert.False(t, sub.Hidden, "system doctor must be visible in default system help")
			assert.NotNil(t, sub.Flags().Lookup(doctorFlagFix), "system doctor must expose --fix flag")
			break
		}
	}
	assert.True(t, found, "doctor subcommand must be registered on system command")
}

func TestSystemDoctor_DefaultReadOnlyNeverInvokesRemediations(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	hygieneCalled := 0
	alignmentCalled := 0
	daemonsCalled := 0

	deps := allPassDoctorDeps()
	deps.checkHygiene = func(_ context.Context, _ string) DoctorCheck {
		return DoctorCheck{
			Name:        doctorCheckHygiene,
			Status:      DoctorStatusWarn,
			Detail:      "2 stale lock(s), 1 orphaned temp file(s)",
			Remediation: paths.CLIUsage("system", "resource-hygiene"),
		}
	}
	deps.checkAlignment = func(_ context.Context, _ string) DoctorCheck {
		return DoctorCheck{
			Name:        doctorCheckAlignment,
			Status:      DoctorStatusWarn,
			Detail:      "alignment cache is stale (1h0m old; score 96.0%)",
			Remediation: paths.CLIUsage("system", "align"),
		}
	}
	deps.checkDaemons = func(_ context.Context, _ string) DoctorCheck {
		return DoctorCheck{
			Name:        doctorCheckDaemons,
			Status:      DoctorStatusFail,
			Detail:      "1 daemon(s) running on stale binary: scheduler",
			Remediation: paths.CLIUsage("daemon", "recycle"),
		}
	}
	deps.remediateHygiene = func(_ context.Context, _ string) (string, error) {
		hygieneCalled++
		return "hygiene: reaped", nil
	}
	deps.remediateAlignment = func(_ context.Context, _ string) (string, error) {
		alignmentCalled++
		return "alignment: refreshed", nil
	}
	deps.remediateDaemons = func(_ context.Context, _ string) (string, error) {
		daemonsCalled++
		return "daemons: recycled", nil
	}

	rawOut, err := runDoctorCmdForTest(t, root, deps, map[string]string{"format": "json"})
	require.Error(t, err, "stale daemon failure must exit non-zero")
	assert.Equal(t, 0, hygieneCalled, "default read-only mode must never invoke hygiene remediation")
	assert.Equal(t, 0, alignmentCalled, "default read-only mode must never invoke alignment remediation")
	assert.Equal(t, 0, daemonsCalled, "default read-only mode must never invoke daemon remediation")

	var rawMap map[string]any
	require.NoError(t, json.Unmarshal([]byte(rawOut), &rawMap))
	assert.NotContains(t, rawMap, "remediations", "remediations must be omitted when empty")
}

func TestSystemDoctor_FixRemediatesAndReverifiesToPass(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	hygieneFixed := false
	alignmentFixed := false
	daemonsFixed := false
	hygieneCalls := 0
	alignmentCalls := 0
	daemonsCalls := 0

	deps := allPassDoctorDeps()
	deps.checkHygiene = func(_ context.Context, _ string) DoctorCheck {
		if !hygieneFixed {
			return DoctorCheck{
				Name:        doctorCheckHygiene,
				Status:      DoctorStatusWarn,
				Detail:      "2 stale lock(s), 1 orphaned temp file(s)",
				Remediation: paths.CLIUsage("system", "resource-hygiene"),
			}
		}
		return DoctorCheck{Name: doctorCheckHygiene, Status: DoctorStatusPass, Detail: "no stale locks or orphaned temp files"}
	}
	deps.checkAlignment = func(_ context.Context, _ string) DoctorCheck {
		if !alignmentFixed {
			return DoctorCheck{
				Name:        doctorCheckAlignment,
				Status:      DoctorStatusWarn,
				Detail:      "alignment cache is stale (2h0m old; score 97.0%)",
				Remediation: paths.CLIUsage("system", "align"),
			}
		}
		return DoctorCheck{Name: doctorCheckAlignment, Status: DoctorStatusPass, Detail: "alignment score 100.0% (fresh)"}
	}
	deps.checkDaemons = func(_ context.Context, _ string) DoctorCheck {
		if !daemonsFixed {
			return DoctorCheck{
				Name:        doctorCheckDaemons,
				Status:      DoctorStatusFail,
				Detail:      "1 daemon(s) running on stale binary: scheduler",
				Remediation: paths.CLIUsage("daemon", "recycle"),
			}
		}
		return DoctorCheck{Name: doctorCheckDaemons, Status: DoctorStatusPass, Detail: "overseer running; 2 enabled daemon(s) healthy on current binary"}
	}
	deps.remediateHygiene = func(_ context.Context, _ string) (string, error) {
		hygieneCalls++
		hygieneFixed = true
		return "hygiene: reaped 2 stale lock(s) and 1 orphaned temp file(s)", nil
	}
	deps.remediateAlignment = func(_ context.Context, _ string) (string, error) {
		alignmentCalls++
		alignmentFixed = true
		return "alignment: refreshed alignment cache (score 100.0%)", nil
	}
	deps.remediateDaemons = func(_ context.Context, _ string) (string, error) {
		daemonsCalls++
		daemonsFixed = true
		return "daemons: recycled project daemons (stopped 1, overseer_started=true)", nil
	}

	jsonOut, err := runDoctorCmdForTest(t, root, deps, map[string]string{
		doctorFlagFix: "true",
		"format":      "json",
	})
	require.NoError(t, err, "--fix should remediate all 3 checks and re-verify to PASS")
	assert.Equal(t, 1, hygieneCalls)
	assert.Equal(t, 1, alignmentCalls)
	assert.Equal(t, 1, daemonsCalls)

	var report DoctorReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.Equal(t, DoctorStatusPass, report.OverallStatus)
	assert.Equal(t, 5, report.Passed)
	assert.Equal(t, 0, report.Warned)
	assert.Equal(t, 0, report.Failed)
	require.Len(t, report.Remediations, 3)
	assert.Contains(t, report.Remediations[0], "hygiene: reaped 2 stale lock(s)")
	assert.Contains(t, report.Remediations[1], "alignment: refreshed alignment cache")
	assert.Contains(t, report.Remediations[2], "daemons: recycled project daemons")

	// Also verify table output renders the Remediations Applied section
	hygieneFixed = false
	tableOut, err := runDoctorCmdForTest(t, root, deps, map[string]string{
		doctorFlagFix: "true",
	})
	require.NoError(t, err)
	assert.Contains(t, tableOut, "System Doctor Diagnostics (PASS)")
	assert.Contains(t, tableOut, "Remediations Applied:")
	assert.Contains(t, tableOut, "hygiene: reaped 2 stale lock(s)")
	assert.Equal(t, 2, hygieneCalls, "only unhealthy hygiene check should re-run")
	assert.Equal(t, 1, alignmentCalls, "healthy alignment check must not invoke remediation")
	assert.Equal(t, 1, daemonsCalls, "healthy daemons check must not invoke remediation")
}

func TestSystemDoctor_FixRemediationErrorSurfacesAndExitsNonZero(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	deps := allPassDoctorDeps()
	deps.checkHygiene = func(_ context.Context, _ string) DoctorCheck {
		return DoctorCheck{
			Name:        doctorCheckHygiene,
			Status:      DoctorStatusWarn,
			Detail:      "1 stale lock(s), 0 orphaned temp file(s)",
			Remediation: paths.CLIUsage("system", "resource-hygiene"),
		}
	}
	deps.remediateHygiene = func(_ context.Context, _ string) (string, error) {
		return "", errors.New("permission denied removing stale lock")
	}

	rawOut, err := runDoctorCmdForTest(t, root, deps, map[string]string{
		doctorFlagFix: "true",
		"format":      "json",
	})
	require.Error(t, err, "remediation hook error must exit non-zero")
	assert.Contains(t, err.Error(), "remediation error")
	assert.Contains(t, err.Error(), "permission denied removing stale lock")

	var report DoctorReport
	require.NoError(t, json.Unmarshal([]byte(rawOut), &report))
	assert.Equal(t, DoctorStatusWarn, report.OverallStatus)
	require.Len(t, report.Remediations, 1)
	assert.Contains(t, report.Remediations[0], "hygiene: remediation failed: permission denied removing stale lock")
}
