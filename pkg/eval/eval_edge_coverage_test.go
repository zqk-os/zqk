package eval

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestEvalCoverage_CircuitBreakerBaselineAndScorecard(t *testing.T) {
	sc := FromModelScorecard("run-1", ModelScorecard{
		ModelID:        "gemini-pro",
		CompositeScore: 92.5,
		LatencyP99Ms:   120,
		PassRate:       0.98,
		StabilityIndex: 0.95,
	})
	if sc.RunID != "run-1" || sc.ModelTier != "gemini-pro" || sc.CompositeScore != 92.5 {
		t.Fatalf("unexpected RegressionScorecard: %+v", sc)
	}

	// Invalid config triggers NewQualityCircuitBreaker error path
	if _, err := NewQualityCircuitBreaker(QualityCircuitBreakerConfig{}); err == nil {
		t.Fatal("expected error for invalid QualityCircuitBreakerConfig")
	}

	cfg := DefaultQualityCircuitBreakerConfig()
	cb, err := NewQualityCircuitBreaker(cfg)
	if err != nil {
		t.Fatalf("NewQualityCircuitBreaker: %v", err)
	}
	if err := cb.SetBaseline(nil); err == nil {
		t.Fatal("SetBaseline(nil) expected error")
	}
	if err := cb.SetBaseline(&RegressionScorecard{CompositeScore: -1}); err == nil {
		t.Fatal("SetBaseline(negative) expected error")
	}
	if err := cb.SetBaseline(&sc); err != nil {
		t.Fatalf("SetBaseline(valid): %v", err)
	}
	got := cb.Baseline()
	if got == nil || got.RunID != "run-1" {
		t.Fatalf("Baseline() = %+v, want run-1", got)
	}
}

func TestEvalCoverage_RemediationDispatcherAndSynthesizerHelpers(t *testing.T) {
	mgr := NewMatrixProfileManager()
	if err := mgr.SaveProfile(nil); err == nil {
		t.Fatal("SaveProfile(nil) expected error")
	}
	if err := mgr.SaveProfile(&MatrixProfile{}); err == nil {
		t.Fatal("SaveProfile(empty name) expected error")
	}
	if err := mgr.SaveProfile(&MatrixProfile{
		Name:      "smoke-matrix",
		Templates: []string{"t1"},
		Models:    []string{"gemini-pro"},
		Targets:   []string{"pkg/cli"},
	}); err != nil {
		t.Fatalf("SaveProfile: %v", err)
	}
	if list := mgr.ListProfiles(); len(list) != 1 || list[0].Name != "smoke-matrix" {
		t.Fatalf("ListProfiles() = %+v, want 1 profile", list)
	}

	synth := NewRemediationSynthesizer(func(context.Context, RemediationItem) error { return nil })
	if synth.ActiveFingerprintCount() != 0 {
		t.Fatalf("initial ActiveFingerprintCount = %d, want 0", synth.ActiveFingerprintCount())
	}
	if _, err := synth.Synthesize(context.Background(), FailurePayload{
		ScenarioID:   "sc-1",
		ModelName:    "gemini-pro",
		ErrorMessage: "timeout waiting for daemon",
		Category:     CategoryTimeout,
	}); err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	if synth.ActiveFingerprintCount() != 1 {
		t.Fatalf("ActiveFingerprintCount after synthesize = %d, want 1", synth.ActiveFingerprintCount())
	}
}

func TestEvalCoverage_LLMScrutinyHelpersAndSaveMetrics(t *testing.T) {
	if got := stringVal("  hello  "); got != "hello" {
		t.Fatalf("stringVal(string) = %q, want hello", got)
	}
	if got := stringVal(123); got != "" {
		t.Fatalf("stringVal(int) = %q, want empty", got)
	}

	providerCases := map[string]string{
		"claude-3-opus":  "anthropic",
		"gpt-4o":         "openai",
		"gemini-2.5-pro": "google",
		"flash-lite":     "google",
		"qwen-2.5":       "alibaba",
		"deepseek-r1":    "deepseek",
		"llama-3-local":  "local/custom",
	}
	for model, want := range providerCases {
		if got := inferProvider(model); got != want {
			t.Errorf("inferProvider(%q) = %q, want %q", model, got, want)
		}
	}

	if got := strutil.TruncateRunes("short", 10); got != "short" {
		t.Fatalf("TruncateRunes short = %q", got)
	}
	if got := strutil.TruncateRunes("this is a long string", 10); got != "this is..." {
		t.Fatalf("TruncateRunes long = %q", got)
	}

	root := t.TempDir()
	report := ScrutinyReport{
		GeneratedAt:       time.Now().UTC(),
		TotalInteractions: 3,
	}
	if err := SaveMetrics(root, report); err != nil {
		t.Fatalf("SaveMetrics: %v", err)
	}
	outPath := filepath.Join(root, paths.ProjectDataDir, paths.MetricsDir, "llm_scrutiny_metrics.json")
	if _, err := fileutil.Stat(outPath); err != nil {
		t.Fatalf("expected saved metrics file at %s: %v", outPath, err)
	}

	// DiscoverLogs in a temp dir with transcript + llm-trace files
	logsDir := filepath.Join(root, "logs")
	if err := fileutil.MkdirAll(logsDir, paths.DirPerm755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(logsDir, "transcript.jsonl"), []byte("{}\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile transcript: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(logsDir, "llm-trace-1.log"), []byte("trace\n"), paths.FilePerm644); err != nil {
		t.Fatalf("WriteFile trace: %v", err)
	}
	discovered, err := DiscoverLogs(logsDir, time.Hour, false)
	if err != nil || len(discovered) != 2 {
		t.Fatalf("DiscoverLogs(%s) = (%v, %v), want 2 files", logsDir, discovered, err)
	}
}

func TestSkillEvalArmsFoldersAndScenarioSetLoading(t *testing.T) {
	if IsValidEvalArm("invalid_arm") {
		t.Fatal("invalid arm must be rejected")
	}
	if _, err := BuildArmBundle("invalid_arm", EvalScenario{ID: "S1"}, "skill", ""); err == nil {
		t.Fatal("BuildArmBundle invalid arm must fail")
	}
	bundle, err := BuildArmBundle(EvalArmPersonaSeated, EvalScenario{ID: "S1", Task: "do task"}, "skill body", "")
	if err != nil || !strings.Contains(bundle.Prompt, "(seated via prepare-context)") {
		t.Fatalf("seated bundle without personaContext = %+v, err=%v", bundle, err)
	}

	if _, err := PrepareRunFolder("", " ", nil); err == nil {
		t.Fatal("blank destDir must fail")
	}
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareRunFolder("", filepath.Join(blocker, "dest"), nil); err == nil {
		t.Fatal("blocked destDir must fail")
	}
	if h, err := PrepareRunFolder(" ", t.TempDir(), nil); err != nil || len(h) != 0 {
		t.Fatalf("empty fixturesDir = %v, err=%v", h, err)
	}
	if _, err := PrepareRunFolder(filepath.Join(t.TempDir(), "missing"), t.TempDir(), nil); err == nil {
		t.Fatal("missing fixturesDir must fail")
	}

	// DefaultExitCriteriaConfig and EvaluateExitCriteria edge paths.
	defCfg := DefaultExitCriteriaConfig()
	if defCfg.MinHeldOutPassRate <= 0 || !defCfg.RequireZeroCriticalFailures {
		t.Fatalf("unexpected default exit criteria: %+v", defCfg)
	}
	scHeld := []EvalScenario{{ID: "H1", HeldOut: true}}
	resHeld := EvaluateExitCriteria(ExitEvaluationInput{
		Scenarios:  scHeld,
		Rows:       []EvalResultRow{{Iteration: 1, ScenarioID: "DEV", Arm: EvalArmSkillText, Pass: true}},
		FinalPhase: true,
		Criteria:   ExitCriteriaConfig{MinHeldOutPassRate: 0.8},
	})
	if resHeld.Reason != ExitReasonHeldOutBelowThreshold || !resHeld.ShouldExit {
		t.Fatalf("missing held-out rows in final phase = %+v", resHeld)
	}
	resCont := EvaluateExitCriteria(ExitEvaluationInput{
		Scenarios:  scHeld,
		Rows:       []EvalResultRow{{Iteration: 1, ScenarioID: "DEV", Arm: EvalArmBaseline, Pass: true}},
		FinalPhase: false,
		Criteria:   ExitCriteriaConfig{MinHeldOutPassRate: 0.8},
	})
	if resCont.Reason != ExitReasonContinue || resCont.CandidateArm != EvalArmBaseline {
		t.Fatalf("continue result = %+v", resCont)
	}
	if streak := computeUnchangedTextStreak([]EvalResultRow{
		{Iteration: 1, SkillTextHash: " "},
		{Iteration: 2, SkillTextHash: "h1"},
		{Iteration: 3, SkillTextHash: "h2"},
	}); streak != 1 {
		t.Fatalf("expected streak 1 after hash change, got %d", streak)
	}
	if computeUnchangedTextStreak([]EvalResultRow{{Iteration: 1, SkillTextHash: " "}}) != 0 {
		t.Fatal("blank hashes should give streak 0")
	}
	if !hitStopLoss(ExitCriteriaConfig{UnchangedTextStreakLimit: 2}, 1, 0, 2) ||
		!hitStopLoss(ExitCriteriaConfig{MaxIterations: 3}, 3, 0, 0) ||
		!hitStopLoss(ExitCriteriaConfig{MaxTokens: 100}, 1, 100, 0) ||
		hitStopLoss(ExitCriteriaConfig{MaxIterations: 5, MaxTokens: 100, UnchangedTextStreakLimit: 3}, 1, 10, 1) {
		t.Fatal("unexpected hitStopLoss behavior")
	}
}

func TestSkillEvalLoadScenarioSetBoundaries(t *testing.T) {
	// LoadScenarioSet error and directory discovery boundaries.
	if _, err := LoadScenarioSet(" "); err == nil {
		t.Fatal("empty path must fail")
	}
	if _, err := LoadScenarioSet(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("missing path must fail")
	}
	badYAML := filepath.Join(t.TempDir(), "bad.yaml")
	if err := fileutil.WriteFile(badYAML, []byte(":::["), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadScenarioSet(badYAML); err == nil {
		t.Fatal("bad YAML must fail")
	}
	emptyYAML := filepath.Join(t.TempDir(), "empty.yaml")
	if err := fileutil.WriteFile(emptyYAML, []byte("title: no scenarios\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadScenarioSet(emptyYAML); err == nil {
		t.Fatal("YAML with zero scenarios must fail")
	}
	dir := t.TempDir()
	if _, err := LoadScenarioSet(dir); err == nil {
		t.Fatal("empty scenario dir must fail")
	}
	if err := fileutil.MkdirAll(filepath.Join(dir, "subdir"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "readme.txt"), []byte("ignore"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "single.yml"), []byte("id: SC-SINGLE\ntitle: Single\ntask: Do it\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadScenarioSet(dir)
	if err != nil || len(loaded.Scenarios) != 1 || loaded.Scenarios[0].ID != "SC-SINGLE" {
		t.Fatalf("dir load single scenario = %+v, err=%v", loaded, err)
	}
	if err := fileutil.WriteFile(filepath.Join(dir, "broken.yaml"), []byte(":::["), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadScenarioSet(dir); err == nil {
		t.Fatal("corrupt YAML in scenario dir must fail")
	}
}

func TestParityEvalPromptDiffVerdictAndGateBoundaries(t *testing.T) {
	if EstimateTokens("   ") != 0 {
		t.Fatal("blank EstimateTokens must be 0")
	}
	if tok := EstimateTokens("a b c d e f g h i j"); tok < 13 {
		t.Fatalf("word-heavy EstimateTokens = %d", tok)
	}
	if _, err := LoadOriginalMarkdownPrompt(" ", nil); err == nil {
		t.Fatal("empty entry path must fail")
	}
	if _, err := LoadOriginalMarkdownPrompt(filepath.Join(t.TempDir(), "missing.md"), nil); err == nil {
		t.Fatal("missing entry path must fail")
	}

	// Linked SKILL.md, cycle, absolute link, missing link, and duplicate refs.
	dir := t.TempDir()
	skillDir := filepath.Join(dir, "helper-skill")
	if err := fileutil.MkdirAll(skillDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	absExtra := filepath.Join(dir, "abs_extra.md")
	entry := filepath.Join(dir, "entry.md")
	if err := fileutil.WriteFile(absExtra, []byte("Absolute extra rule that is long enough to matter.\nSee [[entry]]\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("Helper skill detailed instructions that must stay intact.\nSee [back](entry.md)\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	entryContent := "Primary rule statement for original prompt.\n[[helper-skill]]\n[[helper-skill]]\n[abs](" + absExtra + ")\n[[nonexistent_skill]]\n"
	if err := fileutil.WriteFile(entry, []byte(entryContent), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	bundle, err := LoadOriginalMarkdownPrompt(entry, []string{dir})
	if err != nil || len(bundle.LinkedSkills) != 2 {
		t.Fatalf("LoadOriginalMarkdownPrompt = %+v, err=%v", bundle, err)
	}

	// ComputeDeliveryDiff: omitted linked skill, empty linked section, long excerpt truncation, unrelated skill header.
	bundle.Sections = append(bundle.Sections, OriginalPromptSection{Name: "empty-link", IsLink: true, Body: "# Title\n"})
	diff := ComputeDeliveryDiff(bundle, "Primary rule statement for original prompt.\n## skill:   \n## skill: rogue-skill\n"+strings.Repeat("x", 180))
	if !diff.HasDeliveryDifferences || truncateExcerpt(strings.Repeat("a", 200), 160)[157:] != "..." {
		t.Fatalf("unexpected delivery diff: %+v", diff)
	}

	// ComputeParityVerdict edge cases: zero sample size, lagging kernel pass rate, delivery diff note on non-worse.
	vZero := ComputeParityVerdict("SK-1", "agent_skill", nil, []EvalResultRow{{ScenarioID: "S1", ItemID: "I1", Pass: true}}, DeliveryDiffRecord{HasDeliveryDifferences: true, Summary: "minor"}, ParityEvalConfig{})
	if vZero.Verdict != ParityVerdictIndistinguishable || len(vZero.CauseNotes) < 2 {
		t.Fatalf("zero sample verdict = %+v", vZero)
	}
	vZero2 := ComputeParityVerdict("SK-1", "agent_skill", []EvalResultRow{{ScenarioID: "S1", ItemID: "I1", Pass: true}}, nil, DeliveryDiffRecord{}, ParityEvalConfig{})
	if vZero2.SampleSize != 0 {
		t.Fatalf("expected sample size 0, got %d", vZero2.SampleSize)
	}
	vWorse := ComputeParityVerdict("SK-1", "agent_skill",
		[]EvalResultRow{{ScenarioID: "S1", ItemID: "I1", Pass: true}, {ScenarioID: "S1", ItemID: "I2", Pass: true}},
		[]EvalResultRow{{ScenarioID: "S1", ItemID: "I1", Pass: false}, {ScenarioID: "S1", ItemID: "I2", Pass: false}},
		DeliveryDiffRecord{}, ParityEvalConfig{MinSampleSize: 2, PassTolerance: 0.05})
	if vWorse.Verdict != ParityVerdictWorse {
		t.Fatalf("expected worse verdict, got %+v", vWorse)
	}

	// Parity gate persistence and error boundaries.
	if sanitizeArtifactID("  ") != "unknown" {
		t.Fatal("blank artifact ID should sanitize to unknown")
	}
	if _, err := SaveParityGateRecord(" ", ParityGateRecord{ObjectID: "SK-1"}); err == nil {
		t.Fatal("blank projectRoot SaveParityGateRecord must fail")
	}
	if _, err := SaveParityGateRecord(dir, ParityGateRecord{ObjectID: " "}); err == nil {
		t.Fatal("blank ObjectID SaveParityGateRecord must fail")
	}
	if rec, err := LoadParityGateRecord(" ", "SK-1"); err != nil || rec != nil {
		t.Fatalf("blank root LoadParityGateRecord = %v, %v", rec, err)
	}
	if err := CheckParityGate(dir, "SK-1", false, false); err != nil {
		t.Fatalf("non-imported skill should pass CheckParityGate: %v", err)
	}
	if _, err := SaveParityGateRecord(dir, NewParityGateRecord(vWorse)); err != nil {
		t.Fatal(err)
	}
	if err := CheckParityGate(dir, "SK-1", true, false); err == nil || !strings.Contains(err.Error(), "parity verdict") {
		t.Fatalf("non-shown parity record error = %v", err)
	}
	if err := fileutil.WriteFile(ParityGateRecordPath(dir, "SK-BAD"), []byte(":::["), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := CheckParityGate(dir, "SK-BAD", true, false); err == nil {
		t.Fatal("corrupt parity record must fail CheckParityGate")
	}
}

func TestParityRunnerAndSkillReductionBoundaries(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	fixDir := filepath.Join(root, "fixtures")
	if err := fileutil.MkdirAll(fixDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(fixDir, "out.md"), []byte("hello world\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	set := &EvalScenarioSet{
		ID:      "SET-1",
		BaseDir: root,
		Scenarios: []EvalScenario{
			{ID: "SC-1", Task: "t", FixturesDir: fixDir, RubricID: "RUB-1"},
		},
		Rubrics: []EvalRubric{
			{ID: "RUB-1", Items: []RubricItem{{ID: "I1", CheckType: CheckTypeTextPresent, Target: "out.md", Pattern: "hello"}}},
		},
	}

	// RunParityEvaluation error paths + offline fallback + RunsDir repeat lookup + runner error cleanup.
	if _, err := RunParityEvaluation(ctx, nil, set, ParityEvalConfig{}); err == nil {
		t.Fatal("empty targets must fail")
	}
	if _, err := RunParityEvaluation(ctx, []ParityObjectSpec{{ObjectID: "SK-1"}}, nil, ParityEvalConfig{}); err == nil {
		t.Fatal("nil scenario set must fail")
	}
	if _, err := RunParityEvaluation(ctx, []ParityObjectSpec{{ObjectID: "SK-1", OriginalEntryPath: filepath.Join(root, "nope.md")}}, set, ParityEvalConfig{}); err == nil {
		t.Fatal("missing OriginalEntryPath must fail")
	}
	if _, err := RunParityEvaluation(ctx, []ParityObjectSpec{{ObjectID: "SK-1", OriginalPromptText: "hello"}}, &EvalScenarioSet{
		Scenarios: []EvalScenario{{ID: "SC-X", RubricID: "RUB-MISSING"}},
	}, ParityEvalConfig{}); err == nil {
		t.Fatal("unknown rubric must fail")
	}
	if _, err := RunParityEvaluation(ctx, []ParityObjectSpec{{ObjectID: "SK-1", OriginalPromptText: "hello"}}, set, ParityEvalConfig{
		Runner: func(context.Context, ScenarioRunRequest) error { return errors.New("runner failed") },
	}); err == nil {
		t.Fatal("failing runner must propagate error")
	}
	rep, err := RunParityEvaluation(ctx, []ParityObjectSpec{{ObjectID: "SK-1", OriginalPromptText: "hello"}}, set, ParityEvalConfig{MinSampleSize: 1})
	if err != nil || !rep.AllParityPass {
		t.Fatalf("offline fallback parity eval = %+v, err=%v", rep, err)
	}
	runsDir := filepath.Join(root, "runs")
	run1Dir := filepath.Join(runsDir, "SK-1", string(EvalArmOriginalPrompt), "SC-1", "run-1")
	if err := fileutil.MkdirAll(run1Dir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	gotDir, _, err := prepareArmRunDir(ctx, EvalArmOriginalPrompt, set.Scenarios[0], fixDir, "SK-1", "agent_skill", "p", ParityEvalConfig{RunsDir: runsDir}, 1)
	if err != nil || gotDir != run1Dir {
		t.Fatalf("prepareArmRunDir repeat = %q, err=%v", gotDir, err)
	}
	// Missing repeat-2 must fail closed (no fallback to base folder or fixtures).
	if _, _, err := prepareArmRunDir(ctx, EvalArmOriginalPrompt, set.Scenarios[0], fixDir, "SK-1", "agent_skill", "p", ParityEvalConfig{RunsDir: runsDir}, 2); err == nil {
		t.Fatal("prepareArmRunDir missing repeat-2 must fail closed")
	}
	// Missing base folder for repeatIdx=0 must fail closed even when run-1 exists.
	if _, _, err := prepareArmRunDir(ctx, EvalArmBaseline, set.Scenarios[0], fixDir, "SK-1", "agent_skill", "p", ParityEvalConfig{RunsDir: runsDir}, 0); err == nil {
		t.Fatal("prepareArmRunDir missing base folder must fail closed")
	}
	if resolveScenarioFixturesDir(&EvalScenarioSet{BaseDir: root}, EvalScenario{}) != root {
		t.Fatal("empty FixturesDir should return set.BaseDir")
	}
}

func TestSkillReductionGatesAndSnapshotBoundaries(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	fixDir := filepath.Join(root, "fixtures")
	if err := fileutil.MkdirAll(fixDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(fixDir, "out.md"), []byte("hello world\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	set := &EvalScenarioSet{
		ID:      "SET-1",
		BaseDir: root,
		Scenarios: []EvalScenario{
			{ID: "SC-1", Task: "t", FixturesDir: fixDir, RubricID: "RUB-1"},
		},
		Rubrics: []EvalRubric{
			{ID: "RUB-1", Items: []RubricItem{{ID: "I1", CheckType: CheckTypeTextPresent, Target: "out.md", Pattern: "hello"}}},
		},
	}

	// Skill reduction validation, regression, ambiguity, and snapshot boundaries.
	probe := AnalyzeBaselineProbe("SK-1", "short text",
		[]EvalResultRow{{ScenarioID: "SC-1", ItemID: "I1", Pass: true}},
		[]EvalResultRow{{ScenarioID: "SC-1", ItemID: "I1", Pass: false}})
	if len(probe.RegressedItems) != 1 {
		t.Fatalf("expected 1 regressed item, got %+v", probe.RegressedItems)
	}
	if _, err := RunBaselineProbe(ctx, "SK-1", "txt", nil, "", nil); err == nil {
		t.Fatal("RunBaselineProbe nil set must fail")
	}
	if _, err := RunBaselineProbe(ctx, "SK-1", "txt", &EvalScenarioSet{Scenarios: []EvalScenario{{ID: "S", RubricID: "UNKNOWN"}}}, "", nil); err == nil {
		t.Fatal("RunBaselineProbe unknown rubric must fail")
	}
	if d, v := meanDisagreementAndVariance(nil); d != 0 || v != 0 {
		t.Fatalf("empty stats mean = %v, %v", d, v)
	}
	amb := CheckRunAmbiguity(
		[]EvalResultRow{{ScenarioID: "S1", ItemID: "I1", Pass: true}},
		[]EvalResultRow{{ScenarioID: "S1", ItemID: "I1", Pass: false}, {ScenarioID: "S1", ItemID: "I1", Pass: false}, {ScenarioID: "S1", ItemID: "I1", Pass: true}},
	)
	if !amb.AmbiguityFlagged || amb.RepeatsEvaluated != 3 {
		t.Fatalf("expected ambiguity flagged with 3 repeats, got %+v", amb)
	}

	if err := validateReductionInput(SkillReductionInput{}); err == nil {
		t.Fatal("blank skill_id must fail")
	}
	if err := validateReductionInput(SkillReductionInput{SkillID: "SK-1"}); err == nil {
		t.Fatal("blank OriginalText must fail")
	}
	if err := validateReductionInput(SkillReductionInput{SkillID: "SK-1", OriginalText: "orig"}); err == nil {
		t.Fatal("nil ScenarioSet must fail")
	}
	probeOnly, err := EvaluateSkillReduction(ctx, SkillReductionInput{SkillID: "SK-1", OriginalText: "orig text", ScenarioSet: set})
	if err != nil || probeOnly.Recommendation == "" {
		t.Fatalf("probe-only reduction = %+v, err=%v", probeOnly, err)
	}
	noHeld, err := EvaluateSkillReduction(ctx, SkillReductionInput{SkillID: "SK-1", OriginalText: "orig text", CandidateText: "orig", ScenarioSet: set})
	if err != nil || noHeld.Recommendation != RecommendationRejectNoHeldOutScenarios {
		t.Fatalf("no held-out reduction = %+v, err=%v", noHeld, err)
	}

	heldSet := &EvalScenarioSet{
		ID: "HSET", BaseDir: root,
		Scenarios: []EvalScenario{{ID: "H1", Task: "t", FixturesDir: fixDir, HeldOut: true, RubricID: "RUB-1"}},
		Rubrics:   set.Rubrics,
	}
	regRes, err := EvaluateSkillReduction(ctx, SkillReductionInput{
		SkillID: "SK-1", OriginalText: "orig text long", CandidateText: "short", ScenarioSet: heldSet,
		Runner: func(_ context.Context, req ScenarioRunRequest) error {
			if req.Arm == EvalArm("candidate_reduced") {
				return fileutil.WriteFile(filepath.Join(req.RunDir, "out.md"), []byte("nope\n"), paths.FilePerm644)
			}
			return nil
		},
	})
	if err != nil || regRes.Recommendation != RecommendationRejectHeldOutRegression {
		t.Fatalf("expected held-out regression rejection, got %+v err=%v", regRes, err)
	}
}

func TestSkillReductionSnapshotsAndRestoreBoundaries(t *testing.T) {
	root := t.TempDir()
	// Snapshot version increment + restore by hash prefix + errors.
	snap1, err := SaveSkillSnapshot(root, "SK-SNAP", "version one")
	if err != nil || snap1.Version != 1 {
		t.Fatalf("snap1 = %+v, err=%v", snap1, err)
	}
	snap2, err := SaveSkillSnapshot(root, "SK-SNAP", "version two")
	if err != nil || snap2.Version != 2 {
		t.Fatalf("snap2 = %+v, err=%v", snap2, err)
	}
	if err := fileutil.MkdirAll(filepath.Join(filepath.Dir(snap2.RecoverablePath), "nested"), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreSkillSnapshot(root, "SK-SNAP", " "); err == nil {
		t.Fatal("empty hash must fail restore")
	}
	if _, err := RestoreSkillSnapshot(root, "SK-NONE", "abc"); err == nil {
		t.Fatal("missing snapshots dir must fail restore")
	}
	restored, err := RestoreSkillSnapshot(root, "SK-SNAP", snap2.TextHash[:8])
	if err != nil || restored != "version two" {
		t.Fatalf("restore by hash = %q, err=%v", restored, err)
	}
	if _, err := RestoreSkillSnapshot(root, "SK-SNAP", "ffffffffffff"); err == nil {
		t.Fatal("unmatched hash must fail restore")
	}
}
