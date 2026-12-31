package eval

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/brand"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
)

// Parity evaluation arms comparing original prompt-driven delivery against kernel graph delivery.
const (
	// EvalArmOriginalPrompt delivers original markdown files as the source host does (following linked skill names).
	EvalArmOriginalPrompt EvalArm = "original_prompt"
	// EvalArmKernelGraph delivers imported agent_skill/persona objects through zqk agent prepare-context.
	EvalArmKernelGraph EvalArm = "kernel_graph"
)

// ParityEvalArms returns the two canonical arms for import parity evaluation.
func ParityEvalArms() []EvalArm {
	return []EvalArm{EvalArmOriginalPrompt, EvalArmKernelGraph}
}

// ParityVerdictStatus classifies the import parity outcome for a skill or persona.
type ParityVerdictStatus string

const (
	// ParityVerdictAtLeastAsGood indicates kernel graph delivery matches or beats original prompt delivery.
	ParityVerdictAtLeastAsGood ParityVerdictStatus = "at_least_as_good"
	// ParityVerdictWorse indicates kernel graph delivery regressed relative to original prompt delivery.
	ParityVerdictWorse ParityVerdictStatus = "worse"
	// ParityVerdictIndistinguishable indicates insufficient sample size or inconclusive evidence to call parity.
	ParityVerdictIndistinguishable ParityVerdictStatus = "indistinguishable"
)

// ParityStatusShown is the gate status string recorded when import parity is demonstrated.
const ParityStatusShown = "parity_shown"

// DeliveryDiffReason classifies why a segment was dropped or added between Arm A and Arm B.
type DeliveryDiffReason string

const (
	DiffReasonLinkedSkillOmitted     DeliveryDiffReason = "linked_skill_omitted"
	DiffReasonLinkedSkillSummarized  DeliveryDiffReason = "linked_skill_summarized"
	DiffReasonDroppedText            DeliveryDiffReason = "dropped_text"
	DiffReasonGenericCodeStepsAdded  DeliveryDiffReason = "generic_code_steps_injected"
	DiffReasonUnrelatedSkillInjected DeliveryDiffReason = "unrelated_skill_injected"
	DiffReasonAddedText              DeliveryDiffReason = "added_text"
)

// OriginalPromptSection represents one markdown file loaded into Arm A (entry file or linked skill).
type OriginalPromptSection struct {
	Name   string `json:"name" yaml:"name"`
	Path   string `json:"path" yaml:"path"`
	IsLink bool   `json:"is_link" yaml:"is_link"`
	Body   string `json:"body" yaml:"body"`
	Words  int    `json:"words" yaml:"words"`
}

// OriginalPromptBundle is the assembled Arm A payload from original prompt-driven markdown files.
type OriginalPromptBundle struct {
	EntryPath     string                  `json:"entry_path" yaml:"entry_path"`
	IncludedFiles []string                `json:"included_files" yaml:"included_files"`
	LinkedSkills  []string                `json:"linked_skills,omitempty" yaml:"linked_skills,omitempty"`
	Sections      []OriginalPromptSection `json:"sections" yaml:"sections"`
	FullText      string                  `json:"full_text" yaml:"full_text"`
	WordCount     int                     `json:"word_count" yaml:"word_count"`
	EstimatedToks int                     `json:"estimated_tokens" yaml:"estimated_tokens"`
}

// DeliveryDiffSegment records a concrete block of text dropped from or added to Arm B relative to Arm A.
type DeliveryDiffSegment struct {
	Reason   DeliveryDiffReason `json:"reason" yaml:"reason"`
	Source   string             `json:"source,omitempty" yaml:"source,omitempty"`
	Excerpt  string             `json:"excerpt" yaml:"excerpt"`
	Coverage float64            `json:"coverage,omitempty" yaml:"coverage,omitempty"`
}

// DeliveryDiffRecord captures what prepare-context (Arm B) dropped or added relative to original files (Arm A).
type DeliveryDiffRecord struct {
	OriginalWords          int                   `json:"original_words" yaml:"original_words"`
	KernelWords            int                   `json:"kernel_words" yaml:"kernel_words"`
	OriginalTokens         int                   `json:"original_tokens" yaml:"original_tokens"`
	KernelTokens           int                   `json:"kernel_tokens" yaml:"kernel_tokens"`
	DroppedSegments        []DeliveryDiffSegment `json:"dropped_segments,omitempty" yaml:"dropped_segments,omitempty"`
	AddedSegments          []DeliveryDiffSegment `json:"added_segments,omitempty" yaml:"added_segments,omitempty"`
	HasDeliveryDifferences bool                  `json:"has_delivery_differences" yaml:"has_delivery_differences"`
	Summary                string                `json:"summary" yaml:"summary"`
}

// ParityItemDiff records a single rubric item whose outcome differs between Arm A and Arm B.
type ParityItemDiff struct {
	ScenarioID       string  `json:"scenario_id" yaml:"scenario_id"`
	ItemID           string  `json:"item_id" yaml:"item_id"`
	Critical         bool    `json:"critical" yaml:"critical"`
	OriginalPassRate float64 `json:"original_pass_rate" yaml:"original_pass_rate"`
	KernelPassRate   float64 `json:"kernel_pass_rate" yaml:"kernel_pass_rate"`
	Delta            float64 `json:"delta" yaml:"delta"`
}

// ParityObjectSpec describes one imported skill or persona to evaluate in a parity run.
type ParityObjectSpec struct {
	ObjectID            string   `json:"object_id" yaml:"object_id"`
	ObjectKind          string   `json:"object_kind" yaml:"object_kind"`
	OriginalEntryPath   string   `json:"original_entry_path,omitempty" yaml:"original_entry_path,omitempty"`
	OriginalPromptText  string   `json:"original_prompt_text,omitempty" yaml:"original_prompt_text,omitempty"`
	PreparedContextText string   `json:"prepared_context_text,omitempty" yaml:"prepared_context_text,omitempty"`
	SearchDirs          []string `json:"search_dirs,omitempty" yaml:"search_dirs,omitempty"`
}

// ScenarioRunRequest is passed to a ScenarioRunner to execute one arm on one scenario into RunDir.
type ScenarioRunRequest struct {
	Scenario   EvalScenario
	Arm        EvalArm
	Prompt     string
	RunDir     string
	ObjectID   string
	ObjectKind string
	RepeatIdx  int
}

// ScenarioRunner executes a prompt against a scenario inside req.RunDir.
// Callers may provide a live model runner, a replay runner, or nil to grade prepared run directories directly.
type ScenarioRunner func(ctx context.Context, req ScenarioRunRequest) error

// ParityEvalConfig controls parity evaluation thresholds and execution behavior.
type ParityEvalConfig struct {
	MinSampleSize int            `json:"min_sample_size" yaml:"min_sample_size"`
	PassTolerance float64        `json:"pass_tolerance" yaml:"pass_tolerance"`
	RunsDir       string         `json:"runs_dir,omitempty" yaml:"runs_dir,omitempty"`
	Runner        ScenarioRunner `json:"-" yaml:"-"`
}

// DefaultParityEvalConfig returns conservative defaults for parity verdicts.
func DefaultParityEvalConfig() ParityEvalConfig {
	return ParityEvalConfig{
		MinSampleSize: 3,
		PassTolerance: 0.02,
	}
}

// ObjectParityResult reports the full parity verdict, item diffs, and delivery diff for one skill or persona.
type ObjectParityResult struct {
	ObjectID                 string              `json:"object_id" yaml:"object_id"`
	ObjectKind               string              `json:"object_kind" yaml:"object_kind"`
	Verdict                  ParityVerdictStatus `json:"verdict" yaml:"verdict"`
	ParityShown              bool                `json:"parity_shown" yaml:"parity_shown"`
	OriginalPassRate         float64             `json:"original_pass_rate" yaml:"original_pass_rate"`
	KernelPassRate           float64             `json:"kernel_pass_rate" yaml:"kernel_pass_rate"`
	OriginalCriticalFailures int                 `json:"original_critical_failures" yaml:"original_critical_failures"`
	KernelCriticalFailures   int                 `json:"kernel_critical_failures" yaml:"kernel_critical_failures"`
	SampleSize               int                 `json:"sample_size" yaml:"sample_size"`
	DifferingItems           []ParityItemDiff    `json:"differing_items,omitempty" yaml:"differing_items,omitempty"`
	DeliveryDiff             DeliveryDiffRecord  `json:"delivery_diff" yaml:"delivery_diff"`
	CauseNotes               []string            `json:"cause_notes,omitempty" yaml:"cause_notes,omitempty"`
	SkillTextHash            string              `json:"skill_text_hash,omitempty" yaml:"skill_text_hash,omitempty"`
	Rows                     []EvalResultRow     `json:"rows,omitempty" yaml:"rows,omitempty"`
}

// ParityEvalReport aggregates parity results across a set of skills and personas.
type ParityEvalReport struct {
	ScenarioSetID string               `json:"scenario_set_id,omitempty" yaml:"scenario_set_id,omitempty"`
	EvaluatedAt   string               `json:"evaluated_at" yaml:"evaluated_at"`
	Results       []ObjectParityResult `json:"results" yaml:"results"`
	AllParityPass bool                 `json:"all_parity_pass" yaml:"all_parity_pass"`
}

// ParityGateRecord is the persisted kernel object/record that edit and reduction workflows check before modifying an imported skill.
type ParityGateRecord struct {
	Kind             string              `json:"kind" yaml:"kind"`
	ID               string              `json:"id" yaml:"id"`
	ObjectID         string              `json:"object_id" yaml:"object_id"`
	ObjectKind       string              `json:"object_kind" yaml:"object_kind"`
	Status           string              `json:"status" yaml:"status"`
	Verdict          ParityVerdictStatus `json:"verdict" yaml:"verdict"`
	ParityShown      bool                `json:"parity_shown" yaml:"parity_shown"`
	SkillTextHash    string              `json:"skill_text_hash,omitempty" yaml:"skill_text_hash,omitempty"`
	OriginalPassRate float64             `json:"original_pass_rate" yaml:"original_pass_rate"`
	KernelPassRate   float64             `json:"kernel_pass_rate" yaml:"kernel_pass_rate"`
	DifferingItems   []ParityItemDiff    `json:"differing_items,omitempty" yaml:"differing_items,omitempty"`
	DeliveryDiff     DeliveryDiffRecord  `json:"delivery_diff" yaml:"delivery_diff"`
	CauseNotes       []string            `json:"cause_notes,omitempty" yaml:"cause_notes,omitempty"`
	EvaluatedAt      string              `json:"evaluated_at" yaml:"evaluated_at"`
}

var (
	mdLinkPattern    = regexp.MustCompile(`\[[^\]]+\]\(([^)#\s]+\.md)\)`)
	wikiLinkPattern  = regexp.MustCompile(`\[\[([^\]|]+)(?:\|[^\]]+)?\]\]`)
	skillRefPattern  = regexp.MustCompile(`(?m)^\s*[-*]?\s*(?:linked_skills?|skills?)\s*:\s*(.+)$`)
	kernelSkillHdrRe = regexp.MustCompile(`(?mi)^#{1,4}\s*(?:skill|agent_skill)\s*[:\-]\s*(.+)$`)
	codeStepPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bgo\s+test\b`),
		regexp.MustCompile(`(?i)\bwrite_code\b`),
		regexp.MustCompile(`(?i)\btest[- ]driven\s+development\b|\bTDD\b`),
		regexp.MustCompile(`(?i)\bgit\s+commit\b|\bgit\s+diff\b`),
		regexp.MustCompile(`(?i)\brun\s+(?:unit\s+tests|linter|compiler|make\s+vet)\b`),
		regexp.MustCompile(`(?i)\bcompile\s+the\s+binary\b`),
	}
)

// EstimateTokens estimates token count for skill/prompt text using a deterministic heuristic.
func EstimateTokens(text string) int {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0
	}
	words := len(strings.Fields(trimmed))
	byChars := (len(trimmed) + 3) / 4
	byWords := int(float64(words)*1.33 + 0.5)
	if byChars > byWords {
		return byChars
	}
	return byWords
}

// LoadOriginalMarkdownPrompt reads an original prompt-driven markdown file and recursively follows
// linked skill names (markdown links, wiki-links, or frontmatter skill lists) without cycles.
func LoadOriginalMarkdownPrompt(entryPath string, searchDirs []string) (OriginalPromptBundle, error) {
	cleanEntry := strings.TrimSpace(entryPath)
	if cleanEntry == "" {
		return OriginalPromptBundle{}, errfmt.Errorf("original markdown entry path is required")
	}
	absEntry, err := filepath.Abs(cleanEntry)
	if err != nil {
		return OriginalPromptBundle{}, errfmt.Errorf("failed to resolve entry path %s: %w", cleanEntry, err)
	}

	dirs := []string{filepath.Dir(absEntry)}
	for _, d := range searchDirs {
		if td := strings.TrimSpace(d); td != "" {
			dirs = append(dirs, td)
		}
	}

	visited := make(map[string]bool)
	bundle := OriginalPromptBundle{EntryPath: absEntry}
	if err := loadMarkdownRecursive(absEntry, false, dirs, visited, &bundle); err != nil {
		return OriginalPromptBundle{}, err
	}

	var full strings.Builder
	for i, sec := range bundle.Sections {
		if i > 0 {
			full.WriteString("\n\n")
		}
		full.WriteString(strings.TrimSpace(sec.Body))
	}
	bundle.FullText = full.String()
	bundle.WordCount = len(strings.Fields(bundle.FullText))
	bundle.EstimatedToks = EstimateTokens(bundle.FullText)
	return bundle, nil
}

func loadMarkdownRecursive(path string, isLink bool, searchDirs []string, visited map[string]bool, bundle *OriginalPromptBundle) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if visited[absPath] {
		return nil
	}
	data, err := fileutil.ReadFile(absPath)
	if err != nil {
		return errfmt.Errorf("failed to read markdown prompt %s: %w", absPath, err)
	}
	visited[absPath] = true
	body := strings.TrimSpace(string(data))
	name := strings.TrimSuffix(filepath.Base(absPath), filepath.Ext(absPath))
	if strings.EqualFold(name, "SKILL") {
		name = filepath.Base(filepath.Dir(absPath))
	}
	bundle.IncludedFiles = append(bundle.IncludedFiles, absPath)
	if isLink {
		bundle.LinkedSkills = append(bundle.LinkedSkills, name)
	}
	bundle.Sections = append(bundle.Sections, OriginalPromptSection{
		Name:   name,
		Path:   absPath,
		IsLink: isLink,
		Body:   body,
		Words:  len(strings.Fields(body)),
	})

	refs := extractLinkedSkillRefs(body)
	baseDir := filepath.Dir(absPath)
	for _, ref := range refs {
		resolved := resolveLinkedSkillFile(ref, baseDir, searchDirs)
		if resolved == "" || visited[resolved] {
			continue
		}
		if err := loadMarkdownRecursive(resolved, true, searchDirs, visited, bundle); err != nil {
			return err
		}
	}
	return nil
}

func extractLinkedSkillRefs(content string) []string {
	var refs []string
	seen := make(map[string]bool)
	add := func(r string) {
		r = strings.TrimSpace(strings.Trim(r, `"'[]`))
		if r == "" || seen[r] {
			return
		}
		seen[r] = true
		refs = append(refs, r)
	}

	for _, m := range mdLinkPattern.FindAllStringSubmatch(content, -1) {
		if len(m) > 1 {
			add(m[1])
		}
	}
	for _, m := range wikiLinkPattern.FindAllStringSubmatch(content, -1) {
		if len(m) > 1 {
			add(m[1])
		}
	}
	for _, m := range skillRefPattern.FindAllStringSubmatch(content, -1) {
		if len(m) > 1 {
			for _, part := range strings.Split(m[1], ",") {
				add(part)
			}
		}
	}
	return refs
}

func resolveLinkedSkillFile(ref, baseDir string, searchDirs []string) string {
	candidates := make([]string, 0, 8)
	if filepath.IsAbs(ref) {
		candidates = append(candidates, ref)
	} else {
		allDirs := append([]string{baseDir}, searchDirs...)
		for _, dir := range allDirs {
			candidates = append(candidates,
				filepath.Join(dir, ref),
				filepath.Join(dir, ref+".md"),
				filepath.Join(dir, ref, "SKILL.md"),
				filepath.Join(dir, "skills", ref+".md"),
				filepath.Join(dir, "skills", ref, "SKILL.md"),
			)
		}
	}
	for _, c := range candidates {
		if info, err := fileutil.Stat(c); err == nil && !info.IsDir() {
			if abs, absErr := filepath.Abs(c); absErr == nil {
				return abs
			}
			return c
		}
	}
	return ""
}

// ComputeDeliveryDiff compares what Arm B (prepare-context) delivered against Arm A (original files),
// flagging omitted/summarized linked skills, dropped instructions, injected generic code steps, and unrelated skills.
func ComputeDeliveryDiff(orig OriginalPromptBundle, kernelDelivered string) DeliveryDiffRecord {
	origText := strings.TrimSpace(orig.FullText)
	kernText := strings.TrimSpace(kernelDelivered)
	kernLower := strings.ToLower(kernText)
	origLower := strings.ToLower(origText)

	rec := DeliveryDiffRecord{
		OriginalWords:  len(strings.Fields(origText)),
		KernelWords:    len(strings.Fields(kernText)),
		OriginalTokens: EstimateTokens(origText),
		KernelTokens:   EstimateTokens(kernText),
	}

	// 1. Inspect linked skills from Arm A to detect omission or summarization in Arm B.
	knownSkillNames := make(map[string]bool)
	for _, sec := range orig.Sections {
		knownSkillNames[strings.ToLower(strings.TrimSpace(sec.Name))] = true
		if !sec.IsLink {
			continue
		}
		coverage := lineCoverage(sec.Body, kernLower)
		nameMentioned := strings.Contains(kernLower, strings.ToLower(sec.Name))
		if coverage < 0.25 && !nameMentioned {
			rec.DroppedSegments = append(rec.DroppedSegments, DeliveryDiffSegment{
				Reason:   DiffReasonLinkedSkillOmitted,
				Source:   sec.Name,
				Excerpt:  truncateExcerpt(sec.Body, 160),
				Coverage: coverage,
			})
		} else if coverage < 0.50 {
			rec.DroppedSegments = append(rec.DroppedSegments, DeliveryDiffSegment{
				Reason:   DiffReasonLinkedSkillSummarized,
				Source:   sec.Name,
				Excerpt:  truncateExcerpt(sec.Body, 160),
				Coverage: coverage,
			})
		}
	}

	// 2. Detect substantive lines/rules dropped from primary Arm A text.
	for _, line := range substantiveLines(origText) {
		if !strings.Contains(kernLower, strings.ToLower(line)) {
			// Avoid duplicating already-reported omitted linked skill lines.
			if isCoveredByDroppedSection(line, rec.DroppedSegments) {
				continue
			}
			rec.DroppedSegments = append(rec.DroppedSegments, DeliveryDiffSegment{
				Reason:  DiffReasonDroppedText,
				Source:  "original_prompt",
				Excerpt: truncateExcerpt(line, 160),
			})
		}
	}

	// 3. Detect generic code-oriented steps injected into Arm B when Arm A did not contain them.
	for _, pat := range codeStepPatterns {
		if pat.MatchString(kernText) && !pat.MatchString(origText) {
			matchLine := findMatchingLine(kernText, pat)
			rec.AddedSegments = append(rec.AddedSegments, DeliveryDiffSegment{
				Reason:  DiffReasonGenericCodeStepsAdded,
				Source:  "kernel_graph",
				Excerpt: truncateExcerpt(matchLine, 160),
			})
		}
	}

	// 4. Detect unrelated skills injected into Arm B that were not part of Arm A.
	for _, m := range kernelSkillHdrRe.FindAllStringSubmatch(kernText, -1) {
		if len(m) < 2 {
			continue
		}
		skillName := strings.TrimSpace(m[1])
		if skillName == "" {
			continue
		}
		if !knownSkillNames[strings.ToLower(skillName)] && !strings.Contains(origLower, strings.ToLower(skillName)) {
			rec.AddedSegments = append(rec.AddedSegments, DeliveryDiffSegment{
				Reason:  DiffReasonUnrelatedSkillInjected,
				Source:  skillName,
				Excerpt: truncateExcerpt(m[0], 160),
			})
		}
	}

	rec.HasDeliveryDifferences = len(rec.DroppedSegments) > 0 || len(rec.AddedSegments) > 0
	rec.Summary = summarizeDeliveryDiff(rec)
	return rec
}

func lineCoverage(sectionBody, targetLower string) float64 {
	lines := substantiveLines(sectionBody)
	if len(lines) == 0 {
		return 1.0
	}
	matched := 0
	for _, l := range lines {
		if strings.Contains(targetLower, strings.ToLower(l)) {
			matched++
		}
	}
	return float64(matched) / float64(len(lines))
}

func substantiveLines(text string) []string {
	var out []string
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if len(line) < 12 {
			continue
		}
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "```") {
			continue
		}
		out = append(out, line)
	}
	return out
}

func isCoveredByDroppedSection(line string, dropped []DeliveryDiffSegment) bool {
	low := strings.ToLower(line)
	for _, d := range dropped {
		if d.Reason == DiffReasonLinkedSkillOmitted || d.Reason == DiffReasonLinkedSkillSummarized {
			if strings.Contains(strings.ToLower(d.Excerpt), low) || strings.Contains(low, strings.ToLower(d.Excerpt)) {
				return true
			}
		}
	}
	return false
}

func findMatchingLine(text string, re *regexp.Regexp) string {
	for _, line := range strings.Split(text, "\n") {
		if re.MatchString(line) {
			return strings.TrimSpace(line)
		}
	}
	return re.FindString(text)
}

func truncateExcerpt(s string, maxLen int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) <= maxLen {
		return s
	}
	return strutil.CutUTF8Bytes(s, maxLen-3) + "..."
}

func summarizeDeliveryDiff(rec DeliveryDiffRecord) string {
	if !rec.HasDeliveryDifferences {
		return "no delivery differences detected between original prompt and kernel prepared context"
	}
	parts := make([]string, 0, 2)
	if len(rec.DroppedSegments) > 0 {
		parts = append(parts, fmt.Sprintf("%d dropped/omitted segment(s)", len(rec.DroppedSegments)))
	}
	if len(rec.AddedSegments) > 0 {
		parts = append(parts, fmt.Sprintf("%d added/injected segment(s)", len(rec.AddedSegments)))
	}
	return strings.Join(parts, "; ")
}

// ComputeParityVerdict determines at_least_as_good, worse, or indistinguishable from Arm A and Arm B result rows
// and attaches delivery-difference cause notes whenever relevant.
func ComputeParityVerdict(
	objectID, objectKind string,
	origRows, kernelRows []EvalResultRow,
	deliveryDiff DeliveryDiffRecord,
	cfg ParityEvalConfig,
) ObjectParityResult {
	minSamples := cfg.MinSampleSize
	if minSamples <= 0 {
		minSamples = DefaultParityEvalConfig().MinSampleSize
	}
	tol := cfg.PassTolerance
	if tol <= 0 {
		tol = DefaultParityEvalConfig().PassTolerance
	}

	origRate := computeRowPassRate(origRows)
	kernRate := computeRowPassRate(kernelRows)
	origCrit := countCriticalFailures(origRows)
	kernCrit := countCriticalFailures(kernelRows)
	diffs, pairedItems := compareArmItemResults(origRows, kernelRows)

	sampleSize := pairedItems
	if sampleSize == 0 {
		if len(origRows) < len(kernelRows) {
			sampleSize = len(origRows)
		} else {
			sampleSize = len(kernelRows)
		}
	}

	res := ObjectParityResult{
		ObjectID:                 objectID,
		ObjectKind:               objectKind,
		OriginalPassRate:         origRate,
		KernelPassRate:           kernRate,
		OriginalCriticalFailures: origCrit,
		KernelCriticalFailures:   kernCrit,
		SampleSize:               sampleSize,
		DifferingItems:           diffs,
		DeliveryDiff:             deliveryDiff,
	}

	switch {
	case sampleSize == 0:
		res.Verdict = ParityVerdictIndistinguishable
		res.CauseNotes = append(res.CauseNotes, "no paired rubric evaluations recorded")
	case kernCrit > origCrit:
		res.Verdict = ParityVerdictWorse
		res.CauseNotes = append(res.CauseNotes, fmt.Sprintf("kernel_graph introduced %d critical failure(s) vs %d in original_prompt", kernCrit, origCrit))
	case kernRate < origRate-tol:
		res.Verdict = ParityVerdictWorse
		res.CauseNotes = append(res.CauseNotes, fmt.Sprintf("kernel_graph pass rate %.2f trailed original_prompt %.2f", kernRate, origRate))
	case sampleSize < minSamples:
		res.Verdict = ParityVerdictIndistinguishable
		res.CauseNotes = append(res.CauseNotes, fmt.Sprintf("sample size %d below minimum %d required for parity verdict", sampleSize, minSamples))
	default:
		res.Verdict = ParityVerdictAtLeastAsGood
		res.ParityShown = true
	}

	if deliveryDiff.HasDeliveryDifferences {
		if res.Verdict == ParityVerdictWorse {
			res.CauseNotes = append(res.CauseNotes, "delivery difference flagged as probable cause: "+deliveryDiff.Summary)
		} else {
			res.CauseNotes = append(res.CauseNotes, "delivery difference observed: "+deliveryDiff.Summary)
		}
	}
	return res
}

type itemKey struct {
	scenarioID string
	itemID     string
}

func compareArmItemResults(origRows, kernelRows []EvalResultRow) ([]ParityItemDiff, int) {
	type agg struct {
		passed   int
		total    int
		critical bool
	}
	origMap := make(map[itemKey]*agg)
	kernMap := make(map[itemKey]*agg)
	keys := make(map[itemKey]bool)

	for _, r := range origRows {
		k := itemKey{scenarioID: r.ScenarioID, itemID: r.ItemID}
		keys[k] = true
		a := origMap[k]
		if a == nil {
			a = &agg{critical: r.Critical}
			origMap[k] = a
		}
		a.total++
		if r.Pass {
			a.passed++
		}
	}
	for _, r := range kernelRows {
		k := itemKey{scenarioID: r.ScenarioID, itemID: r.ItemID}
		keys[k] = true
		a := kernMap[k]
		if a == nil {
			a = &agg{critical: r.Critical}
			kernMap[k] = a
		}
		a.total++
		if r.Pass {
			a.passed++
		}
	}

	sortedKeys := sortedItemKeys(keys)

	var diffs []ParityItemDiff
	paired := 0
	for _, k := range sortedKeys {
		o := origMap[k]
		kn := kernMap[k]
		if o != nil && kn != nil {
			paired++
		}
		oRate, kRate := 0.0, 0.0
		crit := false
		if o != nil && o.total > 0 {
			oRate = float64(o.passed) / float64(o.total)
			crit = crit || o.critical
		}
		if kn != nil && kn.total > 0 {
			kRate = float64(kn.passed) / float64(kn.total)
			crit = crit || kn.critical
		}
		if oRate != kRate {
			diffs = append(diffs, ParityItemDiff{
				ScenarioID:       k.scenarioID,
				ItemID:           k.itemID,
				Critical:         crit,
				OriginalPassRate: oRate,
				KernelPassRate:   kRate,
				Delta:            kRate - oRate,
			})
		}
	}
	return diffs, paired
}

// RunParityEvaluation executes both Arm A (original_prompt) and Arm B (kernel_graph) across all
// target objects and scenarios using blind rubric grading (GradeRunBlind).
func RunParityEvaluation(
	ctx context.Context,
	targets []ParityObjectSpec,
	set *EvalScenarioSet,
	cfg ParityEvalConfig,
) (*ParityEvalReport, error) {
	if len(targets) == 0 {
		return nil, errfmt.Errorf("at least one target skill or persona is required for parity evaluation")
	}
	if set == nil || len(set.Scenarios) == 0 {
		return nil, errfmt.Errorf("scenario set with at least one scenario is required")
	}

	rubricByID := indexScenarioRubrics(set)
	report := &ParityEvalReport{
		ScenarioSetID: set.ID,
		EvaluatedAt:   time.Now().UTC().Format(time.RFC3339),
		Results:       make([]ObjectParityResult, 0, len(targets)),
		AllParityPass: true,
	}

	for _, target := range targets {
		objRes, err := evaluateSingleObjectParity(ctx, target, set, rubricByID, cfg)
		if err != nil {
			return nil, err
		}
		if !objRes.ParityShown {
			report.AllParityPass = false
		}
		report.Results = append(report.Results, objRes)
	}
	return report, nil
}

func evaluateSingleObjectParity(
	ctx context.Context,
	target ParityObjectSpec,
	set *EvalScenarioSet,
	rubricByID map[string]EvalRubric,
	cfg ParityEvalConfig,
) (ObjectParityResult, error) {
	origBundle, err := resolveOriginalPromptBundle(target)
	if err != nil {
		return ObjectParityResult{}, err
	}
	kernelText := strings.TrimSpace(target.PreparedContextText)
	if kernelText == "" {
		kernelText = origBundle.FullText
	}
	deliveryDiff := ComputeDeliveryDiff(origBundle, kernelText)

	var origRows, kernRows []EvalResultRow
	origHash := HashSkillText(origBundle.FullText)
	kernHash := HashSkillText(kernelText)

	for _, sc := range set.Scenarios {
		rubric, ok := resolveScenarioRubric(sc, rubricByID)
		if !ok {
			return ObjectParityResult{}, formatUnknownRubricError("scenario", sc.ID, sc.RubricID, rubricByID)
		}
		fixturesDir := resolveScenarioFixturesDir(set, sc)
		baselineHashes, hashErr := ComputeDirectoryHashes(fixturesDir, sc.ProtectedFiles)
		if hashErr != nil {
			return ObjectParityResult{}, errfmt.Errorf("scenario %s baseline hash error: %w", sc.ID, hashErr)
		}

		for _, arm := range ParityEvalArms() {
			armPrompt := origBundle.FullText
			armHash := origHash
			if arm == EvalArmKernelGraph {
				armPrompt = kernelText
				armHash = kernHash
			}

			runDir, cleanup, runErr := prepareArmRunDir(ctx, arm, sc, fixturesDir, target.ObjectID, target.ObjectKind, armPrompt, cfg, 0)
			if runErr != nil {
				return ObjectParityResult{}, runErr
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
				return ObjectParityResult{}, errfmt.Errorf("parity blind grading failed for %s/%s/%s: %w", target.ObjectID, sc.ID, arm, gradeErr)
			}

			runID := generateRunID(string(arm), sc.ID)
			rows := AttachRunMetadata(gradeReport, 1, arm, runID, armHash)
			if arm == EvalArmOriginalPrompt {
				origRows = append(origRows, rows...)
			} else {
				kernRows = append(kernRows, rows...)
			}
		}
	}

	kind := strings.TrimSpace(target.ObjectKind)
	if kind == "" {
		kind = objects.KindAgentSkill
	}
	res := ComputeParityVerdict(target.ObjectID, kind, origRows, kernRows, deliveryDiff, cfg)
	res.SkillTextHash = kernHash
	res.Rows = append(origRows, kernRows...)
	return res, nil
}

func resolveOriginalPromptBundle(target ParityObjectSpec) (OriginalPromptBundle, error) {
	if strings.TrimSpace(target.OriginalEntryPath) != "" {
		return LoadOriginalMarkdownPrompt(target.OriginalEntryPath, target.SearchDirs)
	}
	text := strings.TrimSpace(target.OriginalPromptText)
	return OriginalPromptBundle{
		FullText:      text,
		WordCount:     len(strings.Fields(text)),
		EstimatedToks: EstimateTokens(text),
		Sections: []OriginalPromptSection{
			{
				Name:  target.ObjectID,
				Body:  text,
				Words: len(strings.Fields(text)),
			},
		},
	}, nil
}

func prepareArmRunDir(
	ctx context.Context,
	arm EvalArm,
	sc EvalScenario,
	fixturesDir, objectID, objectKind, prompt string,
	cfg ParityEvalConfig,
	repeatIdx int,
) (string, func(), error) {
	// 1. Check pre-executed runs directory if provided; fail closed if expected folder is missing.
	if strings.TrimSpace(cfg.RunsDir) != "" {
		var candidates []string
		if repeatIdx > 0 {
			repeatSuffix := fmt.Sprintf("run-%d", repeatIdx)
			candidates = []string{
				filepath.Join(cfg.RunsDir, objectID, string(arm), sc.ID, repeatSuffix),
				filepath.Join(cfg.RunsDir, string(arm), sc.ID, repeatSuffix),
			}
		} else {
			candidates = []string{
				filepath.Join(cfg.RunsDir, objectID, string(arm), sc.ID),
				filepath.Join(cfg.RunsDir, string(arm), sc.ID),
			}
		}
		for _, c := range candidates {
			if info, err := fileutil.Stat(c); err == nil && info.IsDir() {
				return c, nil, nil
			}
		}
		if repeatIdx > 0 {
			return "", nil, errfmt.Errorf("missing repeat run folder %q for %s/%s in --runs-dir %s (checked %s, %s)",
				fmt.Sprintf("run-%d", repeatIdx), arm, sc.ID, cfg.RunsDir, candidates[0], candidates[1])
		}
		return "", nil, errfmt.Errorf("missing run folder for %s/%s in --runs-dir %s (checked %s, %s)",
			arm, sc.ID, cfg.RunsDir, candidates[0], candidates[1])
	}

	// 2. If a runner is configured, prepare an isolated copy of fixturesDir and execute the runner.
	if cfg.Runner != nil {
		tmpDir, err := fileutil.MkdirTemp("", "zqk-eval-run-*")
		if err != nil {
			return "", nil, errfmt.Errorf("failed to create temp run dir: %w", err)
		}
		cleanup := func() {
			if rmErr := fileutil.RemoveAll(tmpDir); rmErr != nil {
				logging.LogSwallowedError(rmErr)
			}
		}
		if _, err := PrepareRunFolder(fixturesDir, tmpDir, sc.ProtectedFiles); err != nil {
			cleanup()
			return "", nil, err
		}
		fullPrompt := fmt.Sprintf("%s\n\n## Task\n%s\n", strings.TrimSpace(prompt), strings.TrimSpace(sc.Task))
		if err := cfg.Runner(ctx, ScenarioRunRequest{
			Scenario:   sc,
			Arm:        arm,
			Prompt:     fullPrompt,
			RunDir:     tmpDir,
			ObjectID:   objectID,
			ObjectKind: objectKind,
			RepeatIdx:  repeatIdx,
		}); err != nil {
			cleanup()
			return "", nil, err
		}
		return tmpDir, cleanup, nil
	}

	// 3. Fallback: grade fixturesDir directly (offline/deterministic mode).
	return fixturesDir, nil, nil
}

func indexScenarioRubrics(set *EvalScenarioSet) map[string]EvalRubric {
	out := make(map[string]EvalRubric, len(set.Rubrics))
	for _, r := range set.Rubrics {
		out[r.ID] = r
	}
	return out
}

func resolveScenarioRubric(sc EvalScenario, rubricByID map[string]EvalRubric) (EvalRubric, bool) {
	if r, ok := rubricByID[sc.RubricID]; ok {
		return r, true
	}
	return GetStarterRubric(sc.RubricID)
}

func formatUnknownRubricError(scope, scenarioID, rubricID string, rubricByID map[string]EvalRubric) error {
	available := listAvailableRubricIDs(rubricByID)
	if strings.TrimSpace(rubricID) == "" {
		return errfmt.Errorf("%s %s is missing required key \"rubric_id\" (available rubrics: %s)", scope, scenarioID, strings.Join(available, ", "))
	}
	return errfmt.Errorf("%s %s references unknown rubric_id %q (expected key \"rubric_id\"; available rubrics: %s)", scope, scenarioID, rubricID, strings.Join(available, ", "))
}

func listAvailableRubricIDs(rubricByID map[string]EvalRubric) []string {
	seen := make(map[string]bool)
	var ids []string
	for id := range rubricByID {
		if trimmed := strings.TrimSpace(id); trimmed != "" && !seen[trimmed] {
			seen[trimmed] = true
			ids = append(ids, trimmed)
		}
	}
	for _, starter := range ListStarterRubricTypes() {
		if !seen[starter] {
			seen[starter] = true
			ids = append(ids, starter)
		}
	}
	sort.Strings(ids)
	return ids
}

func resolveScenarioFixturesDir(set *EvalScenarioSet, sc EvalScenario) string {
	if strings.TrimSpace(sc.FixturesDir) == "" {
		return set.BaseDir
	}
	if filepath.IsAbs(sc.FixturesDir) {
		return sc.FixturesDir
	}
	return filepath.Join(set.BaseDir, sc.FixturesDir)
}

func generateRunID(prefix, scenarioID string) string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("%s-%s-%d", prefix, scenarioID, time.Now().UnixNano())
	}
	return fmt.Sprintf("%s-%s-%s", prefix, scenarioID, hex.EncodeToString(buf[:]))
}

// ParityGateRecordPath returns the canonical path for storing an object's parity gate record.
func ParityGateRecordPath(projectRoot, objectID string) string {
	safeID := sanitizeArtifactID(objectID)
	return filepath.Join(projectRoot, paths.ProjectDataDir, "eval", "parity", safeID+".yaml")
}

// NewParityGateRecord builds a persisted ParityGateRecord from an ObjectParityResult.
func NewParityGateRecord(res ObjectParityResult) ParityGateRecord {
	status := string(res.Verdict)
	if res.ParityShown {
		status = ParityStatusShown
	}
	return ParityGateRecord{
		Kind:             "skill_parity_record",
		ID:               "PARITY-" + sanitizeArtifactID(res.ObjectID),
		ObjectID:         res.ObjectID,
		ObjectKind:       res.ObjectKind,
		Status:           status,
		Verdict:          res.Verdict,
		ParityShown:      res.ParityShown,
		SkillTextHash:    res.SkillTextHash,
		OriginalPassRate: res.OriginalPassRate,
		KernelPassRate:   res.KernelPassRate,
		DifferingItems:   res.DifferingItems,
		DeliveryDiff:     res.DeliveryDiff,
		CauseNotes:       res.CauseNotes,
		EvaluatedAt:      time.Now().UTC().Format(time.RFC3339),
	}
}

// SaveParityGateRecord persists a ParityGateRecord under .zqk/eval/parity/<object_id>.yaml.
func SaveParityGateRecord(projectRoot string, rec ParityGateRecord) (string, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return "", errfmt.Errorf("projectRoot is required to save parity gate record")
	}
	if strings.TrimSpace(rec.ObjectID) == "" {
		return "", errfmt.Errorf("object_id is required to save parity gate record")
	}
	targetPath := ParityGateRecordPath(projectRoot, rec.ObjectID)
	if err := fileutil.MkdirAll(filepath.Dir(targetPath), paths.DirPerm755); err != nil {
		return "", errfmt.Errorf("failed to create parity gate directory: %w", err)
	}
	data, err := yaml.Marshal(rec)
	if err != nil {
		return "", errfmt.Errorf("failed to marshal parity gate record: %w", err)
	}
	if err := fileutil.WriteFile(targetPath, data, paths.FilePerm644); err != nil {
		return "", errfmt.Errorf("failed to write parity gate record %s: %w", targetPath, err)
	}
	return targetPath, nil
}

// LoadParityGateRecord loads a persisted ParityGateRecord for objectID, or returns nil if none exists.
func LoadParityGateRecord(projectRoot, objectID string) (*ParityGateRecord, error) {
	if strings.TrimSpace(projectRoot) == "" || strings.TrimSpace(objectID) == "" {
		return nil, nil
	}
	targetPath := ParityGateRecordPath(projectRoot, objectID)
	if _, err := fileutil.Stat(targetPath); err != nil {
		logging.LogSwallowedError(err)
		return nil, nil
	}
	data, err := fileutil.ReadFile(targetPath)
	if err != nil {
		return nil, errfmt.Errorf("failed to read parity gate record %s: %w", targetPath, err)
	}
	var rec ParityGateRecord
	if err := yaml.Unmarshal(data, &rec); err != nil {
		return nil, errfmt.Errorf("failed to parse parity gate record %s: %w", targetPath, err)
	}
	return &rec, nil
}

// CheckParityGate enforces that imported skills have a recorded parity_shown verdict before editing or reduction.
// The force flag is ONLY permitted for non-imported skills; imported skills always require parity_shown.
func CheckParityGate(projectRoot, objectID string, imported bool, force bool) error {
	if !imported {
		return nil
	}
	rec, err := LoadParityGateRecord(projectRoot, objectID)
	if err != nil {
		return err
	}
	if rec != nil && rec.ParityShown && rec.Status == ParityStatusShown {
		return nil
	}
	cliCmd := fmt.Sprintf("%s eval parity --targets %s", brand.ExecutableName(), objectID)
	if force {
		return errfmt.Errorf("cannot use --force on imported skill %s: import parity (%s) is required before reduction; run '%s' first",
			objectID, ParityStatusShown, cliCmd)
	}
	if rec != nil {
		return errfmt.Errorf("imported skill %s has parity verdict %q (requires %s); run '%s' to establish parity before reducing",
			objectID, rec.Verdict, ParityStatusShown, cliCmd)
	}
	return errfmt.Errorf("imported skill %s has no recorded import parity (%s); run '%s' before reducing",
		objectID, ParityStatusShown, cliCmd)
}

func sanitizeArtifactID(id string) string {
	s := strings.TrimSpace(id)
	if s == "" {
		return "unknown"
	}
	replacer := strings.NewReplacer("/", "_", "\\", "_", " ", "_", ":", "_")
	return replacer.Replace(s)
}
