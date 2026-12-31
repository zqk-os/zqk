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

func TestEvalHarnessCmd_CandidateFileRepeatsAndValidation_GH3785(t *testing.T) {
	root, skillPath, scenarioPath, scriptPath := setupCLIHarnessFixture(t)
	// Make skillPath longer than candidatePath and mark scenario held_out.
	require.NoError(t, fileutil.WriteFile(skillPath, []byte("Always carefully review every fixture file and output Finding: in transcript.md.\n"), paths.FilePerm644))
	candPath := filepath.Join(root, "CAND-CLI.md")
	require.NoError(t, fileutil.WriteFile(candPath, []byte("Output Finding: in transcript.md.\n"), paths.FilePerm644))
	scenarioYAML := `id: SET-CLI-HARNESS-3785
scenarios:
  - id: SCN-1
    title: CLI harness scenario
    task: Review fixture
    fixtures_dir: fixtures
    held_out: true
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
`
	require.NoError(t, fileutil.WriteFile(scenarioPath, []byte(scenarioYAML), paths.FilePerm644))

	runsDir := filepath.Join(root, "runs")
	out, err := runEvalSubcommand(t,
		"harness",
		"--skill", skillPath,
		"--candidate-file", candPath,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--command", scriptPath+" -p {prompt}",
		"--skill-target-dir", ".agents/skills",
		"--repeats", "2",
		"-f", "json",
	)
	require.NoError(t, err, "out: %s", out)

	var report pkgeval.HarnessExecutionReport
	require.NoError(t, json.Unmarshal([]byte(out), &report))
	assert.Equal(t, []pkgeval.EvalArm{pkgeval.EvalArmBaseline, pkgeval.EvalArmSkillText, pkgeval.EvalArmCandidateReduced}, report.Arms)
	require.Len(t, report.Results, 6)

	// Feed directly into `eval reduce --candidate-file --repeats 2 --runs-dir`.
	redOut, err := runEvalSubcommand(t,
		"reduce",
		"--skill", skillPath,
		"--candidate-file", candPath,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--repeats", "2",
		"--save-snapshot=false",
		"-f", "json",
	)
	require.NoError(t, err, "reduce out: %s", redOut)
	var red pkgeval.SkillReductionResult
	require.NoError(t, json.Unmarshal([]byte(redOut), &red))
	assert.True(t, red.Accepted)
	assert.InDelta(t, 1.0, red.CandidateHeldOutRate, 1e-9)

	// Reject invalid --timeout and --repeats.
	_, err = runEvalSubcommand(t,
		"harness", "--skill", skillPath, "--scenario-set", scenarioPath, "--runs-dir", runsDir,
		"--command", scriptPath+" {prompt}", "--timeout", "0s",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be > 0")

	_, err = runEvalSubcommand(t,
		"harness", "--skill", skillPath, "--scenario-set", scenarioPath, "--runs-dir", runsDir,
		"--command", scriptPath+" {prompt}", "--repeats", "0",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--repeats must be >= 1")

	// Reject partial --runs-dir in --validate-only.
	emptyRuns := filepath.Join(root, "empty-runs")
	require.NoError(t, fileutil.MkdirAll(emptyRuns, paths.DirPerm755))
	_, err = runEvalSubcommand(t,
		"reduce", "--scenario-set", scenarioPath, "--runs-dir", emptyRuns, "--validate-only",
	)
	require.Error(t, err)

	// Warn when command template omits {prompt}.
	cmd := evalcmd.NewEvalCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{
		"harness",
		"--skill", skillPath,
		"--scenario-set", scenarioPath,
		"--runs-dir", filepath.Join(root, "runs-noprompt"),
		"--command", scriptPath,
		"--skill-target-dir", ".agents/skills",
	})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, stderr.String(), "does not contain {prompt}")

	// Help text documents ZQK_EVAL_* env vars and --candidate-file.
	helpOut, helpErr := runEvalSubcommand(t, "harness", "--help")
	require.NoError(t, helpErr)
	assert.Contains(t, helpOut, "ZQK_EVAL_ARM")
	assert.Contains(t, helpOut, "ZQK_EVAL_SKILL_STAGED")
	assert.Contains(t, helpOut, "--candidate-file")
}
