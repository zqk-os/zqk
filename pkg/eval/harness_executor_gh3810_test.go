package eval

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHasYAMLFrontMatter_GH3810(t *testing.T) {
	assert.True(t, HasYAMLFrontMatter("---\nname: demo\ndescription: test\n---\n# Body\n"))
	assert.True(t, HasYAMLFrontMatter("\xef\xbb\xbf---\r\nname: demo\r\n---\r\nBody\r\n"))
	assert.False(t, HasYAMLFrontMatter("# No front matter\nJust instructions.\n"))
	assert.False(t, HasYAMLFrontMatter("---\nname: unclosed\n"))
	assert.False(t, HasYAMLFrontMatter(""))
}

func TestHarnessExecutor_ExcludesCandidateFileInsideSkillDir_GH3810(t *testing.T) {
	root := t.TempDir()
	fixturesDir := filepath.Join(root, "fixtures")
	skillDir := filepath.Join(root, "skill-src")
	require.NoError(t, fileutil.MkdirAll(fixturesDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(skillDir, paths.DirPerm755))

	origText := "LONG_ORIGINAL: Follow helper.txt and emit Finding: in transcript."
	candText := "SHORT_CANDIDATE: Emit Finding:."
	require.NoError(t, fileutil.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(origText), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(skillDir, "helper.txt"), []byte("helper"), paths.FilePerm644))
	candPath := filepath.Join(skillDir, "candidate.md")
	require.NoError(t, fileutil.WriteFile(candPath, []byte(candText), paths.FilePerm644))

	set := &EvalScenarioSet{
		ID:      "SET-EXCL-3810",
		BaseDir: root,
		Scenarios: []EvalScenario{
			{ID: "SCN-1", Title: "S1", Task: "T1", FixturesDir: "fixtures", HeldOut: true, RubricID: "RUB-1"},
		},
		Rubrics: []EvalRubric{
			{
				ID: "RUB-1",
				Items: []RubricItem{
					{ID: "i1", Critical: true, CheckType: CheckTypeTextPresent, Target: "transcript.md", Pattern: "Finding:"},
				},
			},
		},
	}

	script := writeMockHarnessScript(t, root, "inspect-staged.sh", `#!/bin/sh
set -eu
SKILL_ROOT=".claude/skills/SK-3810"
if [ "$ZQK_EVAL_ARM" = "baseline" ]; then
  if [ -d "$SKILL_ROOT" ]; then
    echo "ERROR: skill staged in baseline" >&2
    exit 1
  fi
  echo "baseline"
  exit 0
fi
if [ -e "$SKILL_ROOT/candidate.md" ]; then
  echo "ERROR: candidate.md leaked into $ZQK_EVAL_ARM" >&2
  exit 1
fi
test -f "$SKILL_ROOT/SKILL.md"
test -f "$SKILL_ROOT/helper.txt"
echo "Finding: staged ok for $ZQK_EVAL_ARM"
`)

	exec, err := NewHarnessExecutor(HarnessConfig{
		CommandTemplate:   script + " {prompt}",
		SkillTargetDir:    ".claude/skills",
		SkillSourceDir:    skillDir,
		ExcludeSkillFiles: []string{candPath},
		Timeout:           10 * time.Second,
	})
	require.NoError(t, err)

	runsDir := filepath.Join(root, "runs")
	rep, err := exec.ExecuteToRunsDirWithCandidate(context.Background(), "SK-3810", origText, candText, set, runsDir, 1)
	require.NoError(t, err)
	require.Len(t, rep.Results, 3)

	for _, arm := range []EvalArm{EvalArmSkillText, EvalArmCandidateReduced} {
		metaBytes, readErr := fileutil.ReadFile(filepath.Join(runsDir, "SK-3810", string(arm), "SCN-1", "run-1", DefaultHarnessMetaFile))
		require.NoError(t, readErr)
		var meta HarnessRunMetadata
		require.NoError(t, json.Unmarshal(metaBytes, &meta))
		assert.True(t, meta.SkillStaged)
		_, hasCand := meta.StagedFiles["candidate.md"]
		assert.False(t, hasCand, "candidate.md must not be in staged_files for %s", arm)
		_, hasHelper := meta.StagedFiles["helper.txt"]
		assert.True(t, hasHelper, "helper.txt must be staged for %s", arm)
		_, hasSkill := meta.StagedFiles["SKILL.md"]
		assert.True(t, hasSkill, "SKILL.md must be staged for %s", arm)
	}
}

func TestHarnessExecutor_RecordsMetadataHashesAndVerifyMismatch_GH3810(t *testing.T) {
	root := t.TempDir()
	fixturesDir := filepath.Join(root, "fixtures")
	require.NoError(t, fileutil.MkdirAll(fixturesDir, paths.DirPerm755))

	set := &EvalScenarioSet{
		ID:      "SET-HASH-3810",
		BaseDir: root,
		Scenarios: []EvalScenario{
			{ID: "SCN-1", Title: "S1", Task: "T1", FixturesDir: "fixtures", HeldOut: true, RubricID: "RUB-1"},
		},
		Rubrics: []EvalRubric{
			{
				ID: "RUB-1",
				Items: []RubricItem{
					{ID: "i1", Critical: true, CheckType: CheckTypeTextPresent, Target: "transcript.md", Pattern: "Finding:"},
				},
			},
		},
	}

	script := writeMockHarnessScript(t, root, "emit.sh", `#!/bin/sh
if [ "$ZQK_EVAL_ARM" = "baseline" ]; then
  echo "No finding"
else
  echo "Finding: ok"
fi
`)

	exec, err := NewHarnessExecutor(HarnessConfig{
		CommandTemplate: script + " {prompt}",
		SkillTargetDir:  ".claude/skills",
		Timeout:         10 * time.Second,
	})
	require.NoError(t, err)

	origText := "Always carefully inspect the files and emit Finding: in the output."
	candText := "Emit Finding: in the output."
	runsDir := filepath.Join(root, "runs")

	_, err = exec.ExecuteToRunsDirWithCandidate(context.Background(), "SK-HASH", origText, candText, set, runsDir, 1)
	require.NoError(t, err)

	// Matching candidate succeeds.
	res, err := EvaluateSkillReduction(context.Background(), SkillReductionInput{
		ProjectRoot:   root,
		SkillID:       "SK-HASH",
		OriginalText:  origText,
		CandidateText: candText,
		ScenarioSet:   set,
		RunsDir:       runsDir,
		Repeats:       1,
	})
	require.NoError(t, err)
	assert.True(t, res.Accepted)

	// Mismatched candidate fails closed with clear hash mismatch error.
	_, err = EvaluateSkillReduction(context.Background(), SkillReductionInput{
		ProjectRoot:   root,
		SkillID:       "SK-HASH",
		OriginalText:  origText,
		CandidateText: "oneword",
		ScenarioSet:   set,
		RunsDir:       runsDir,
		Repeats:       1,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hash mismatch")
	assert.Contains(t, err.Error(), HashSkillText(candText))
}
