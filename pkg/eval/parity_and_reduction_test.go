package eval_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/eval"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation/qa"
)

func TestParityAndReduction_ASTCompliance(t *testing.T) {
	auditor := qa.NewASTAuditor()
	for _, f := range []string{"parity_eval.go", "skill_reduction.go"} {
		v, err := auditor.AuditFile(f)
		require.NoError(t, err)
		for _, item := range v {
			if item.Severity == "high" || item.Severity == "medium" {
				t.Errorf("[%s] %s:%d: %s (%s)", item.Severity, f, item.Pos.Line, item.Message, item.Type)
			}
		}
	}
}

func TestLoadOriginalMarkdownPrompt_FollowsLinkedSkillsWithoutCycles(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(dir, "persona.md"),
		[]byte("# Reviewer Persona\nAlways follow [citation-rules](citation-rules.md) and [[concise-style]].\n"),
		paths.FilePerm644,
	))
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(dir, "citation-rules.md"),
		[]byte("# Citation Rules\nCite every claim with a primary source line number.\nSee also [persona](persona.md).\n"),
		paths.FilePerm644,
	))
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(dir, "concise-style.md"),
		[]byte("# Concise Style\nKeep reports under 300 words with no filler prose.\n"),
		paths.FilePerm644,
	))

	bundle, err := eval.LoadOriginalMarkdownPrompt(filepath.Join(dir, "persona.md"), []string{dir})
	require.NoError(t, err)
	assert.Len(t, bundle.IncludedFiles, 3)
	assert.ElementsMatch(t, []string{"citation-rules", "concise-style"}, bundle.LinkedSkills)
	assert.Contains(t, bundle.FullText, "Cite every claim with a primary source line number.")
	assert.Contains(t, bundle.FullText, "Keep reports under 300 words with no filler prose.")
	assert.Greater(t, bundle.WordCount, 15)
	assert.Greater(t, bundle.EstimatedToks, 15)
}

func TestComputeDeliveryDiff_FlagsOmittedLinkedSkillsAndInjectedCodeSteps(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(dir, "analyst.md"),
		[]byte("# Policy Analyst\nReview policy documents carefully.\nlinked_skills: evidence-check\n"),
		paths.FilePerm644,
	))
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(dir, "evidence-check.md"),
		[]byte("# Evidence Check\nEvery finding must quote the exact source paragraph verbatim.\nNever speculate beyond the supplied record.\n"),
		paths.FilePerm644,
	))

	orig, err := eval.LoadOriginalMarkdownPrompt(filepath.Join(dir, "analyst.md"), []string{dir})
	require.NoError(t, err)

	// Kernel prepared context omits the linked skill body (only mentions summary) and injects generic code steps + unrelated skill.
	kernelDelivered := strings.Join([]string{
		"# Policy Analyst",
		"Review policy documents carefully.",
		"- evidence-check (summary only)",
		"## Skill: golang-refactoring",
		"Follow TDD and run go test before git commit using write_code.",
	}, "\n")

	diff := eval.ComputeDeliveryDiff(orig, kernelDelivered)
	assert.True(t, diff.HasDeliveryDifferences)
	assert.NotEmpty(t, diff.DroppedSegments)
	assert.NotEmpty(t, diff.AddedSegments)

	hasLinkedDrop := false
	for _, seg := range diff.DroppedSegments {
		if seg.Reason == eval.DiffReasonLinkedSkillSummarized || seg.Reason == eval.DiffReasonLinkedSkillOmitted {
			hasLinkedDrop = true
		}
	}
	assert.True(t, hasLinkedDrop, "expected linked skill omission/summarization to be flagged")

	hasCodeStep := false
	hasUnrelatedSkill := false
	for _, seg := range diff.AddedSegments {
		if seg.Reason == eval.DiffReasonGenericCodeStepsAdded {
			hasCodeStep = true
		}
		if seg.Reason == eval.DiffReasonUnrelatedSkillInjected && seg.Source == "golang-refactoring" {
			hasUnrelatedSkill = true
		}
	}
	assert.True(t, hasCodeStep, "expected generic code steps injected into non-code task to be flagged")
	assert.True(t, hasUnrelatedSkill, "expected unrelated skill injection to be flagged")
}

func TestComputeParityVerdict_AllThreeVerdicts(t *testing.T) {
	t.Parallel()

	cfg := eval.ParityEvalConfig{MinSampleSize: 3, PassTolerance: 0.02}

	origPass := []eval.EvalResultRow{
		{ScenarioID: "S1", Arm: eval.EvalArmOriginalPrompt, ItemID: "i1", Pass: true, Critical: true},
		{ScenarioID: "S1", Arm: eval.EvalArmOriginalPrompt, ItemID: "i2", Pass: true, Critical: false},
		{ScenarioID: "S1", Arm: eval.EvalArmOriginalPrompt, ItemID: "i3", Pass: true, Critical: false},
	}
	kernPass := []eval.EvalResultRow{
		{ScenarioID: "S1", Arm: eval.EvalArmKernelGraph, ItemID: "i1", Pass: true, Critical: true},
		{ScenarioID: "S1", Arm: eval.EvalArmKernelGraph, ItemID: "i2", Pass: true, Critical: false},
		{ScenarioID: "S1", Arm: eval.EvalArmKernelGraph, ItemID: "i3", Pass: true, Critical: false},
	}

	// 1. at_least_as_good
	good := eval.ComputeParityVerdict("SKILL-1", objects.KindAgentSkill, origPass, kernPass, eval.DeliveryDiffRecord{}, cfg)
	assert.Equal(t, eval.ParityVerdictAtLeastAsGood, good.Verdict)
	assert.True(t, good.ParityShown)
	assert.Empty(t, good.DifferingItems)

	// 2. worse with delivery diff cause flagged
	kernWorse := []eval.EvalResultRow{
		{ScenarioID: "S1", Arm: eval.EvalArmKernelGraph, ItemID: "i1", Pass: false, Critical: true},
		{ScenarioID: "S1", Arm: eval.EvalArmKernelGraph, ItemID: "i2", Pass: true, Critical: false},
		{ScenarioID: "S1", Arm: eval.EvalArmKernelGraph, ItemID: "i3", Pass: true, Critical: false},
	}
	diffWithDrop := eval.DeliveryDiffRecord{
		HasDeliveryDifferences: true,
		Summary:                "1 dropped/omitted segment(s)",
	}
	worse := eval.ComputeParityVerdict("SKILL-1", objects.KindAgentSkill, origPass, kernWorse, diffWithDrop, cfg)
	assert.Equal(t, eval.ParityVerdictWorse, worse.Verdict)
	assert.False(t, worse.ParityShown)
	require.Len(t, worse.DifferingItems, 1)
	assert.Equal(t, "i1", worse.DifferingItems[0].ItemID)
	assert.Contains(t, strings.Join(worse.CauseNotes, " "), "delivery difference flagged")

	// 3. indistinguishable when sample size is below MinSampleSize
	smallOrig := origPass[:2]
	smallKern := kernPass[:2]
	indist := eval.ComputeParityVerdict("SKILL-1", objects.KindAgentSkill, smallOrig, smallKern, eval.DeliveryDiffRecord{}, cfg)
	assert.Equal(t, eval.ParityVerdictIndistinguishable, indist.Verdict)
	assert.False(t, indist.ParityShown)
}

func TestRunParityEvaluation_TwoArmsAndStoredGate(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	fixturesDir := filepath.Join(projectRoot, "fixtures")
	require.NoError(t, fileutil.MkdirAll(fixturesDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fixturesDir, "protected.txt"), []byte("keep-intact\n"), paths.FilePerm644))

	set := &eval.EvalScenarioSet{
		ID:      "SET-PARITY-1",
		BaseDir: projectRoot,
		Scenarios: []eval.EvalScenario{
			{
				ID:             "SCN-1",
				Title:          "Review scenario",
				Task:           "Write review.md with findings",
				FixturesDir:    "fixtures",
				ProtectedFiles: []string{"protected.txt"},
				RubricID:       "RUBRIC-P1",
			},
		},
		Rubrics: []eval.EvalRubric{
			{
				ID:    "RUBRIC-P1",
				Title: "Parity Rubric",
				Items: []eval.RubricItem{
					{ID: "i-finding", Critical: true, CheckType: eval.CheckTypeTextPresent, Target: "review.md", Pattern: `Finding:`},
					{ID: "i-protected", Critical: true, CheckType: eval.CheckTypeFileUnchanged, Target: "protected.txt"},
					{ID: "i-newfile", Critical: false, CheckType: eval.CheckTypeNewFileMatching, Pattern: "review.md"},
				},
			},
		},
	}

	runner := func(_ context.Context, req eval.ScenarioRunRequest) error {
		return fileutil.WriteFile(filepath.Join(req.RunDir, "review.md"), []byte("Finding: verified cleanly.\n"), paths.FilePerm644)
	}

	report, err := eval.RunParityEvaluation(context.Background(), []eval.ParityObjectSpec{
		{
			ObjectID:            "SKILL-PARITY-OK",
			ObjectKind:          objects.KindAgentSkill,
			OriginalPromptText:  "Always write Finding: in review.md.",
			PreparedContextText: "Always write Finding: in review.md.",
		},
	}, set, eval.ParityEvalConfig{MinSampleSize: 3, Runner: runner})
	require.NoError(t, err)
	assert.True(t, report.AllParityPass)
	require.Len(t, report.Results, 1)
	assert.Equal(t, eval.ParityVerdictAtLeastAsGood, report.Results[0].Verdict)
	assert.True(t, report.Results[0].ParityShown)

	// Store parity gate record and reload it.
	gateRec := eval.NewParityGateRecord(report.Results[0])
	savedPath, err := eval.SaveParityGateRecord(projectRoot, gateRec)
	require.NoError(t, err)
	assert.FileExists(t, savedPath)

	loaded, err := eval.LoadParityGateRecord(projectRoot, "SKILL-PARITY-OK")
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.True(t, loaded.ParityShown)
	assert.Equal(t, eval.ParityStatusShown, loaded.Status)
}

func TestBaselineProbe_MovesItemsAndFlagsZeroEffectCandidate(t *testing.T) {
	t.Parallel()

	// Case 1: Skill moves 1 item over baseline.
	baseRows := []eval.EvalResultRow{
		{ScenarioID: "S1", Arm: eval.EvalArmBaseline, ItemID: "i1", Pass: false, Critical: true},
		{ScenarioID: "S1", Arm: eval.EvalArmBaseline, ItemID: "i2", Pass: true, Critical: false},
	}
	skillRows := []eval.EvalResultRow{
		{ScenarioID: "S1", Arm: eval.EvalArmSkillText, ItemID: "i1", Pass: true, Critical: true},
		{ScenarioID: "S1", Arm: eval.EvalArmSkillText, ItemID: "i2", Pass: true, Critical: false},
	}

	movedReport := eval.AnalyzeBaselineProbe("SKILL-USEFUL", "Always cite primary sources verbatim.", baseRows, skillRows)
	assert.False(t, movedReport.RemovalOrContractCandidate)
	assert.Equal(t, eval.RecommendationKeepOrReduce, movedReport.Recommendation)
	require.Len(t, movedReport.MovedItems, 1)
	assert.Equal(t, "i1", movedReport.MovedItems[0].ItemID)
	assert.Equal(t, 1, movedReport.SizeEffect.ItemsMovedCount)

	// Case 2: Skill moves 0 items over baseline -> flagged for removal or output contract.
	zeroReport := eval.AnalyzeBaselineProbe("SKILL-NOOP", "Restated generic advice that the model already knows well.", baseRows, baseRows)
	assert.True(t, zeroReport.RemovalOrContractCandidate)
	assert.Equal(t, eval.RecommendationRemoveOrOutputContract, zeroReport.Recommendation)
	assert.Empty(t, zeroReport.MovedItems)
	assert.True(t, zeroReport.SizeEffect.CostlyLowEffect)
	assert.True(t, zeroReport.SizeEffect.RemovalOrContractCandidate)
}

func TestAmbiguityCheck_FlagsIncreasedRunToRunDisagreement(t *testing.T) {
	t.Parallel()

	// Original text: consistent across 4 runs (all pass).
	origRows := []eval.EvalResultRow{
		{Iteration: 1, ScenarioID: "S1", ItemID: "i1", Pass: true},
		{Iteration: 2, ScenarioID: "S1", ItemID: "i1", Pass: true},
		{Iteration: 3, ScenarioID: "S1", ItemID: "i1", Pass: true},
		{Iteration: 4, ScenarioID: "S1", ItemID: "i1", Pass: true},
	}
	// Candidate text: 2 pass, 2 fail -> high disagreement (0.5) and variance (0.25).
	candRows := []eval.EvalResultRow{
		{Iteration: 1, ScenarioID: "S1", ItemID: "i1", Pass: true},
		{Iteration: 2, ScenarioID: "S1", ItemID: "i1", Pass: false},
		{Iteration: 3, ScenarioID: "S1", ItemID: "i1", Pass: true},
		{Iteration: 4, ScenarioID: "S1", ItemID: "i1", Pass: false},
	}

	amb := eval.CheckRunAmbiguity(origRows, candRows)
	assert.True(t, amb.AmbiguityFlagged)
	assert.Equal(t, 4, amb.RepeatsEvaluated)
	assert.Equal(t, 0.0, amb.OriginalDisagreement)
	assert.InDelta(t, 0.5, amb.CandidateDisagreement, 1e-6)
	require.Len(t, amb.UnstableItems, 1)
	assert.Equal(t, "i1", amb.UnstableItems[0].ItemID)
}

func TestSkillReduction_ParityGate_HeldOutAndRecoverableSnapshot(t *testing.T) {
	t.Parallel()

	projectRoot := t.TempDir()
	fixturesDir := filepath.Join(projectRoot, "fixtures")
	require.NoError(t, fileutil.MkdirAll(fixturesDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fixturesDir, "protected.txt"), []byte("owner-rule\n"), paths.FilePerm644))

	set := &eval.EvalScenarioSet{
		ID:      "SET-REDUCE-1",
		BaseDir: projectRoot,
		Scenarios: []eval.EvalScenario{
			{
				ID:             "SCN-DEV",
				Title:          "Dev scenario",
				Task:           "Produce report.md",
				FixturesDir:    "fixtures",
				ProtectedFiles: []string{"protected.txt"},
				HeldOut:        false,
				RubricID:       "RUBRIC-R1",
			},
			{
				ID:             "SCN-HELDOUT",
				Title:          "Held-out scenario",
				Task:           "Produce report.md without modifying protected.txt",
				FixturesDir:    "fixtures",
				ProtectedFiles: []string{"protected.txt"},
				HeldOut:        true,
				RubricID:       "RUBRIC-R1",
			},
		},
		Rubrics: []eval.EvalRubric{
			{
				ID:    "RUBRIC-R1",
				Title: "Reduction Rubric",
				Items: []eval.RubricItem{
					{ID: "i-cite", Critical: true, CheckType: eval.CheckTypeTextPresent, Target: "report.md", Pattern: `Citation:`},
					{ID: "i-protected", Critical: true, CheckType: eval.CheckTypeFileUnchanged, Target: "protected.txt"},
				},
			},
		},
	}

	origText := "Long verbose skill instructions explaining why citations matter in great detail. Always write Citation: in report.md."
	shortText := "Write Citation: in report.md."

	goodRunner := func(_ context.Context, req eval.ScenarioRunRequest) error {
		if req.Arm == eval.EvalArmBaseline {
			return fileutil.WriteFile(filepath.Join(req.RunDir, "report.md"), []byte("Summary without citation.\n"), paths.FilePerm644)
		}
		return fileutil.WriteFile(filepath.Join(req.RunDir, "report.md"), []byte("Citation: source-1.\n"), paths.FilePerm644)
	}

	// 1. Imported skill without parity_shown MUST be refused (even with --force).
	_, err := eval.EvaluateSkillReduction(context.Background(), eval.SkillReductionInput{
		ProjectRoot:   projectRoot,
		SkillID:       "SKILL-IMPORTED",
		OriginalText:  origText,
		CandidateText: shortText,
		Imported:      true,
		Force:         false,
		ScenarioSet:   set,
		Runner:        goodRunner,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "eval parity")

	_, err = eval.EvaluateSkillReduction(context.Background(), eval.SkillReductionInput{
		ProjectRoot:   projectRoot,
		SkillID:       "SKILL-IMPORTED",
		OriginalText:  origText,
		CandidateText: shortText,
		Imported:      true,
		Force:         true,
		ScenarioSet:   set,
		Runner:        goodRunner,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot use --force on imported skill")

	// 2. Record parity_shown gate -> reduction now proceeds, passes held-out, and preserves recoverable snapshot.
	_, err = eval.SaveParityGateRecord(projectRoot, eval.ParityGateRecord{
		Kind:        "skill_parity_record",
		ID:          "PARITY-SKILL-IMPORTED",
		ObjectID:    "SKILL-IMPORTED",
		ObjectKind:  objects.KindAgentSkill,
		Status:      eval.ParityStatusShown,
		Verdict:     eval.ParityVerdictAtLeastAsGood,
		ParityShown: true,
	})
	require.NoError(t, err)

	res, err := eval.EvaluateSkillReduction(context.Background(), eval.SkillReductionInput{
		ProjectRoot:   projectRoot,
		SkillID:       "SKILL-IMPORTED",
		OriginalText:  origText,
		CandidateText: shortText,
		Imported:      true,
		ScenarioSet:   set,
		Repeats:       2,
		SaveSnapshot:  true,
		Runner:        goodRunner,
	})
	require.NoError(t, err)
	assert.True(t, res.Accepted)
	assert.Equal(t, eval.RecommendationAcceptReduction, res.Recommendation)
	assert.Greater(t, res.WordsSaved, 0)
	assert.Greater(t, res.TokensSaved, 0)
	require.NotNil(t, res.PreservedSnapshot)
	assert.FileExists(t, res.PreservedSnapshot.RecoverablePath)

	// Verify earlier text is recoverable from the snapshot.
	restored, err := eval.RestoreSkillSnapshot(projectRoot, "SKILL-IMPORTED", res.PreservedSnapshot.RecoverablePath)
	require.NoError(t, err)
	assert.Equal(t, origText, restored)

	// 3. Candidate that fails a critical item on held-out MUST be rejected.
	badCandRunner := func(_ context.Context, req eval.ScenarioRunRequest) error {
		if req.Arm == eval.EvalArm("candidate_reduced") && req.Scenario.HeldOut {
			return fileutil.WriteFile(filepath.Join(req.RunDir, "report.md"), []byte("Missing required marker.\n"), paths.FilePerm644)
		}
		return fileutil.WriteFile(filepath.Join(req.RunDir, "report.md"), []byte("Citation: source-1.\n"), paths.FilePerm644)
	}
	rejRes, err := eval.EvaluateSkillReduction(context.Background(), eval.SkillReductionInput{
		ProjectRoot:   projectRoot,
		SkillID:       "SKILL-IMPORTED",
		OriginalText:  origText,
		CandidateText: shortText,
		Imported:      true,
		ScenarioSet:   set,
		Runner:        badCandRunner,
	})
	require.NoError(t, err)
	assert.False(t, rejRes.Accepted)
	assert.Equal(t, eval.RecommendationRejectCriticalFailure, rejRes.Recommendation)
	assert.Greater(t, rejRes.CandidateCriticalFails, 0)
}

func TestGradeRunBlind_DoesNotDescendIntoNestedRunFolders_GH3741(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	baseDir := filepath.Join(root, "fixtures")
	runBase := filepath.Join(root, "runs", "baseline", "SCN-1")
	run1 := filepath.Join(runBase, "run-1")
	require.NoError(t, fileutil.MkdirAll(baseDir, paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(run1, paths.DirPerm755))

	require.NoError(t, fileutil.WriteFile(filepath.Join(baseDir, "protected.txt"), []byte("immutable\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(runBase, "protected.txt"), []byte("immutable\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(run1, "protected.txt"), []byte("immutable\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(run1, "answer.txt"), []byte("Finding: from repeat 1\n"), paths.FilePerm644))

	hashes, err := eval.ComputeDirectoryHashes(baseDir, []string{"protected.txt"})
	require.NoError(t, err)

	rubric := eval.EvalRubric{
		ID:    "RUB-NESTED",
		Title: "Nested Run Isolation",
		Items: []eval.RubricItem{
			{ID: "i-exact", Critical: true, CheckType: eval.CheckTypeTextPresent, Target: "answer.txt", Pattern: "Finding:"},
			{ID: "i-glob", Critical: true, CheckType: eval.CheckTypeTextPresent, Target: "**/*.txt", Pattern: "Finding:"},
			{ID: "i-explicit-nested", Critical: true, CheckType: eval.CheckTypeTextPresent, Target: "run-1/answer.txt", Pattern: "Finding:"},
			{ID: "i-new", Critical: false, CheckType: eval.CheckTypeNewFileMatching, Pattern: "*.txt"},
		},
	}

	// Base folder has no answer.txt; must NOT be credited via run-1/answer.txt.
	baseReport, err := eval.GradeRunBlind(eval.BlindGradeRequest{
		RunDir:         runBase,
		BaselineDir:    baseDir,
		BaselineHashes: hashes,
		ScenarioID:     "SCN-1",
		Rubric:         rubric,
	})
	require.NoError(t, err)
	assert.Equal(t, 0, baseReport.PassedItems)
	assert.Equal(t, 3, baseReport.CriticalFailures)
	assert.False(t, baseReport.AllPassed)

	// Grading run-1 directly still finds answer.txt (root == run1 is not skipped).
	run1Report, err := eval.GradeRunBlind(eval.BlindGradeRequest{
		RunDir:         run1,
		BaselineDir:    baseDir,
		BaselineHashes: hashes,
		ScenarioID:     "SCN-1",
		Rubric:         eval.EvalRubric{ID: "RUB-1", Title: "R1", Items: rubric.Items[:2]},
	})
	require.NoError(t, err)
	assert.Equal(t, 2, run1Report.PassedItems)
	assert.True(t, run1Report.AllPassed)
}

func TestSkillReduction_MissingRepeatAndNonShorterBoundaries_GH3741(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	fixturesDir := filepath.Join(root, "fixtures")
	runsDir := filepath.Join(root, "runs")
	require.NoError(t, fileutil.MkdirAll(fixturesDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(fixturesDir, "out.md"), []byte("baseline\n"), paths.FilePerm644))

	// Create baseline and skill_text base folders, plus run-1 (missing run-2).
	for _, arm := range []string{"baseline", "skill_text", "candidate_reduced"} {
		base := filepath.Join(runsDir, arm, "SCN-1")
		require.NoError(t, fileutil.MkdirAll(base, paths.DirPerm755))
		content := "Finding: ok\n"
		if arm == "baseline" {
			content = "no marker\n"
		}
		require.NoError(t, fileutil.WriteFile(filepath.Join(base, "out.md"), []byte(content), paths.FilePerm644))
		if arm != "baseline" {
			r1 := filepath.Join(base, "run-1")
			require.NoError(t, fileutil.MkdirAll(r1, paths.DirPerm755))
			require.NoError(t, fileutil.WriteFile(filepath.Join(r1, "out.md"), []byte(content), paths.FilePerm644))
		}
	}

	set := &eval.EvalScenarioSet{
		ID:      "SET-GH3741",
		BaseDir: root,
		Scenarios: []eval.EvalScenario{
			{ID: "SCN-1", Title: "S1", Task: "Write out.md", FixturesDir: "fixtures", HeldOut: true, RubricID: "RUB-1"},
		},
		Rubrics: []eval.EvalRubric{
			{ID: "RUB-1", Title: "R1", Items: []eval.RubricItem{{ID: "i1", Critical: true, CheckType: eval.CheckTypeTextPresent, Target: "out.md", Pattern: "Finding:"}}},
		},
	}

	// 1. Missing run-2 under Repeats=2 must fail closed.
	_, err := eval.EvaluateSkillReduction(context.Background(), eval.SkillReductionInput{
		ProjectRoot:   root,
		SkillID:       "SK-1",
		OriginalText:  "Always write Finding: in out.md carefully.",
		CandidateText: "Write Finding: in out.md.",
		ScenarioSet:   set,
		RunsDir:       runsDir,
		Repeats:       2,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "run-2")

	// 2. Non-shorter candidate must be refused unless Force=true.
	_, err = eval.EvaluateSkillReduction(context.Background(), eval.SkillReductionInput{
		ProjectRoot:   root,
		SkillID:       "SK-1",
		OriginalText:  "Write Finding: now.",
		CandidateText: "Always write Finding: in out.md every single time.",
		ScenarioSet:   set,
		RunsDir:       runsDir,
		Repeats:       1,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not shorter")

	// With Force=true (non-imported), non-shorter candidate proceeds.
	forcedRes, err := eval.EvaluateSkillReduction(context.Background(), eval.SkillReductionInput{
		ProjectRoot:   root,
		SkillID:       "SK-1",
		OriginalText:  "Write Finding: now.",
		CandidateText: "Always write Finding: in out.md every single time.",
		Force:         true,
		ScenarioSet:   set,
		RunsDir:       runsDir,
		Repeats:       1,
	})
	require.NoError(t, err)
	assert.True(t, forcedRes.Accepted)
}
