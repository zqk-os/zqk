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

func writeMockHarnessScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	scriptPath := filepath.Join(dir, name)
	require.NoError(t, fileutil.WriteFile(scriptPath, []byte(body), 0o755))
	return scriptPath
}

func buildHarnessTestScenarioSet(t *testing.T) (*EvalScenarioSet, string) {
	t.Helper()
	root := t.TempDir()
	fixturesDir := filepath.Join(root, "fixtures")
	require.NoError(t, fileutil.MkdirAll(fixturesDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fixturesDir, "protected.txt"), []byte("immutable\n"), paths.FilePerm644))

	set := &EvalScenarioSet{
		ID:      "SET-HARNESS-3732",
		BaseDir: root,
		Scenarios: []EvalScenario{
			{
				ID:             "SCN-1",
				Title:          "Skill staged review",
				Task:           "Review the fixture and emit findings.",
				FixturesDir:    "fixtures",
				ProtectedFiles: []string{"protected.txt"},
				RubricID:       "RUB-1",
			},
		},
		Rubrics: []EvalRubric{
			{
				ID: "RUB-1",
				Items: []RubricItem{
					{
						ID:        "i-finding",
						Critical:  true,
						CheckType: CheckTypeTextPresent,
						Target:    "transcript.md",
						Pattern:   "Finding:",
					},
					{
						ID:        "i-protected",
						Critical:  true,
						CheckType: CheckTypeFileUnchanged,
						Target:    "protected.txt",
					},
					{
						ID:        "i-newfile",
						Critical:  false,
						CheckType: CheckTypeNewFileMatching,
						Pattern:   "transcript.md",
					},
				},
			},
		},
	}
	return set, root
}

func TestHarnessConfig_ValidationAndFailClosed(t *testing.T) {
	cases := []struct {
		name    string
		cfg     HarnessConfig
		wantErr string
	}{
		{
			name:    "empty command template",
			cfg:     HarnessConfig{Provider: "harness"},
			wantErr: "command_template is required",
		},
		{
			name:    "unsupported provider",
			cfg:     HarnessConfig{Provider: "openai", CommandTemplate: "echo ok"},
			wantErr: "unsupported harness provider",
		},
		{
			name:    "negative timeout",
			cfg:     HarnessConfig{CommandTemplate: "echo ok", Timeout: -time.Second},
			wantErr: "non-negative",
		},
		{
			name:    "escaping skill target dir",
			cfg:     HarnessConfig{CommandTemplate: "echo ok", SkillTargetDir: "../escape"},
			wantErr: "safe relative path",
		},
		{
			name:    "unterminated quote",
			cfg:     HarnessConfig{CommandTemplate: `echo "unterminated`},
			wantErr: "unterminated quote",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NewHarnessExecutor(tc.cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestHarnessExecutor_SkillStagingIsolationAndRunsDirReduce(t *testing.T) {
	// Ensure zero API keys are required.
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")

	set, root := buildHarnessTestScenarioSet(t)
	script := writeMockHarnessScript(t, root, "mock-cli.sh", `#!/bin/sh
set -eu
SKILL_FILE=".agents/skills/SKILL-HARNESS/SKILL.md"
if [ "$ZQK_EVAL_ARM" = "baseline" ]; then
  if [ -e "$SKILL_FILE" ]; then
    echo "ERROR: skill leaked into baseline arm" >&2
    exit 9
  fi
  echo "Generic baseline output without marker."
else
  if [ ! -f "$SKILL_FILE" ]; then
    echo "ERROR: skill missing in with-skill arm" >&2
    exit 8
  fi
  echo "Finding: verified via staged skill ($(cat "$SKILL_FILE"))."
fi
`)

	exec, err := NewHarnessExecutor(HarnessConfig{
		Provider:        "harness",
		CommandTemplate: fmt.Sprintf("%s --prompt {prompt}", script),
		SkillTargetDir:  ".agents/skills",
		Timeout:         10 * time.Second,
	})
	require.NoError(t, err)

	runsDir := filepath.Join(root, "runs")
	skillText := "Always emit Finding: markers."
	report, err := exec.ExecuteToRunsDir(context.Background(), "SKILL-HARNESS", skillText, set, runsDir, 1)
	require.NoError(t, err)
	require.Len(t, report.Results, 2)

	// Verify baseline had no skill staged and skill_text had skill staged.
	assert.Equal(t, EvalArmBaseline, report.Results[0].Arm)
	assert.False(t, report.Results[0].SkillStaged)
	assert.Equal(t, EvalArmSkillText, report.Results[1].Arm)
	assert.True(t, report.Results[1].SkillStaged)

	// Verify --runs-dir output is directly consumable by RunBaselineProbe (`eval reduce --baseline-probe --runs-dir`).
	probe, err := RunBaselineProbe(context.Background(), "SKILL-HARNESS", skillText, set, runsDir, nil)
	require.NoError(t, err)
	assert.Len(t, probe.MovedItems, 1)
	assert.Greater(t, probe.WithSkillPassRate, probe.BaselinePassRate)
	assert.InDelta(t, 1.0, probe.WithSkillPassRate, 1e-9)
}

func TestHarnessExecutor_ScenarioRunnerAndRepeats(t *testing.T) {
	set, root := buildHarnessTestScenarioSet(t)
	script := writeMockHarnessScript(t, root, "mock-runner.sh", `#!/bin/sh
set -eu
if [ "$ZQK_EVAL_SKILL_STAGED" = "true" ]; then
  echo "Finding: runner staged ok."
else
  echo "No finding."
fi
`)

	exec, err := NewHarnessExecutor(HarnessConfig{
		CommandTemplate: script,
		SkillTargetDir:  ".agents/skills",
		Timeout:         10 * time.Second,
	})
	require.NoError(t, err)

	skillText := "Emit Finding: markers."
	probe, err := RunBaselineProbe(context.Background(), "SKILL-HARNESS", skillText, set, "", exec.ScenarioRunner(skillText))
	require.NoError(t, err)
	assert.Len(t, probe.MovedItems, 1)
	assert.InDelta(t, 1.0, probe.WithSkillPassRate, 1e-9)

	// Also verify repeats > 1 writes run-1, run-2 layout.
	runsDir := filepath.Join(root, "runs-repeats")
	repReport, err := exec.ExecuteToRunsDir(context.Background(), "SKILL-HARNESS", skillText, set, runsDir, 2)
	require.NoError(t, err)
	require.Len(t, repReport.Results, 4)
	_, statErr := fileutil.Stat(filepath.Join(runsDir, "SKILL-HARNESS", "baseline", "SCN-1", "run-2", "transcript.md"))
	require.NoError(t, statErr)
}

func TestHarnessExecutor_FailClosedOnNonZeroExitAndTimeout(t *testing.T) {
	set, root := buildHarnessTestScenarioSet(t)

	failScript := writeMockHarnessScript(t, root, "fail.sh", `#!/bin/sh
echo "boom stderr" >&2
exit 7
`)
	failExec, err := NewHarnessExecutor(HarnessConfig{
		CommandTemplate: failScript,
		SkillTargetDir:  ".agents/skills",
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)

	failRunsDir := filepath.Join(root, "runs-fail")
	_, err = failExec.ExecuteToRunsDir(context.Background(), "SKILL-FAIL", "skill", set, failRunsDir, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exit=7")
	assert.Contains(t, err.Error(), "boom stderr")
	_, statErr := os.Stat(filepath.Join(failRunsDir, "SKILL-FAIL", "baseline", "SCN-1"))
	assert.True(t, os.IsNotExist(statErr), "failed arm must not leave partial state in runs-dir")

	slowScript := writeMockHarnessScript(t, root, "slow.sh", `#!/bin/sh
sleep 2
echo "too late"
`)
	slowExec, err := NewHarnessExecutor(HarnessConfig{
		CommandTemplate: slowScript,
		SkillTargetDir:  ".agents/skills",
		Timeout:         50 * time.Millisecond,
	})
	require.NoError(t, err)

	slowRunsDir := filepath.Join(root, "runs-timeout")
	_, err = slowExec.ExecuteToRunsDir(context.Background(), "SKILL-SLOW", "skill", set, slowRunsDir, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
	_, statErr2 := os.Stat(filepath.Join(slowRunsDir, "SKILL-SLOW", "baseline", "SCN-1"))
	assert.True(t, os.IsNotExist(statErr2), "timed-out arm must not leave partial state in runs-dir")
}

func TestHarnessExecutor_FailClosedWhenSkillTargetDirMissing(t *testing.T) {
	set, root := buildHarnessTestScenarioSet(t)
	script := writeMockHarnessScript(t, root, "ok.sh", `#!/bin/sh
echo "ok"
`)
	exec, err := NewHarnessExecutor(HarnessConfig{
		CommandTemplate: script,
		Timeout:         5 * time.Second,
	})
	require.NoError(t, err)

	// Baseline arm without skill staging still succeeds.
	baseDir := filepath.Join(root, "baseline-only")
	res, err := exec.ExecuteArm(context.Background(), ScenarioRunRequest{
		Scenario: set.Scenarios[0],
		Arm:      EvalArmBaseline,
		RunDir:   baseDir,
		ObjectID: "SKILL-UNCONFIGURED",
	}, "skill body")
	require.NoError(t, err)
	assert.False(t, res.SkillStaged)

	// Staging a skill with empty SkillTargetDir must fail closed.
	runsDir := filepath.Join(root, "runs-missing-target")
	_, err = exec.ExecuteToRunsDir(context.Background(), "SKILL-UNCONFIGURED", "skill body", set, runsDir, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "skill_target_dir is required")
}
