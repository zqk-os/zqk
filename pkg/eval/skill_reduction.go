package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

// Reduction recommendation classifications.
const (
	RecommendationKeepOrReduce             = "keep_or_reduce"
	RecommendationRemoveOrOutputContract   = "candidate_for_removal_or_output_contract"
	RecommendationAcceptReduction          = "accept_reduction"
	RecommendationRejectCriticalFailure    = "reject_critical_failure"
	RecommendationRejectHeldOutRegression  = "reject_held_out_regression"
	RecommendationRejectAmbiguityIncreased = "reject_ambiguity_increased"
	RecommendationRejectNoHeldOutScenarios = "reject_no_held_out_scenarios"
)

// MovedRubricItem records a rubric item whose pass rate changed between baseline and with_skill.
type MovedRubricItem struct {
	ScenarioID        string  `json:"scenario_id" yaml:"scenario_id"`
	ItemID            string  `json:"item_id" yaml:"item_id"`
	Critical          bool    `json:"critical" yaml:"critical"`
	BaselinePassRate  float64 `json:"baseline_pass_rate" yaml:"baseline_pass_rate"`
	WithSkillPassRate float64 `json:"with_skill_pass_rate" yaml:"with_skill_pass_rate"`
	Delta             float64 `json:"delta" yaml:"delta"`
}

// SkillSizeEffectRecord captures size cost and behavioral effect for a single skill.
type SkillSizeEffectRecord struct {
	SkillID                    string   `json:"skill_id" yaml:"skill_id"`
	Words                      int      `json:"words" yaml:"words"`
	EstimatedTokens            int      `json:"estimated_tokens" yaml:"estimated_tokens"`
	ItemsMoved                 []string `json:"items_moved,omitempty" yaml:"items_moved,omitempty"`
	ItemsMovedCount            int      `json:"items_moved_count" yaml:"items_moved_count"`
	TokensPerMovedItem         float64  `json:"tokens_per_moved_item" yaml:"tokens_per_moved_item"`
	CostlyLowEffect            bool     `json:"costly_low_effect" yaml:"costly_low_effect"`
	RemovalOrContractCandidate bool     `json:"removal_or_contract_candidate" yaml:"removal_or_contract_candidate"`
}

// BaselineProbeReport summarizes a first-class baseline vs with_skill probe.
type BaselineProbeReport struct {
	SkillID                    string                `json:"skill_id" yaml:"skill_id"`
	SkillTextHash              string                `json:"skill_text_hash" yaml:"skill_text_hash"`
	BaselinePassRate           float64               `json:"baseline_pass_rate" yaml:"baseline_pass_rate"`
	WithSkillPassRate          float64               `json:"with_skill_pass_rate" yaml:"with_skill_pass_rate"`
	MovedItems                 []MovedRubricItem     `json:"moved_items,omitempty" yaml:"moved_items,omitempty"`
	RegressedItems             []MovedRubricItem     `json:"regressed_items,omitempty" yaml:"regressed_items,omitempty"`
	RemovalOrContractCandidate bool                  `json:"removal_or_contract_candidate" yaml:"removal_or_contract_candidate"`
	Recommendation             string                `json:"recommendation" yaml:"recommendation"`
	SizeEffect                 SkillSizeEffectRecord `json:"size_effect" yaml:"size_effect"`
	Rows                       []EvalResultRow       `json:"rows,omitempty" yaml:"rows,omitempty"`
}

// AmbiguousItem identifies a rubric item whose run-to-run disagreement increased under a shortened text.
type AmbiguousItem struct {
	ScenarioID            string  `json:"scenario_id" yaml:"scenario_id"`
	ItemID                string  `json:"item_id" yaml:"item_id"`
	OriginalDisagreement  float64 `json:"original_disagreement" yaml:"original_disagreement"`
	CandidateDisagreement float64 `json:"candidate_disagreement" yaml:"candidate_disagreement"`
	OriginalVariance      float64 `json:"original_variance" yaml:"original_variance"`
	CandidateVariance     float64 `json:"candidate_variance" yaml:"candidate_variance"`
}

// AmbiguityCheckReport measures run-to-run item disagreement/variance across repeated runs.
type AmbiguityCheckReport struct {
	RepeatsEvaluated      int             `json:"repeats_evaluated" yaml:"repeats_evaluated"`
	OriginalDisagreement  float64         `json:"original_disagreement" yaml:"original_disagreement"`
	CandidateDisagreement float64         `json:"candidate_disagreement" yaml:"candidate_disagreement"`
	OriginalMeanVariance  float64         `json:"original_mean_variance" yaml:"original_mean_variance"`
	CandidateMeanVariance float64         `json:"candidate_mean_variance" yaml:"candidate_mean_variance"`
	AmbiguityFlagged      bool            `json:"ambiguity_flagged" yaml:"ambiguity_flagged"`
	UnstableItems         []AmbiguousItem `json:"unstable_items,omitempty" yaml:"unstable_items,omitempty"`
	Summary               string          `json:"summary" yaml:"summary"`
}

// SkillTextSnapshot preserves a versioned, recoverable copy of a skill's earlier text before reduction.
type SkillTextSnapshot struct {
	SnapshotID      string `json:"snapshot_id" yaml:"snapshot_id"`
	SkillID         string `json:"skill_id" yaml:"skill_id"`
	Version         int    `json:"version" yaml:"version"`
	TextHash        string `json:"text_hash" yaml:"text_hash"`
	WordCount       int    `json:"word_count" yaml:"word_count"`
	EstimatedTokens int    `json:"estimated_tokens" yaml:"estimated_tokens"`
	RecoverablePath string `json:"recoverable_path" yaml:"recoverable_path"`
	CreatedAt       string `json:"created_at" yaml:"created_at"`
}

// SkillReductionInput configures a skill reduction evaluation.
type SkillReductionInput struct {
	ProjectRoot      string
	SkillID          string
	OriginalText     string
	CandidateText    string
	Imported         bool
	Force            bool
	RequireRunRecord bool
	ScenarioSet      *EvalScenarioSet
	RunsDir          string
	Repeats          int
	SaveSnapshot     bool
	Runner           ScenarioRunner
}

// SkillReductionResult records the outcome, held-out verification, ambiguity check, snapshot, and size savings.
type SkillReductionResult struct {
	SkillID                 string                `json:"skill_id" yaml:"skill_id"`
	Accepted                bool                  `json:"accepted" yaml:"accepted"`
	Recommendation          string                `json:"recommendation" yaml:"recommendation"`
	Reasons                 []string              `json:"reasons,omitempty" yaml:"reasons,omitempty"`
	Warnings                []string              `json:"warnings,omitempty" yaml:"warnings,omitempty"`
	OriginalWords           int                   `json:"original_words" yaml:"original_words"`
	CandidateWords          int                   `json:"candidate_words" yaml:"candidate_words"`
	WordsSaved              int                   `json:"words_saved" yaml:"words_saved"`
	OriginalTokens          int                   `json:"original_tokens" yaml:"original_tokens"`
	CandidateTokens         int                   `json:"candidate_tokens" yaml:"candidate_tokens"`
	TokensSaved             int                   `json:"tokens_saved" yaml:"tokens_saved"`
	OriginalHash            string                `json:"original_hash" yaml:"original_hash"`
	CandidateHash           string                `json:"candidate_hash" yaml:"candidate_hash"`
	HeldOutScenariosCount   int                   `json:"held_out_scenarios_count" yaml:"held_out_scenarios_count"`
	OriginalHeldOutPassRate float64               `json:"original_held_out_pass_rate" yaml:"original_held_out_pass_rate"`
	CandidateHeldOutRate    float64               `json:"candidate_held_out_pass_rate" yaml:"candidate_held_out_pass_rate"`
	CandidateCriticalFails  int                   `json:"candidate_critical_failures" yaml:"candidate_critical_failures"`
	BaselineProbe           *BaselineProbeReport  `json:"baseline_probe,omitempty" yaml:"baseline_probe,omitempty"`
	Ambiguity               *AmbiguityCheckReport `json:"ambiguity_check,omitempty" yaml:"ambiguity_check,omitempty"`
	PreservedSnapshot       *SkillTextSnapshot    `json:"preserved_snapshot,omitempty" yaml:"preserved_snapshot,omitempty"`
	SizeEffect              SkillSizeEffectRecord `json:"size_effect" yaml:"size_effect"`
	EvaluatedAt             string                `json:"evaluated_at" yaml:"evaluated_at"`
}

// ComputeSkillSizeEffect computes words, estimated tokens, moved items, and low-effect flagging for a skill.
func ComputeSkillSizeEffect(skillID, skillText string, movedItems []MovedRubricItem) SkillSizeEffectRecord {
	words := len(strings.Fields(skillText))
	tokens := EstimateTokens(skillText)
	itemIDs := make([]string, 0, len(movedItems))
	for _, m := range movedItems {
		itemIDs = append(itemIDs, fmt.Sprintf("%s:%s", m.ScenarioID, m.ItemID))
	}
	sort.Strings(itemIDs)

	count := len(itemIDs)
	tokensPerItem := 0.0
	if count > 0 {
		tokensPerItem = math.Round((float64(tokens)/float64(count))*100) / 100
	}
	removalCandidate := count == 0
	costlyLowEffect := removalCandidate || tokensPerItem >= 200.0

	return SkillSizeEffectRecord{
		SkillID:                    skillID,
		Words:                      words,
		EstimatedTokens:            tokens,
		ItemsMoved:                 itemIDs,
		ItemsMovedCount:            count,
		TokensPerMovedItem:         tokensPerItem,
		CostlyLowEffect:            costlyLowEffect,
		RemovalOrContractCandidate: removalCandidate,
	}
}

// AnalyzeBaselineProbe computes which rubric items moved between baseline rows and with_skill rows.
func AnalyzeBaselineProbe(skillID, skillText string, baselineRows, withSkillRows []EvalResultRow) BaselineProbeReport {
	baseRate := computeRowPassRate(baselineRows)
	skillRate := computeRowPassRate(withSkillRows)
	diffs, paired := compareArmItemResults(baselineRows, withSkillRows)
	if paired < 0 {
		diffs = nil
	}

	var moved, regressed []MovedRubricItem
	for _, d := range diffs {
		item := MovedRubricItem{
			ScenarioID:        d.ScenarioID,
			ItemID:            d.ItemID,
			Critical:          d.Critical,
			BaselinePassRate:  d.OriginalPassRate,
			WithSkillPassRate: d.KernelPassRate,
			Delta:             d.Delta,
		}
		if d.Delta > 0 {
			moved = append(moved, item)
		} else if d.Delta < 0 {
			regressed = append(regressed, item)
		}
	}

	sizeEffect := ComputeSkillSizeEffect(skillID, skillText, moved)
	rec := RecommendationKeepOrReduce
	if len(moved) == 0 {
		rec = RecommendationRemoveOrOutputContract
	}

	return BaselineProbeReport{
		SkillID:                    skillID,
		SkillTextHash:              HashSkillText(skillText),
		BaselinePassRate:           baseRate,
		WithSkillPassRate:          skillRate,
		MovedItems:                 moved,
		RegressedItems:             regressed,
		RemovalOrContractCandidate: len(moved) == 0,
		Recommendation:             rec,
		SizeEffect:                 sizeEffect,
		Rows:                       append(append([]EvalResultRow(nil), baselineRows...), withSkillRows...),
	}
}

// RunBaselineProbe executes the baseline arm (no skill) and the skill_text arm across scenarios
// and reports which rubric items the skill actually moves.
func RunBaselineProbe(
	ctx context.Context,
	skillID, skillText string,
	set *EvalScenarioSet,
	runsDir string,
	runner ScenarioRunner,
) (*BaselineProbeReport, error) {
	if set == nil || len(set.Scenarios) == 0 {
		return nil, errfmt.Errorf("scenario set with at least one scenario is required for baseline probe")
	}
	rubricByID := indexScenarioRubrics(set)
	skillHash := HashSkillText(skillText)
	cfg := ParityEvalConfig{RunsDir: runsDir, Runner: runner}

	var baseRows, skillRows []EvalResultRow
	for _, sc := range set.Scenarios {
		rubric, ok := resolveScenarioRubric(sc, rubricByID)
		if !ok {
			return nil, formatUnknownRubricError("scenario", sc.ID, sc.RubricID, rubricByID)
		}
		fixturesDir := resolveScenarioFixturesDir(set, sc)
		baselineHashes, err := ComputeDirectoryHashes(fixturesDir, sc.ProtectedFiles)
		if err != nil {
			return nil, errfmt.Errorf("scenario %s baseline hash error: %w", sc.ID, err)
		}

		for _, arm := range []EvalArm{EvalArmBaseline, EvalArmSkillText} {
			prompt := ""
			hash := ""
			if arm == EvalArmSkillText {
				prompt = skillText
				hash = skillHash
			}
			var (
				runDir  string
				cleanup func()
				runErr  error
			)
			if strings.TrimSpace(runsDir) != "" {
				runDir, cleanup, runErr = prepareBaselineProbeRunsDir(ctx, arm, sc, fixturesDir, skillID, prompt, cfg)
			} else {
				runDir, cleanup, runErr = prepareArmRunDir(ctx, arm, sc, fixturesDir, skillID, "agent_skill", prompt, cfg, 0)
			}
			if runErr != nil {
				return nil, runErr
			}
			gradeReport, gradeErr := GradeRunBlind(BlindGradeRequest{
				RunDir:         runDir,
				BaselineDir:    fixturesDir,
				BaselineHashes: baselineHashes,
				ScenarioID:     sc.ID,
				Rubric:         rubric,
			})
			if cleanup != nil {
				cleanup()
			}
			if gradeErr != nil {
				return nil, errfmt.Errorf("baseline probe grading failed for %s/%s: %w", sc.ID, arm, gradeErr)
			}
			rows := AttachRunMetadata(gradeReport, 1, arm, generateRunID(string(arm), sc.ID), hash)
			if arm == EvalArmBaseline {
				baseRows = append(baseRows, rows...)
			} else {
				skillRows = append(skillRows, rows...)
			}
		}
	}

	report := AnalyzeBaselineProbe(skillID, skillText, baseRows, skillRows)
	return &report, nil
}

// prepareBaselineProbeRunsDir resolves pre-executed --runs-dir folders for RunBaselineProbe,
// preferring the 1-based run-1 layout produced by `eval harness` and falling back to a flat
// base folder only when it contains actual run artifacts (failing closed on empty/partial dirs).
func prepareBaselineProbeRunsDir(
	ctx context.Context,
	arm EvalArm,
	sc EvalScenario,
	fixturesDir, skillID, prompt string,
	cfg ParityEvalConfig,
) (string, func(), error) {
	if runDir, cleanup, err := prepareArmRunDir(ctx, arm, sc, fixturesDir, skillID, "agent_skill", prompt, cfg, 1); err == nil {
		return runDir, cleanup, nil
	}
	baseDir, cleanup, baseErr := prepareArmRunDir(ctx, arm, sc, fixturesDir, skillID, "agent_skill", prompt, cfg, 0)
	if baseErr != nil {
		return "", nil, errfmt.Errorf("missing run-1 or base folder for %s/%s in --runs-dir %s", arm, sc.ID, cfg.RunsDir)
	}
	files, listErr := listRelativeFiles(baseDir)
	if listErr != nil {
		return "", nil, errfmt.Errorf("failed to inspect run folder %s: %w", baseDir, listErr)
	}
	if len(files) == 0 {
		return "", nil, errfmt.Errorf("empty run folder %s for %s/%s (missing run-1 or run artifacts)", baseDir, arm, sc.ID)
	}
	return baseDir, cleanup, nil
}

// CheckRunAmbiguity measures run-to-run item disagreement and Bernoulli variance across repeated runs
// and flags shortened candidate text whose disagreement exceeds the longer original text's disagreement.
func CheckRunAmbiguity(originalRows, candidateRows []EvalResultRow) AmbiguityCheckReport {
	origStats, origRepeats := computeItemDisagreement(originalRows)
	candStats, candRepeats := computeItemDisagreement(candidateRows)

	repeats := origRepeats
	if candRepeats > repeats {
		repeats = candRepeats
	}

	origDisagree, origVar := meanDisagreementAndVariance(origStats)
	candDisagree, candVar := meanDisagreementAndVariance(candStats)

	keys := make(map[itemKey]bool)
	for k := range origStats {
		keys[k] = true
	}
	for k := range candStats {
		keys[k] = true
	}
	sortedKeys := sortedItemKeys(keys)

	var unstable []AmbiguousItem
	for _, k := range sortedKeys {
		o := origStats[k]
		c := candStats[k]
		if c.disagreement > o.disagreement+1e-9 || c.variance > o.variance+1e-9 {
			unstable = append(unstable, AmbiguousItem{
				ScenarioID:            k.scenarioID,
				ItemID:                k.itemID,
				OriginalDisagreement:  o.disagreement,
				CandidateDisagreement: c.disagreement,
				OriginalVariance:      o.variance,
				CandidateVariance:     c.variance,
			})
		}
	}

	flagged := candDisagree > origDisagree+1e-9 || candVar > origVar+1e-9 || len(unstable) > 0
	summary := "candidate run-to-run agreement matches or improves on original text"
	if flagged {
		summary = fmt.Sprintf(
			"shortened text increased run-to-run disagreement (%.3f vs %.3f across %d unstable item(s)); instruction may have become unclear",
			candDisagree, origDisagree, len(unstable),
		)
	}

	return AmbiguityCheckReport{
		RepeatsEvaluated:      repeats,
		OriginalDisagreement:  origDisagree,
		CandidateDisagreement: candDisagree,
		OriginalMeanVariance:  origVar,
		CandidateMeanVariance: candVar,
		AmbiguityFlagged:      flagged,
		UnstableItems:         unstable,
		Summary:               summary,
	}
}

type disagreementStat struct {
	runs         int
	disagreement float64
	variance     float64
}

func computeItemDisagreement(rows []EvalResultRow) (map[itemKey]disagreementStat, int) {
	type counts struct {
		pass  int
		total int
	}
	byItem := make(map[itemKey]*counts)
	maxRuns := 0
	for _, r := range rows {
		k := itemKey{scenarioID: r.ScenarioID, itemID: r.ItemID}
		c := byItem[k]
		if c == nil {
			c = &counts{}
			byItem[k] = c
		}
		c.total++
		if r.Pass {
			c.pass++
		}
		if c.total > maxRuns {
			maxRuns = c.total
		}
	}

	out := make(map[itemKey]disagreementStat, len(byItem))
	for k, c := range byItem {
		if c.total <= 1 {
			out[k] = disagreementStat{runs: c.total}
			continue
		}
		p := float64(c.pass) / float64(c.total)
		maj := p
		if 1.0-p > maj {
			maj = 1.0 - p
		}
		out[k] = disagreementStat{
			runs:         c.total,
			disagreement: 1.0 - maj,
			variance:     p * (1.0 - p),
		}
	}
	return out, maxRuns
}

func meanDisagreementAndVariance(stats map[itemKey]disagreementStat) (float64, float64) {
	if len(stats) == 0 {
		return 0, 0
	}
	var sumD, sumV float64
	for _, s := range stats {
		sumD += s.disagreement
		sumV += s.variance
	}
	n := float64(len(stats))
	return sumD / n, sumV / n
}

func validateReductionInput(input SkillReductionInput) error {
	if strings.TrimSpace(input.SkillID) == "" {
		return errfmt.Errorf("skill_id is required for skill reduction")
	}
	if strings.TrimSpace(input.OriginalText) == "" {
		return errfmt.Errorf("original skill text is required")
	}
	if input.ScenarioSet == nil || len(input.ScenarioSet.Scenarios) == 0 {
		return errfmt.Errorf("scenario set with at least one scenario is required")
	}
	return CheckParityGate(input.ProjectRoot, input.SkillID, input.Imported, input.Force)
}

func collectHeldOutScenarios(scenarios []EvalScenario) []EvalScenario {
	var heldOut []EvalScenario
	for _, sc := range scenarios {
		if sc.HeldOut {
			heldOut = append(heldOut, sc)
		}
	}
	return heldOut
}

func applyReductionAcceptanceGates(res *SkillReductionResult, heldOutCount int) {
	switch {
	case res.CandidateCriticalFails > 0:
		res.Accepted = false
		res.Recommendation = RecommendationRejectCriticalFailure
		res.Reasons = append(res.Reasons, fmt.Sprintf("candidate failed %d critical rubric item(s) on held-out scenarios", res.CandidateCriticalFails))
	case res.CandidateHeldOutRate < res.OriginalHeldOutPassRate-1e-9:
		res.Accepted = false
		res.Recommendation = RecommendationRejectHeldOutRegression
		res.Reasons = append(res.Reasons, fmt.Sprintf("candidate held-out pass rate %.2f regressed below original %.2f", res.CandidateHeldOutRate, res.OriginalHeldOutPassRate))
	case res.Ambiguity != nil && res.Ambiguity.AmbiguityFlagged:
		res.Accepted = false
		res.Recommendation = RecommendationRejectAmbiguityIncreased
		res.Reasons = append(res.Reasons, res.Ambiguity.Summary)
	default:
		res.Accepted = true
		res.Recommendation = RecommendationAcceptReduction
		res.Reasons = append(res.Reasons, fmt.Sprintf("all critical items passed on %d held-out scenario(s) (pass rate %.2f >= %.2f); saved %d words (%d tokens)",
			heldOutCount, res.CandidateHeldOutRate, res.OriginalHeldOutPassRate, res.WordsSaved, res.TokensSaved))
	}
}

// EvaluateSkillReduction enforces the import parity gate, evaluates a shorter candidate skill text
// against held-out scenarios, runs the ambiguity check when repeats >= 2, and preserves a versioned
// recoverable snapshot of the earlier text when the reduction is accepted.
func EvaluateSkillReduction(ctx context.Context, input SkillReductionInput) (*SkillReductionResult, error) {
	if err := validateReductionInput(input); err != nil {
		return nil, err
	}

	var preflightWarnings []string
	if strings.TrimSpace(input.RunsDir) != "" {
		origHash := HashSkillText(input.OriginalText)
		candHash := ""
		if strings.TrimSpace(input.CandidateText) != "" {
			candHash = HashSkillText(input.CandidateText)
		}
		var warnErr error
		preflightWarnings, warnErr = verifyAllRunsDirMetadata(input.RunsDir, input.SkillID, origHash, candHash, input.ScenarioSet, input.RequireRunRecord)
		if warnErr != nil {
			return nil, warnErr
		}
	}

	origWords := len(strings.Fields(input.OriginalText))
	candWords := len(strings.Fields(input.CandidateText))
	if strings.TrimSpace(input.CandidateText) != "" && !input.Force && candWords >= origWords {
		return nil, errfmt.Errorf("candidate skill text (%d words) is not shorter than original (%d words); pass --force to override", candWords, origWords)
	}

	probe, err := RunBaselineProbe(ctx, input.SkillID, input.OriginalText, input.ScenarioSet, input.RunsDir, input.Runner)
	if err != nil {
		return nil, err
	}

	origTokens := EstimateTokens(input.OriginalText)
	candTokens := EstimateTokens(input.CandidateText)

	res := &SkillReductionResult{
		SkillID:         input.SkillID,
		Warnings:        preflightWarnings,
		OriginalWords:   origWords,
		CandidateWords:  candWords,
		WordsSaved:      origWords - candWords,
		OriginalTokens:  origTokens,
		CandidateTokens: candTokens,
		TokensSaved:     origTokens - candTokens,
		OriginalHash:    HashSkillText(input.OriginalText),
		CandidateHash:   HashSkillText(input.CandidateText),
		BaselineProbe:   probe,
		SizeEffect:      probe.SizeEffect,
		EvaluatedAt:     time.Now().UTC().Format(time.RFC3339),
	}

	if strings.TrimSpace(input.CandidateText) == "" {
		res.Recommendation = probe.Recommendation
		return res, nil
	}

	heldOut := collectHeldOutScenarios(input.ScenarioSet.Scenarios)
	res.HeldOutScenariosCount = len(heldOut)
	if len(heldOut) == 0 {
		res.Accepted = false
		res.Recommendation = RecommendationRejectNoHeldOutScenarios
		res.Reasons = append(res.Reasons, "reduction cannot be accepted without at least one held_out scenario")
		return res, nil
	}

	repeats := input.Repeats
	if repeats <= 0 {
		repeats = 1
	}

	origHeldOutRows, candHeldOutRows, err := runHeldOutComparison(ctx, input, heldOut, repeats)
	if err != nil {
		return nil, err
	}

	res.OriginalHeldOutPassRate = computeRowPassRate(origHeldOutRows)
	res.CandidateHeldOutRate = computeRowPassRate(candHeldOutRows)
	res.CandidateCriticalFails = countCriticalFailures(candHeldOutRows)
	if repeats >= 2 {
		amb := CheckRunAmbiguity(origHeldOutRows, candHeldOutRows)
		res.Ambiguity = &amb
	}

	applyReductionAcceptanceGates(res, len(heldOut))

	if res.Accepted && input.SaveSnapshot && strings.TrimSpace(input.ProjectRoot) != "" {
		snap, snapErr := SaveSkillSnapshot(input.ProjectRoot, input.SkillID, input.OriginalText)
		if snapErr != nil {
			return nil, snapErr
		}
		res.PreservedSnapshot = &snap
		if _, recErr := SaveReductionRecord(input.ProjectRoot, *res); recErr != nil {
			return nil, recErr
		}
	}

	return res, nil
}

func runHeldOutComparison(
	ctx context.Context,
	input SkillReductionInput,
	heldOut []EvalScenario,
	repeats int,
) ([]EvalResultRow, []EvalResultRow, error) {
	rubricByID := indexScenarioRubrics(input.ScenarioSet)
	origHash := HashSkillText(input.OriginalText)
	candHash := HashSkillText(input.CandidateText)
	cfg := ParityEvalConfig{RunsDir: input.RunsDir, Runner: input.Runner}

	var origRows, candRows []EvalResultRow
	for _, sc := range heldOut {
		rubric, ok := resolveScenarioRubric(sc, rubricByID)
		if !ok {
			return nil, nil, formatUnknownRubricError("held-out scenario", sc.ID, sc.RubricID, rubricByID)
		}
		fixturesDir := resolveScenarioFixturesDir(input.ScenarioSet, sc)
		baselineHashes, err := ComputeDirectoryHashes(fixturesDir, sc.ProtectedFiles)
		if err != nil {
			return nil, nil, errfmt.Errorf("held-out scenario %s baseline hash error: %w", sc.ID, err)
		}

		for rep := 1; rep <= repeats; rep++ {
			// Original text run
			origDir, origCleanup, err := prepareArmRunDir(ctx, EvalArmSkillText, sc, fixturesDir, input.SkillID, "agent_skill", input.OriginalText, cfg, rep)
			if err != nil {
				return nil, nil, err
			}
			if strings.TrimSpace(input.RunsDir) != "" {
				if _, verifyErr := verifyHarnessRunMetadataHash(origDir, origHash, EvalArmSkillText, sc.ID, rep, input.RequireRunRecord); verifyErr != nil {
					if origCleanup != nil {
						origCleanup()
					}
					return nil, nil, verifyErr
				}
			}
			origGrade, err := GradeRunBlind(BlindGradeRequest{
				RunDir:         origDir,
				BaselineDir:    fixturesDir,
				BaselineHashes: baselineHashes,
				ScenarioID:     sc.ID,
				Rubric:         rubric,
			})
			if origCleanup != nil {
				origCleanup()
			}
			if err != nil {
				return nil, nil, errfmt.Errorf("original held-out grading failed for %s rep %d: %w", sc.ID, rep, err)
			}
			origRows = append(origRows, AttachRunMetadata(origGrade, rep, EvalArmSkillText, generateRunID("orig", sc.ID), origHash)...)

			// Candidate reduced text run (arm label "candidate_reduced" for RunsDir lookup, tagged EvalArmSkillText in metadata)
			candDir, candCleanup, err := prepareArmRunDir(ctx, EvalArm("candidate_reduced"), sc, fixturesDir, input.SkillID, "agent_skill", input.CandidateText, cfg, rep)
			if err != nil {
				return nil, nil, err
			}
			if strings.TrimSpace(input.RunsDir) != "" {
				if _, verifyErr := verifyHarnessRunMetadataHash(candDir, candHash, EvalArmCandidateReduced, sc.ID, rep, input.RequireRunRecord); verifyErr != nil {
					if candCleanup != nil {
						candCleanup()
					}
					return nil, nil, verifyErr
				}
			}
			candGrade, err := GradeRunBlind(BlindGradeRequest{
				RunDir:         candDir,
				BaselineDir:    fixturesDir,
				BaselineHashes: baselineHashes,
				ScenarioID:     sc.ID,
				Rubric:         rubric,
			})
			if candCleanup != nil {
				candCleanup()
			}
			if err != nil {
				return nil, nil, errfmt.Errorf("candidate held-out grading failed for %s rep %d: %w", sc.ID, rep, err)
			}
			candRows = append(candRows, AttachRunMetadata(candGrade, rep, EvalArmSkillText, generateRunID("cand", sc.ID), candHash)...)
		}
	}
	return origRows, candRows, nil
}

func verifyHarnessRunMetadataHash(runDir, expectedHash string, arm EvalArm, scenarioID string, rep int, requireRunRecord bool) (string, error) {
	metaPath := filepath.Join(runDir, DefaultHarnessMetaFile)
	data, err := fileutil.ReadFile(metaPath)
	if err != nil {
		if os.IsNotExist(err) {
			msg := fmt.Sprintf("candidate not verified against what was executed: missing %s for %s/%s (run %d)", metaPath, scenarioID, arm, rep)
			if requireRunRecord {
				return "", errfmt.Errorf("%s", msg)
			}
			return msg, nil
		}
		return "", errfmt.Errorf("failed to read harness metadata %s: %w", metaPath, err)
	}
	var meta HarnessRunMetadata
	if uErr := json.Unmarshal(data, &meta); uErr != nil {
		return "", errfmt.Errorf("failed to parse harness metadata %s: %w", metaPath, uErr)
	}
	if !meta.SkillStaged || strings.TrimSpace(meta.SkillTextHash) == "" {
		return "", errfmt.Errorf("harness run %s/%s (run %d) in %s has no staged skill hash recorded", scenarioID, arm, rep, metaPath)
	}
	if meta.SkillTextHash != expectedHash {
		if arm == EvalArmSkillText {
			return "", errfmt.Errorf("skill hash mismatch for %s/%s (run %d): --skill hash %s does not match executed hash %s in %s; re-run `zqk eval harness` with the current --skill",
				scenarioID, arm, rep, expectedHash, meta.SkillTextHash, metaPath)
		}
		return "", errfmt.Errorf("candidate skill hash mismatch for %s/%s (run %d): --candidate-file hash %s does not match executed hash %s in %s; re-run `zqk eval harness` with the current --candidate-file",
			scenarioID, arm, rep, expectedHash, meta.SkillTextHash, metaPath)
	}
	return "", nil
}

func verifyAllRunsDirMetadata(
	runsDir, skillID, origHash, candHash string,
	set *EvalScenarioSet,
	requireRunRecord bool,
) ([]string, error) {
	if set == nil || strings.TrimSpace(runsDir) == "" {
		return nil, nil
	}
	type armCheck struct {
		arm  EvalArm
		hash string
	}
	checks := []armCheck{{arm: EvalArmSkillText, hash: origHash}}
	if candHash != "" {
		checks = append(checks, armCheck{arm: EvalArmCandidateReduced, hash: candHash})
	}

	var warnings []string
	seenWarnings := make(map[string]bool)
	for _, sc := range set.Scenarios {
		for _, chk := range checks {
			baseDir, ok := resolveExistingScenarioArmDir(runsDir, skillID, chk.arm, sc.ID)
			if !ok {
				continue
			}
			runDirs := discoverRunSubdirs(baseDir)
			if len(runDirs) == 0 {
				w, err := verifyHarnessRunMetadataHash(baseDir, chk.hash, chk.arm, sc.ID, 1, requireRunRecord)
				if err != nil {
					return nil, err
				}
				if w != "" && !seenWarnings[w] {
					seenWarnings[w] = true
					warnings = append(warnings, w)
				}
				continue
			}
			for _, rd := range runDirs {
				w, err := verifyHarnessRunMetadataHash(rd.path, chk.hash, chk.arm, sc.ID, rd.rep, requireRunRecord)
				if err != nil {
					return nil, err
				}
				if w != "" && !seenWarnings[w] {
					seenWarnings[w] = true
					warnings = append(warnings, w)
				}
			}
		}
	}
	return warnings, nil
}

type discoveredRunDir struct {
	rep  int
	path string
}

func resolveExistingScenarioArmDir(runsDir, skillID string, arm EvalArm, scenarioID string) (string, bool) {
	candidates := []string{
		filepath.Join(runsDir, skillID, string(arm), scenarioID),
		filepath.Join(runsDir, string(arm), scenarioID),
	}
	for _, c := range candidates {
		if info, err := fileutil.Stat(c); err == nil && info.IsDir() {
			return c, true
		}
	}
	return "", false
}

func discoverRunSubdirs(baseDir string) []discoveredRunDir {
	entries, err := fileutil.ReadDir(baseDir)
	if err != nil {
		return nil
	}
	var out []discoveredRunDir
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), "run-") {
			continue
		}
		var rep int
		if _, scanErr := fmt.Sscanf(strings.TrimPrefix(e.Name(), "run-"), "%d", &rep); scanErr != nil || rep <= 0 {
			continue
		}
		out = append(out, discoveredRunDir{rep: rep, path: filepath.Join(baseDir, e.Name())})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].rep < out[j].rep })
	return out
}

// SaveSkillSnapshot writes a versioned, recoverable copy of earlier skill text under .zqk/eval/reductions/<skill_id>/snapshots/.
func SaveSkillSnapshot(projectRoot, skillID, text string) (SkillTextSnapshot, error) {
	safeID := sanitizeArtifactID(skillID)
	snapDir := filepath.Join(projectRoot, paths.ProjectDataDir, "eval", "reductions", safeID, "snapshots")
	if err := fileutil.MkdirAll(snapDir, paths.DirPerm755); err != nil {
		return SkillTextSnapshot{}, errfmt.Errorf("failed to create snapshot dir: %w", err)
	}

	version := 1
	if entries, err := fileutil.ReadDir(snapDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
				version++
			}
		}
	}

	hash := HashSkillText(text)
	shortHash := hash
	if len(shortHash) > 12 {
		shortHash = shortHash[:12]
	}
	fileName := fmt.Sprintf("v%03d-%s.md", version, shortHash)
	fullPath := filepath.Join(snapDir, fileName)
	if err := fileutil.WriteFile(fullPath, []byte(text), paths.FilePerm644); err != nil {
		return SkillTextSnapshot{}, errfmt.Errorf("failed to write skill snapshot %s: %w", fullPath, err)
	}

	return SkillTextSnapshot{
		SnapshotID:      fmt.Sprintf("SNAP-%s-v%03d", safeID, version),
		SkillID:         skillID,
		Version:         version,
		TextHash:        hash,
		WordCount:       len(strings.Fields(text)),
		EstimatedTokens: EstimateTokens(text),
		RecoverablePath: fullPath,
		CreatedAt:       time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// RestoreSkillSnapshot recovers the preserved text of a previous skill snapshot by path or hash prefix.
func RestoreSkillSnapshot(projectRoot, skillID, hashOrPath string) (string, error) {
	target := strings.TrimSpace(hashOrPath)
	if target == "" {
		return "", errfmt.Errorf("snapshot hash or path is required")
	}
	if info, err := fileutil.Stat(target); err == nil && !info.IsDir() {
		data, readErr := fileutil.ReadFile(target)
		if readErr != nil {
			return "", readErr
		}
		return string(data), nil
	}

	safeID := sanitizeArtifactID(skillID)
	snapDir := filepath.Join(projectRoot, paths.ProjectDataDir, "eval", "reductions", safeID, "snapshots")
	entries, err := fileutil.ReadDir(snapDir)
	if err != nil {
		return "", errfmt.Errorf("no snapshots found for skill %s: %w", skillID, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if strings.Contains(e.Name(), target) {
			data, readErr := fileutil.ReadFile(filepath.Join(snapDir, e.Name()))
			if readErr != nil {
				return "", readErr
			}
			return string(data), nil
		}
	}
	return "", errfmt.Errorf("snapshot matching %q not found for skill %s", target, skillID)
}

// SaveReductionRecord persists the reduction evidence record under .zqk/eval/reductions/<skill_id>/record.yaml.
func SaveReductionRecord(projectRoot string, rec SkillReductionResult) (string, error) {
	safeID := sanitizeArtifactID(rec.SkillID)
	recPath := filepath.Join(projectRoot, paths.ProjectDataDir, "eval", "reductions", safeID, "record.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(recPath), paths.DirPerm755); err != nil {
		return "", errfmt.Errorf("failed to create reduction record dir: %w", err)
	}
	data, err := yaml.Marshal(rec)
	if err != nil {
		return "", errfmt.Errorf("failed to marshal reduction record: %w", err)
	}
	if err := fileutil.WriteFile(recPath, data, paths.FilePerm644); err != nil {
		return "", errfmt.Errorf("failed to write reduction record %s: %w", recPath, err)
	}
	return recPath, nil
}
