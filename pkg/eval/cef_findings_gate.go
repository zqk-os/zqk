package eval

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
)

// Remediation and adversarial resolution tokens recognized by the CEF findings gate.
const (
	RemediationStatusVerified = "verified_remediated"
	RemediationStatusClosed   = "closed"
	RemediationStatusResolved = "resolved"

	AdversarialResolutionRetract = "retract"

	cefFindingsGateExitCode = 1

	cefFindingsInitialScanBufBytes = 64 * 1024
	cefFindingsMaxScanLineBytes    = 1024 * 1024
)

// CEFFinding is the minimal projection of a CEF findings.jsonl row needed for
// the unresolved-P0 fail-closed gate. Fields mirror the CEF finding schema
// without importing host-specific packaging.
type CEFFinding struct {
	FindingID             string   `json:"finding_id"`
	Severity              string   `json:"severity"`
	LensID                string   `json:"lens_id"`
	DiamondAxes           []string `json:"diamond_axes"`
	Title                 string   `json:"title,omitempty"`
	RemediationStatus     string   `json:"remediation_status,omitempty"`
	AdversarialResolution string   `json:"-"`
	PriorityTier          string   `json:"priority_tier,omitempty"`
	Adversarial           *struct {
		Resolution string `json:"resolution,omitempty"`
	} `json:"adversarial,omitempty"`
}

// CEFFindingsGateResult is the fail-closed decision for unresolved P0
// security/verification findings.
type CEFFindingsGateResult struct {
	Passed         bool
	ExitCode       int
	OpenP0Findings []CEFFinding
	Violations     []string
}

// cefFindingsGateError carries a non-zero process exit code for CLI adapters.
type cefFindingsGateError struct {
	exitCode int
	msg      string
}

func (e *cefFindingsGateError) Error() string {
	if e == nil {
		return ""
	}
	return e.msg
}

func (e *cefFindingsGateError) ExitCode() int {
	if e == nil {
		return 0
	}
	return e.exitCode
}

// Err returns nil when the gate passed; otherwise a typed error whose ExitCode
// is non-zero so CLI hosts can fail closed without guessing status.
func (r *CEFFindingsGateResult) Err() error {
	if r == nil || r.Passed {
		return nil
	}
	msg := "CEF findings gate failed: unresolved P0 security/verification findings remain open"
	if len(r.Violations) > 0 {
		msg = msg + ": " + strings.Join(r.Violations, "; ")
	}
	return &cefFindingsGateError{exitCode: r.ExitCode, msg: msg}
}

// EvaluateCEFFindingsGate fails closed when any unresolved P0 finding that
// touches security (SEC / L-SECURITY) or verification (TST / L-TESTING)
// remains open. Clean paths (no such findings, or all remediated/retracted)
// succeed with exit code 0.
func EvaluateCEFFindingsGate(findings []CEFFinding) *CEFFindingsGateResult {
	result := &CEFFindingsGateResult{
		Passed:   true,
		ExitCode: 0,
	}

	for _, raw := range findings {
		f := normalizeCEFFinding(raw)
		if !isP0Finding(f) {
			continue
		}
		if !isSecurityOrVerificationFinding(f) {
			continue
		}
		if !isOpenCEFFinding(f) {
			continue
		}
		result.OpenP0Findings = append(result.OpenP0Findings, f)
		title := strings.TrimSpace(f.Title)
		if title == "" {
			title = "(untitled)"
		}
		result.Violations = append(result.Violations, fmt.Sprintf(
			"open P0 %s finding %s (%s)",
			classifySecurityOrVerification(f),
			f.FindingID,
			title,
		))
	}

	if len(result.OpenP0Findings) > 0 {
		result.Passed = false
		result.ExitCode = cefFindingsGateExitCode
	}
	return result
}

// ParseCEFFindingsJSONL decodes CEF findings.jsonl rows. Blank lines and
// '#' comments are ignored. Malformed rows fail closed with an error.
func ParseCEFFindingsJSONL(r io.Reader) ([]CEFFinding, error) {
	if r == nil {
		return nil, errfmt.Errorf("findings reader cannot be nil")
	}

	var out []CEFFinding
	scanner := bufio.NewScanner(r)
	// CEF finding rows can carry citations/evidence; allow larger lines.
	scanner.Buffer(make([]byte, 0, cefFindingsInitialScanBufBytes), cefFindingsMaxScanLineBytes)

	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		var f CEFFinding
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			return nil, errfmt.Errorf("findings.jsonl line %d: invalid JSON: %w", lineNo, err)
		}
		if strings.TrimSpace(f.FindingID) == "" {
			return nil, errfmt.Errorf("findings.jsonl line %d: finding_id is required", lineNo)
		}
		out = append(out, normalizeCEFFinding(f))
	}
	if err := scanner.Err(); err != nil {
		return nil, errfmt.Errorf("findings.jsonl scan failed: %w", err)
	}
	return out, nil
}

func normalizeCEFFinding(f CEFFinding) CEFFinding {
	if f.AdversarialResolution == "" && f.Adversarial != nil {
		f.AdversarialResolution = f.Adversarial.Resolution
	}
	f.FindingID = strings.TrimSpace(f.FindingID)
	f.Severity = strings.TrimSpace(f.Severity)
	f.LensID = strings.TrimSpace(f.LensID)
	f.RemediationStatus = strings.TrimSpace(f.RemediationStatus)
	f.AdversarialResolution = strings.TrimSpace(f.AdversarialResolution)
	f.PriorityTier = strings.TrimSpace(f.PriorityTier)
	return f
}

func isP0Finding(f CEFFinding) bool {
	sev := strings.ToLower(f.Severity)
	if sev == "critical" || sev == "p0" {
		return true
	}
	tier := strings.ToUpper(f.PriorityTier)
	return tier == "P0"
}

func isSecurityOrVerificationFinding(f CEFFinding) bool {
	lens := strings.ToUpper(f.LensID)
	if lens == "L-SECURITY" || lens == "L-TESTING" {
		return true
	}
	for _, axis := range f.DiamondAxes {
		switch strings.ToUpper(strings.TrimSpace(axis)) {
		case "SEC", "TST":
			return true
		}
	}
	return false
}

func classifySecurityOrVerification(f CEFFinding) string {
	lens := strings.ToUpper(f.LensID)
	hasSEC, hasTST := false, false
	if lens == "L-SECURITY" {
		hasSEC = true
	}
	if lens == "L-TESTING" {
		hasTST = true
	}
	for _, axis := range f.DiamondAxes {
		switch strings.ToUpper(strings.TrimSpace(axis)) {
		case "SEC":
			hasSEC = true
		case "TST":
			hasTST = true
		}
	}
	switch {
	case hasSEC && hasTST:
		return "security/verification"
	case hasSEC:
		return "security"
	case hasTST:
		return "verification"
	default:
		return "security/verification"
	}
}

func isOpenCEFFinding(f CEFFinding) bool {
	if strings.EqualFold(f.AdversarialResolution, AdversarialResolutionRetract) {
		return false
	}
	status := strings.ToLower(f.RemediationStatus)
	switch status {
	case RemediationStatusVerified, RemediationStatusClosed, RemediationStatusResolved, "retracted":
		return false
	default:
		// Empty / unknown / standing / open → fail closed.
		return true
	}
}
