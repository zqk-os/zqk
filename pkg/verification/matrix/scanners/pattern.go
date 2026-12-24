package scanners

import (
	"bufio"
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/safepath"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/verification/matrix"
)

const (
	patternScannerInitBufBytes = 65536
	patternScannerMaxBufBytes  = 4194304
)

// Standard regex definitions for universal anti-hardcoding and security patterns.
var (
	rxHardcodedIP      = regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\.){3}(?:25[0-5]|2[0-4][0-9]|[01]?[0-9][0-9]?)\b`)
	rxHardcodedUserDir = regexp.MustCompile(`/(?:Users|home)/[a-zA-Z0-9_\.\-]+`)
	rxRawPermOctal     = regexp.MustCompile(`\b0[67][0-7]{2}\b`)
	rxHardcodedRelease = regexp.MustCompile(`"v[0-9]+\.[0-9]+\.[0-9]+(?:-[a-zA-Z0-9\.\-]+)?"`)
	rxHardcodedSecret  = regexp.MustCompile(`(?i)(?:bearer\s+[a-zA-Z0-9_\-\.]{20,}|ghp_[a-zA-Z0-9]{20,}|sk_live_[a-zA-Z0-9]{20,}|AKIA[0-9A-Z]{16})`)
)

// PatternRule defines a declarative pattern inspection rule.
type PatternRule struct {
	ID               string               `json:"id" yaml:"id"`
	Message          string               `json:"message" yaml:"message"`
	Severity         string               `json:"severity" yaml:"severity"` // "critical", "error", "warning", "info"
	Pattern          string               `json:"pattern,omitempty" yaml:"pattern,omitempty"`
	Regex            *regexp.Regexp       `json:"-" yaml:"-"`
	TargetClasses    []matrix.FileClass   `json:"target_classes,omitempty" yaml:"target_classes,omitempty"`
	ExcludeClasses   []matrix.FileClass   `json:"exclude_classes,omitempty" yaml:"exclude_classes,omitempty"`
	IgnoreIfContains []string             `json:"ignore_if_contains,omitempty" yaml:"ignore_if_contains,omitempty"`
	Dimension        matrix.DimensionCode `json:"dimension,omitempty" yaml:"dimension,omitempty"`
}

// Compile compiles the rule's Pattern string into Regex if not already compiled.
func (r *PatternRule) Compile() error {
	if r == nil {
		return fmt.Errorf("pattern rule is nil")
	}
	if r.Regex != nil {
		return nil
	}
	if r.Pattern != "" {
		rx, err := regexp.Compile(r.Pattern)
		if err != nil {
			return fmt.Errorf("invalid pattern regex %q for rule %s: %w", r.Pattern, r.ID, err)
		}
		r.Regex = rx
	}
	return nil
}

// DefaultPatternRules returns the standard set of pattern rules for anti-hardcoding and secrets.
func DefaultPatternRules() []PatternRule {
	return []PatternRule{
		{
			ID:             "no-hardcoded-user-path",
			Message:        "Forbidden hardcoded absolute user home directory path detected",
			Severity:       "error",
			Regex:          rxHardcodedUserDir,
			ExcludeClasses: []matrix.FileClass{matrix.ClassDocs, matrix.ClassConfigFile},
			Dimension:      matrix.DimensionHCODE,
		},
		{
			ID:               "no-hardcoded-release-tag",
			Message:          "Production code contains hardcoded semantic version release tag; use build variables or configuration",
			Severity:         "error",
			Regex:            rxHardcodedRelease,
			TargetClasses:    []matrix.FileClass{matrix.ClassSource},
			IgnoreIfContains: []string{"example", "mock"},
			Dimension:        matrix.DimensionHCODE,
		},
		{
			ID:               "no-raw-permission-octal",
			Message:          "Raw octal file permission literal used in production code; prefer symbolic permission constants",
			Severity:         "error",
			Regex:            rxRawPermOctal,
			TargetClasses:    []matrix.FileClass{matrix.ClassSource},
			IgnoreIfContains: []string{"fileutil", "permissions"},
			Dimension:        matrix.DimensionHCODE,
		},
		{
			ID:        "no-hardcoded-secret",
			Message:   "Potential secret, API key, or authentication token pattern detected",
			Severity:  "error",
			Regex:     rxHardcodedSecret,
			Dimension: matrix.DimensionSECOBS,
		},
		{
			ID:               "no-hardcoded-ip",
			Message:          "Hardcoded IP address literal detected in non-test file",
			Severity:         "warning",
			Regex:            rxHardcodedIP,
			ExcludeClasses:   []matrix.FileClass{matrix.ClassTest, matrix.ClassDocs, matrix.ClassConfigFile},
			IgnoreIfContains: []string{"127.0.0.1", "0.0.0.0"},
			Dimension:        matrix.DimensionHCODE,
		},
	}
}

// PatternScanner is a generic, language-agnostic scanner executing declarative regex pattern rules.
type PatternScanner struct {
	checkID string
	rules   []PatternRule
}

// NewPatternScanner creates a new PatternScanner with the given check ID and pattern rules.
func NewPatternScanner(checkID string, rules ...PatternRule) *PatternScanner {
	if checkID == "" {
		checkID = "pattern-scanner"
	}
	s := &PatternScanner{
		checkID: checkID,
	}
	s.AddRules(rules...)
	return s
}

// AddRules appends pattern rules to the scanner, compiling any uncompiled regexes.
func (s *PatternScanner) AddRules(rules ...PatternRule) *PatternScanner {
	if s == nil {
		return nil
	}
	for _, r := range rules {
		if err := r.Compile(); err != nil {
			logging.LogSwallowedError(err)
		}
		s.rules = append(s.rules, r)
	}
	return s
}

// Rules returns a copy of the active pattern rules.
func (s *PatternScanner) Rules() []PatternRule {
	if s == nil {
		return nil
	}
	cp := make([]PatternRule, len(s.rules))
	copy(cp, s.rules)
	return cp
}

func (s *PatternScanner) failedResult(feedback string, findings []matrix.Finding) matrix.CheckResult {
	return matrix.CheckResult{
		CheckID:     s.checkID,
		Status:      matrix.CheckStatusFailed,
		Evaluator:   "scanner:" + s.checkID,
		EvaluatedAt: time.Now().UTC(),
		Feedback:    feedback,
		Findings:    findings,
	}
}

func isSkippablePatternLine(trimmed string) bool {
	return trimmed == "" ||
		strings.HasPrefix(trimmed, "//") ||
		strings.HasPrefix(trimmed, "#") ||
		strings.HasPrefix(trimmed, "/*") ||
		strings.HasPrefix(trimmed, "*") ||
		strings.HasPrefix(trimmed, "--") ||
		strings.HasPrefix(trimmed, ";")
}

func (r PatternRule) appliesToEntry(entry *matrix.FileEntry, line string) bool {
	if r.Regex == nil {
		return false
	}
	if len(r.TargetClasses) > 0 && !containsFileClass(r.TargetClasses, entry.Class) {
		return false
	}
	if len(r.ExcludeClasses) > 0 && containsFileClass(r.ExcludeClasses, entry.Class) {
		return false
	}
	for _, ign := range r.IgnoreIfContains {
		if strings.Contains(line, ign) || strings.Contains(entry.Path, ign) {
			return false
		}
	}
	return true
}

func containsFileClass(classes []matrix.FileClass, target matrix.FileClass) bool {
	for _, fc := range classes {
		if fc == target {
			return true
		}
	}
	return false
}

func (s *PatternScanner) matchLine(entry *matrix.FileEntry, line string, lineNum int) []matrix.Finding {
	var matched []matrix.Finding
	for _, rule := range s.rules {
		if !rule.appliesToEntry(entry, line) {
			continue
		}
		if rule.Regex.MatchString(line) {
			matched = append(matched, matrix.Finding{
				Line:     lineNum,
				RuleID:   rule.ID,
				Message:  rule.Message,
				Severity: rule.Severity,
				Category: string(rule.Dimension),
			})
		}
	}
	return matched
}

func (s *PatternScanner) summarizeFindings(entryPath string, findings []matrix.Finding) (matrix.CheckStatus, string) {
	for _, f := range findings {
		if f.Severity == "error" || f.Severity == "critical" {
			return matrix.CheckStatusFailed, fmt.Sprintf("Found %d pattern violations in %s.", len(findings), entryPath)
		}
	}
	return matrix.CheckStatusPassed, fmt.Sprintf("All %s pattern checks passed.", s.checkID)
}

// Run executes all configured pattern rules line-by-line against the target file.
func (s *PatternScanner) Run(ctx context.Context, repoRoot string, entry *matrix.FileEntry) (matrix.CheckResult, error) {
	if s == nil {
		return matrix.CheckResult{
			Status:      matrix.CheckStatusFailed,
			EvaluatedAt: time.Now().UTC(),
			Feedback:    "PatternScanner is nil",
		}, fmt.Errorf("pattern scanner is nil")
	}
	if entry == nil {
		return s.failedResult("FileEntry is nil", nil), fmt.Errorf("file entry is nil")
	}
	fullPath, err := safepath.JoinUnderRoot(repoRoot, entry.Path)
	if err != nil {
		return s.failedResult(fmt.Sprintf("Invalid file path %q: %v", entry.Path, err), nil), err
	}
	file, err := fileutil.OpenRead(fullPath)
	if err != nil {
		return s.failedResult(fmt.Sprintf("Failed to open file: %v", err), nil), err
	}
	defer func() {
		if closeErr := file.Close(); closeErr != nil {
			logging.LogSwallowedError(closeErr)
		}
	}()

	var findings []matrix.Finding
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, patternScannerInitBufBytes), patternScannerMaxBufBytes)
	lineNum := 0

	for scanner.Scan() {
		if ctx != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return s.failedResult(fmt.Sprintf("Scan canceled: %v", ctxErr), nil), ctxErr
			}
		}
		lineNum++
		line := scanner.Text()
		if isSkippablePatternLine(strings.TrimSpace(line)) {
			continue
		}
		findings = append(findings, s.matchLine(entry, line, lineNum)...)
	}

	if err := scanner.Err(); err != nil {
		return s.failedResult(fmt.Sprintf("Failed to scan file %s: %v", entry.Path, err), findings), err
	}

	status, feedback := s.summarizeFindings(entry.Path, findings)
	return matrix.CheckResult{
		CheckID:     s.checkID,
		Status:      status,
		Evaluator:   "scanner:" + s.checkID,
		EvaluatedAt: time.Now().UTC(),
		Feedback:    feedback,
		Findings:    findings,
	}, nil
}
