package eval

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHarnessExecutor_PerArmTimeoutNotWholePass_GH3785(t *testing.T) {
	root := t.TempDir()
	fixturesDir := filepath.Join(root, "fixtures")
	require.NoError(t, fileutil.MkdirAll(fixturesDir, paths.DirPerm755))

	set := &EvalScenarioSet{
		ID:      "SET-PER-ARM-TIMEOUT",
		BaseDir: root,
		Scenarios: []EvalScenario{
			{ID: "SCN-1", Title: "S1", Task: "T1", FixturesDir: "fixtures", RubricID: "RUB-1"},
			{ID: "SCN-2", Title: "S2", Task: "T2", FixturesDir: "fixtures", RubricID: "RUB-1"},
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

	// Each arm sleeps 350ms -> 4 arms total = 1.4s > 1s per-arm timeout.
	script := writeMockHarnessScript(t, root, "arm-sleep.sh", `#!/bin/sh
sleep 0.35
echo "Finding: ok"
`)
	exec, err := NewHarnessExecutor(HarnessConfig{
		CommandTemplate: script + " {prompt}",
		SkillTargetDir:  ".agents/skills",
		Timeout:         1 * time.Second,
	})
	require.NoError(t, err)

	report, err := exec.ExecuteToRunsDir(context.Background(), "SK-TIME", "Emit Finding:", set, filepath.Join(root, "runs"), 1)
	require.NoError(t, err)
	require.Len(t, report.Results, 4)
}

func TestHarnessExecutor_ProcessGroupKilledOnTimeout_GH3785(t *testing.T) {
	set, root := buildHarnessTestScenarioSet(t)
	pidFile := filepath.Join(root, "child.pid")
	script := writeMockHarnessScript(t, root, "spawn-child.sh", fmt.Sprintf(`#!/bin/sh
sleep 30 &
echo $! > %q
wait
`, pidFile))

	exec, err := NewHarnessExecutor(HarnessConfig{
		CommandTemplate: script,
		SkillTargetDir:  ".agents/skills",
		Timeout:         80 * time.Millisecond,
	})
	require.NoError(t, err)

	start := time.Now()
	_, err = exec.ExecuteToRunsDir(context.Background(), "SK-PGID", "skill", set, filepath.Join(root, "runs"), 1)
	elapsed := time.Since(start)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
	assert.Less(t, elapsed, 2*time.Second, "timeout must not hang waiting on background child")
}

func TestHarnessExecutor_CandidateReducedAndRepeatsReduce_GH3785(t *testing.T) {
	root := t.TempDir()
	fixturesDir := filepath.Join(root, "fixtures")
	require.NoError(t, fileutil.MkdirAll(fixturesDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fixturesDir, "protected.txt"), []byte("immutable\n"), paths.FilePerm644))

	set := &EvalScenarioSet{
		ID:      "SET-CAND-REDUCE",
		BaseDir: root,
		Scenarios: []EvalScenario{
			{
				ID:             "SCN-1",
				Title:          "Held-out review",
				Task:           "Review fixture and emit Finding:",
				FixturesDir:    "fixtures",
				ProtectedFiles: []string{"protected.txt"},
				HeldOut:        true,
				RubricID:       "RUB-1",
			},
		},
		Rubrics: []EvalRubric{
			{
				ID: "RUB-1",
				Items: []RubricItem{
					{ID: "i-finding", Critical: true, CheckType: CheckTypeTextPresent, Target: "transcript.md", Pattern: "Finding:"},
				},
			},
		},
	}

	script := writeMockHarnessScript(t, root, "cand-cli.sh", `#!/bin/sh
set -eu
SKILL_FILE=".agents/skills/SK-CAND/SKILL.md"
if [ "$ZQK_EVAL_ARM" = "baseline" ]; then
  echo "Generic output."
elif [ "$ZQK_EVAL_ARM" = "candidate_reduced" ]; then
  grep -q "SHORT_CANDIDATE" "$SKILL_FILE"
  echo "Finding: from candidate_reduced."
else
  grep -q "LONG_ORIGINAL" "$SKILL_FILE"
  echo "Finding: from skill_text."
fi
`)

	exec, err := NewHarnessExecutor(HarnessConfig{
		CommandTemplate: script + " {prompt}",
		SkillTargetDir:  ".agents/skills",
		Timeout:         10 * time.Second,
	})
	require.NoError(t, err)

	origText := "LONG_ORIGINAL: Always carefully inspect all files and emit Finding: markers in every report."
	candText := "SHORT_CANDIDATE: Emit Finding: markers."

	// 1. --repeats 1 writes run-1/ for all 3 arms and works seamlessly with both RunBaselineProbe and EvaluateSkillReduction.
	runs1 := filepath.Join(root, "runs-1")
	rep1, err := exec.ExecuteToRunsDirWithCandidate(context.Background(), "SK-CAND", origText, candText, set, runs1, 1)
	require.NoError(t, err)
	assert.Equal(t, []EvalArm{EvalArmBaseline, EvalArmSkillText, EvalArmCandidateReduced}, rep1.Arms)
	require.Len(t, rep1.Results, 3)
	_, statErr := fileutil.Stat(filepath.Join(runs1, "SK-CAND", "candidate_reduced", "SCN-1", "run-1", "transcript.md"))
	require.NoError(t, statErr)

	probe1, err := RunBaselineProbe(context.Background(), "SK-CAND", origText, set, runs1, nil)
	require.NoError(t, err)
	assert.InDelta(t, 0.0, probe1.BaselinePassRate, 1e-9)
	assert.InDelta(t, 1.0, probe1.WithSkillPassRate, 1e-9)

	red1, err := EvaluateSkillReduction(context.Background(), SkillReductionInput{
		ProjectRoot:   root,
		SkillID:       "SK-CAND",
		OriginalText:  origText,
		CandidateText: candText,
		ScenarioSet:   set,
		RunsDir:       runs1,
		Repeats:       1,
	})
	require.NoError(t, err)
	assert.True(t, red1.Accepted)
	assert.InDelta(t, 1.0, red1.CandidateHeldOutRate, 1e-9)

	// 2. --repeats 2 writes run-1/ and run-2/ and works seamlessly with both RunBaselineProbe and EvaluateSkillReduction.
	runs2 := filepath.Join(root, "runs-2")
	rep2, err := exec.ExecuteToRunsDirWithCandidate(context.Background(), "SK-CAND", origText, candText, set, runs2, 2)
	require.NoError(t, err)
	require.Len(t, rep2.Results, 6)

	probe2, err := RunBaselineProbe(context.Background(), "SK-CAND", origText, set, runs2, nil)
	require.NoError(t, err)
	assert.InDelta(t, 1.0, probe2.WithSkillPassRate, 1e-9)

	red2, err := EvaluateSkillReduction(context.Background(), SkillReductionInput{
		ProjectRoot:   root,
		SkillID:       "SK-CAND",
		OriginalText:  origText,
		CandidateText: candText,
		ScenarioSet:   set,
		RunsDir:       runs2,
		Repeats:       2,
	})
	require.NoError(t, err)
	assert.True(t, red2.Accepted)
	require.NotNil(t, red2.Ambiguity)
	assert.Equal(t, 2, red2.Ambiguity.RepeatsEvaluated)
}

func TestRunBaselineProbe_FailsOnMissingOrEmptyRunsDir_GH3785(t *testing.T) {
	set, root := buildHarnessTestScenarioSet(t)

	// Completely empty runs-dir must fail closed instead of returning 0.00 / 0.00.
	emptyRuns := filepath.Join(root, "empty-runs")
	require.NoError(t, fileutil.MkdirAll(emptyRuns, paths.DirPerm755))
	_, err := RunBaselineProbe(context.Background(), "SK-MISS", "skill", set, emptyRuns, nil)
	require.Error(t, err)

	// Parent dir containing only run-2 (missing run-1 and no flat files) must also fail closed.
	partialRuns := filepath.Join(root, "partial-runs")
	for _, arm := range []string{"baseline", "skill_text"} {
		r2 := filepath.Join(partialRuns, "SK-MISS", arm, "SCN-1", "run-2")
		require.NoError(t, fileutil.MkdirAll(r2, paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(filepath.Join(r2, "transcript.md"), []byte("Finding: late\n"), paths.FilePerm644))
	}
	_, err = RunBaselineProbe(context.Background(), "SK-MISS", "skill", set, partialRuns, nil)
	require.Error(t, err)
}

func TestHarnessExecutor_FullSkillDirAndCleanEmptyDirs_GH3785(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "my-skill")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(skillDir, "scripts"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("Use helper.sh\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(skillDir, "scripts", "helper.sh"), []byte("#!/bin/sh\necho helper-ok\n"), 0o755))

	script := writeMockHarnessScript(t, root, "check-dir.sh", `#!/bin/sh
set -eu
sh .agents/skills/SK-DIR/scripts/helper.sh
`)
	exec, err := NewHarnessExecutor(HarnessConfig{
		CommandTemplate: script,
		SkillTargetDir:  ".agents/skills",
		SkillSourceDir:  skillDir,
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)

	workDir := filepath.Join(root, "work")
	res, err := exec.ExecuteArm(context.Background(), ScenarioRunRequest{
		Scenario: EvalScenario{ID: "SCN-1", Task: "Run helper"},
		Arm:      EvalArmSkillText,
		RunDir:   workDir,
		ObjectID: "SK-DIR",
	}, "Use helper.sh\n")
	require.NoError(t, err)
	assert.True(t, res.SkillStaged)

	// Staged skill dir and empty .agents/skills/.agents parent dirs must be cleaned up.
	_, statErr := os.Stat(filepath.Join(workDir, ".agents"))
	assert.True(t, os.IsNotExist(statErr), "expected empty .agents staging parent dir to be removed")
}

func TestValidateScenarioSet_RejectsPartialRunsDir_GH3785(t *testing.T) {
	set, root := buildHarnessTestScenarioSet(t)

	emptyRuns := filepath.Join(root, "empty")
	require.NoError(t, fileutil.MkdirAll(emptyRuns, paths.DirPerm755))
	require.Error(t, ValidateScenarioSet(set, emptyRuns))

	partialRuns := filepath.Join(root, "partial")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(partialRuns, "SK-1", "baseline", "SCN-1", "run-1"), paths.DirPerm755))
	require.Error(t, ValidateScenarioSet(set, partialRuns))

	// Adding skill_text/SCN-1/run-1 completes it.
	require.NoError(t, fileutil.MkdirAll(filepath.Join(partialRuns, "SK-1", "skill_text", "SCN-1", "run-1"), paths.DirPerm755))
	require.NoError(t, ValidateScenarioSet(set, partialRuns))
}

func TestRubric_WildcardExcludesTranscriptMD_GH3785(t *testing.T) {
	root := t.TempDir()
	baseDir := filepath.Join(root, "fixtures")
	runDir := filepath.Join(root, "run")
	require.NoError(t, fileutil.MkdirAll(baseDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(runDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(runDir, "transcript.md"), []byte("lots of words in transcript one two three four five six\n"), paths.FilePerm644))

	hashes, err := ComputeDirectoryHashes(baseDir, nil)
	require.NoError(t, err)

	// Wildcard *.md new_file_matching must NOT false-positive on transcript.md alone.
	rubric := EvalRubric{
		ID: "RUB-TR",
		Items: []RubricItem{
			{ID: "i-wild-new", Critical: true, CheckType: CheckTypeNewFileMatching, Pattern: "*.md"},
			{ID: "i-explicit-tr", Critical: false, CheckType: CheckTypeNewFileMatching, Pattern: "transcript.md"},
		},
	}
	rep, err := GradeRunBlind(BlindGradeRequest{
		RunDir:         runDir,
		BaselineDir:    baseDir,
		BaselineHashes: hashes,
		ScenarioID:     "SCN-1",
		Rubric:         rubric,
	})
	require.NoError(t, err)
	assert.False(t, rep.Items[0].Pass, "wildcard *.md must not match transcript.md")
	assert.True(t, rep.Items[1].Pass, "explicit transcript.md must still match")
}
