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
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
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
	var flagPairs [][2]string
	for k, v := range flags {
		flagPairs = append(flagPairs, [2]string{k, v})
	}
	return runDoctorCmdForTestWithFlagPairs(t, root, deps, flagPairs)
}

func runDoctorCmdForTestWithFlagPairs(t *testing.T, root string, deps doctorDeps, flags [][2]string) (string, error) {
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
	for _, kv := range flags {
		require.NoError(t, cmd.Flags().Set(kv[0], kv[1]))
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
		checkDisk: func(_ context.Context, _ string) DoctorCheck {
			return DoctorCheck{Name: doctorCheckDisk, Status: DoctorStatusPass, Detail: "available disk space 42.00 GiB of 100.00 GiB (58.0% used)"}
		},
		checkBroker: func(_ context.Context, _ string) DoctorCheck {
			return DoctorCheck{Name: doctorCheckBroker, Status: DoctorStatusPass, Detail: "broker not configured (socket absent; 0 active capability grant(s) (0 total); audit chain verified)"}
		},
		checkFeed: func(_ context.Context, _ string) DoctorCheck {
			return DoctorCheck{Name: doctorCheckFeed, Status: DoctorStatusPass, Detail: "agent feed healthy (4 event(s) scanned); bridge healthy (dlq_depth=0)"}
		},
		checkDocs: func(_ context.Context, _ string) DoctorCheck {
			return DoctorCheck{Name: doctorCheckDocs, Status: DoctorStatusPass, Detail: "all 3 shipped doc_entry seal(s) verified"}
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
	assert.Contains(t, tableOut, "disk")
	assert.Contains(t, tableOut, "broker")
	assert.Contains(t, tableOut, "feed")
	assert.Contains(t, tableOut, "docs")
	assert.Contains(t, tableOut, "Summary: 9 passed, 0 warned, 0 failed")

	// JSON format
	jsonOut, err := runDoctorCmdForTest(t, root, allPassDoctorDeps(), map[string]string{"format": "json"})
	require.NoError(t, err)

	var report DoctorReport
	require.NoError(t, json.Unmarshal([]byte(jsonOut), &report))
	assert.Equal(t, DoctorStatusPass, report.OverallStatus)
	assert.Equal(t, 9, report.Passed)
	assert.Equal(t, 0, report.Warned)
	assert.Equal(t, 0, report.Failed)
	require.Len(t, report.Checks, 9)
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
	assert.Equal(t, 9, yamlReport.Passed)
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
	assert.Equal(t, 8, report.Passed)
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
	assert.Equal(t, 7, report.Passed)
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
	require.Len(t, checksRaw, 9)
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

func TestSystemDoctor_AlignmentCacheComputedAtPrecedence(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)
	ctx := context.Background()

	ambientDir := filepath.Join(root, paths.ProjectDataDir, "state", "ambient")
	require.NoError(t, fileutil.MkdirAll(ambientDir, paths.DirPerm755))
	cachePath := filepath.Join(ambientDir, "align-latest.json")

	// Stale computed_at (2h ago) with fresh file mtime -> warn stale.
	staleComputedAt := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	require.NoError(t, fileutil.WriteFile(cachePath, []byte(`{"alignment_score": 100.0, "computed_at": "`+staleComputedAt+`"}`), paths.FilePerm644))
	chk := checkDoctorAlignment(ctx, root)
	assert.Equal(t, DoctorStatusWarn, chk.Status)
	assert.Contains(t, chk.Detail, "stale")

	// Fresh computed_at (1m ago) with stale file mtime (2h ago) -> pass.
	freshComputedAt := time.Now().UTC().Add(-1 * time.Minute).Format(time.RFC3339)
	require.NoError(t, fileutil.WriteFile(cachePath, []byte(`{"alignment_score": 100.0, "computed_at": "`+freshComputedAt+`"}`), paths.FilePerm644))
	oldMtime := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(cachePath, oldMtime, oldMtime))
	chk = checkDoctorAlignment(ctx, root)
	assert.Equal(t, DoctorStatusPass, chk.Status)
	assert.Contains(t, chk.Detail, "100.0%")

	// Malformed computed_at falls back to file mtime (fresh mtime -> pass, stale mtime -> warn).
	require.NoError(t, fileutil.WriteFile(cachePath, []byte(`{"alignment_score": 100.0, "computed_at": "not-a-timestamp"}`), paths.FilePerm644))
	chk = checkDoctorAlignment(ctx, root)
	assert.Equal(t, DoctorStatusPass, chk.Status)

	require.NoError(t, os.Chtimes(cachePath, oldMtime, oldMtime))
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
			checkFlag := sub.Flags().Lookup(doctorFlagCheck)
			require.NotNil(t, checkFlag, "system doctor must expose --check flag")
			assert.Equal(t, "stringArray", checkFlag.Value.Type())
			assert.Contains(t, sub.Short, "disk")
			assert.Contains(t, sub.Short, "broker")
			assert.Contains(t, sub.Short, "feed")
			assert.Contains(t, sub.Short, "docs")
			assert.Contains(t, sub.Long, "nine")
			assert.Contains(t, sub.Long, "disk space")
			assert.Contains(t, sub.Long, "--check")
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
	assert.Equal(t, 9, report.Passed)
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

func TestSystemDoctor_DiskReportMappingAndRealProbe(t *testing.T) {
	t.Parallel()

	const (
		totalBytes uint64 = 100 << 30
		passAvail  uint64 = 20 << 30
		warnAvail  uint64 = 3 << 30
		failAvail  uint64 = 512 << 20
	)
	thresholds := pkgsystem.DefaultDiskSpaceThresholds()

	passCheck := mapDiskReportToDoctorCheck(pkgsystem.EvaluateDiskSpace("/workspace", totalBytes, passAvail, thresholds))
	assert.Equal(t, doctorCheckDisk, passCheck.Name)
	assert.Equal(t, DoctorStatusPass, passCheck.Status)
	assert.Contains(t, passCheck.Detail, "20.00 GiB")
	assert.Empty(t, passCheck.Remediation)

	warnCheck := mapDiskReportToDoctorCheck(pkgsystem.EvaluateDiskSpace("/workspace", totalBytes, warnAvail, thresholds))
	assert.Equal(t, doctorCheckDisk, warnCheck.Name)
	assert.Equal(t, DoctorStatusWarn, warnCheck.Status)
	assert.Contains(t, warnCheck.Detail, "below warn threshold")
	assert.NotEmpty(t, warnCheck.Remediation)

	failCheck := mapDiskReportToDoctorCheck(pkgsystem.EvaluateDiskSpace("/workspace", totalBytes, failAvail, thresholds))
	assert.Equal(t, doctorCheckDisk, failCheck.Name)
	assert.Equal(t, DoctorStatusFail, failCheck.Status)
	assert.Contains(t, failCheck.Detail, "below fail threshold")
	assert.NotEmpty(t, failCheck.Remediation)

	// Missing path -> WARN with unable-to-probe detail
	missingChk := checkDoctorDisk(context.Background(), filepath.Join(t.TempDir(), "does-not-exist"))
	assert.Equal(t, doctorCheckDisk, missingChk.Name)
	assert.Equal(t, DoctorStatusWarn, missingChk.Status)
	assert.Contains(t, missingChk.Detail, "unable to probe workspace disk space")

	// Real temp workspace -> valid status with non-empty detail
	realChk := checkDoctorDisk(context.Background(), setupInitializedDoctorProject(t))
	assert.Equal(t, doctorCheckDisk, realChk.Name)
	assert.Contains(t, []string{DoctorStatusPass, DoctorStatusWarn, DoctorStatusFail}, realChk.Status)
	assert.NotEmpty(t, realChk.Detail)
}

func TestSystemDoctor_DiskVerdictsAndStrictMode(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	// PASS verdict
	passDeps := allPassDoctorDeps()
	passOut, passErr := runDoctorCmdForTest(t, root, passDeps, map[string]string{"format": "json"})
	require.NoError(t, passErr)
	var passReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(passOut), &passReport))
	assert.Equal(t, DoctorStatusPass, passReport.OverallStatus)
	assert.Equal(t, 9, passReport.Passed)
	assert.Equal(t, 0, passReport.Warned)
	assert.Equal(t, 0, passReport.Failed)

	// WARN verdict: default exits 0, --strict exits non-zero
	warnDeps := allPassDoctorDeps()
	warnDeps.checkDisk = func(_ context.Context, _ string) DoctorCheck {
		return DoctorCheck{
			Name:        doctorCheckDisk,
			Status:      DoctorStatusWarn,
			Detail:      "available disk space 3.00 GiB is below warn threshold 5.00 GiB (total 100.00 GiB, 97.0% used)",
			Remediation: "Free disk space by cleaning Go build caches (go clean -cache), unused container images, or stale worktrees.",
		}
	}

	warnOut, warnErr := runDoctorCmdForTest(t, root, warnDeps, map[string]string{"format": "json"})
	require.NoError(t, warnErr, "default mode must exit 0 on disk warning")
	var warnReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(warnOut), &warnReport))
	assert.Equal(t, DoctorStatusWarn, warnReport.OverallStatus)
	assert.Equal(t, 8, warnReport.Passed)
	assert.Equal(t, 1, warnReport.Warned)
	assert.Equal(t, 0, warnReport.Failed)

	strictOut, strictErr := runDoctorCmdForTest(t, root, warnDeps, map[string]string{
		doctorFlagStrict: "true",
		"format":         "json",
	})
	require.Error(t, strictErr, "--strict mode must fail on disk warning")
	assert.Contains(t, strictErr.Error(), "strict mode")
	var strictReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(strictOut), &strictReport))
	assert.Equal(t, DoctorStatusWarn, strictReport.OverallStatus)

	// FAIL verdict: exits non-zero and preserves remediation
	failDeps := allPassDoctorDeps()
	failDeps.checkDisk = func(_ context.Context, _ string) DoctorCheck {
		return DoctorCheck{
			Name:        doctorCheckDisk,
			Status:      DoctorStatusFail,
			Detail:      "available disk space 0.50 GiB is below fail threshold 1.00 GiB (total 100.00 GiB, 99.5% used)",
			Remediation: "Critically low disk space; builds and swarm runs risk ENOSPC failure.",
		}
	}

	failOut, failErr := runDoctorCmdForTest(t, root, failDeps, map[string]string{"format": "json"})
	require.Error(t, failErr, "disk failure must exit non-zero")
	assert.Contains(t, failErr.Error(), "1 failed")
	var failReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(failOut), &failReport))
	assert.Equal(t, DoctorStatusFail, failReport.OverallStatus)
	assert.Equal(t, 8, failReport.Passed)
	assert.Equal(t, 0, failReport.Warned)
	assert.Equal(t, 1, failReport.Failed)

	byName := make(map[string]DoctorCheck, len(failReport.Checks))
	for _, chk := range failReport.Checks {
		byName[chk.Name] = chk
	}
	assert.Equal(t, DoctorStatusFail, byName[doctorCheckDisk].Status)
	assert.Contains(t, byName[doctorCheckDisk].Detail, "below fail threshold")
	assert.Contains(t, byName[doctorCheckDisk].Remediation, "ENOSPC")
}

func countingPassDoctorDeps(counts map[string]int) doctorDeps {
	return doctorDeps{
		checkDaemons: func(_ context.Context, _ string) DoctorCheck {
			counts[doctorCheckDaemons]++
			return DoctorCheck{Name: doctorCheckDaemons, Status: DoctorStatusPass, Detail: "all daemons running"}
		},
		checkMCP: func(_ context.Context, _ string) DoctorCheck {
			counts[doctorCheckMCP]++
			return DoctorCheck{Name: doctorCheckMCP, Status: DoctorStatusPass, Detail: "MCP config healthy"}
		},
		checkSkills: func(_ context.Context, _ string) DoctorCheck {
			counts[doctorCheckSkills]++
			return DoctorCheck{Name: doctorCheckSkills, Status: DoctorStatusPass, Detail: "all skills verified"}
		},
		checkAlignment: func(_ context.Context, _ string) DoctorCheck {
			counts[doctorCheckAlignment]++
			return DoctorCheck{Name: doctorCheckAlignment, Status: DoctorStatusPass, Detail: "alignment score 100.0% (fresh)"}
		},
		checkHygiene: func(_ context.Context, _ string) DoctorCheck {
			counts[doctorCheckHygiene]++
			return DoctorCheck{Name: doctorCheckHygiene, Status: DoctorStatusPass, Detail: "no stale locks"}
		},
		checkDisk: func(_ context.Context, _ string) DoctorCheck {
			counts[doctorCheckDisk]++
			return DoctorCheck{Name: doctorCheckDisk, Status: DoctorStatusPass, Detail: "available disk space 42.00 GiB"}
		},
		checkBroker: func(_ context.Context, _ string) DoctorCheck {
			counts[doctorCheckBroker]++
			return DoctorCheck{Name: doctorCheckBroker, Status: DoctorStatusPass, Detail: "broker not configured"}
		},
		checkFeed: func(_ context.Context, _ string) DoctorCheck {
			counts[doctorCheckFeed]++
			return DoctorCheck{Name: doctorCheckFeed, Status: DoctorStatusPass, Detail: "feed healthy"}
		},
		checkDocs: func(_ context.Context, _ string) DoctorCheck {
			counts[doctorCheckDocs]++
			return DoctorCheck{Name: doctorCheckDocs, Status: DoctorStatusPass, Detail: "docs verified"}
		},
	}
}

func TestSystemDoctor_CheckFilterSelectionModes(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	// 1. Single check (--check disk)
	singleCounts := map[string]int{}
	singleOut, err := runDoctorCmdForTestWithFlagPairs(t, root, countingPassDoctorDeps(singleCounts), [][2]string{
		{doctorFlagCheck, "disk"},
		{"format", "json"},
	})
	require.NoError(t, err)
	var singleReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(singleOut), &singleReport))
	assert.Equal(t, DoctorStatusPass, singleReport.OverallStatus)
	assert.Equal(t, 1, singleReport.Passed)
	assert.Equal(t, 0, singleReport.Warned)
	assert.Equal(t, 0, singleReport.Failed)
	require.Len(t, singleReport.Checks, 1)
	assert.Equal(t, doctorCheckDisk, singleReport.Checks[0].Name)
	assert.Equal(t, map[string]int{doctorCheckDisk: 1}, singleCounts)

	// 2. CSV in reverse order (--check disk,daemons) preserves canonical order
	csvCounts := map[string]int{}
	csvOut, err := runDoctorCmdForTestWithFlagPairs(t, root, countingPassDoctorDeps(csvCounts), [][2]string{
		{doctorFlagCheck, "disk,daemons"},
		{"format", "json"},
	})
	require.NoError(t, err)
	var csvReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(csvOut), &csvReport))
	assert.Equal(t, 2, csvReport.Passed)
	require.Len(t, csvReport.Checks, 2)
	assert.Equal(t, doctorCheckDaemons, csvReport.Checks[0].Name)
	assert.Equal(t, doctorCheckDisk, csvReport.Checks[1].Name)
	assert.Equal(t, map[string]int{doctorCheckDaemons: 1, doctorCheckDisk: 1}, csvCounts)

	// 3. Repeatable flags (--check mcp --check skills)
	repCounts := map[string]int{}
	repOut, err := runDoctorCmdForTestWithFlagPairs(t, root, countingPassDoctorDeps(repCounts), [][2]string{
		{doctorFlagCheck, "mcp"},
		{doctorFlagCheck, "skills"},
		{"format", "json"},
	})
	require.NoError(t, err)
	var repReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(repOut), &repReport))
	assert.Equal(t, 2, repReport.Passed)
	require.Len(t, repReport.Checks, 2)
	assert.Equal(t, doctorCheckMCP, repReport.Checks[0].Name)
	assert.Equal(t, doctorCheckSkills, repReport.Checks[1].Name)
	assert.Equal(t, map[string]int{doctorCheckMCP: 1, doctorCheckSkills: 1}, repCounts)

	// 4. Case-insensitivity, whitespace trimming, and deduplication + table summary
	dedupCounts := map[string]int{}
	tableOut, err := runDoctorCmdForTestWithFlagPairs(t, root, countingPassDoctorDeps(dedupCounts), [][2]string{
		{doctorFlagCheck, " DISK , Alignment "},
		{doctorFlagCheck, "disk"},
	})
	require.NoError(t, err)
	assert.Contains(t, tableOut, "alignment")
	assert.Contains(t, tableOut, "disk")
	assert.NotContains(t, tableOut, "daemons")
	assert.Contains(t, tableOut, "Summary: 2 passed, 0 warned, 0 failed")
	assert.Equal(t, map[string]int{doctorCheckAlignment: 1, doctorCheckDisk: 1}, dedupCounts)
}

func TestSystemDoctor_CheckFilterScopesExitStatusAndFix(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	hygieneFixed := false
	hygieneRemediations := 0
	alignmentRemediations := 0
	daemonsRemediations := 0
	daemonsChecks := 0
	alignmentChecks := 0

	deps := allPassDoctorDeps()
	deps.checkDaemons = func(_ context.Context, _ string) DoctorCheck {
		daemonsChecks++
		return DoctorCheck{
			Name:        doctorCheckDaemons,
			Status:      DoctorStatusFail,
			Detail:      "1 daemon(s) running on stale binary: scheduler",
			Remediation: paths.CLIUsage("daemon", "recycle"),
		}
	}
	deps.checkAlignment = func(_ context.Context, _ string) DoctorCheck {
		alignmentChecks++
		return DoctorCheck{
			Name:        doctorCheckAlignment,
			Status:      DoctorStatusWarn,
			Detail:      "alignment cache is stale",
			Remediation: paths.CLIUsage("system", "align"),
		}
	}
	deps.checkHygiene = func(_ context.Context, _ string) DoctorCheck {
		if !hygieneFixed {
			return DoctorCheck{
				Name:        doctorCheckHygiene,
				Status:      DoctorStatusWarn,
				Detail:      "1 stale lock(s), 0 orphaned temp file(s)",
				Remediation: paths.CLIUsage("system", "resource-hygiene"),
			}
		}
		return DoctorCheck{Name: doctorCheckHygiene, Status: DoctorStatusPass, Detail: "no stale locks"}
	}
	deps.remediateHygiene = func(_ context.Context, _ string) (string, error) {
		hygieneRemediations++
		hygieneFixed = true
		return "hygiene: reaped 1 stale lock(s) and 0 orphaned temp file(s)", nil
	}
	deps.remediateAlignment = func(_ context.Context, _ string) (string, error) {
		alignmentRemediations++
		return "alignment: refreshed", nil
	}
	deps.remediateDaemons = func(_ context.Context, _ string) (string, error) {
		daemonsRemediations++
		return "daemons: recycled", nil
	}

	// Selecting only disk passes even in --strict mode despite unselected daemons fail & alignment warn.
	diskOut, err := runDoctorCmdForTestWithFlagPairs(t, root, deps, [][2]string{
		{doctorFlagCheck, "disk"},
		{doctorFlagStrict, "true"},
		{"format", "json"},
	})
	require.NoError(t, err)
	var diskReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(diskOut), &diskReport))
	assert.Equal(t, DoctorStatusPass, diskReport.OverallStatus)
	assert.Equal(t, 1, diskReport.Passed)
	assert.Equal(t, 0, diskReport.Warned)
	assert.Equal(t, 0, diskReport.Failed)
	assert.Equal(t, 0, daemonsChecks)
	assert.Equal(t, 0, alignmentChecks)

	// Selecting --check hygiene --fix remediates ONLY hygiene and never touches unselected checks/remediations.
	fixOut, err := runDoctorCmdForTestWithFlagPairs(t, root, deps, [][2]string{
		{doctorFlagCheck, "hygiene"},
		{doctorFlagFix, "true"},
		{"format", "json"},
	})
	require.NoError(t, err)
	var fixReport DoctorReport
	require.NoError(t, json.Unmarshal([]byte(fixOut), &fixReport))
	assert.Equal(t, DoctorStatusPass, fixReport.OverallStatus)
	assert.Equal(t, 1, fixReport.Passed)
	assert.Equal(t, 0, fixReport.Warned)
	assert.Equal(t, 0, fixReport.Failed)
	require.Len(t, fixReport.Checks, 1)
	assert.Equal(t, doctorCheckHygiene, fixReport.Checks[0].Name)
	require.Len(t, fixReport.Remediations, 1)
	assert.Contains(t, fixReport.Remediations[0], "hygiene: reaped 1 stale lock(s)")
	assert.Equal(t, 1, hygieneRemediations)
	assert.Equal(t, 0, alignmentRemediations)
	assert.Equal(t, 0, daemonsRemediations)
	assert.Equal(t, 0, daemonsChecks)
	assert.Equal(t, 0, alignmentChecks)
}

func TestSystemDoctor_CheckFilterUnknownFailsClosed(t *testing.T) {
	t.Parallel()
	root := setupInitializedDoctorProject(t)

	counts := map[string]int{}
	_, err := runDoctorCmdForTestWithFlagPairs(t, root, countingPassDoctorDeps(counts), [][2]string{
		{doctorFlagCheck, "bogus"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bogus")
	assert.Contains(t, err.Error(), "daemons, mcp, skills, alignment, hygiene, disk, broker, feed, docs")
	assert.Empty(t, counts, "invalid --check must fail closed before running any diagnostic checks")

	_, err = runDoctorCmdForTestWithFlagPairs(t, root, countingPassDoctorDeps(counts), [][2]string{
		{doctorFlagCheck, "daemons,bogus,nope"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bogus")
	assert.Contains(t, err.Error(), "nope")
	assert.Contains(t, err.Error(), "daemons, mcp, skills, alignment, hygiene, disk, broker, feed, docs")
	assert.Empty(t, counts)

	_, err = runDoctorCmdForTestWithFlagPairs(t, root, countingPassDoctorDeps(counts), [][2]string{
		{doctorFlagCheck, " , "},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "daemons, mcp, skills, alignment, hygiene, disk, broker, feed, docs")
	assert.Empty(t, counts)
}
