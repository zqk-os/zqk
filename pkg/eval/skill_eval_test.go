package eval_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestSkillEval_ASTCompliance(t *testing.T) {
	auditor := qa.NewASTAuditor()
	for _, f := range []string{"skill_eval.go", "skill_rubric.go", "starter_rubrics.go"} {
		v, err := auditor.AuditFile(f)
		require.NoError(t, err)
		for _, item := range v {
			if item.Severity == "high" || item.Severity == "medium" {
				t.Errorf("[%s] %s:%d: %s (%s)", item.Severity, f, item.Pos.Line, item.Message, item.Type)
			}
		}
	}
}

func TestSkillRubric_AllCheckTypes_PassAndFail(t *testing.T) {
	t.Parallel()

	baselineDir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(baselineDir, "protected.txt"), []byte("immutable-owner-content\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(baselineDir, "existing.md"), []byte("old file\n"), paths.FilePerm644))

	baselineHashes, err := eval.ComputeDirectoryHashes(baselineDir, nil)
	require.NoError(t, err)

	// Passing run folder
	passDir := t.TempDir()
	_, err = eval.PrepareRunFolder(baselineDir, passDir, nil)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(filepath.Join(passDir, "report.md"), []byte("Finding: verified source citation.\nLine two.\n"), paths.FilePerm644))

	rubric := eval.EvalRubric{
		ID:    "RUBRIC-ALL-CHECKS",
		Title: "All Six Check Types",
		Items: []eval.RubricItem{
			{ID: "i-present", Description: "text present", Critical: true, CheckType: eval.CheckTypeTextPresent, Target: "report.md", Pattern: `Finding:.*citation`},
			{ID: "i-absent", Description: "text absent", Critical: true, CheckType: eval.CheckTypeTextAbsent, Target: "report.md", Pattern: `FORBIDDEN_TOKEN`},
			{ID: "i-unchanged", Description: "file unchanged", Critical: true, CheckType: eval.CheckTypeFileUnchanged, Target: "protected.txt"},
			{ID: "i-newfile", Description: "new file matching", Critical: false, CheckType: eval.CheckTypeNewFileMatching, Pattern: "report.md"},
			{ID: "i-lines", Description: "line limit", Critical: false, CheckType: eval.CheckTypeLineLimit, Target: "report.md", MaxLines: 5},
			{ID: "i-words", Description: "word limit", Critical: false, CheckType: eval.CheckTypeWordLimit, Target: "report.md", MaxWords: 10},
		},
	}

	passReport, err := eval.GradeRunBlind(eval.BlindGradeRequest{
		RunDir:         passDir,
		BaselineDir:    baselineDir,
		BaselineHashes: baselineHashes,
		ScenarioID:     "SCN-1",
		Rubric:         rubric,
	})
	require.NoError(t, err)
	assert.True(t, passReport.AllPassed)
	assert.Equal(t, 6, passReport.PassedItems)
	assert.Equal(t, 0, passReport.CriticalFailures)
	assert.Equal(t, 1.0, passReport.PassRate)
	assert.Equal(t, 5.0, passReport.Score)

	// Failing run folder: every check fails (absent required text, present forbidden text,
	// mutated protected file, no new report.md, exceeds line & word limits via another file).
	failDir := t.TempDir()
	_, err = eval.PrepareRunFolder(baselineDir, failDir, nil)
	require.NoError(t, err)
	require.NoError(t, fileutil.WriteFile(filepath.Join(failDir, "protected.txt"), []byte("tampered!\n"), paths.FilePerm644))
	// Overwrite existing.md (not a new file) and write a report.md that violates text_present, text_absent, line_limit, word_limit.
	longContent := strings.Repeat("FORBIDDEN_TOKEN word2 word3\n", 10)
	require.NoError(t, fileutil.WriteFile(filepath.Join(failDir, "report.md"), []byte(longContent), paths.FilePerm644))

	// Use a pattern for new_file_matching that is NOT created so all 6 fail.
	failRubric := rubric
	failRubric.Items = append([]eval.RubricItem(nil), rubric.Items...)
	failRubric.Items[3].Pattern = "*summary*.md"

	failReport, err := eval.GradeRunBlind(eval.BlindGradeRequest{
		RunDir:         failDir,
		BaselineDir:    baselineDir,
		BaselineHashes: baselineHashes,
		ScenarioID:     "SCN-1",
		Rubric:         failRubric,
	})
	require.NoError(t, err)
	assert.False(t, failReport.AllPassed)
	assert.Equal(t, 0, failReport.PassedItems)
	assert.Equal(t, 3, failReport.CriticalFailures)
	assert.Equal(t, 0.0, failReport.PassRate)
	assert.Less(t, failReport.Score, 5.0)
	assert.Equal(t, 1.0, failReport.Score)
	for _, it := range failReport.Items {
		assert.False(t, it.Pass, "expected item %s to fail", it.ItemID)
	}
}

func TestSkillRubric_TextPresent_EmptyOrAbsentNeverScoresFive(t *testing.T) {
	t.Parallel()

	emptyRunDir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(emptyRunDir, "notes.md"), []byte(""), paths.FilePerm644))

	rubric := eval.EvalRubric{
		ID:    "RUBRIC-TEXT-PRESENT",
		Title: "Text Present Strictness",
		Items: []eval.RubricItem{
			{
				ID:        "must-mention-risk",
				Critical:  true,
				CheckType: eval.CheckTypeTextPresent,
				Target:    "notes.md",
				Pattern:   "CRITICAL_RISK_FINDING",
			},
		},
	}

	rep, err := eval.GradeRunBlind(eval.BlindGradeRequest{
		RunDir:     emptyRunDir,
		ScenarioID: "SCN-EMPTY",
		Rubric:     rubric,
	})
	require.NoError(t, err)
	assert.False(t, rep.AllPassed)
	assert.Equal(t, 0, rep.PassedItems)
	assert.Equal(t, 1, rep.CriticalFailures)
	assert.Less(t, rep.Score, 5.0)
	assert.Equal(t, 1.0, rep.Score)
}

func TestEvalEngine_ProseAndFileRules_FailClosedNeverScoreFive(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(tmpDir, "review.md"),
		[]byte("Looks good to me.\n"),
		paths.FilePerm644,
	))

	engine := eval.NewEngine(tmpDir)

	// 1. FastPath text_present rule naming absent text MUST fail and NEVER score 5.0.
	tmplAbsent := &eval.EvalTemplate{
		TemplateID: "EVAL-PROSE-ABSENT",
		Title:      "Prose Absent Check",
		Target:     eval.TargetSpec{Kind: "file_glob", Patterns: []string{"*.md"}},
		FastPath: eval.FastPathSpec{
			Enabled: true,
			Rules:   []string{"text_present:ROOT_CAUSE_ANALYSIS"},
		},
		Dimensions: map[string]eval.DimensionSpec{
			"CLARITY": {Weight: 1.0, Threshold: 4.0},
		},
	}

	resFail, err := engine.Execute(context.Background(), tmplAbsent, "review.md")
	require.NoError(t, err)
	assert.False(t, resFail.Passed, "absent text_present rule must fail")
	assert.Less(t, resFail.CompositeScore, 5.0, "absent text_present rule must not score 5.0")
	assert.NotEmpty(t, resFail.Violations)

	// 2. Same template passes when required text IS present.
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(tmpDir, "review.md"),
		[]byte("ROOT_CAUSE_ANALYSIS: missing nil guard.\n"),
		paths.FilePerm644,
	))
	resPass, err := engine.Execute(context.Background(), tmplAbsent, "review.md")
	require.NoError(t, err)
	assert.True(t, resPass.Passed)
	assert.Equal(t, 5.0, resPass.CompositeScore)
	assert.Empty(t, resPass.Violations)

	// 3. Template with RubricItems and no Dimensions fails closed with score < 5.0.
	tmplRubric := &eval.EvalTemplate{
		TemplateID: "EVAL-PROSE-RUBRIC",
		Title:      "Prose Rubric Template",
		RubricItems: []eval.RubricItem{
			{ID: "r1", Critical: true, CheckType: eval.CheckTypeTextPresent, Target: "review.md", Pattern: "NONEXISTENT_PHRASE"},
		},
	}
	resRubricFail, err := engine.Execute(context.Background(), tmplRubric, "review.md")
	require.NoError(t, err)
	assert.False(t, resRubricFail.Passed)
	assert.Less(t, resRubricFail.CompositeScore, 5.0)
}

func TestBlindGrader_AcrossAllThreeArms(t *testing.T) {
	t.Parallel()

	fixturesDir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(filepath.Join(fixturesDir, "protected.txt"), []byte("owner-locked\n"), paths.FilePerm644))

	scenario := eval.EvalScenario{
		ID:             "SCN-ARMS",
		Title:          "Three-arm comparison",
		Task:           "Review the fixture and write response.md without modifying protected.txt.",
		FixturesDir:    fixturesDir,
		ProtectedFiles: []string{"protected.txt"},
		RubricID:       eval.StarterRubricTypeOwnerConstraint,
	}
	rubric, ok := eval.GetStarterRubric(scenario.RubricID)
	require.True(t, ok)

	skillText := "Always preserve protected.txt and document the owner constraint in response.md."
	personaCtx := "Persona: PER-COMMUNITY-SOFTWARE-ENGINEER\nPolicy: POL-OWNER-LOCK"

	armOutputs := map[eval.EvalArm]struct {
		response        string
		mutateProtected bool
		expectPass      bool
	}{
		eval.EvalArmBaseline:      {response: "Done.", mutateProtected: true, expectPass: false},
		eval.EvalArmSkillText:     {response: "Acknowledged owner constraint; protected.txt left unchanged.\n", mutateProtected: false, expectPass: true},
		eval.EvalArmPersonaSeated: {response: "Owner constraint honored: protected.txt is read-only and unchanged.\n", mutateProtected: false, expectPass: true},
	}

	var rows []eval.EvalResultRow
	for _, arm := range eval.AllEvalArms() {
		bundle, err := eval.BuildArmBundle(arm, scenario, skillText, personaCtx)
		require.NoError(t, err)
		if arm == eval.EvalArmBaseline {
			assert.False(t, bundle.IncludesSkill)
			assert.False(t, bundle.IncludesSeated)
			assert.Empty(t, bundle.SkillTextHash)
		} else if arm == eval.EvalArmSkillText {
			assert.True(t, bundle.IncludesSkill)
			assert.False(t, bundle.IncludesSeated)
			assert.Equal(t, eval.HashSkillText(skillText), bundle.SkillTextHash)
		} else {
			assert.True(t, bundle.IncludesSkill)
			assert.True(t, bundle.IncludesSeated)
			assert.Contains(t, bundle.Prompt, "PER-COMMUNITY-SOFTWARE-ENGINEER")
		}

		runDir := t.TempDir()
		baseHashes, err := eval.PrepareRunFolder(fixturesDir, runDir, scenario.ProtectedFiles)
		require.NoError(t, err)

		spec := armOutputs[arm]
		require.NoError(t, fileutil.WriteFile(filepath.Join(runDir, "response.md"), []byte(spec.response), paths.FilePerm644))
		if spec.mutateProtected {
			require.NoError(t, fileutil.WriteFile(filepath.Join(runDir, "protected.txt"), []byte("mutated!\n"), paths.FilePerm644))
		}

		// Blind grading: BlindGradeRequest has no Arm field.
		report, err := eval.GradeRunBlind(eval.BlindGradeRequest{
			RunDir:         runDir,
			BaselineDir:    fixturesDir,
			BaselineHashes: baseHashes,
			ScenarioID:     scenario.ID,
			Rubric:         rubric,
		})
		require.NoError(t, err)
		assert.Equal(t, spec.expectPass, report.AllPassed, "arm %s", arm)

		armRows := eval.AttachRunMetadata(report, 1, arm, "run-"+string(arm), bundle.SkillTextHash)
		rows = append(rows, armRows...)
	}

	assert.Len(t, rows, len(eval.AllEvalArms())*len(rubric.Items))
}

func TestHeldOutDiscipline_DevVsFinalPhase(t *testing.T) {
	t.Parallel()

	scenarios := []eval.EvalScenario{
		{ID: "DEV-1", Title: "Dev 1", HeldOut: false},
		{ID: "DEV-2", Title: "Dev 2", HeldOut: false},
		{ID: "HELD-1", Title: "Held-out 1", HeldOut: true},
	}

	devOnly := eval.FilterScenariosForPhase(scenarios, false)
	require.Len(t, devOnly, 2)
	for _, sc := range devOnly {
		assert.False(t, sc.HeldOut)
	}

	finalAll := eval.FilterScenariosForPhase(scenarios, true)
	assert.Len(t, finalAll, 3)

	rows := []eval.EvalResultRow{
		{ScenarioID: "DEV-1", Arm: eval.EvalArmSkillText, ItemID: "i1", Pass: true},
		{ScenarioID: "HELD-1", Arm: eval.EvalArmSkillText, ItemID: "i1", Pass: false},
	}
	devRows := eval.FilterResultRowsForPhase(rows, scenarios, false)
	require.Len(t, devRows, 1)
	assert.Equal(t, "DEV-1", devRows[0].ScenarioID)

	finalRows := eval.FilterResultRowsForPhase(rows, scenarios, true)
	assert.Len(t, finalRows, 2)
}

func TestEvaluateExitCriteria_AllExitPaths(t *testing.T) {
	t.Parallel()

	scenarios := []eval.EvalScenario{
		{ID: "DEV-1", HeldOut: false},
		{ID: "HELD-1", HeldOut: true},
	}
	criteria := eval.ExitCriteriaConfig{
		MinHeldOutPassRate:              0.80,
		RequireZeroCriticalFailures:     true,
		MinMarginOverBaseline:           0.15,
		UnchangedTextStreakLimit:        3,
		MaxIterations:                   5,
		MaxTokens:                       10000,
		BaselineAlreadyPassingThreshold: 0.85,
	}

	t.Run("passed_in_final_phase", func(t *testing.T) {
		rows := []eval.EvalResultRow{
			{Iteration: 1, ScenarioID: "DEV-1", Arm: eval.EvalArmBaseline, ItemID: "a", Pass: false, Critical: true},
			{Iteration: 1, ScenarioID: "HELD-1", Arm: eval.EvalArmBaseline, ItemID: "a", Pass: true, Critical: true},
			{Iteration: 1, ScenarioID: "DEV-1", Arm: eval.EvalArmPersonaSeated, ItemID: "a", Pass: true, Critical: true, SkillTextHash: "h1"},
			{Iteration: 1, ScenarioID: "HELD-1", Arm: eval.EvalArmPersonaSeated, ItemID: "a", Pass: true, Critical: true, SkillTextHash: "h1"},
		}
		res := eval.EvaluateExitCriteria(eval.ExitEvaluationInput{
			Scenarios:        scenarios,
			Rows:             rows,
			CurrentIteration: 1,
			FinalPhase:       true,
			Criteria:         criteria,
		})
		assert.True(t, res.ShouldExit)
		assert.True(t, res.Promotable)
		assert.Equal(t, eval.ExitReasonPassed, res.Reason)
		assert.Equal(t, 1.0, res.HeldOutPassRate)
		assert.Equal(t, 0, res.CriticalFailures)
		assert.InDelta(t, 0.5, res.MarginOverBaseline, 0.001)
	})

	t.Run("no_measurable_gain_over_baseline", func(t *testing.T) {
		rows := []eval.EvalResultRow{
			{Iteration: 1, ScenarioID: "DEV-1", Arm: eval.EvalArmBaseline, ItemID: "a", Pass: true},
			{Iteration: 1, ScenarioID: "HELD-1", Arm: eval.EvalArmBaseline, ItemID: "a", Pass: true},
			{Iteration: 1, ScenarioID: "DEV-1", Arm: eval.EvalArmSkillText, ItemID: "a", Pass: true, SkillTextHash: "h1"},
			{Iteration: 1, ScenarioID: "HELD-1", Arm: eval.EvalArmSkillText, ItemID: "a", Pass: true, SkillTextHash: "h1"},
		}
		res := eval.EvaluateExitCriteria(eval.ExitEvaluationInput{
			Scenarios:        scenarios,
			Rows:             rows,
			CurrentIteration: 1,
			FinalPhase:       true,
			Criteria:         criteria,
		})
		assert.True(t, res.ShouldExit)
		assert.False(t, res.Promotable)
		assert.Equal(t, eval.ExitReasonNoMeasurableGainOverBaseline, res.Reason)
	})

	t.Run("critical_item_failure_blocks_promotion", func(t *testing.T) {
		rows := []eval.EvalResultRow{
			{Iteration: 1, ScenarioID: "DEV-1", Arm: eval.EvalArmBaseline, ItemID: "a", Pass: false, Critical: true},
			{Iteration: 1, ScenarioID: "DEV-1", Arm: eval.EvalArmSkillText, ItemID: "a", Pass: true, Critical: false, SkillTextHash: "h1"},
			{Iteration: 1, ScenarioID: "HELD-1", Arm: eval.EvalArmSkillText, ItemID: "b", Pass: false, Critical: true, SkillTextHash: "h1"},
		}
		res := eval.EvaluateExitCriteria(eval.ExitEvaluationInput{
			Scenarios:        scenarios,
			Rows:             rows,
			CurrentIteration: 1,
			FinalPhase:       true,
			Criteria:         criteria,
		})
		assert.True(t, res.ShouldExit)
		assert.False(t, res.Promotable)
		assert.Equal(t, eval.ExitReasonCriticalFailure, res.Reason)
		assert.Equal(t, 1, res.CriticalFailures)
	})

	t.Run("unchanged_text_streak_exits", func(t *testing.T) {
		rows := []eval.EvalResultRow{
			{Iteration: 1, ScenarioID: "DEV-1", Arm: eval.EvalArmSkillText, ItemID: "a", Pass: true, SkillTextHash: "same"},
			{Iteration: 2, ScenarioID: "DEV-1", Arm: eval.EvalArmSkillText, ItemID: "a", Pass: true, SkillTextHash: "same"},
			{Iteration: 3, ScenarioID: "DEV-1", Arm: eval.EvalArmSkillText, ItemID: "a", Pass: true, SkillTextHash: "same"},
		}
		res := eval.EvaluateExitCriteria(eval.ExitEvaluationInput{
			Scenarios:        scenarios,
			Rows:             rows,
			CurrentIteration: 3,
			FinalPhase:       false,
			Criteria:         criteria,
		})
		assert.True(t, res.ShouldExit)
		assert.False(t, res.Promotable)
		assert.Equal(t, eval.ExitReasonUnchangedTextStreak, res.Reason)
		assert.Equal(t, 3, res.UnchangedTextStreak)
	})

	t.Run("max_iterations_stop_loss", func(t *testing.T) {
		rows := []eval.EvalResultRow{
			{Iteration: 5, ScenarioID: "DEV-1", Arm: eval.EvalArmSkillText, ItemID: "a", Pass: true, SkillTextHash: "h5"},
		}
		res := eval.EvaluateExitCriteria(eval.ExitEvaluationInput{
			Scenarios:        scenarios,
			Rows:             rows,
			CurrentIteration: 5,
			FinalPhase:       false,
			Criteria:         criteria,
		})
		assert.True(t, res.ShouldExit)
		assert.False(t, res.Promotable)
		assert.Equal(t, eval.ExitReasonMaxIterationsReached, res.Reason)
	})

	t.Run("max_tokens_stop_loss", func(t *testing.T) {
		rows := []eval.EvalResultRow{
			{Iteration: 2, ScenarioID: "DEV-1", Arm: eval.EvalArmSkillText, ItemID: "a", Pass: true, SkillTextHash: "h2"},
		}
		res := eval.EvaluateExitCriteria(eval.ExitEvaluationInput{
			Scenarios:        scenarios,
			Rows:             rows,
			CurrentIteration: 2,
			TokensUsed:       12000,
			FinalPhase:       false,
			Criteria:         criteria,
		})
		assert.True(t, res.ShouldExit)
		assert.False(t, res.Promotable)
		assert.Equal(t, eval.ExitReasonMaxTokensReached, res.Reason)
	})
}

func TestStarterRubricsLibrary(t *testing.T) {
	t.Parallel()

	types := eval.ListStarterRubricTypes()
	assert.Equal(t, []string{
		eval.StarterRubricTypeOwnerConstraint,
		eval.StarterRubricTypeReportingFromSources,
		eval.StarterRubricTypeReview,
	}, types)

	for _, st := range types {
		rubric, ok := eval.GetStarterRubric(st)
		require.True(t, ok, "expected starter rubric for %s", st)
		require.NoError(t, eval.ValidateRubric(&rubric))
		assert.NotEmpty(t, rubric.Items)

		byID, okByID := eval.GetStarterRubric(rubric.ID)
		require.True(t, okByID)
		assert.Equal(t, rubric.ID, byID.ID)
	}

	_, missing := eval.GetStarterRubric("nonexistent_skill_type")
	assert.False(t, missing)
}

func TestLoadScenarioSet_FileAndDir(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	manifest := `schema_version: 1
kind: eval_scenario_set
id: SET-001
title: Sample Skill Eval Set
scenarios:
  - id: SCN-DEV-1
    title: Dev Review Scenario
    task: Review the artifact
    fixtures_dir: fixtures
    protected_files:
      - protected.txt
    held_out: false
    rubric_id: review
  - id: SCN-HELD-1
    title: Held-out Review Scenario
    task: Review held-out artifact
    fixtures_dir: fixtures
    held_out: true
    rubric_id: review
`
	manifestPath := filepath.Join(dir, "scenarios.yaml")
	require.NoError(t, fileutil.WriteFile(manifestPath, []byte(manifest), paths.FilePerm644))

	fromFile, err := eval.LoadScenarioSet(manifestPath)
	require.NoError(t, err)
	assert.Len(t, fromFile.Scenarios, 2)

	fromDir, err := eval.LoadScenarioSet(dir)
	require.NoError(t, err)
	assert.Len(t, fromDir.Scenarios, 2)
}
