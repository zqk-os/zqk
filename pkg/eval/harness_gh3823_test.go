package eval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestHashSkillText_MatchesRawSHA256(t *testing.T) {
	raw := "Line one\nLine two\n"
	sum := sha256.Sum256([]byte(raw))
	assert.Equal(t, hex.EncodeToString(sum[:]), HashSkillText(raw))

	// Trailing newline, trailing space, and CRLF must produce distinct hashes.
	assert.NotEqual(t, HashSkillText("Line one\n"), HashSkillText("Line one"))
	assert.NotEqual(t, HashSkillText("Line one "), HashSkillText("Line one"))
	assert.NotEqual(t, HashSkillText("Line one\r\n"), HashSkillText("Line one\n"))
}

func setupGH3823Runs(t *testing.T, origText, candText string, repeats int) (string, *EvalScenarioSet) {
	t.Helper()
	tmp := t.TempDir()
	runsDir := filepath.Join(tmp, "runs")
	skillID := "SK-3823"

	set := &EvalScenarioSet{
		ID: "SET-3823",
		Scenarios: []EvalScenario{
			{ID: "SCN-TRAIN", Task: "Write train.md", HeldOut: false, RubricID: "RUB-1"},
			{ID: "SCN-HELD", Task: "Write held.md", HeldOut: true, RubricID: "RUB-1"},
		},
		Rubrics: []EvalRubric{
			{
				ID: "RUB-1",
				Items: []RubricItem{
					{ID: "i-1", Critical: true, CheckType: CheckTypeTextPresent, Target: "out.md", Pattern: "OK"},
				},
			},
		},
	}

	writeRun := func(arm EvalArm, scID string, rep int, hash string) {
		dir := filepath.Join(runsDir, skillID, string(arm), scID, "run-"+string(rune('0'+rep)))
		require.NoError(t, fileutil.MkdirAll(dir, 0o755))
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, "out.md"), []byte("OK\n"), 0o644))
		if arm == EvalArmBaseline {
			return
		}
		meta := `{"schema_version":1,"scenario_id":"` + scID + `","arm":"` + string(arm) + `","repeat":1,"skill_id":"` + skillID + `","skill_staged":true,"skill_text_hash":"` + hash + `"}`
		require.NoError(t, fileutil.WriteFile(filepath.Join(dir, DefaultHarnessMetaFile), []byte(meta), 0o644))
	}

	origHash := HashSkillText(origText)
	candHash := HashSkillText(candText)
	for _, sc := range set.Scenarios {
		for rep := 1; rep <= repeats; rep++ {
			writeRun(EvalArmBaseline, sc.ID, rep, "")
			writeRun(EvalArmSkillText, sc.ID, rep, origHash)
			writeRun(EvalArmCandidateReduced, sc.ID, rep, candHash)
		}
	}
	return runsDir, set
}

func TestEvaluateSkillReduction_MissingRunRecordWarnsAndRequireRunRecordFails(t *testing.T) {
	origText := "Original skill instructions with plenty of words here.\n"
	candText := "Short skill.\n"
	runsDir, set := setupGH3823Runs(t, origText, candText, 1)

	// Remove .zqk-harness-meta.json from candidate_reduced held-out run.
	metaPath := filepath.Join(runsDir, "SK-3823", "candidate_reduced", "SCN-HELD", "run-1", DefaultHarnessMetaFile)
	require.NoError(t, fileutil.Remove(metaPath))

	res, err := EvaluateSkillReduction(context.Background(), SkillReductionInput{
		SkillID:       "SK-3823",
		OriginalText:  origText,
		CandidateText: candText,
		ScenarioSet:   set,
		RunsDir:       runsDir,
		Repeats:       1,
	})
	require.NoError(t, err)
	require.NotEmpty(t, res.Warnings)
	assert.Contains(t, res.Warnings[0], "candidate not verified against what was executed")

	_, err = EvaluateSkillReduction(context.Background(), SkillReductionInput{
		SkillID:          "SK-3823",
		OriginalText:     origText,
		CandidateText:    candText,
		RequireRunRecord: true,
		ScenarioSet:      set,
		RunsDir:          runsDir,
		Repeats:          1,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "candidate not verified against what was executed")
}

func TestEvaluateSkillReduction_SkillTextEditedFailsHashCheck(t *testing.T) {
	origText := "Original skill instructions with plenty of words here.\n"
	candText := "Short skill.\n"
	runsDir, set := setupGH3823Runs(t, origText, candText, 1)

	_, err := EvaluateSkillReduction(context.Background(), SkillReductionInput{
		SkillID:       "SK-3823",
		OriginalText:  origText + "Edited after run.\n",
		CandidateText: candText,
		ScenarioSet:   set,
		RunsDir:       runsDir,
		Repeats:       1,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "skill hash mismatch")
}

func TestEvaluateSkillReduction_NonHeldOutAndExtraRepeatChecked(t *testing.T) {
	origText := "Original skill instructions with plenty of words here.\n"
	candText := "Short skill.\n"

	t.Run("non_held_out_mismatch", func(t *testing.T) {
		runsDir, set := setupGH3823Runs(t, origText, candText, 1)
		badMeta := `{"schema_version":1,"scenario_id":"SCN-TRAIN","arm":"candidate_reduced","repeat":1,"skill_id":"SK-3823","skill_staged":true,"skill_text_hash":"deadbeef"}`
		require.NoError(t, fileutil.WriteFile(filepath.Join(runsDir, "SK-3823", "candidate_reduced", "SCN-TRAIN", "run-1", DefaultHarnessMetaFile), []byte(badMeta), 0o644))

		_, err := EvaluateSkillReduction(context.Background(), SkillReductionInput{
			SkillID:       "SK-3823",
			OriginalText:  origText,
			CandidateText: candText,
			ScenarioSet:   set,
			RunsDir:       runsDir,
			Repeats:       1,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "candidate skill hash mismatch")
		assert.Contains(t, err.Error(), "SCN-TRAIN")
	})

	t.Run("extra_repeat_run2_mismatch", func(t *testing.T) {
		runsDir, set := setupGH3823Runs(t, origText, candText, 2)
		badMeta := `{"schema_version":1,"scenario_id":"SCN-HELD","arm":"candidate_reduced","repeat":2,"skill_id":"SK-3823","skill_staged":true,"skill_text_hash":"deadbeef"}`
		require.NoError(t, fileutil.WriteFile(filepath.Join(runsDir, "SK-3823", "candidate_reduced", "SCN-HELD", "run-2", DefaultHarnessMetaFile), []byte(badMeta), 0o644))

		_, err := EvaluateSkillReduction(context.Background(), SkillReductionInput{
			SkillID:       "SK-3823",
			OriginalText:  origText,
			CandidateText: candText,
			ScenarioSet:   set,
			RunsDir:       runsDir,
			Repeats:       1,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "candidate skill hash mismatch")
		assert.Contains(t, err.Error(), "run 2")
	})
}

func TestEvaluateSkillReduction_MismatchReportedBeforeNotShorter(t *testing.T) {
	origText := "Short original.\n"
	candExecuted := "Shorter.\n"
	candNotShorter := "Candidate text that is both different and much longer than original.\n"
	runsDir, set := setupGH3823Runs(t, origText, candExecuted, 1)

	_, err := EvaluateSkillReduction(context.Background(), SkillReductionInput{
		SkillID:       "SK-3823",
		OriginalText:  origText,
		CandidateText: candNotShorter,
		ScenarioSet:   set,
		RunsDir:       runsDir,
		Repeats:       1,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "candidate skill hash mismatch")
}
