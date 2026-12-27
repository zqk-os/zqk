package eval

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCircuitBreaker_FromModelScorecardAndSetBaseline(t *testing.T) {
	sc := FromModelScorecard("run-1", ModelScorecard{
		ModelID:        "claude-sonnet",
		CompositeScore: 4.8,
		LatencyP99Ms:   220.5,
		PassRate:       0.98,
		StabilityIndex: 0.95,
	})
	if sc.RunID != "run-1" || sc.ModelTier != "claude-sonnet" || sc.CompositeScore != 4.8 {
		t.Fatalf("unexpected RegressionScorecard: %#v", sc)
	}

	if _, err := NewQualityCircuitBreaker(QualityCircuitBreakerConfig{}); err == nil {
		t.Fatal("expected error for invalid empty circuit breaker config")
	}

	cb, err := NewQualityCircuitBreaker(DefaultQualityCircuitBreakerConfig())
	if err != nil {
		t.Fatalf("NewQualityCircuitBreaker: %v", err)
	}
	if err := cb.SetBaseline(nil); err == nil {
		t.Fatal("expected error for nil baseline")
	}
	if err := cb.SetBaseline(&RegressionScorecard{CompositeScore: -1}); err == nil {
		t.Fatal("expected error for negative composite score")
	}
	if err := cb.SetBaseline(&sc); err != nil {
		t.Fatalf("SetBaseline failed: %v", err)
	}
	got := cb.Baseline()
	if got == nil || got.RunID != "run-1" || got.CompositeScore != 4.8 {
		t.Fatalf("unexpected stored baseline: %#v", got)
	}
}

func TestLLMScrutiny_HelpersDiscoverLogsAndSaveMetrics(t *testing.T) {
	if stringVal("  hello  ") != "hello" || stringVal(123) != "" {
		t.Fatal("unexpected stringVal results")
	}
	if strutil.TruncateRunes("short", 10) != "short" || strutil.TruncateRunes("abcdefghijkl", 8) != "abcde..." {
		t.Fatal("unexpected TruncateRunes results")
	}

	providers := map[string]string{
		"claude-3-7":  "anthropic",
		"gpt-5":       "openai",
		"gemini-pro":  "google",
		"qwen-2.5":    "alibaba",
		"deepseek-r1": "deepseek",
		"llama-local": "local/custom",
	}
	for model, want := range providers {
		if got := inferProvider(model); got != want {
			t.Fatalf("inferProvider(%q) = %q, want %q", model, got, want)
		}
	}

	dir := t.TempDir()
	trPath := filepath.Join(dir, "transcript-demo.jsonl")
	lgPath := filepath.Join(dir, "llm-trace-demo.log")
	igPath := filepath.Join(dir, "ignore.txt")
	for _, p := range []string{trPath, lgPath, igPath} {
		if err := fileutil.WriteFile(p, []byte("x\n"), paths.FilePerm644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	found, err := DiscoverLogs(dir, time.Hour, false)
	if err != nil {
		t.Fatalf("DiscoverLogs failed: %v", err)
	}
	if len(found) != 2 {
		t.Fatalf("expected 2 discovered logs, got %v", found)
	}

	// SaveMetrics happy path.
	projRoot := t.TempDir()
	report := ScrutinyReport{
		TotalInteractions: 3,
		ModelsScrutinized: 1,
		Summary:           "ok",
	}
	if err := SaveMetrics(projRoot, report); err != nil {
		t.Fatalf("SaveMetrics failed: %v", err)
	}
	savedPath := filepath.Join(projRoot, paths.ProjectDataDir, paths.MetricsDir, "llm_scrutiny_metrics.json")
	raw, err := fileutil.ReadFile(savedPath)
	if err != nil || !strings.Contains(string(raw), `"total_interactions": 3`) {
		t.Fatalf("expected saved metrics JSON, got err=%v raw=%s", err, string(raw))
	}

	// SaveMetrics error when .zqk is a regular file.
	badRoot := t.TempDir()
	if err := fileutil.WriteFile(filepath.Join(badRoot, paths.ProjectDataDir), []byte("file"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := SaveMetrics(badRoot, report); err == nil {
		t.Fatal("expected SaveMetrics error when .zqk is a regular file")
	}
}

func TestRemediation_ListProfilesAndActiveFingerprintCount(t *testing.T) {
	mgr := NewMatrixProfileManager()
	if err := mgr.SaveProfile(nil); err == nil {
		t.Fatal("expected error saving nil profile")
	}
	if err := mgr.SaveProfile(&MatrixProfile{}); err == nil {
		t.Fatal("expected error saving profile with empty name")
	}
	if err := mgr.SaveProfile(&MatrixProfile{Name: "prof-1", Models: []string{"m1"}}); err != nil {
		t.Fatalf("SaveProfile failed: %v", err)
	}
	list := mgr.ListProfiles()
	if len(list) != 1 || list[0].Name != "prof-1" {
		t.Fatalf("unexpected ListProfiles: %#v", list)
	}

	synth := NewRemediationSynthesizer(nil)
	if synth.ActiveFingerprintCount() != 0 {
		t.Fatalf("expected 0 initial fingerprints, got %d", synth.ActiveFingerprintCount())
	}
}

func TestSkillRubricValidationAndScoringBoundaries(t *testing.T) {
	if IsValidCheckType("bogus_check") {
		t.Fatal("bogus check type must be invalid")
	}
	if err := ValidateRubric(nil); err == nil {
		t.Fatal("nil rubric must fail")
	}
	if err := ValidateRubric(&EvalRubric{ID: " ", Items: []RubricItem{{ID: "i1", CheckType: CheckTypeTextPresent, Pattern: "x"}}}); err == nil {
		t.Fatal("blank rubric ID must fail")
	}
	if err := ValidateRubric(&EvalRubric{ID: "R1"}); err == nil {
		t.Fatal("empty rubric items must fail")
	}
	if err := ValidateRubric(&EvalRubric{
		ID: "R1",
		Items: []RubricItem{
			{ID: "dup", CheckType: CheckTypeTextPresent, Pattern: "a"},
			{ID: "dup", CheckType: CheckTypeTextPresent, Pattern: "b"},
		},
	}); err == nil {
		t.Fatal("duplicate item IDs must fail")
	}

	invalidItems := []RubricItem{
		{ID: "", CheckType: CheckTypeTextPresent, Pattern: "x"},
		{ID: "i1", CheckType: "unsupported"},
		{ID: "i2", CheckType: CheckTypeTextPresent},
		{ID: "i3", CheckType: CheckTypeTextAbsent},
		{ID: "i4", CheckType: CheckTypeFileUnchanged},
		{ID: "i5", CheckType: CheckTypeNewFileMatching},
		{ID: "i6", CheckType: CheckTypeLineLimit, MaxLines: 0},
		{ID: "i7", CheckType: CheckTypeWordLimit, MaxWords: 0},
	}
	for i, it := range invalidItems {
		if err := ValidateRubricItem(it); err == nil {
			t.Errorf("invalid rubric item %d should fail", i)
		}
		if err := ValidateRubric(&EvalRubric{ID: "R1", Items: []RubricItem{it}}); err == nil {
			t.Errorf("rubric with invalid item %d should fail", i)
		}
	}

	if AttachRunMetadata(nil, 1, EvalArmBaseline, "run-1", "h") != nil {
		t.Fatal("AttachRunMetadata(nil) must return nil")
	}
	if scoreFromPassRate(-0.5, 0) != minDiamondScore {
		t.Fatal("negative pass rate should clamp to minDiamondScore")
	}
	if scoreFromPassRate(2.0, 0) != maxDiamondScore {
		t.Fatal("pass rate > 1 should clamp to maxDiamondScore")
	}
	if pass, _ := evaluateRubricItem(t.TempDir(), "", nil, RubricItem{CheckType: "unknown"}); pass {
		t.Fatal("unsupported check type must return pass=false")
	}

	// GradeRunBlind input error boundaries.
	validRubric := EvalRubric{ID: "R1", Items: []RubricItem{{ID: "i1", CheckType: CheckTypeTextPresent, Pattern: "ok"}}}
	if _, err := GradeRunBlind(BlindGradeRequest{RunDir: " ", Rubric: validRubric}); err == nil {
		t.Fatal("blank RunDir must fail")
	}
	if _, err := GradeRunBlind(BlindGradeRequest{RunDir: filepath.Join(t.TempDir(), "missing"), Rubric: validRubric}); err == nil {
		t.Fatal("missing RunDir must fail")
	}
	fileNotDir := filepath.Join(t.TempDir(), "plain.txt")
	if err := fileutil.WriteFile(fileNotDir, []byte("x"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if _, err := GradeRunBlind(BlindGradeRequest{RunDir: fileNotDir, Rubric: validRubric}); err == nil {
		t.Fatal("file RunDir must fail")
	}
	if _, err := GradeRunBlind(BlindGradeRequest{RunDir: t.TempDir(), Rubric: EvalRubric{}}); err == nil {
		t.Fatal("invalid rubric in GradeRunBlind must fail")
	}
}

func TestSkillRubricCheckEdgesAndFileMatching(t *testing.T) {
	runDir := t.TempDir()
	baseDir := t.TempDir()
	nested := filepath.Join(runDir, "reports", "sub")
	if err := fileutil.MkdirAll(nested, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(nested, "note.md"), []byte("literal [unclosed token\nsecond line\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(baseDir, "keep.txt"), []byte("same"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(runDir, "keep.txt"), []byte("same"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	// Invalid regex literal fallback in text_present & text_absent, plus empty/missing target errors.
	if pass, _ := evalTextPresent(runDir, RubricItem{Pattern: "[unclosed", Target: "reports/**/*.md"}); !pass {
		t.Fatal("text_present literal fallback should match")
	}
	if pass, _ := evalTextPresent(runDir, RubricItem{Pattern: "", Target: "keep.txt"}); pass {
		t.Fatal("empty pattern should fail")
	}
	if pass, _ := evalTextPresent(filepath.Join(runDir, "missing"), RubricItem{Pattern: "x", Target: "*.md"}); pass {
		t.Fatal("missing runDir should fail")
	}
	if pass, _ := evalTextPresent(runDir, RubricItem{Pattern: "x", Target: "*.none"}); pass {
		t.Fatal("no matching target files should fail")
	}
	if pass, _ := evalTextAbsent(runDir, RubricItem{Pattern: "[unclosed", Target: "reports/**/*.md"}); pass {
		t.Fatal("text_absent literal fallback should detect prohibited literal")
	}
	if pass, _ := evalTextAbsent(runDir, RubricItem{Pattern: "", Target: "keep.txt"}); pass {
		t.Fatal("text_absent empty pattern should fail")
	}

	// evalFileUnchanged: blank target, baselineDir fallback, raw key lookup, missing run file.
	if pass, _ := evalFileUnchanged(runDir, baseDir, nil, RubricItem{Target: "."}); pass {
		t.Fatal("dot target must fail file_unchanged")
	}
	if pass, _ := evalFileUnchanged(runDir, "", nil, RubricItem{Target: "keep.txt"}); pass {
		t.Fatal("missing baseline hash must fail file_unchanged")
	}
	if pass, _ := evalFileUnchanged(runDir, baseDir, nil, RubricItem{Target: "keep.txt"}); !pass {
		t.Fatal("baselineDir fallback hash should pass")
	}
	keepHash, err := HashFileSHA256(filepath.Join(baseDir, "keep.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if h, ok := lookupBaselineHash("./keep.txt", "", map[string]string{"./keep.txt": keepHash}); !ok || h != keepHash {
		t.Fatalf("raw key lookupBaselineHash = %q, %v", h, ok)
	}
	if pass, _ := evalFileUnchanged(runDir, baseDir, map[string]string{"absent.txt": keepHash}, RubricItem{Target: "absent.txt"}); pass {
		t.Fatal("missing file in runDir must fail file_unchanged")
	}
}

func TestSkillRubricLimitsGlobAndHashEdges(t *testing.T) {
	runDir := t.TempDir()
	baseDir := t.TempDir()
	nested := filepath.Join(runDir, "reports", "sub")
	if err := fileutil.MkdirAll(nested, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(nested, "note.md"), []byte("line1\nline2\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(runDir, "keep.txt"), []byte("same"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}

	// evalNewFileMatching, evalLineLimit, evalWordLimit, ComputeDirectoryHashes, countLines, matchesFilePattern.
	if pass, _ := evalNewFileMatching(runDir, baseDir, nil, RubricItem{Target: "*.md"}); !pass {
		t.Fatal("new_file_matching should fall back to Target and match note.md")
	}
	if pass, _ := evalNewFileMatching(runDir, baseDir, nil, RubricItem{}); pass {
		t.Fatal("empty pattern and target must fail new_file_matching")
	}
	if pass, _ := evalNewFileMatching(filepath.Join(runDir, "nope"), baseDir, nil, RubricItem{Pattern: "*.md"}); pass {
		t.Fatal("missing runDir must fail new_file_matching")
	}
	if pass, _ := evalLineLimit(runDir, RubricItem{MaxLines: 0, Target: "keep.txt"}); pass {
		t.Fatal("zero max_lines must fail")
	}
	if pass, _ := evalLineLimit(filepath.Join(runDir, "nope"), RubricItem{MaxLines: 5, Target: "*.md"}); pass {
		t.Fatal("missing runDir must fail line_limit")
	}
	if pass, _ := evalLineLimit(runDir, RubricItem{MaxLines: 5, Target: "*.none"}); pass {
		t.Fatal("no matching files must fail line_limit")
	}
	if pass, _ := evalWordLimit(runDir, RubricItem{MaxWords: 0, Target: "keep.txt"}); pass {
		t.Fatal("zero max_words must fail")
	}
	if pass, _ := evalWordLimit(filepath.Join(runDir, "nope"), RubricItem{MaxWords: 5, Target: "*.md"}); pass {
		t.Fatal("missing runDir must fail word_limit")
	}
	if pass, _ := evalWordLimit(runDir, RubricItem{MaxWords: 5, Target: "*.none"}); pass {
		t.Fatal("no matching files must fail word_limit")
	}
	if files, err := resolveRunFiles(runDir, ""); err != nil || len(files) < 2 {
		t.Fatalf("resolveRunFiles empty target = %v, err=%v", files, err)
	}
	if matchesFilePattern("a/b.md", " ") || !matchesFilePattern("reports/sub/note.md", "reports/**/note.md") || !matchesFilePattern("reports/sub/note.md", "**/sub/note.md") {
		t.Fatal("unexpected matchesFilePattern results")
	}
	if countLines("") != 0 || countLines("\n") != 0 || countLines("a\nb\n") != 2 {
		t.Fatal("unexpected countLines results")
	}
	if _, err := HashFileSHA256(filepath.Join(runDir, "missing")); err == nil {
		t.Fatal("HashFileSHA256 missing file must fail")
	}
	if hashes, err := ComputeDirectoryHashes(" ", nil); err != nil || len(hashes) != 0 {
		t.Fatalf("empty dir hashes = %v, err=%v", hashes, err)
	}
	if _, err := ComputeDirectoryHashes(filepath.Join(runDir, "missing"), nil); err == nil {
		t.Fatal("missing dir ComputeDirectoryHashes must fail")
	}
	if _, err := ComputeDirectoryHashes(runDir, []string{"no-such-file.txt"}); err == nil {
		t.Fatal("missing explicit file ComputeDirectoryHashes must fail")
	}
}

func TestEngineFastPathAndThresholdBoundaries(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	eng := NewEngine(root)
	if _, err := eng.Execute(ctx, nil, ""); err == nil {
		t.Fatal("nil template must fail")
	}
	if hasProseOrFileRules(nil) {
		t.Fatal("hasProseOrFileRules(nil) must be false")
	}
	if v := eng.evaluateProseAndFileRules(nil, "", nil); len(v) != 0 {
		t.Fatalf("nil template prose violations = %v", v)
	}
	if _, err := eng.Execute(ctx, &EvalTemplate{TemplateID: "T0", FastPath: FastPathSpec{Rules: []string{RuleNoRawOSCalls}}}, ""); err == nil {
		t.Fatal("no target files must fail")
	}

	// Write a valid markdown file and a broken Go syntax file.
	if err := fileutil.WriteFile(filepath.Join(root, "doc.md"), []byte("line one\nline two\nline three\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(root, "broken.go"), []byte("package broken\nfunc ({"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	baseDir := filepath.Join(root, "base")
	if err := fileutil.MkdirAll(baseDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(baseDir, "doc.md"), []byte("line one\nline two\nline three\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	docHash, err := HashFileSHA256(filepath.Join(root, "doc.md"))
	if err != nil {
		t.Fatal(err)
	}

	tmpl := &EvalTemplate{
		TemplateID: "T-EDGE",
		Target:     TargetSpec{Patterns: []string{"*.md", "*.go"}, BaselineDir: "base"},
		Dimensions: map[string]DimensionSpec{
			"SYNTAX": {Weight: 0.5, Threshold: 4.9},
			"PROSE":  {Weight: 0.5, Threshold: 4.9},
		},
		FastPath: FastPathSpec{
			Rules: []string{
				"malformed_without_colon",
				"unsupported_kind:foo",
				"text_present:",
				"text_absent:",
				"line_limit:notanint",
				"line_limit:1",
				"word_limit:0",
				"word_limit:1",
				"new_file_matching:*.md",
				"new_file_matching:*.missing",
				"file_unchanged:doc.md:" + docHash,
				"file_unchanged:doc.md:deadbeef",
			},
		},
	}
	res, err := eng.Execute(ctx, tmpl, "")
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.Passed || len(res.Violations) < 8 {
		t.Fatalf("expected failed evaluation with multiple violations, got passed=%v count=%d", res.Passed, len(res.Violations))
	}

	// Zero-weight dimensions fallback + score clamping + absolute BaselineDir + single file override.
	zeroTmpl := &EvalTemplate{
		TemplateID: "T-ZERO",
		Target:     TargetSpec{BaselineDir: baseDir},
		RubricItems: []RubricItem{
			{ID: "r1", CheckType: CheckTypeTextPresent, Pattern: "nope", Target: "doc.md"},
		},
		Dimensions: map[string]DimensionSpec{
			"DIM": {Weight: 0, Threshold: 1.0},
		},
	}
	res2, err := eng.Execute(ctx, zeroTmpl, "doc.md")
	if err != nil || res2.Passed {
		t.Fatalf("zero-weight execute = %+v, err=%v", res2, err)
	}
	// Clamp to minDiamondScore with many warnings and blockers.
	manyViol := &EvalResult{DimensionScores: make(map[string]float64)}
	for i := 0; i < 25; i++ {
		manyViol.Violations = append(manyViol.Violations, Violation{Rule: "DIM", Severity: "warning"})
	}
	computeEvalScores(&EvalTemplate{Dimensions: map[string]DimensionSpec{"DIM": {Weight: 1.0}}}, manyViol)
	if manyViol.DimensionScores["DIM"] != minDiamondScore {
		t.Fatalf("expected clamped dimension score, got %v", manyViol.DimensionScores["DIM"])
	}
	manyNoWeight := &EvalResult{DimensionScores: make(map[string]float64), Violations: manyViol.Violations}
	computeEvalScores(&EvalTemplate{}, manyNoWeight)
	if manyNoWeight.CompositeScore != minDiamondScore {
		t.Fatalf("expected clamped composite score, got %v", manyNoWeight.CompositeScore)
	}
}

func TestLLMScrutinyEdgeCasesAndDiscovery(t *testing.T) {
	parser := NewLLMScrutinyParser()
	jsonl := strings.Join([]string{
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"ERROR","created_at":"bad-ts","tool_calls":[{"name":"invoke_subagent","args":{"Model":"claude-sonnet"}}]}`,
		`{corrupt-json-line`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","status":"OK","tool_calls":"not-an-array"}`,
		`{"step_index":3,"type":"PLANNER_RESPONSE","status":"OK","tool_calls":[{"name":"run_cmd","args":"not-a-map"}]}`,
		`{"step_index":4,"type":"TOOL_RESULT","content":"failed with error: boom"}`,
		`{"step_index":5,"type":"PLANNER_RESPONSE","status":"OK","content":"trailing"}`,
	}, "\n")
	interactions, err := parser.ParseTranscriptJSONL(strings.NewReader(jsonl), "transcript-test.jsonl")
	if err != nil || len(interactions) != 4 {
		t.Fatalf("parsed interactions = %d, err=%v", len(interactions), err)
	}
	if interactions[0].Model != "claude-sonnet" || interactions[0].Outcome != OutcomeSyntaxErr {
		t.Fatalf("first interaction = %+v", interactions[0])
	}
	if interactions[2].Outcome != OutcomeFailure || interactions[2].ToolCalls[0].Successful {
		t.Fatalf("third interaction = %+v", interactions[2])
	}

	traceLog := strings.Join([]string{
		"preamble before session",
		"========== [Session: S-1] ==========",
		"channel: markdown-recovered-dropped",
		"========== [Session: S-2] ==========",
		"channel: empty",
	}, "\n")
	traceItems, err := parser.ParseLLMTraceLog(strings.NewReader(traceLog), "llm-trace-1.log")
	if err != nil || len(traceItems) != 2 {
		t.Fatalf("trace interactions = %d, err=%v", len(traceItems), err)
	}
	if traceItems[0].Outcome != OutcomeFailure || traceItems[1].Outcome != OutcomeFailure {
		t.Fatalf("expected both trace sessions to fail: %+v", traceItems)
	}

	// Evaluator: empty model name + tie-breaking on CompositeScore by TotalInteractions + formatting with ScannedLocations.
	evalr := NewScrutinyEvaluator()
	rep := evalr.Evaluate([]LLMInteraction{
		{Model: "", Outcome: OutcomeSuccess},
		{Model: "model-b", Outcome: OutcomeSuccess},
		{Model: "model-b", Outcome: OutcomeSuccess},
	})
	if len(rep.Rankings) != 2 || rep.Rankings[0].Model != "model-b" || rep.Rankings[1].Model != "unknown-model" {
		t.Fatalf("unexpected tie-break rankings: %+v", rep.Rankings)
	}
	rep.ScannedLocations = []ScannedLocation{{Path: "/tmp/logs", Scope: "project", LogsFound: 1}}
	if tbl := FormatTable(rep); !strings.Contains(tbl, "Scanned Locations") {
		t.Fatalf("FormatTable missing Scanned Locations: %s", tbl)
	}
	if md := FormatMarkdown(rep); !strings.Contains(md, "Scanned Locations") {
		t.Fatalf("FormatMarkdown missing Scanned Locations: %s", md)
	}

	// DiscoverLogsDetailed: missing dir, old file skipped by since, and hermetic includeUserLogs.
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	brainDir := filepath.Join(fakeHome, ".gemini", "antigravity-cli", "brain")
	if err := fileutil.MkdirAll(brainDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	oldLog := filepath.Join(brainDir, "transcript-old.jsonl")
	if err := fileutil.WriteFile(oldLog, []byte("{}\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(oldLog, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(brainDir, "transcript-new.jsonl"), []byte("{}\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	found, locs, err := DiscoverLogsDetailed(filepath.Join(fakeHome, "missing-base"), time.Hour, true)
	if err != nil || len(found) != 1 || len(locs) != 2 {
		t.Fatalf("DiscoverLogsDetailed = found:%v locs:%v err:%v", found, locs, err)
	}
}
