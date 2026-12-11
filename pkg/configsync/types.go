package configsync

import (
	"context"
	"fmt"
)

// FindingKind classifies a configuration synchronization drift finding.
type FindingKind string

const (
	// FindingOrphan indicates a configuration entry that refers to a target
	// (command, job type, policy, provider, or spec) that does not exist.
	FindingOrphan FindingKind = "orphan"

	// FindingMissing indicates a target or required configuration file that
	// needs an entry and has none.
	FindingMissing FindingKind = "missing"

	// FindingShadowed indicates a duplicate or unreachable entry (for example,
	// a pattern always matched first by an earlier substring or wildcard rule).
	FindingShadowed FindingKind = "shadowed"
)

// Severity indicates whether a finding fails validation or is advisory.
type Severity string

const (
	SeverityError Severity = "ERROR"
	SeverityWarn  Severity = "WARN"
)

// Finding represents a single synchronization discrepancy detected by a Validator.
type Finding struct {
	Validator string      `json:"validator" yaml:"validator"`
	Kind      FindingKind `json:"kind" yaml:"kind"`
	File      string      `json:"file,omitempty" yaml:"file,omitempty"`
	Line      int         `json:"line,omitempty" yaml:"line,omitempty"`
	Entry     string      `json:"entry,omitempty" yaml:"entry,omitempty"`
	Message   string      `json:"message" yaml:"message"`
	Severity  Severity    `json:"severity" yaml:"severity"`
}

// String formats the finding with file:line location when present.
func (f Finding) String() string {
	loc := f.File
	if loc != "" && f.Line > 0 {
		loc = fmt.Sprintf("%s:%d", f.File, f.Line)
	}
	if loc != "" {
		return fmt.Sprintf("[%s] %s (%s/%s): %s", f.Severity, loc, f.Validator, f.Kind, f.Message)
	}
	return fmt.Sprintf("[%s] (%s/%s): %s", f.Severity, f.Validator, f.Kind, f.Message)
}

// Validator compares one stale-prone configuration source against its
// authoritative source of truth and returns drift findings.
type Validator interface {
	// Name returns the unique identifier for this validator.
	Name() string
	// ConfigSource describes the configuration artifact being validated.
	ConfigSource() string
	// TruthSource describes the authoritative source of truth compared against.
	TruthSource() string
	// Validate inspects projectRoot and returns all orphan, missing, and shadowed findings.
	Validate(ctx context.Context, projectRoot string) ([]Finding, error)
}
