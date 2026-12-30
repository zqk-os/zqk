package eval_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	evalcmd "github.com/zqk-os/zqk/cmd/zqk/eval"
	pkgeval "github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupCLIHarnessFixture(t *testing.T) (string, string, string, string) {
	t.Helper()
	root := t.TempDir()
	fixturesDir := filepath.Join(root, "fixtures")
	require.NoError(t, fileutil.MkdirAll(fixturesDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fixturesDir, "protected.txt"), []byte("immutable\n"), paths.FilePerm644))

	skillPath := filepath.Join(root, "SKILL-CLI.md")
	require.NoError(t, fileutil.WriteFile(skillPath, []byte("Always output Finding: in transcript.md.\n"), paths.FilePerm644))

	scenarioYAML := `id: SET-CLI-HARNESS
scenarios:
  - id: SCN-1
    title: CLI harness scenario
    task: Review fixture
    fixtures_dir: fixtures
    protected_files:
      - protected.txt
    rubric_id: RUB-1
rubrics:
  - id: RUB-1
    items:
      - id: i-finding
        critical: true
        check_type: text_present
        target: transcript.md
        pattern: "Finding:"
      - id: i-protected
        critical: true
        check_type: file_unchanged
        target: protected.txt
`
	scenarioPath := filepath.Join(root, "scenarios.yaml")
	require.NoError(t, fileutil.WriteFile(scenarioPath, []byte(scenarioYAML), paths.FilePerm644))

	scriptPath := filepath.Join(root, "mock-harness.sh")
	scriptBody := `#!/bin/sh
set -eu
if [ "$ZQK_EVAL_ARM" = "baseline" ]; then
  if [ -e ".agents/skills/SKILL-CLI/SKILL.md" ]; then
    exit 9
  fi
  echo "Baseline commentary only."
else
  if [ ! -f ".agents/skills/SKILL-CLI/SKILL.md" ]; then
    exit 8
  fi
  echo "Finding: verified with staged skill."
fi
`
	require.NoError(t, fileutil.WriteFile(scriptPath, []byte(scriptBody), 0o755))
	return root, skillPath, scenarioPath, scriptPath
}

func runEvalSubcommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := evalcmd.NewEvalCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return buf.String(), err
}

func TestEvalHarnessCmd_EndToEndWithReduce(t *testing.T) {
	root, skillPath, scenarioPath, scriptPath := setupCLIHarnessFixture(t)
	runsDir := filepath.Join(root, "runs")

	out, err := runEvalSubcommand(t,
		"harness",
		"--skill", skillPath,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--command", scriptPath+" -p {prompt}",
		"--skill-target-dir", ".agents/skills",
		"--timeout", "10s",
		"-f", "json",
	)
	require.NoError(t, err, "out: %s", out)

	var report pkgeval.HarnessExecutionReport
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	assert.Equal(t, "harness", report.Provider)
	require.Len(t, report.Results, 2)
	assert.False(t, report.Results[0].SkillStaged)
	assert.True(t, report.Results[1].SkillStaged)

	// Feed generated --runs-dir directly into `zqk eval reduce --baseline-probe --runs-dir`.
	reduceOut, err := runEvalSubcommand(t,
		"reduce",
		"--skill", skillPath,
		"--scenario-set", scenarioPath,
		"--baseline-probe",
		"--runs-dir", runsDir,
		"-f", "json",
	)
	require.NoError(t, err, "reduce out: %s", reduceOut)

	var probe pkgeval.BaselineProbeReport
	require.NoError(t, json.Unmarshal([]byte(reduceOut), &probe))
	assert.Len(t, probe.MovedItems, 1)
	assert.InDelta(t, 1.0, probe.WithSkillPassRate, 1e-9)
}

func TestEvalHarnessCmd_FailClosedMissingCommand(t *testing.T) {
	root, skillPath, scenarioPath, _ := setupCLIHarnessFixture(t)
	runsDir := filepath.Join(root, "runs")

	_, err := runEvalSubcommand(t,
		"harness",
		"--skill", skillPath,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "command_template is required")
}

func TestEvalHarnessCmd_FailClosedMissingSkillTargetDir(t *testing.T) {
	root, skillPath, scenarioPath, scriptPath := setupCLIHarnessFixture(t)
	runsDir := filepath.Join(root, "runs-missing-target")

	_, err := runEvalSubcommand(t,
		"harness",
		"--skill", skillPath,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--command", scriptPath+" -p {prompt}",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "skill_target_dir is required")
}
