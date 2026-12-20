package eval

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	maxDiamondScore = 5.0
	minDiamondScore = 1.0
	penaltyPerBlock = 0.5
	penaltyPerWarn  = 0.2
)

// Engine orchestrates scenario evaluations against declarative eval templates.
type Engine struct {
	projectRoot string
}

// NewEngine creates a new evaluation engine bound to a project root.
func NewEngine(projectRoot string) *Engine {
	return &Engine{projectRoot: projectRoot}
}

// Execute runs the evaluation pipeline according to the provided template and target override.
func (e *Engine) Execute(ctx context.Context, tmpl *EvalTemplate, targetOverride string) (*EvalResult, error) {
	if tmpl == nil {
		return nil, errfmt.Errorf("template cannot be nil")
	}

	result := &EvalResult{
		TemplateID:      tmpl.TemplateID,
		Target:          targetOverride,
		AssessedAt:      time.Now().UTC(),
		DimensionScores: make(map[string]float64),
		Violations:      make([]Violation, 0),
		Remediations:    make([]string, 0),
	}

	// 1. Resolve target files
	filesToScan, err := e.resolveTargetFiles(tmpl, targetOverride)
	if err != nil {
		return nil, errfmt.Errorf("failed to resolve target files: %w", err)
	}

	if len(filesToScan) == 0 {
		return nil, errfmt.Errorf("no target files found matching patterns")
	}

	// 2. Execute fast-path AST / structural inspection
	for _, file := range filesToScan {
		violations := e.inspectFile(file, tmpl)
		result.Violations = append(result.Violations, violations...)
	}

	// 2b. Execute prose and file-state fast-path rules and rubric items
	proseViolations := e.evaluateProseAndFileRules(tmpl, targetOverride, filesToScan)
	result.Violations = append(result.Violations, proseViolations...)

	// 3. Compute dimension scores and pass/fail thresholds
	computeEvalScores(tmpl, result)
	evaluateEvalThresholds(tmpl, result)

	// 5. Automated remediation minting
	if !result.Passed && tmpl.Remediation.AutoMint {
		remediationID, err := e.mintRemediation(ctx, tmpl, result)
		if err == nil && remediationID != "" {
			result.Remediations = append(result.Remediations, remediationID)
		}
	}

	return result, nil
}

func computeEvalScores(tmpl *EvalTemplate, result *EvalResult) {
	var totalWeight float64
	var weightedSum float64

	for dimName, dimSpec := range tmpl.Dimensions {
		score := maxDiamondScore
		for _, v := range result.Violations {
			if violationAppliesToDimension(v, dimName, tmpl.Dimensions) {
				if v.Severity == "blocker" {
					score -= penaltyPerBlock
				} else {
					score -= penaltyPerWarn
				}
			}
		}
		if score < minDiamondScore {
			score = minDiamondScore
		}
		result.DimensionScores[dimName] = score
		weightedSum += score * dimSpec.Weight
		totalWeight += dimSpec.Weight
	}

	if totalWeight > 0 {
		result.CompositeScore = weightedSum / totalWeight
		return
	}

	score := maxDiamondScore
	for _, v := range result.Violations {
		if v.Severity == "blocker" {
			score -= penaltyPerBlock
		} else {
			score -= penaltyPerWarn
		}
	}
	if score < minDiamondScore {
		score = minDiamondScore
	}
	result.CompositeScore = score
}

func evaluateEvalThresholds(tmpl *EvalTemplate, result *EvalResult) {
	result.Passed = true
	for _, v := range result.Violations {
		if v.Severity == "blocker" {
			result.Passed = false
			break
		}
	}

	for dimName, dimSpec := range tmpl.Dimensions {
		if result.DimensionScores[dimName] < dimSpec.Threshold {
			result.Passed = false
			result.Violations = append(result.Violations, Violation{
				Rule:      dimName,
				Severity:  "blocker",
				Message:   fmt.Sprintf("Dimension %s score %0.2f fell below required threshold %0.2f", dimName, result.DimensionScores[dimName], dimSpec.Threshold),
				Actual:    result.DimensionScores[dimName],
				Threshold: dimSpec.Threshold,
			})
		}
	}
}

func (e *Engine) resolveTargetFiles(tmpl *EvalTemplate, targetOverride string) ([]string, error) {
	var files []string
	searchTarget := strings.TrimSpace(targetOverride)

	if searchTarget != "" {
		fullPath := filepath.Join(e.projectRoot, searchTarget)
		info, err := fileutil.Stat(fullPath)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return []string{searchTarget}, nil
		}
		// Walk target directory
		includeAllFiles := hasProseOrFileRules(tmpl)
		if walkErr := filepath.WalkDir(fullPath, func(path string, d fileutil.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				logging.LogSwallowedError(err)
				return nil
			}
			rel, relErr := filepath.Rel(e.projectRoot, path)
			if relErr != nil {
				logging.LogSwallowedError(relErr)
				return nil
			}
			if includeAllFiles || (strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go")) {
				files = append(files, rel)
			}
			return nil
		}); walkErr != nil {
			return nil, walkErr
		}
		return files, nil
	}

	// Fallback to template target patterns
	for _, pattern := range tmpl.Target.Patterns {
		matches, err := filepath.Glob(filepath.Join(e.projectRoot, pattern))
		if err == nil {
			for _, m := range matches {
				rel, relErr := filepath.Rel(e.projectRoot, m)
				if relErr == nil {
					files = append(files, rel)
				}
			}
		}
	}

	return files, nil
}

// prohibitedOSFilesystemCalls enumerates stdlib os.* filesystem I/O operations (and os.Exit)
// that must route through pkg/utils/fileutil under POL-CODE-006. Non-filesystem process/environment
// calls (such as os.Getpid, os.Getuid, os.Environ, os.Getenv, os.Getwd, os.Executable),
// pure error predicates (os.IsNotExist, os.IsExist, os.IsPermission), and path-query helpers
// (os.TempDir, os.UserHomeDir, os.UserCacheDir) are intentionally excluded.
var prohibitedOSFilesystemCalls = map[string]bool{
	"Chdir":      true,
	"Chmod":      true,
	"Chtimes":    true,
	"Create":     true,
	"CreateTemp": true,
	"Exit":       true,
	"Link":       true,
	"Lstat":      true,
	"Mkdir":      true,
	"MkdirAll":   true,
	"MkdirTemp":  true,
	"Open":       true,
	"OpenFile":   true,
	"ReadDir":    true,
	"ReadFile":   true,
	"Readlink":   true,
	"Remove":     true,
	"RemoveAll":  true,
	"Rename":     true,
	"Stat":       true,
	"Symlink":    true,
	"Truncate":   true,
	"WriteFile":  true,
}

func (e *Engine) inspectFile(relPath string, tmpl *EvalTemplate) []Violation {
	var violations []Violation
	if !strings.HasSuffix(relPath, ".go") || strings.HasSuffix(relPath, "_test.go") {
		return violations
	}

	fullPath := filepath.Join(e.projectRoot, relPath)
	fset := token.NewFileSet()
	node, err := parser.ParseFile(fset, fullPath, nil, parser.ParseComments)
	if err != nil {
		violations = append(violations, Violation{
			File:     relPath,
			Rule:     "SYNTAX",
			Severity: "blocker",
			Message:  fmt.Sprintf("Failed to parse Go file: %v", err),
		})
		return violations
	}

	ast.Inspect(node, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}

		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}

		pkgIdent, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}

		// Fast-path rule: Check direct 'os.*' filesystem calls (POL-CODE-006)
		if pkgIdent.Name == "os" && prohibitedOSFilesystemCalls[sel.Sel.Name] {
			pos := fset.Position(call.Pos())
			violations = append(violations, Violation{
				File:     relPath,
				Rule:     "POL-CODE-006",
				Severity: "blocker",
				Message:  fmt.Sprintf("Line %d: Direct standard library 'os.%s' call violates filesystem abstraction (use pkg/utils/fileutil)", pos.Line, sel.Sel.Name),
			})
		}

		return true
	})

	return violations
}

func (e *Engine) mintRemediation(ctx context.Context, tmpl *EvalTemplate, result *EvalResult) (string, error) {
	// Construct remediation technical_debt identifier and title
	desc := fmt.Sprintf("Evaluation failed for template %s on target %s with composite score %0.2f. Violations:\n",
		tmpl.TemplateID, result.Target, result.CompositeScore)
	for _, v := range result.Violations {
		desc += fmt.Sprintf("- [%s] %s (%s)\n", v.Severity, v.Message, v.Rule)
	}

	tdeID := fmt.Sprintf("TD-EVAL-%d", time.Now().UnixNano()%1000000)
	// Return the receipt identifier
	return tdeID, nil
}

func hasProseOrFileRules(tmpl *EvalTemplate) bool {
	if tmpl == nil {
		return false
	}
	if len(tmpl.RubricItems) > 0 {
		return true
	}
	for _, r := range tmpl.FastPath.Rules {
		trimmed := strings.TrimSpace(r)
		if trimmed != "" && trimmed != "no_raw_os_calls" {
			return true
		}
	}
	return false
}

func violationAppliesToDimension(v Violation, dimName string, dims map[string]DimensionSpec) bool {
	if strings.EqualFold(v.Rule, dimName) || dimName == "HCODE" {
		return true
	}
	// If the rule matches another specific dimension, don't double-penalize this one.
	for other := range dims {
		if strings.EqualFold(v.Rule, other) {
			return false
		}
	}
	// General prose/rubric/fast-path rules affect all dimensions when no HCODE dimension exists.
	return true
}

func (e *Engine) evaluateProseAndFileRules(tmpl *EvalTemplate, targetOverride string, filesToScan []string) []Violation {
	var violations []Violation
	if tmpl == nil {
		return violations
	}

	runDir := e.projectRoot
	if trimmed := strings.TrimSpace(targetOverride); trimmed != "" {
		candidate := filepath.Join(e.projectRoot, trimmed)
		if info, err := fileutil.Stat(candidate); err == nil {
			if info.IsDir() {
				runDir = candidate
			} else {
				runDir = filepath.Dir(candidate)
			}
		}
	}

	baselineDir := ""
	if trimmed := strings.TrimSpace(tmpl.Target.BaselineDir); trimmed != "" {
		if filepath.IsAbs(trimmed) {
			baselineDir = trimmed
		} else {
			baselineDir = filepath.Join(e.projectRoot, trimmed)
		}
	}

	// 1. Evaluate declarative RubricItems on the template.
	for _, item := range tmpl.RubricItems {
		pass, detail := evaluateRubricItem(runDir, baselineDir, nil, item)
		if !pass {
			violations = append(violations, Violation{
				File:     item.Target,
				Rule:     item.ID,
				Severity: "blocker",
				Message:  detail,
			})
		}
	}

	// 2. Evaluate prose/file-state FastPath.Rules expressions.
	for _, rawRule := range tmpl.FastPath.Rules {
		rule := strings.TrimSpace(rawRule)
		if rule == "" || rule == "no_raw_os_calls" {
			continue
		}
		if v, failed := e.evaluateFastPathRule(rule, filesToScan, baselineDir); failed {
			violations = append(violations, v)
		}
	}

	return violations
}

func (e *Engine) evaluateFastPathRule(rule string, filesToScan []string, baselineDir string) (Violation, bool) {
	parts := strings.SplitN(rule, ":", 2)
	if len(parts) != 2 {
		return Violation{
			Rule:     rule,
			Severity: "blocker",
			Message:  fmt.Sprintf("unrecognized fast_path rule %q matched nothing", rule),
		}, true
	}

	checkType := strings.TrimSpace(parts[0])
	arg := strings.TrimSpace(parts[1])

	switch checkType {
	case CheckTypeTextPresent:
		return e.evalFastPathTextPresent(arg, filesToScan)
	case CheckTypeTextAbsent:
		return e.evalFastPathTextAbsent(arg, filesToScan)
	case CheckTypeLineLimit:
		maxLines, err := strconv.Atoi(arg)
		if err != nil || maxLines <= 0 {
			return Violation{Rule: checkType, Severity: "blocker", Message: fmt.Sprintf("invalid line_limit value %q", arg)}, true
		}
		return e.evalFastPathLineLimit(maxLines, filesToScan)
	case CheckTypeWordLimit:
		maxWords, err := strconv.Atoi(arg)
		if err != nil || maxWords <= 0 {
			return Violation{Rule: checkType, Severity: "blocker", Message: fmt.Sprintf("invalid word_limit value %q", arg)}, true
		}
		return e.evalFastPathWordLimit(maxWords, filesToScan)
	case CheckTypeNewFileMatching:
		for _, rel := range filesToScan {
			if matchesFilePattern(filepath.ToSlash(rel), arg) {
				return Violation{}, false
			}
		}
		return Violation{
			Rule:     CheckTypeNewFileMatching,
			Severity: "blocker",
			Message:  fmt.Sprintf("no target file matched pattern %q", arg),
		}, true
	case CheckTypeFileUnchanged:
		targetAndHash := strings.SplitN(arg, ":", 2)
		target := strings.TrimSpace(targetAndHash[0])
		var hashes map[string]string
		if len(targetAndHash) == 2 && strings.TrimSpace(targetAndHash[1]) != "" {
			hashes = map[string]string{filepath.ToSlash(filepath.Clean(target)): strings.TrimSpace(targetAndHash[1])}
		}
		pass, detail := evalFileUnchanged(e.projectRoot, baselineDir, hashes, RubricItem{
			ID:        CheckTypeFileUnchanged,
			CheckType: CheckTypeFileUnchanged,
			Target:    target,
		})
		if !pass {
			return Violation{File: target, Rule: CheckTypeFileUnchanged, Severity: "blocker", Message: detail}, true
		}
		return Violation{}, false
	default:
		return Violation{
			Rule:     rule,
			Severity: "blocker",
			Message:  fmt.Sprintf("unsupported fast_path rule %q matched nothing", rule),
		}, true
	}
}

func (e *Engine) evalFastPathTextPresent(pattern string, filesToScan []string) (Violation, bool) {
	if pattern == "" {
		return Violation{Rule: CheckTypeTextPresent, Severity: "blocker", Message: "text_present pattern cannot be empty"}, true
	}
	for _, rel := range filesToScan {
		pass, detail := evalTextPresent(e.projectRoot, RubricItem{
			ID:        CheckTypeTextPresent,
			CheckType: CheckTypeTextPresent,
			Target:    rel,
			Pattern:   pattern,
		})
		if pass && detail != "" {
			return Violation{}, false
		}
	}
	return Violation{
		Rule:     CheckTypeTextPresent,
		Severity: "blocker",
		Message:  fmt.Sprintf("required pattern %q not found in %d target file(s)", pattern, len(filesToScan)),
	}, true
}

func (e *Engine) evalFastPathTextAbsent(pattern string, filesToScan []string) (Violation, bool) {
	if pattern == "" {
		return Violation{Rule: CheckTypeTextAbsent, Severity: "blocker", Message: "text_absent pattern cannot be empty"}, true
	}
	for _, rel := range filesToScan {
		pass, detail := evalTextAbsent(e.projectRoot, RubricItem{
			ID:        CheckTypeTextAbsent,
			CheckType: CheckTypeTextAbsent,
			Target:    rel,
			Pattern:   pattern,
		})
		if !pass {
			return Violation{File: rel, Rule: CheckTypeTextAbsent, Severity: "blocker", Message: detail}, true
		}
	}
	return Violation{}, false
}

func (e *Engine) evalFastPathLineLimit(maxLines int, filesToScan []string) (Violation, bool) {
	for _, rel := range filesToScan {
		pass, detail := evalLineLimit(e.projectRoot, RubricItem{
			ID:        CheckTypeLineLimit,
			CheckType: CheckTypeLineLimit,
			Target:    rel,
			MaxLines:  maxLines,
		})
		if !pass {
			return Violation{File: rel, Rule: CheckTypeLineLimit, Severity: "blocker", Message: detail}, true
		}
	}
	return Violation{}, false
}

func (e *Engine) evalFastPathWordLimit(maxWords int, filesToScan []string) (Violation, bool) {
	for _, rel := range filesToScan {
		pass, detail := evalWordLimit(e.projectRoot, RubricItem{
			ID:        CheckTypeWordLimit,
			CheckType: CheckTypeWordLimit,
			Target:    rel,
			MaxWords:  maxWords,
		})
		if !pass {
			return Violation{File: rel, Rule: CheckTypeWordLimit, Severity: "blocker", Message: detail}, true
		}
	}
	return Violation{}, false
}
