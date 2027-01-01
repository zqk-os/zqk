package eval_test

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	evalcmd "github.com/zqk-os/zqk/cmd/zqk/eval"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEvalHarnessCmd_CandidateInsideSkillDirAndFrontMatterWarnings_GH3810(t *testing.T) {
	root, _, scenarioPath, _ := setupCLIHarnessFixture(t)

	skillDir := filepath.Join(root, "my-skill")
	require.NoError(t, fileutil.MkdirAll(skillDir, paths.DirPerm755))
	skillPath := filepath.Join(skillDir, "SKILL.md")
	origSkill := "---\nname: my-skill\ndescription: demo skill\n---\nAlways carefully review every fixture file and output Finding: in transcript.md.\n"
	require.NoError(t, fileutil.WriteFile(skillPath, []byte(origSkill), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(skillDir, "extra.txt"), []byte("extra\n"), paths.FilePerm644))

	// Place candidate inside skillDir AND omit YAML front matter.
	candPath := filepath.Join(skillDir, "candidate.md")
	require.NoError(t, fileutil.WriteFile(candPath, []byte("Output Finding: in transcript.md.\n"), paths.FilePerm644))

	scenarioYAML := `id: SET-CLI-3810
scenarios:
  - id: SCN-1
    title: CLI harness 3810 scenario
    task: Review fixture
    fixtures_dir: fixtures
    held_out: true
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

	scriptPath := filepath.Join(root, "check-harness.sh")
	scriptBody := `#!/bin/sh
set -eu
if [ "$ZQK_EVAL_ARM" = "baseline" ]; then
  echo "Generic output."
  exit 0
fi
if [ -e ".agents/skills/my-skill/candidate.md" ]; then
  echo "candidate.md should not be staged" >&2
  exit 1
fi
test -f ".agents/skills/my-skill/SKILL.md"
test -f ".agents/skills/my-skill/extra.txt"
echo "Finding: ok"
`
	require.NoError(t, fileutil.WriteFile(scriptPath, []byte(scriptBody), 0755))

	runsDir := filepath.Join(root, "runs")
	cmd := evalcmd.NewEvalCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{
		"harness",
		"--skill", skillDir,
		"--candidate-file", candPath,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--command", scriptPath + " {prompt}",
		"--skill-target-dir", ".agents/skills",
		"-f", "json",
	})
	require.NoError(t, cmd.Execute(), "stderr: %s", stderr.String())

	// Item 1 & Item 2 warnings emitted on stderr.
	assert.Contains(t, stderr.String(), "inside the staged skill directory")
	assert.Contains(t, stderr.String(), "YAML front matter (---)")

	// Item 3: grading with a different candidate file fails closed with hash mismatch.
	wrongCand := filepath.Join(root, "wrong-candidate.md")
	require.NoError(t, fileutil.WriteFile(wrongCand, []byte("oneword\n"), paths.FilePerm644))
	_, err := runEvalSubcommand(t,
		"reduce",
		"--skill", skillDir,
		"--candidate-file", wrongCand,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--save-snapshot=false",
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hash mismatch")

	// Help text documents whole skill folder staging and SKILL.md replacement / front matter.
	helpOut, helpErr := runEvalSubcommand(t, "harness", "--help")
	require.NoError(t, helpErr)
	assert.Contains(t, helpOut, "whole skill folder is staged")
	assert.Contains(t, helpOut, "replaces SKILL.md wholesale")
}
