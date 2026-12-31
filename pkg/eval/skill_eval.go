package eval

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

// EvalArm identifies the experimental arm under which a scenario is executed.
type EvalArm string

const (
	// EvalArmBaseline runs the scenario task with no skill instructions and no persona seating.
	EvalArmBaseline EvalArm = "baseline"
	// EvalArmSkillText runs the scenario task with the raw skill instructions injected.
	EvalArmSkillText EvalArm = "skill_text"
	// EvalArmPersonaSeated runs the scenario task with a prepare-context style persona + skill bundle.
	EvalArmPersonaSeated EvalArm = "persona_seated"
)

// AllEvalArms returns the canonical ordered list of evaluation arms.
func AllEvalArms() []EvalArm {
	return []EvalArm{EvalArmBaseline, EvalArmSkillText, EvalArmPersonaSeated}
}

// IsValidEvalArm reports whether arm is one of the canonical evaluation arms.
func IsValidEvalArm(arm EvalArm) bool {
	switch arm {
	case EvalArmBaseline, EvalArmSkillText, EvalArmPersonaSeated:
		return true
	default:
		return false
	}
}

// EvalScenario defines a single evaluation scenario with task, fixtures, protected files, and held-out flag.
type EvalScenario struct {
	ID             string   `yaml:"id" json:"id"`
	Title          string   `yaml:"title" json:"title"`
	Task           string   `yaml:"task" json:"task"`
	FixturesDir    string   `yaml:"fixtures_dir" json:"fixtures_dir"`
	ProtectedFiles []string `yaml:"protected_files" json:"protected_files"`
	HeldOut        bool     `yaml:"held_out" json:"held_out"`
	RubricID       string   `yaml:"rubric_id" json:"rubric_id"`
}

// EvalScenarioSet groups scenarios and optional inline rubrics loaded from a file or directory.
type EvalScenarioSet struct {
	SchemaVersion int            `yaml:"schema_version,omitempty" json:"schema_version,omitempty"`
	Kind          string         `yaml:"kind,omitempty" json:"kind,omitempty"`
	ID            string         `yaml:"id,omitempty" json:"id,omitempty"`
	Title         string         `yaml:"title,omitempty" json:"title,omitempty"`
	BaseDir       string         `yaml:"-" json:"base_dir,omitempty"`
	Scenarios     []EvalScenario `yaml:"scenarios" json:"scenarios"`
	Rubrics       []EvalRubric   `yaml:"rubrics,omitempty" json:"rubrics,omitempty"`
}

// EvalResultRow records one graded rubric item for one run in one iteration, tied to the tested skill text hash.
type EvalResultRow struct {
	Iteration     int     `yaml:"iteration" json:"iteration"`
	ScenarioID    string  `yaml:"scenario_id" json:"scenario_id"`
	Arm           EvalArm `yaml:"arm" json:"arm"`
	RunID         string  `yaml:"run_id" json:"run_id"`
	ItemID        string  `yaml:"item_id" json:"item_id"`
	Pass          bool    `yaml:"pass" json:"pass"`
	Critical      bool    `yaml:"critical" json:"critical"`
	SkillTextHash string  `yaml:"skill_text_hash" json:"skill_text_hash"`
	Detail        string  `yaml:"detail,omitempty" json:"detail,omitempty"`
}

// ArmBundle represents the prompt/context payload assembled for a specific EvalArm.
type ArmBundle struct {
	Arm            EvalArm `json:"arm"`
	ScenarioID     string  `json:"scenario_id"`
	Prompt         string  `json:"prompt"`
	SkillTextHash  string  `json:"skill_text_hash"`
	IncludesSkill  bool    `json:"includes_skill"`
	IncludesSeated bool    `json:"includes_seated"`
}

// HashSkillText returns a deterministic SHA-256 hex digest of normalized skill text.
func HashSkillText(skillText string) string {
	normalized := strings.TrimSpace(strings.ReplaceAll(skillText, "\r\n", "\n"))
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

// BuildArmBundle assembles the execution bundle for baseline, skill_text, or persona_seated arms.
func BuildArmBundle(arm EvalArm, scenario EvalScenario, skillText string, personaContext string) (ArmBundle, error) {
	if !IsValidEvalArm(arm) {
		return ArmBundle{}, errfmt.Errorf("unsupported eval arm %q", arm)
	}
	task := strings.TrimSpace(scenario.Task)
	skillHash := HashSkillText(skillText)

	bundle := ArmBundle{
		Arm:        arm,
		ScenarioID: scenario.ID,
	}

	switch arm {
	case EvalArmBaseline:
		bundle.Prompt = fmt.Sprintf("## Task\n%s\n", task)
	case EvalArmSkillText:
		bundle.SkillTextHash = skillHash
		bundle.IncludesSkill = true
		bundle.Prompt = fmt.Sprintf("## Skill Instructions\n%s\n\n## Task\n%s\n", strings.TrimSpace(skillText), task)
	case EvalArmPersonaSeated:
		bundle.SkillTextHash = skillHash
		bundle.IncludesSkill = true
		bundle.IncludesSeated = true
		var b strings.Builder
		b.WriteString("## Prepared Persona Context\n")
		if trimmed := strings.TrimSpace(personaContext); trimmed != "" {
			b.WriteString(trimmed)
			b.WriteString("\n\n")
		} else {
			b.WriteString("(seated via prepare-context)\n\n")
		}
		b.WriteString("## Skill Instructions\n")
		b.WriteString(strings.TrimSpace(skillText))
		b.WriteString("\n\n## Task\n")
		b.WriteString(task)
		b.WriteString("\n")
		bundle.Prompt = b.String()
	}
	return bundle, nil
}

// PrepareRunFolder copies fixturesDir into destDir for an isolated arm run and returns baseline hashes
// for protectedFiles (or all fixture files when protectedFiles is empty).
func PrepareRunFolder(fixturesDir, destDir string, protectedFiles []string) (map[string]string, error) {
	if strings.TrimSpace(destDir) == "" {
		return nil, errfmt.Errorf("destDir is required")
	}
	if err := fileutil.MkdirAll(destDir, paths.DirPerm755); err != nil {
		return nil, errfmt.Errorf("failed to create run folder %s: %w", destDir, err)
	}
	if strings.TrimSpace(fixturesDir) == "" {
		return map[string]string{}, nil
	}
	files, err := listRelativeFiles(fixturesDir)
	if err != nil {
		return nil, errfmt.Errorf("failed to read fixtures dir %s: %w", fixturesDir, err)
	}
	for _, rel := range files {
		srcPath := filepath.Join(fixturesDir, filepath.FromSlash(rel))
		dstPath := filepath.Join(destDir, filepath.FromSlash(rel))
		if err := fileutil.MkdirAll(filepath.Dir(dstPath), paths.DirPerm755); err != nil {
			return nil, errfmt.Errorf("failed to create parent dir for %s: %w", rel, err)
		}
		data, readErr := fileutil.ReadFile(srcPath)
		if readErr != nil {
			return nil, errfmt.Errorf("failed to read fixture %s: %w", rel, readErr)
		}
		if writeErr := fileutil.WriteFile(dstPath, data, paths.FilePerm644); writeErr != nil {
			return nil, errfmt.Errorf("failed to write fixture %s: %w", rel, writeErr)
		}
	}
	return ComputeDirectoryHashes(fixturesDir, protectedFiles)
}

// FilterScenariosForPhase enforces held-out discipline: held_out scenarios are excluded during
// development phases (finalPhase == false) and included only when finalPhase == true.
func FilterScenariosForPhase(scenarios []EvalScenario, finalPhase bool) []EvalScenario {
	out := make([]EvalScenario, 0, len(scenarios))
	for _, sc := range scenarios {
		if sc.HeldOut && !finalPhase {
			continue
		}
		out = append(out, sc)
	}
	return out
}

func heldOutScenarioIDs(scenarios []EvalScenario) map[string]bool {
	heldOutIDs := make(map[string]bool)
	for _, sc := range scenarios {
		if sc.HeldOut {
			heldOutIDs[sc.ID] = true
		}
	}
	return heldOutIDs
}

// FilterResultRowsForPhase excludes EvalResultRows belonging to held_out scenarios unless finalPhase is true.
func FilterResultRowsForPhase(rows []EvalResultRow, scenarios []EvalScenario, finalPhase bool) []EvalResultRow {
	if finalPhase {
		out := make([]EvalResultRow, len(rows))
		copy(out, rows)
		return out
	}
	heldOutIDs := heldOutScenarioIDs(scenarios)
	out := make([]EvalResultRow, 0, len(rows))
	for _, row := range rows {
		if heldOutIDs[row.ScenarioID] {
			continue
		}
		out = append(out, row)
	}
	return out
}

// ExitReason classifies the outcome of EvaluateExitCriteria.
type ExitReason string

const (
	ExitReasonContinue                     ExitReason = "continue"
	ExitReasonPassed                       ExitReason = "passed"
	ExitReasonCriticalFailure              ExitReason = "critical_failure"
	ExitReasonNoMeasurableGainOverBaseline ExitReason = "no_measurable_gain_over_baseline"
	ExitReasonUnchangedTextStreak          ExitReason = "unchanged_text_streak"
	ExitReasonMaxIterationsReached         ExitReason = "max_iterations_reached"
	ExitReasonMaxTokensReached             ExitReason = "max_tokens_reached"
	ExitReasonHeldOutBelowThreshold        ExitReason = "held_out_below_threshold"
)

// ExitCriteriaConfig configures thresholds and stop-losses for a skill evaluation loop.
type ExitCriteriaConfig struct {
	MinHeldOutPassRate              float64 `yaml:"min_held_out_pass_rate" json:"min_held_out_pass_rate"`
	RequireZeroCriticalFailures     bool    `yaml:"require_zero_critical_failures" json:"require_zero_critical_failures"`
	MinMarginOverBaseline           float64 `yaml:"min_margin_over_baseline" json:"min_margin_over_baseline"`
	UnchangedTextStreakLimit        int     `yaml:"unchanged_text_streak_limit" json:"unchanged_text_streak_limit"`
	MaxIterations                   int     `yaml:"max_iterations" json:"max_iterations"`
	MaxTokens                       int64   `yaml:"max_tokens" json:"max_tokens"`
	BaselineAlreadyPassingThreshold float64 `yaml:"baseline_already_passing_threshold" json:"baseline_already_passing_threshold"`
}

// DefaultExitCriteriaConfig returns sensible default thresholds for skill evaluation loops.
func DefaultExitCriteriaConfig() ExitCriteriaConfig {
	return ExitCriteriaConfig{
		MinHeldOutPassRate:              0.85,
		RequireZeroCriticalFailures:     true,
		MinMarginOverBaseline:           0.10,
		UnchangedTextStreakLimit:        3,
		MaxIterations:                   10,
		MaxTokens:                       500000,
		BaselineAlreadyPassingThreshold: 0.85,
	}
}

// ExitEvaluationInput holds the recorded results and loop state for EvaluateExitCriteria.
type ExitEvaluationInput struct {
	Scenarios        []EvalScenario
	Rows             []EvalResultRow
	CandidateArm     EvalArm
	CurrentIteration int
	TokensUsed       int64
	FinalPhase       bool
	Criteria         ExitCriteriaConfig
}

// ExitEvaluationResult reports whether the evaluation loop should stop, whether the skill is promotable,
// and the exact ExitReason with supporting metrics.
type ExitEvaluationResult struct {
	ShouldExit          bool       `json:"should_exit" yaml:"should_exit"`
	Promotable          bool       `json:"promotable" yaml:"promotable"`
	Reason              ExitReason `json:"reason" yaml:"reason"`
	CandidateArm        EvalArm    `json:"candidate_arm" yaml:"candidate_arm"`
	HeldOutPassRate     float64    `json:"held_out_pass_rate" yaml:"held_out_pass_rate"`
	CandidatePassRate   float64    `json:"candidate_pass_rate" yaml:"candidate_pass_rate"`
	BaselinePassRate    float64    `json:"baseline_pass_rate" yaml:"baseline_pass_rate"`
	MarginOverBaseline  float64    `json:"margin_over_baseline" yaml:"margin_over_baseline"`
	CriticalFailures    int        `json:"critical_failures" yaml:"critical_failures"`
	UnchangedTextStreak int        `json:"unchanged_text_streak" yaml:"unchanged_text_streak"`
	Details             []string   `json:"details,omitempty" yaml:"details,omitempty"`
}

// EvaluateExitCriteria evaluates held-out pass rate, zero critical failures, margin over baseline,
// unchanged text streak, iteration/token stop-losses, and no_measurable_gain_over_baseline.
func EvaluateExitCriteria(input ExitEvaluationInput) ExitEvaluationResult {
	candidateArm := resolveCandidateArm(input.CandidateArm, input.Rows)
	baselineRows, candidateRows, heldOutCandidateRows, heldOutCount := partitionExitRows(input.Scenarios, input.Rows, candidateArm)

	baselinePassRate := computeRowPassRate(baselineRows)
	candidatePassRate := computeRowPassRate(candidateRows)
	heldOutPassRate := candidatePassRate
	if len(heldOutCandidateRows) > 0 {
		heldOutPassRate = computeRowPassRate(heldOutCandidateRows)
	} else if heldOutCount > 0 && input.FinalPhase {
		heldOutPassRate = 0.0
	}

	res := ExitEvaluationResult{
		CandidateArm:        candidateArm,
		HeldOutPassRate:     heldOutPassRate,
		CandidatePassRate:   candidatePassRate,
		BaselinePassRate:    baselinePassRate,
		MarginOverBaseline:  candidatePassRate - baselinePassRate,
		CriticalFailures:    countCriticalFailures(candidateRows),
		UnchangedTextStreak: computeUnchangedTextStreak(candidateRows),
	}

	return applyExitDecision(input, res, len(baselineRows) > 0, len(candidateRows) > 0)
}

func partitionExitRows(scenarios []EvalScenario, rows []EvalResultRow, candidateArm EvalArm) ([]EvalResultRow, []EvalResultRow, []EvalResultRow, int) {
	heldOutIDs := heldOutScenarioIDs(scenarios)
	var baselineRows, candidateRows, heldOutCandidateRows []EvalResultRow
	for _, row := range rows {
		if row.Arm == EvalArmBaseline {
			baselineRows = append(baselineRows, row)
		}
		if row.Arm == candidateArm {
			candidateRows = append(candidateRows, row)
			if heldOutIDs[row.ScenarioID] {
				heldOutCandidateRows = append(heldOutCandidateRows, row)
			}
		}
	}
	return baselineRows, candidateRows, heldOutCandidateRows, len(heldOutIDs)
}

func applyExitDecision(input ExitEvaluationInput, res ExitEvaluationResult, hasBaseline, hasCandidate bool) ExitEvaluationResult {
	cfg := input.Criteria
	baselinePassFloor := cfg.BaselineAlreadyPassingThreshold
	if baselinePassFloor <= 0 {
		baselinePassFloor = cfg.MinHeldOutPassRate
	}

	// 1. Legitimate exit: baseline already passes and candidate provides no measurable gain over baseline.
	if hasBaseline && hasCandidate &&
		res.BaselinePassRate >= baselinePassFloor &&
		res.MarginOverBaseline < cfg.MinMarginOverBaseline {
		res.ShouldExit = true
		res.Promotable = false
		res.Reason = ExitReasonNoMeasurableGainOverBaseline
		res.Details = append(res.Details, fmt.Sprintf(
			"baseline already passes (%.2f >= %.2f) and margin %.2f < required %.2f",
			res.BaselinePassRate, baselinePassFloor, res.MarginOverBaseline, cfg.MinMarginOverBaseline,
		))
		return res
	}

	// 2. Critical failures block promotion across all runs.
	if cfg.RequireZeroCriticalFailures && res.CriticalFailures > 0 {
		res.Promotable = false
		res.Reason = ExitReasonCriticalFailure
		res.Details = append(res.Details, fmt.Sprintf("%d critical rubric failure(s) recorded on arm %s", res.CriticalFailures, res.CandidateArm))
		if input.FinalPhase || hitStopLoss(cfg, input.CurrentIteration, input.TokensUsed, res.UnchangedTextStreak) {
			res.ShouldExit = true
		}
		return res
	}

	// 3. Full promotion criteria satisfied in final phase.
	marginOK := !hasBaseline || res.MarginOverBaseline >= cfg.MinMarginOverBaseline
	heldOutOK := res.HeldOutPassRate >= cfg.MinHeldOutPassRate
	if input.FinalPhase && hasCandidate && heldOutOK && marginOK {
		res.ShouldExit = true
		res.Promotable = true
		res.Reason = ExitReasonPassed
		res.Details = append(res.Details, fmt.Sprintf(
			"held-out pass rate %.2f >= %.2f, 0 critical failures, margin %.2f",
			res.HeldOutPassRate, cfg.MinHeldOutPassRate, res.MarginOverBaseline,
		))
		return res
	}

	// 4. Stop-loss checks: unchanged skill text streak, max iterations, max tokens.
	if cfg.UnchangedTextStreakLimit > 0 && res.UnchangedTextStreak >= cfg.UnchangedTextStreakLimit {
		res.ShouldExit = true
		res.Reason = ExitReasonUnchangedTextStreak
		res.Details = append(res.Details, fmt.Sprintf("skill text unchanged for %d consecutive iterations (limit %d)", res.UnchangedTextStreak, cfg.UnchangedTextStreakLimit))
		return res
	}
	if cfg.MaxIterations > 0 && input.CurrentIteration >= cfg.MaxIterations {
		res.ShouldExit = true
		res.Reason = ExitReasonMaxIterationsReached
		res.Details = append(res.Details, fmt.Sprintf("reached iteration stop-loss %d/%d", input.CurrentIteration, cfg.MaxIterations))
		return res
	}
	if cfg.MaxTokens > 0 && input.TokensUsed >= cfg.MaxTokens {
		res.ShouldExit = true
		res.Reason = ExitReasonMaxTokensReached
		res.Details = append(res.Details, fmt.Sprintf("reached token stop-loss %d/%d", input.TokensUsed, cfg.MaxTokens))
		return res
	}

	// 5. Final phase held-out threshold failure.
	if input.FinalPhase && !heldOutOK {
		res.ShouldExit = true
		res.Reason = ExitReasonHeldOutBelowThreshold
		res.Details = append(res.Details, fmt.Sprintf("held-out pass rate %.2f < required %.2f", res.HeldOutPassRate, cfg.MinHeldOutPassRate))
		return res
	}

	res.Reason = ExitReasonContinue
	return res
}

// LoadScenarioSet loads an EvalScenarioSet from a YAML file or a directory containing scenario YAML files.
func LoadScenarioSet(path string) (*EvalScenarioSet, error) {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return nil, errfmt.Errorf("scenario set path cannot be empty")
	}
	info, err := fileutil.Stat(cleanPath)
	if err != nil {
		return nil, errfmt.Errorf("failed to access scenario set %s: %w", cleanPath, err)
	}
	if !info.IsDir() {
		return loadScenarioSetFile(cleanPath)
	}
	return loadScenarioSetDir(cleanPath)
}

func decodeYAMLStrict(data []byte, dst any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	return dec.Decode(dst)
}

func loadScenarioSetFile(filePath string) (*EvalScenarioSet, error) {
	data, err := fileutil.ReadFile(filePath)
	if err != nil {
		return nil, errfmt.Errorf("failed to read scenario set file %s: %w", filePath, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errfmt.Errorf("scenario set %s contains no scenarios", filePath)
	}
	var set EvalScenarioSet
	setErr := decodeYAMLStrict(data, &set)
	if setErr == nil {
		set.BaseDir = filepath.Dir(filePath)
		if len(set.Scenarios) > 0 {
			return &set, nil
		}
	}
	// Try parsing as a single EvalScenario document when scenarios list is empty or set decode failed on scenario-level keys.
	var single EvalScenario
	if singleErr := decodeYAMLStrict(data, &single); singleErr == nil && strings.TrimSpace(single.ID) != "" {
		return &EvalScenarioSet{
			BaseDir:   filepath.Dir(filePath),
			Scenarios: []EvalScenario{single},
		}, nil
	}
	if setErr != nil {
		return nil, errfmt.Errorf("failed to parse scenario set YAML %s: %w", filePath, setErr)
	}
	return nil, errfmt.Errorf("scenario set %s contains no scenarios", filePath)
}

// ValidateScenarioSet validates scenario-set structure, rubrics, check_types, rubric_id references, and optional runsDir.
func ValidateScenarioSet(set *EvalScenarioSet, runsDir string) error {
	if set == nil || len(set.Scenarios) == 0 {
		return errfmt.Errorf("scenario set must contain at least one scenario")
	}
	seenRubrics := make(map[string]bool, len(set.Rubrics))
	for i := range set.Rubrics {
		r := &set.Rubrics[i]
		if err := ValidateRubric(r); err != nil {
			return err
		}
		if seenRubrics[r.ID] {
			return errfmt.Errorf("scenario set has duplicate rubric id %q", r.ID)
		}
		seenRubrics[r.ID] = true
	}

	rubricByID := indexScenarioRubrics(set)
	seenScenarios := make(map[string]bool, len(set.Scenarios))
	for i, sc := range set.Scenarios {
		if strings.TrimSpace(sc.ID) == "" {
			return errfmt.Errorf("scenario[%d] is missing required key \"id\"", i)
		}
		if seenScenarios[sc.ID] {
			return errfmt.Errorf("scenario set has duplicate scenario id %q", sc.ID)
		}
		seenScenarios[sc.ID] = true
		if _, ok := resolveScenarioRubric(sc, rubricByID); !ok {
			return formatUnknownRubricError("scenario", sc.ID, sc.RubricID, rubricByID)
		}
		if strings.TrimSpace(sc.FixturesDir) != "" {
			fixturesDir := resolveScenarioFixturesDir(set, sc)
			info, err := fileutil.Stat(fixturesDir)
			if err != nil {
				return errfmt.Errorf("scenario %s fixtures_dir %q: %w", sc.ID, fixturesDir, err)
			}
			if !info.IsDir() {
				return errfmt.Errorf("scenario %s fixtures_dir %q must be a directory", sc.ID, fixturesDir)
			}
		}
	}

	if trimmedRuns := strings.TrimSpace(runsDir); trimmedRuns != "" {
		info, err := fileutil.Stat(trimmedRuns)
		if err != nil {
			return errfmt.Errorf("--runs-dir %q: %w", trimmedRuns, err)
		}
		if !info.IsDir() {
			return errfmt.Errorf("--runs-dir %q must be a directory", trimmedRuns)
		}
		if err := validateRunsDirCompleteness(set, trimmedRuns); err != nil {
			return err
		}
	}
	return nil
}

func validateRunsDirCompleteness(set *EvalScenarioSet, runsDir string) error {
	roots := []string{runsDir}
	entries, err := fileutil.ReadDir(runsDir)
	if err != nil {
		return errfmt.Errorf("failed to inspect --runs-dir %q: %w", runsDir, err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if isKnownEvalArmDir(name) {
			continue
		}
		roots = append(roots, filepath.Join(runsDir, name))
	}

	var firstMissing string
	for _, root := range roots {
		missing := findMissingArmScenario(root, set.Scenarios)
		if missing == "" {
			return nil
		}
		if firstMissing == "" {
			firstMissing = missing
		}
	}
	return errfmt.Errorf("--runs-dir %q is incomplete or empty (%s)", runsDir, firstMissing)
}

func isKnownEvalArmDir(name string) bool {
	switch EvalArm(name) {
	case EvalArmBaseline, EvalArmSkillText, EvalArmCandidateReduced,
		EvalArmOriginalPrompt, EvalArmPersonaSeated, EvalArmKernelGraph, EvalArmWithSkill:
		return true
	default:
		return false
	}
}

func findMissingArmScenario(root string, scenarios []EvalScenario) string {
	for _, sc := range scenarios {
		for _, arm := range []EvalArm{EvalArmBaseline, EvalArmSkillText} {
			if !hasValidArmRunFolder(root, arm, sc.ID) {
				return fmt.Sprintf("missing %s/%s (expected run-1/ or populated folder)", arm, sc.ID)
			}
		}
	}
	return ""
}

func hasValidArmRunFolder(root string, arm EvalArm, scenarioID string) bool {
	base := filepath.Join(root, string(arm), scenarioID)
	run1 := filepath.Join(base, "run-1")
	if info, err := fileutil.Stat(run1); err == nil && info.IsDir() {
		return true
	}
	info, err := fileutil.Stat(base)
	if err != nil || !info.IsDir() {
		return false
	}
	files, listErr := listRelativeFiles(base)
	return listErr == nil && len(files) > 0
}

func loadScenarioSetDir(dirPath string) (*EvalScenarioSet, error) {
	// Check for canonical manifest files first.
	for _, candidate := range []string{"scenario_set.yaml", "scenario_set.yml", "scenarios.yaml", "scenarios.yml"} {
		manifestPath := filepath.Join(dirPath, candidate)
		if info, err := fileutil.Stat(manifestPath); err == nil && !info.IsDir() {
			return loadScenarioSetFile(manifestPath)
		}
	}

	entries, err := fileutil.ReadDir(dirPath)
	if err != nil {
		return nil, errfmt.Errorf("failed to list scenario set dir %s: %w", dirPath, err)
	}
	set := &EvalScenarioSet{
		ID:      filepath.Base(dirPath),
		Title:   filepath.Base(dirPath),
		BaseDir: dirPath,
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
			continue
		}
		sub, loadErr := loadScenarioSetFile(filepath.Join(dirPath, name))
		if loadErr != nil {
			return nil, loadErr
		}
		set.Scenarios = append(set.Scenarios, sub.Scenarios...)
		set.Rubrics = append(set.Rubrics, sub.Rubrics...)
	}
	if len(set.Scenarios) == 0 {
		return nil, errfmt.Errorf("scenario set directory %s contains no scenario YAML files", dirPath)
	}
	return set, nil
}

func resolveCandidateArm(explicit EvalArm, rows []EvalResultRow) EvalArm {
	if explicit != "" {
		return explicit
	}
	hasPersona := false
	hasSkillText := false
	for _, r := range rows {
		switch r.Arm {
		case EvalArmPersonaSeated:
			hasPersona = true
		case EvalArmSkillText:
			hasSkillText = true
		}
	}
	if hasPersona {
		return EvalArmPersonaSeated
	}
	if hasSkillText {
		return EvalArmSkillText
	}
	return EvalArmBaseline
}

func computeRowPassRate(rows []EvalResultRow) float64 {
	if len(rows) == 0 {
		return 0.0
	}
	passed := 0
	for _, r := range rows {
		if r.Pass {
			passed++
		}
	}
	return float64(passed) / float64(len(rows))
}

func countCriticalFailures(rows []EvalResultRow) int {
	count := 0
	for _, r := range rows {
		if r.Critical && !r.Pass {
			count++
		}
	}
	return count
}

func computeUnchangedTextStreak(rows []EvalResultRow) int {
	hashByIter := make(map[int]string)
	for _, r := range rows {
		if strings.TrimSpace(r.SkillTextHash) == "" {
			continue
		}
		hashByIter[r.Iteration] = strings.TrimSpace(r.SkillTextHash)
	}
	if len(hashByIter) == 0 {
		return 0
	}
	iters := make([]int, 0, len(hashByIter))
	for it := range hashByIter {
		iters = append(iters, it)
	}
	sort.Ints(iters)
	latestHash := hashByIter[iters[len(iters)-1]]
	streak := 0
	for i := len(iters) - 1; i >= 0; i-- {
		if hashByIter[iters[i]] == latestHash {
			streak++
		} else {
			break
		}
	}
	return streak
}

func hitStopLoss(cfg ExitCriteriaConfig, currentIter int, tokensUsed int64, streak int) bool {
	if cfg.UnchangedTextStreakLimit > 0 && streak >= cfg.UnchangedTextStreakLimit {
		return true
	}
	if cfg.MaxIterations > 0 && currentIter >= cfg.MaxIterations {
		return true
	}
	if cfg.MaxTokens > 0 && tokensUsed >= cfg.MaxTokens {
		return true
	}
	return false
}
