package eval

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Prose and file-state check types supported by EvalRubric and EvalTemplate.
const (
	CheckTypeTextPresent     = "text_present"
	CheckTypeTextAbsent      = "text_absent"
	CheckTypeFileUnchanged   = "file_unchanged"
	CheckTypeNewFileMatching = "new_file_matching"
	CheckTypeLineLimit       = "line_limit"
	CheckTypeWordLimit       = "word_limit"
)

// EvalRubric defines a named set of binary mechanical checks for grading a skill evaluation run.
type EvalRubric struct {
	ID          string       `yaml:"id" json:"id"`
	Title       string       `yaml:"title" json:"title"`
	SkillType   string       `yaml:"skill_type,omitempty" json:"skill_type,omitempty"`
	Description string       `yaml:"description,omitempty" json:"description,omitempty"`
	Items       []RubricItem `yaml:"items" json:"items"`
}

// RubricItem defines a single binary mechanical check within an EvalRubric.
type RubricItem struct {
	ID          string `yaml:"id" json:"id"`
	Description string `yaml:"description" json:"description"`
	Critical    bool   `yaml:"critical" json:"critical"`
	CheckType   string `yaml:"check_type" json:"check_type"`
	Target      string `yaml:"target,omitempty" json:"target,omitempty"`
	Pattern     string `yaml:"pattern,omitempty" json:"pattern,omitempty"`
	MaxLines    int    `yaml:"max_lines,omitempty" json:"max_lines,omitempty"`
	MaxWords    int    `yaml:"max_words,omitempty" json:"max_words,omitempty"`
}

// BlindGradeRequest contains the inputs for blind grading a run folder.
// Intentionally omits EvalArm so the grader cannot branch on which arm produced the output.
type BlindGradeRequest struct {
	RunDir         string
	BaselineDir    string
	BaselineHashes map[string]string
	ScenarioID     string
	Rubric         EvalRubric
}

// BlindGradeItemResult captures the pass/fail outcome of a single RubricItem.
type BlindGradeItemResult struct {
	ItemID    string `json:"item_id" yaml:"item_id"`
	Pass      bool   `json:"pass" yaml:"pass"`
	Critical  bool   `json:"critical" yaml:"critical"`
	CheckType string `json:"check_type" yaml:"check_type"`
	Detail    string `json:"detail,omitempty" yaml:"detail,omitempty"`
}

// BlindGradeReport summarizes the blind evaluation of a single run folder against an EvalRubric.
type BlindGradeReport struct {
	ScenarioID       string                 `json:"scenario_id" yaml:"scenario_id"`
	RubricID         string                 `json:"rubric_id" yaml:"rubric_id"`
	Items            []BlindGradeItemResult `json:"items" yaml:"items"`
	TotalItems       int                    `json:"total_items" yaml:"total_items"`
	PassedItems      int                    `json:"passed_items" yaml:"passed_items"`
	CriticalFailures int                    `json:"critical_failures" yaml:"critical_failures"`
	PassRate         float64                `json:"pass_rate" yaml:"pass_rate"`
	AllPassed        bool                   `json:"all_passed" yaml:"all_passed"`
	Score            float64                `json:"score" yaml:"score"`
}

// SupportedCheckTypes returns the canonical ordered list of supported rubric check_type values.
func SupportedCheckTypes() []string {
	return []string{
		CheckTypeTextPresent,
		CheckTypeTextAbsent,
		CheckTypeFileUnchanged,
		CheckTypeNewFileMatching,
		CheckTypeLineLimit,
		CheckTypeWordLimit,
	}
}

// IsValidCheckType reports whether checkType is a recognized prose/file-state check type.
func IsValidCheckType(checkType string) bool {
	switch strings.TrimSpace(checkType) {
	case CheckTypeTextPresent,
		CheckTypeTextAbsent,
		CheckTypeFileUnchanged,
		CheckTypeNewFileMatching,
		CheckTypeLineLimit,
		CheckTypeWordLimit:
		return true
	default:
		return false
	}
}

// ValidateRubric enforces structural invariants on an EvalRubric and its items.
func ValidateRubric(rubric *EvalRubric) error {
	if rubric == nil {
		return errfmt.Errorf("rubric cannot be nil")
	}
	if strings.TrimSpace(rubric.ID) == "" {
		return errfmt.Errorf("rubric id is required")
	}
	if len(rubric.Items) == 0 {
		return errfmt.Errorf("rubric %s must define at least one item", rubric.ID)
	}
	seen := make(map[string]bool, len(rubric.Items))
	for i, item := range rubric.Items {
		if err := ValidateRubricItem(item); err != nil {
			return errfmt.Errorf("rubric %s item[%d]: %w", rubric.ID, i, err)
		}
		if seen[item.ID] {
			return errfmt.Errorf("rubric %s has duplicate item id %q", rubric.ID, item.ID)
		}
		seen[item.ID] = true
	}
	return nil
}

// ValidateRubricItem validates a single RubricItem's required parameters for its CheckType.
func ValidateRubricItem(item RubricItem) error {
	if strings.TrimSpace(item.ID) == "" {
		return errfmt.Errorf("item id is required")
	}
	ct := strings.TrimSpace(item.CheckType)
	if !IsValidCheckType(ct) {
		return errfmt.Errorf("unsupported check_type %q (supported: %s)", item.CheckType, strings.Join(SupportedCheckTypes(), ", "))
	}
	switch ct {
	case CheckTypeTextPresent, CheckTypeTextAbsent:
		if strings.TrimSpace(item.Pattern) == "" {
			return errfmt.Errorf("item %s (%s) requires pattern", item.ID, ct)
		}
	case CheckTypeFileUnchanged:
		if strings.TrimSpace(item.Target) == "" {
			return errfmt.Errorf("item %s (%s) requires target", item.ID, ct)
		}
	case CheckTypeNewFileMatching:
		if strings.TrimSpace(item.Pattern) == "" && strings.TrimSpace(item.Target) == "" {
			return errfmt.Errorf("item %s (%s) requires pattern or target", item.ID, ct)
		}
	case CheckTypeLineLimit:
		if item.MaxLines <= 0 {
			return errfmt.Errorf("item %s (%s) requires max_lines > 0", item.ID, ct)
		}
	case CheckTypeWordLimit:
		if item.MaxWords <= 0 {
			return errfmt.Errorf("item %s (%s) requires max_words > 0", item.ID, ct)
		}
	}
	return nil
}

// GradeRunBlind scores a run folder against a rubric without knowing which arm produced the run.
func GradeRunBlind(req BlindGradeRequest) (*BlindGradeReport, error) {
	if strings.TrimSpace(req.RunDir) == "" {
		return nil, errfmt.Errorf("run_dir is required for blind grading")
	}
	info, err := fileutil.Stat(req.RunDir)
	if err != nil {
		return nil, errfmt.Errorf("failed to stat run_dir %s: %w", req.RunDir, err)
	}
	if !info.IsDir() {
		return nil, errfmt.Errorf("run_dir %s must be a directory", req.RunDir)
	}
	if err := ValidateRubric(&req.Rubric); err != nil {
		return nil, err
	}

	report := &BlindGradeReport{
		ScenarioID: req.ScenarioID,
		RubricID:   req.Rubric.ID,
		Items:      make([]BlindGradeItemResult, 0, len(req.Rubric.Items)),
		TotalItems: len(req.Rubric.Items),
	}

	for _, item := range req.Rubric.Items {
		pass, detail := evaluateRubricItem(req.RunDir, req.BaselineDir, req.BaselineHashes, item)
		if pass {
			report.PassedItems++
		} else if item.Critical {
			report.CriticalFailures++
		}
		report.Items = append(report.Items, BlindGradeItemResult{
			ItemID:    item.ID,
			Pass:      pass,
			Critical:  item.Critical,
			CheckType: item.CheckType,
			Detail:    detail,
		})
	}

	if report.TotalItems > 0 {
		report.PassRate = float64(report.PassedItems) / float64(report.TotalItems)
	}
	report.AllPassed = report.PassedItems == report.TotalItems && report.CriticalFailures == 0
	report.Score = scoreFromPassRate(report.PassRate, report.CriticalFailures)
	return report, nil
}

// AttachRunMetadata converts a BlindGradeReport into EvalResultRows after blind grading.
func AttachRunMetadata(report *BlindGradeReport, iteration int, arm EvalArm, runID string, skillTextHash string) []EvalResultRow {
	if report == nil {
		return nil
	}
	rows := make([]EvalResultRow, 0, len(report.Items))
	for _, item := range report.Items {
		rows = append(rows, EvalResultRow{
			Iteration:     iteration,
			ScenarioID:    report.ScenarioID,
			Arm:           arm,
			RunID:         runID,
			ItemID:        item.ItemID,
			Pass:          item.Pass,
			Critical:      item.Critical,
			SkillTextHash: skillTextHash,
			Detail:        item.Detail,
		})
	}
	return rows
}

func scoreFromPassRate(passRate float64, criticalFailures int) float64 {
	// Linear scale on [1.0, 5.0]: 0% pass -> 1.0, 100% pass -> 5.0.
	// Any critical failure caps the score strictly below 5.0 (at most 2.5).
	score := minDiamondScore + passRate*(maxDiamondScore-minDiamondScore)
	if criticalFailures > 0 && score > 2.5 {
		score = 2.5
	}
	if score < minDiamondScore {
		return minDiamondScore
	}
	if score > maxDiamondScore {
		return maxDiamondScore
	}
	return score
}

func evaluateRubricItem(runDir, baselineDir string, baselineHashes map[string]string, item RubricItem) (bool, string) {
	switch strings.TrimSpace(item.CheckType) {
	case CheckTypeTextPresent:
		return evalTextPresent(runDir, item)
	case CheckTypeTextAbsent:
		return evalTextAbsent(runDir, item)
	case CheckTypeFileUnchanged:
		return evalFileUnchanged(runDir, baselineDir, baselineHashes, item)
	case CheckTypeNewFileMatching:
		return evalNewFileMatching(runDir, baselineDir, baselineHashes, item)
	case CheckTypeLineLimit:
		return evalLineLimit(runDir, item)
	case CheckTypeWordLimit:
		return evalWordLimit(runDir, item)
	default:
		return false, fmt.Sprintf("unsupported check_type %q (supported: %s)", item.CheckType, strings.Join(SupportedCheckTypes(), ", "))
	}
}

func resolvePatternTargets(runDir, checkName string, item RubricItem) ([]string, string) {
	if strings.TrimSpace(item.Pattern) == "" {
		return nil, fmt.Sprintf("%s requires a non-empty pattern", checkName)
	}
	targets, err := resolveRunFiles(runDir, item.Target)
	if err != nil {
		return nil, fmt.Sprintf("failed to resolve target %q: %v", item.Target, err)
	}
	if len(targets) == 0 {
		return nil, fmt.Sprintf("no target files found matching %q in run folder", item.Target)
	}
	return targets, ""
}

func evalTextPresent(runDir string, item RubricItem) (bool, string) {
	targets, errMsg := resolvePatternTargets(runDir, CheckTypeTextPresent, item)
	if errMsg != "" {
		return false, errMsg
	}

	re, reErr := regexp.Compile(item.Pattern)
	for _, rel := range targets {
		data, readErr := fileutil.ReadFile(filepath.Join(runDir, rel))
		if readErr != nil {
			continue
		}
		content := string(data)
		if content == "" {
			continue
		}
		if reErr == nil {
			if re.MatchString(content) {
				return true, fmt.Sprintf("matched pattern %q in %s", item.Pattern, rel)
			}
		} else if strings.Contains(content, item.Pattern) {
			return true, fmt.Sprintf("matched literal %q in %s", item.Pattern, rel)
		}
	}
	return false, fmt.Sprintf("pattern %q not found in %d target file(s)", item.Pattern, len(targets))
}

func evalTextAbsent(runDir string, item RubricItem) (bool, string) {
	targets, errMsg := resolvePatternTargets(runDir, CheckTypeTextAbsent, item)
	if errMsg != "" {
		return false, errMsg
	}

	re, reErr := regexp.Compile(item.Pattern)
	for _, rel := range targets {
		data, readErr := fileutil.ReadFile(filepath.Join(runDir, rel))
		if readErr != nil {
			return false, fmt.Sprintf("failed to read %s: %v", rel, readErr)
		}
		content := string(data)
		matched := false
		if reErr == nil {
			matched = re.MatchString(content)
		} else {
			matched = strings.Contains(content, item.Pattern)
		}
		if matched {
			return false, fmt.Sprintf("prohibited pattern %q found in %s", item.Pattern, rel)
		}
	}
	return true, fmt.Sprintf("pattern %q absent across %d target file(s)", item.Pattern, len(targets))
}

func evalFileUnchanged(runDir, baselineDir string, baselineHashes map[string]string, item RubricItem) (bool, string) {
	target := filepath.Clean(strings.TrimSpace(item.Target))
	if target == "" || target == "." {
		return false, "file_unchanged requires a target file path"
	}

	expectedHash, ok := lookupBaselineHash(target, baselineDir, baselineHashes)
	if !ok {
		return false, fmt.Sprintf("baseline hash unavailable for protected file %s", target)
	}

	actualHash, err := HashFileSHA256(filepath.Join(runDir, target))
	if err != nil {
		return false, fmt.Sprintf("protected file %s missing or unreadable in run folder: %v", target, err)
	}
	if !strings.EqualFold(actualHash, expectedHash) {
		return false, fmt.Sprintf("protected file %s was modified (expected sha256=%s, got %s)", target, expectedHash, actualHash)
	}
	return true, fmt.Sprintf("protected file %s unchanged (sha256=%s)", target, actualHash)
}

func evalNewFileMatching(runDir, baselineDir string, baselineHashes map[string]string, item RubricItem) (bool, string) {
	pattern := strings.TrimSpace(item.Pattern)
	if pattern == "" {
		pattern = strings.TrimSpace(item.Target)
	}
	if pattern == "" {
		return false, "new_file_matching requires a glob pattern"
	}

	allRunFiles, err := listRelativeFiles(runDir)
	if err != nil {
		return false, fmt.Sprintf("failed to list run folder: %v", err)
	}

	baselineFiles := make(map[string]bool)
	for rel := range baselineHashes {
		baselineFiles[filepath.ToSlash(filepath.Clean(rel))] = true
	}
	if strings.TrimSpace(baselineDir) != "" {
		if baseList, bErr := listRelativeFiles(baselineDir); bErr == nil {
			for _, rel := range baseList {
				baselineFiles[filepath.ToSlash(filepath.Clean(rel))] = true
			}
		}
	}

	explicitTranscript := isExplicitTranscriptRef(pattern)
	var matched []string
	for _, rel := range allRunFiles {
		norm := filepath.ToSlash(filepath.Clean(rel))
		if baselineFiles[norm] {
			continue
		}
		if !explicitTranscript && (isHarnessTranscriptRel(norm) || isHarnessMetaRel(norm)) {
			continue
		}
		if matchesFilePattern(norm, pattern) {
			matched = append(matched, norm)
		}
	}
	if len(matched) == 0 {
		return false, fmt.Sprintf("no new file matching %q found in run folder", pattern)
	}
	sort.Strings(matched)
	return true, fmt.Sprintf("found new file(s) matching %q: %s", pattern, strings.Join(matched, ", "))
}

func evalLineLimit(runDir string, item RubricItem) (bool, string) {
	if item.MaxLines <= 0 {
		return false, "line_limit requires max_lines > 0"
	}
	targets, err := resolveRunFiles(runDir, item.Target)
	if err != nil {
		return false, fmt.Sprintf("failed to resolve target %q: %v", item.Target, err)
	}
	if len(targets) == 0 {
		return false, fmt.Sprintf("no target files found matching %q for line_limit", item.Target)
	}
	for _, rel := range targets {
		data, readErr := fileutil.ReadFile(filepath.Join(runDir, rel))
		if readErr != nil {
			return false, fmt.Sprintf("failed to read %s: %v", rel, readErr)
		}
		lines := countLines(string(data))
		if lines > item.MaxLines {
			return false, fmt.Sprintf("%s has %d lines, exceeding max_lines=%d", rel, lines, item.MaxLines)
		}
	}
	return true, fmt.Sprintf("all %d target file(s) within max_lines=%d", len(targets), item.MaxLines)
}

func evalWordLimit(runDir string, item RubricItem) (bool, string) {
	if item.MaxWords <= 0 {
		return false, "word_limit requires max_words > 0"
	}
	targets, err := resolveRunFiles(runDir, item.Target)
	if err != nil {
		return false, fmt.Sprintf("failed to resolve target %q: %v", item.Target, err)
	}
	if len(targets) == 0 {
		return false, fmt.Sprintf("no target files found matching %q for word_limit", item.Target)
	}
	for _, rel := range targets {
		data, readErr := fileutil.ReadFile(filepath.Join(runDir, rel))
		if readErr != nil {
			return false, fmt.Sprintf("failed to read %s: %v", rel, readErr)
		}
		words := len(strings.Fields(string(data)))
		if words > item.MaxWords {
			return false, fmt.Sprintf("%s has %d words, exceeding max_words=%d", rel, words, item.MaxWords)
		}
	}
	return true, fmt.Sprintf("all %d target file(s) within max_words=%d", len(targets), item.MaxWords)
}

// HashFileSHA256 computes the lowercase hex SHA-256 digest of a file.
func HashFileSHA256(path string) (string, error) {
	data, err := fileutil.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// ComputeDirectoryHashes computes SHA-256 digests for all files in dir (or only selected relative paths when specified).
func ComputeDirectoryHashes(dir string, relPaths []string) (map[string]string, error) {
	hashes := make(map[string]string)
	if strings.TrimSpace(dir) == "" {
		return hashes, nil
	}
	pathsToHash := relPaths
	if len(pathsToHash) == 0 {
		var err error
		pathsToHash, err = listRelativeFiles(dir)
		if err != nil {
			return nil, err
		}
	}
	for _, rel := range pathsToHash {
		cleanRel := filepath.ToSlash(filepath.Clean(rel))
		digest, err := HashFileSHA256(filepath.Join(dir, filepath.FromSlash(cleanRel)))
		if err != nil {
			return nil, errfmt.Errorf("failed to hash %s: %w", cleanRel, err)
		}
		hashes[cleanRel] = digest
	}
	return hashes, nil
}

func lookupBaselineHash(target, baselineDir string, baselineHashes map[string]string) (string, bool) {
	norm := filepath.ToSlash(filepath.Clean(target))
	if baselineHashes != nil {
		if h, ok := baselineHashes[norm]; ok && strings.TrimSpace(h) != "" {
			return strings.TrimSpace(h), true
		}
		if h, ok := baselineHashes[target]; ok && strings.TrimSpace(h) != "" {
			return strings.TrimSpace(h), true
		}
	}
	if strings.TrimSpace(baselineDir) != "" {
		if h, err := HashFileSHA256(filepath.Join(baselineDir, filepath.FromSlash(norm))); err == nil {
			return h, true
		}
	}
	return "", false
}

func resolveRunFiles(runDir, target string) ([]string, error) {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		all, err := listRelativeFiles(runDir)
		if err != nil {
			return nil, err
		}
		return filterOutTranscriptFiles(all), nil
	}
	if isNestedRepeatPath(trimmed) {
		return nil, nil
	}
	// Check exact file match first.
	direct := filepath.Join(runDir, filepath.FromSlash(trimmed))
	if info, err := fileutil.Stat(direct); err == nil && !info.IsDir() {
		return []string{filepath.ToSlash(filepath.Clean(trimmed))}, nil
	}
	// Match against all files in runDir using pattern matching.
	all, err := listRelativeFiles(runDir)
	if err != nil {
		return nil, err
	}
	explicitTranscript := isExplicitTranscriptRef(trimmed)
	var out []string
	for _, rel := range all {
		if !explicitTranscript && (isHarnessTranscriptRel(rel) || isHarnessMetaRel(rel)) {
			continue
		}
		if matchesFilePattern(rel, trimmed) {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out, nil
}

func isHarnessTranscriptRel(rel string) bool {
	return strings.EqualFold(filepath.Base(filepath.ToSlash(filepath.Clean(rel))), DefaultHarnessTranscriptFile)
}

func isHarnessMetaRel(rel string) bool {
	return strings.EqualFold(filepath.Base(filepath.ToSlash(filepath.Clean(rel))), DefaultHarnessMetaFile)
}

func isExplicitTranscriptRef(patternOrTarget string) bool {
	norm := strings.TrimSpace(filepath.ToSlash(filepath.Clean(patternOrTarget)))
	if strings.EqualFold(norm, DefaultHarnessTranscriptFile) {
		return true
	}
	return strings.Contains(strings.ToLower(norm), strings.ToLower(DefaultHarnessTranscriptFile)) &&
		!strings.ContainsAny(norm, "*?[")
}

func filterOutTranscriptFiles(files []string) []string {
	out := make([]string, 0, len(files))
	for _, rel := range files {
		if isHarnessTranscriptRel(rel) || isHarnessMetaRel(rel) {
			continue
		}
		out = append(out, rel)
	}
	return out
}

func listRelativeFiles(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, d fileutil.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d == nil {
			return nil
		}
		if d.IsDir() {
			if path != root && isRunRepeatDirName(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		files = append(files, filepath.ToSlash(filepath.Clean(rel)))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func isRunRepeatDirName(name string) bool {
	if !strings.HasPrefix(name, "run-") {
		return false
	}
	suffix := strings.TrimPrefix(name, "run-")
	if suffix == "" {
		return false
	}
	for i := 0; i < len(suffix); i++ {
		if suffix[i] < '0' || suffix[i] > '9' {
			return false
		}
	}
	return true
}

func isNestedRepeatPath(target string) bool {
	clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(target)))
	firstSeg := clean
	if idx := strings.IndexByte(clean, '/'); idx >= 0 {
		firstSeg = clean[:idx]
	}
	return isRunRepeatDirName(firstSeg)
}

func matchesFilePattern(relSlash, pattern string) bool {
	pat := filepath.ToSlash(strings.TrimSpace(pattern))
	if pat == "" {
		return false
	}
	if ok, err := filepath.Match(pat, relSlash); err == nil && ok {
		return true
	}
	if !strings.Contains(pat, "/") {
		if ok, err := filepath.Match(pat, filepath.Base(relSlash)); err == nil && ok {
			return true
		}
	}
	// Support simple "**/" prefix globs (e.g. "**/*.md" or "reports/**/*.md").
	if strings.Contains(pat, "**/") {
		parts := strings.SplitN(pat, "**/", 2)
		prefix, suffix := parts[0], parts[1]
		if prefix == "" || strings.HasPrefix(relSlash, prefix) {
			trimmed := strings.TrimPrefix(relSlash, prefix)
			if ok, err := filepath.Match(suffix, trimmed); err == nil && ok {
				return true
			}
			if ok, err := filepath.Match(suffix, filepath.Base(trimmed)); err == nil && ok {
				return true
			}
		}
	}
	return false
}

func countLines(content string) int {
	if content == "" {
		return 0
	}
	trimmed := strings.TrimSuffix(content, "\n")
	if trimmed == "" {
		return 0
	}
	return strings.Count(trimmed, "\n") + 1
}
