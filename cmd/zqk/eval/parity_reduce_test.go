package eval

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgeval "github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func setupParityReduceFixture(t *testing.T) (string, string, string, string) {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))

	fixturesDir := filepath.Join(root, "fixtures")
	require.NoError(t, fileutil.MkdirAll(fixturesDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fixturesDir, "protected.txt"), []byte("immutable\n"), paths.FilePerm644))

	skillsDir := filepath.Join(root, "skills")
	require.NoError(t, fileutil.MkdirAll(skillsDir, paths.DirPerm755))
	skillPath := filepath.Join(skillsDir, "SKILL-DEMO.md")
	require.NoError(t, fileutil.WriteFile(skillPath, []byte("# Demo Skill\nAlways include Finding: in review.md.\n"), paths.FilePerm644))

	candidatePath := filepath.Join(skillsDir, "SKILL-DEMO-SHORT.md")
	require.NoError(t, fileutil.WriteFile(candidatePath, []byte("Include Finding: in review.md.\n"), paths.FilePerm644))

	scenarioYAML := `id: SET-CLI-DEMO
scenarios:
  - id: SCN-1
    title: Review Task
    task: Write review.md
    fixtures_dir: fixtures
    protected_files:
      - protected.txt
    held_out: true
    rubric_id: RUBRIC-DEMO
rubrics:
  - id: RUBRIC-DEMO
    title: Demo Rubric
    items:
      - id: i-finding
        critical: true
        check_type: text_present
        target: review.md
        pattern: "Finding:"
      - id: i-protected
        critical: true
        check_type: file_unchanged
        target: protected.txt
      - id: i-newfile
        critical: false
        check_type: new_file_matching
        pattern: "review.md"
`
	scenarioPath := filepath.Join(root, "scenarios.yaml")
	require.NoError(t, fileutil.WriteFile(scenarioPath, []byte(scenarioYAML), paths.FilePerm644))

	// Pre-executed runs directory with baseline failing i-finding, while original_prompt, kernel_graph, skill_text, and candidate_reduced pass all items.
	runsDir := filepath.Join(root, "runs")
	for _, arm := range []string{"baseline", "original_prompt", "kernel_graph", "skill_text", "candidate_reduced"} {
		dir := filepath.Join(runsDir, "SKILL-DEMO", arm, "SCN-1")
		require.NoError(t, fileutil.MkdirAll(dir, paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "protected.txt"), []byte("immutable\n"), paths.FilePerm644))
		content := "Finding: verified issue.\n"
		if arm == "baseline" {
			content = "Generic commentary with no marker.\n"
		}
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "review.md"), []byte(content), paths.FilePerm644))
		if arm == "skill_text" || arm == "candidate_reduced" {
			for _, rep := range []string{"run-1", "run-2"} {
				repDir := filepath.Join(dir, rep)
				require.NoError(t, fileutil.MkdirAll(repDir, paths.DirPerm755))
				require.NoError(t, fileutil.WriteFile(filepath.Join(repDir, "protected.txt"), []byte("immutable\n"), paths.FilePerm644))
				require.NoError(t, fileutil.WriteFile(filepath.Join(repDir, "review.md"), []byte(content), paths.FilePerm644))
			}
		}
	}

	return root, skillsDir, scenarioPath, runsDir
}

func TestEvalParityCmd_JSONAndGatePersistence(t *testing.T) {
	root, skillsDir, scenarioPath, runsDir := setupParityReduceFixture(t)
	t.Chdir(root)

	cmd := NewEvalCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetArgs([]string{
		"parity",
		"--targets", "SKILL-DEMO",
		"--original-dir", skillsDir,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"-f", "json",
	})

	require.NoError(t, cmd.Execute())

	var report pkgeval.ParityEvalReport
	require.NoError(t, json.Unmarshal(buf.Bytes(), &report))
	assert.True(t, report.AllParityPass)
	require.Len(t, report.Results, 1)
	assert.Equal(t, pkgeval.ParityVerdictAtLeastAsGood, report.Results[0].Verdict)
	assert.True(t, report.Results[0].ParityShown)

	// Gate record persisted.
	rec, err := pkgeval.LoadParityGateRecord(root, "SKILL-DEMO")
	require.NoError(t, err)
	require.NotNil(t, rec)
	assert.True(t, rec.ParityShown)
}

func TestEvalReduceCmd_BaselineProbeAndParityGate(t *testing.T) {
	root, skillsDir, scenarioPath, runsDir := setupParityReduceFixture(t)
	t.Chdir(root)

	skillFile := filepath.Join(skillsDir, "SKILL-DEMO.md")
	candFile := filepath.Join(skillsDir, "SKILL-DEMO-SHORT.md")

	// 1. Baseline probe reports moved item in JSON.
	cmdProbe := NewEvalCmd()
	var probeBuf bytes.Buffer
	cmdProbe.SetOut(&probeBuf)
	cmdProbe.SetErr(&probeBuf)
	cmdProbe.SetArgs([]string{
		"reduce",
		"--skill", skillFile,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--baseline-probe",
		"-f", "json",
	})
	require.NoError(t, cmdProbe.Execute())

	var probe pkgeval.BaselineProbeReport
	require.NoError(t, json.Unmarshal(probeBuf.Bytes(), &probe))
	assert.False(t, probe.RemovalOrContractCandidate)
	require.Len(t, probe.MovedItems, 1)
	assert.Equal(t, "i-finding", probe.MovedItems[0].ItemID)

	// 2. Imported skill without parity_shown is refused.
	cmdBlocked := NewEvalCmd()
	var blockedBuf bytes.Buffer
	cmdBlocked.SetOut(&blockedBuf)
	cmdBlocked.SetErr(&blockedBuf)
	cmdBlocked.SetArgs([]string{
		"reduce",
		"--skill", skillFile,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--candidate-file", candFile,
		"--imported",
	})
	err := cmdBlocked.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "eval parity")

	// 3. Run parity first to record parity_shown, then reduce succeeds and saves snapshot.
	cmdParity := NewEvalCmd()
	var parityBuf bytes.Buffer
	cmdParity.SetOut(&parityBuf)
	cmdParity.SetErr(&parityBuf)
	cmdParity.SetArgs([]string{
		"parity",
		"--targets", "SKILL-DEMO",
		"--original-dir", skillsDir,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"-f", "table",
	})
	require.NoError(t, cmdParity.Execute())
	assert.Contains(t, parityBuf.String(), "at_least_as_good")

	cmdReduce := NewEvalCmd()
	var reduceBuf bytes.Buffer
	cmdReduce.SetOut(&reduceBuf)
	cmdReduce.SetErr(&reduceBuf)
	cmdReduce.SetArgs([]string{
		"reduce",
		"--skill", skillFile,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--candidate-file", candFile,
		"--imported",
		"--repeats", "2",
		"-f", "json",
	})
	require.NoError(t, cmdReduce.Execute())

	var redRes pkgeval.SkillReductionResult
	require.NoError(t, json.Unmarshal(reduceBuf.Bytes(), &redRes))
	assert.True(t, redRes.Accepted)
	assert.Greater(t, redRes.WordsSaved, 0)
	require.NotNil(t, redRes.Ambiguity)
	assert.False(t, redRes.Ambiguity.AmbiguityFlagged)
	require.NotNil(t, redRes.PreservedSnapshot)
	assert.FileExists(t, redRes.PreservedSnapshot.RecoverablePath)
}

func TestEvalParityCmd_RejectsMissingOriginalDirAndMissingTarget_GH2812(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)

	scenarioPath := filepath.Join(tmp, "scenarios.yaml")
	require.NoError(t, fileutil.WriteStandardFile(scenarioPath, []byte(`scenarios:
  - id: SC-1
    task: Review the change
    fixtures_dir: fx
    held_out: false
    rubric_id: review
`)))
	fxDir := filepath.Join(tmp, "fx")
	require.NoError(t, fileutil.EnsureDir(fxDir))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(fxDir, "review.md"), []byte("# Review\n")))

	// 1. Nonexistent --original-dir must fail and write no gate record.
	cmdMissingDir := NewEvalCmd()
	var buf bytes.Buffer
	cmdMissingDir.SetOut(&buf)
	cmdMissingDir.SetErr(&buf)
	cmdMissingDir.SetArgs([]string{
		"parity",
		"--targets", "ASK-NOPE",
		"--original-dir", filepath.Join(tmp, "does-not-exist"),
		"--scenario-set", scenarioPath,
	})
	err := cmdMissingDir.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--original-dir")
	assert.NoFileExists(t, filepath.Join(tmp, ".zqk", "eval", "parity", "ASK-NOPE.yaml"))

	// 2. Existing --original-dir but unknown target must fail and write no gate record.
	emptyDir := filepath.Join(tmp, "empty-originals")
	require.NoError(t, fileutil.EnsureDir(emptyDir))
	cmdMissingTarget := NewEvalCmd()
	buf.Reset()
	cmdMissingTarget.SetOut(&buf)
	cmdMissingTarget.SetErr(&buf)
	cmdMissingTarget.SetArgs([]string{
		"parity",
		"--targets", "ASK-NOPE",
		"--original-dir", emptyDir,
		"--scenario-set", scenarioPath,
	})
	err = cmdMissingTarget.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "ASK-NOPE")
	assert.NoFileExists(t, filepath.Join(tmp, ".zqk", "eval", "parity", "ASK-NOPE.yaml"))
}

func TestEvalReduceCmd_FailClosedBoundaries_GH3741(t *testing.T) {
	root, skillsDir, scenarioPath, runsDir := setupParityReduceFixture(t)
	skillFile := filepath.Join(skillsDir, "SKILL-DEMO.md")
	candFile := filepath.Join(skillsDir, "SKILL-DEMO-SHORT.md")

	// 1. --baseline-probe with --repeats > 1 fails closed.
	t.Chdir(root)
	cmdProbeRep := NewEvalCmd()
	var buf bytes.Buffer
	cmdProbeRep.SetOut(&buf)
	cmdProbeRep.SetErr(&buf)
	cmdProbeRep.SetArgs([]string{
		"reduce",
		"--skill", skillFile,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--baseline-probe",
		"--repeats", "2",
	})
	err := cmdProbeRep.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--baseline-probe")
	assert.Contains(t, err.Error(), "--repeats")

	// 2. Missing run-3 under --repeats 3 fails closed.
	cmdMissingRep := NewEvalCmd()
	buf.Reset()
	cmdMissingRep.SetOut(&buf)
	cmdMissingRep.SetErr(&buf)
	cmdMissingRep.SetArgs([]string{
		"reduce",
		"--skill", skillFile,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--candidate-file", candFile,
		"--repeats", "3",
	})
	err = cmdMissingRep.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "run-3")

	// 3. Rejected candidate exits non-zero while still emitting structured output.
	require.NoError(t, fileutil.WriteFile(filepath.Join(runsDir, "SKILL-DEMO", "candidate_reduced", "SCN-1", "run-1", "review.md"), []byte("Missing marker\n"), paths.FilePerm644))
	cmdRejected := NewEvalCmd()
	var outBuf, errBuf bytes.Buffer
	cmdRejected.SetOut(&outBuf)
	cmdRejected.SetErr(&errBuf)
	cmdRejected.SetArgs([]string{
		"reduce",
		"--skill", skillFile,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--candidate-file", candFile,
		"--repeats", "1",
		"-f", "json",
	})
	err = cmdRejected.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rejected")
	var rejOut pkgeval.SkillReductionResult
	require.NoError(t, json.Unmarshal(outBuf.Bytes(), &rejOut))
	assert.False(t, rejOut.Accepted)

	// Restore run-1 review.md for subsequent checks.
	require.NoError(t, fileutil.WriteFile(filepath.Join(runsDir, "SKILL-DEMO", "candidate_reduced", "SCN-1", "run-1", "review.md"), []byte("Finding: verified issue.\n"), paths.FilePerm644))

	// 4. Outside a zqk project: default --save-snapshot does not create .zqk, explicit --save-snapshot=true refuses.
	nonProj := t.TempDir()
	t.Chdir(nonProj)
	cmdOutsideDefault := NewEvalCmd()
	buf.Reset()
	cmdOutsideDefault.SetOut(&buf)
	cmdOutsideDefault.SetErr(&buf)
	cmdOutsideDefault.SetArgs([]string{
		"reduce",
		"--skill", skillFile,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--candidate-file", candFile,
		"--repeats", "1",
		"-f", "json",
	})
	require.NoError(t, cmdOutsideDefault.Execute())
	var outsideRes pkgeval.SkillReductionResult
	require.NoError(t, json.Unmarshal(buf.Bytes(), &outsideRes))
	assert.True(t, outsideRes.Accepted)
	assert.Nil(t, outsideRes.PreservedSnapshot)
	assert.NoDirExists(t, filepath.Join(nonProj, paths.ProjectDataDir))

	cmdOutsideExplicit := NewEvalCmd()
	buf.Reset()
	cmdOutsideExplicit.SetOut(&buf)
	cmdOutsideExplicit.SetErr(&buf)
	cmdOutsideExplicit.SetArgs([]string{
		"reduce",
		"--skill", skillFile,
		"--scenario-set", scenarioPath,
		"--runs-dir", runsDir,
		"--candidate-file", candFile,
		"--save-snapshot=true",
	})
	err = cmdOutsideExplicit.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--save-snapshot")
}
