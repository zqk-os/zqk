package agentprompt

import (
	"fmt"
	"strings"
)

// BlockPrecedence declares how an injected context block relates to the parent's brief.
type BlockPrecedence string

const (
	// PrecedenceOverride means the block takes precedence over conflicting instructions.
	PrecedenceOverride BlockPrecedence = "override"
	// PrecedenceMerge means the block combines with the parent's brief unless restricted.
	PrecedenceMerge BlockPrecedence = "merge"
	// PrecedenceAdvisory means the block is informational and yields to parent brief restrictions.
	PrecedenceAdvisory BlockPrecedence = "advisory"
)

// ParseBlockPrecedence parses a precedence value, defaulting to PrecedenceAdvisory when empty.
func ParseBlockPrecedence(raw string) BlockPrecedence {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(PrecedenceOverride):
		return PrecedenceOverride
	case string(PrecedenceMerge):
		return PrecedenceMerge
	case string(PrecedenceAdvisory), "isolate", "isolated":
		return PrecedenceAdvisory
	default:
		return PrecedenceAdvisory
	}
}

// SeatConstraints declares structured execution boundaries for a subagent seat
// independent of free-text wording (Issue #2718).
type SeatConstraints struct {
	ReadOnly         bool     `json:"read_only,omitempty"`
	NoKernelWrites   bool     `json:"no_kernel_writes,omitempty"`
	NoExternalWrites bool     `json:"no_external_writes,omitempty"`
	Explicit         []string `json:"explicit,omitempty"`
}

// Any reports whether any constraint is active.
func (c SeatConstraints) Any() bool {
	return c.ReadOnly || c.NoKernelWrites || c.NoExternalWrites || len(c.Explicit) > 0
}

// Merge combines two SeatConstraints, taking the logical OR of boolean restrictions
// and deduplicating explicit constraint labels.
func (c SeatConstraints) Merge(other SeatConstraints) SeatConstraints {
	out := SeatConstraints{
		ReadOnly:         c.ReadOnly || other.ReadOnly,
		NoKernelWrites:   c.NoKernelWrites || other.NoKernelWrites,
		NoExternalWrites: c.NoExternalWrites || other.NoExternalWrites,
	}
	seen := make(map[string]struct{})
	for _, list := range [][]string{c.Explicit, other.Explicit} {
		for _, item := range list {
			trimmed := strings.TrimSpace(item)
			if trimmed == "" {
				continue
			}
			key := strings.ToLower(trimmed)
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out.Explicit = append(out.Explicit, trimmed)
		}
	}
	return out
}

// ParseSeatConstraints parses structured constraints from a launch payload field
// or kernel task object field ([]string, []any, map[string]any, or comma-separated string).
func ParseSeatConstraints(raw any) SeatConstraints {
	var out SeatConstraints
	if raw == nil {
		return out
	}

	applyToken := func(tok string) {
		norm := strings.ToLower(strings.TrimSpace(tok))
		norm = strings.ReplaceAll(norm, "-", "_")
		norm = strings.ReplaceAll(norm, " ", "_")
		switch norm {
		case "":
			return
		case "read_only", "readonly":
			out.ReadOnly = true
			out.NoKernelWrites = true
		case "no_kernel_writes", "no_kernel_write", "no_kernel_mutations", "kernel_read_only":
			out.NoKernelWrites = true
		case "no_external_writes", "no_external_write", "no_external_mutations":
			out.NoExternalWrites = true
		default:
			out.Explicit = append(out.Explicit, strings.TrimSpace(tok))
		}
	}

	switch v := raw.(type) {
	case string:
		for _, part := range strings.Split(v, ",") {
			applyToken(part)
		}
	case []string:
		for _, item := range v {
			applyToken(item)
		}
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok {
				applyToken(s)
			}
		}
	case map[string]any:
		if b, ok := v["read_only"].(bool); ok && b {
			out.ReadOnly = true
			out.NoKernelWrites = true
		}
		if b, ok := v["no_kernel_writes"].(bool); ok && b {
			out.NoKernelWrites = true
		}
		if b, ok := v["no_external_writes"].(bool); ok && b {
			out.NoExternalWrites = true
		}
		if nested, exists := v["constraints"]; exists {
			out = out.Merge(ParseSeatConstraints(nested))
		}
		if nested, exists := v["seat_constraints"]; exists {
			out = out.Merge(ParseSeatConstraints(nested))
		}
	}
	return out
}

// DetectBriefConstraints detects explicit restriction statements in a parent brief
// as a safety net when structured seat_constraints are not supplied.
func DetectBriefConstraints(brief string) SeatConstraints {
	var out SeatConstraints
	lower := strings.ToLower(strings.TrimSpace(brief))
	if lower == "" {
		return out
	}

	for _, marker := range []string{
		"must not create, update or promote kernel objects",
		"must not create, update, or promote kernel objects",
		"do not create, update or promote kernel objects",
		"do not create, update, or promote kernel objects",
		"no kernel writes",
		"no kernel mutations",
		"parent session is the only kernel writer",
		"do not modify kernel objects",
		"do not mutate kernel objects",
		"must not mutate kernel objects",
		"must not modify kernel objects",
	} {
		if strings.Contains(lower, marker) {
			out.NoKernelWrites = true
			break
		}
	}

	for _, marker := range []string{
		"no external writes",
		"do not push",
		"must not push",
		"do not comment on github",
	} {
		if strings.Contains(lower, marker) {
			out.NoExternalWrites = true
			break
		}
	}

	if hasWholeTaskReadOnlyFraming(lower) {
		out.ReadOnly = true
		out.NoKernelWrites = true
	}

	return out
}

// BuildPrecedenceSection formats the explicit precedence declaration and any active
// seat constraints so subagents never face ambiguous conflicting mandates (Issue #2718).
func BuildPrecedenceSection(constraints SeatConstraints) string {
	var sb strings.Builder
	sb.WriteString("## Context Precedence\n")
	sb.WriteString("- **Default Rule (`advisory`/`merge`):** Explicit restrictions and constraints in the parent's brief take precedence over general role mandates in this Orchestration Context.\n")
	if constraints.Any() {
		sb.WriteString("- **Active Seat Constraints (`override`):**\n")
		if constraints.ReadOnly {
			sb.WriteString("  - `read_only`: Inspect and report only; do NOT modify files, git state, or kernel objects.\n")
		}
		if constraints.NoKernelWrites {
			sb.WriteString("  - `no_kernel_writes`: Do NOT create, update, link, or promote Knowledge Kernel objects; return proposals to the parent session.\n")
		}
		if constraints.NoExternalWrites {
			sb.WriteString("  - `no_external_writes`: Do NOT perform external writes (git push, PR creation/comments, network mutations).\n")
		}
		for _, exp := range constraints.Explicit {
			sb.WriteString(fmt.Sprintf("  - `%s`\n", exp))
		}
	}
	return sb.String()
}

// ContextPartSize reports the character and estimated token footprint of one prompt section.
type ContextPartSize struct {
	Name            string `json:"name"`
	Chars           int    `json:"chars"`
	EstimatedTokens int    `json:"estimated_tokens"`
}

// ContextSizeReport summarizes total and per-section prepared context size (Issue #2757).
type ContextSizeReport struct {
	TotalChars      int               `json:"total_chars"`
	EstimatedTokens int               `json:"estimated_tokens"`
	Parts           []ContextPartSize `json:"parts"`
}

// ContextBlockAttribution records which source contributed a context block, its declared
// precedence, and why it was included or omitted (Issue #2718 --explain mode).
type ContextBlockAttribution struct {
	ID              string          `json:"id"`
	Source          string          `json:"source"`
	Precedence      BlockPrecedence `json:"precedence"`
	Included        bool            `json:"included"`
	Reason          string          `json:"reason"`
	Chars           int             `json:"chars"`
	EstimatedTokens int             `json:"estimated_tokens"`
}
