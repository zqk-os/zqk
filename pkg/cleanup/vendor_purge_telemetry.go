// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package cleanup

import (
	"sort"

	"github.com/zqk-os/zqk/pkg/objects"
)

// PurgeMode identifies dry-run vs live vendor-purge audit telemetry
// (preserved vs purged path accounting for operator JSON reports).
type PurgeMode string

const (
	// PurgeModeDryRun plans preserved vs candidate paths without mutation.
	PurgeModeDryRun PurgeMode = "dry_run"
	// PurgeModeLive records post-gate mutation outcomes (purged vs skipped).
	PurgeModeLive PurgeMode = "live"
)

// Canonical 4-gate quiescence names for audit telemetry JSON.
const (
	GateNameProcessGroup = "process_group"
	GateNameOpenAgentFD  = "open_agent_fd"
	GateNameWALStability = "wal_stability"
	GateNameLockProbe    = "lock_probe"
)

// GateResult records one quiescence gate outcome for preserved-vs-purged audit.
type GateResult struct {
	Gate   int    `json:"gate" yaml:"gate"`
	Name   string `json:"name" yaml:"name"`
	Passed bool   `json:"passed" yaml:"passed"`
	Detail string `json:"detail,omitempty" yaml:"detail,omitempty"`
}

// LivePurgeOutcomes is the mutation-side input to BuildLivePurgeReport.
// Callers supply gate results and path lists; this builder does not mutate the FS.
type LivePurgeOutcomes struct {
	GateResults []GateResult
	Purged      []string
	Scrubbed    []string
	// SkippedExtra are disposable/scrub targets skipped beyond never-unlink preserved.
	SkippedExtra []string
	Mutated      bool
}

// LivePurgeReport is the live-mode preserved-vs-purged audit telemetry surface.
type LivePurgeReport struct {
	Mode                 PurgeMode        `json:"mode" yaml:"mode"`
	DryRun               bool             `json:"dry_run" yaml:"dry_run"`
	Vendors              []string         `json:"vendors" yaml:"vendors"`
	GOOS                 string           `json:"goos" yaml:"goos"`
	Home                 string           `json:"home" yaml:"home"`
	Preserved            []string         `json:"preserved" yaml:"preserved"`
	Candidates           []string         `json:"candidates" yaml:"candidates"`
	ScrubCandidates      []string         `json:"scrub_candidates" yaml:"scrub_candidates"`
	Purged               []string         `json:"purged" yaml:"purged"`
	Skipped              []string         `json:"skipped" yaml:"skipped"`
	Scrubbed             []string         `json:"scrubbed" yaml:"scrubbed"`
	GateResults          []GateResult     `json:"gate_results" yaml:"gate_results"`
	PreservedCount       int              `json:"preserved_count" yaml:"preserved_count"`
	CandidatesCount      int              `json:"candidates_count" yaml:"candidates_count"`
	ScrubCandidatesCount int              `json:"scrub_candidates_count" yaml:"scrub_candidates_count"`
	PurgedCount          int              `json:"purged_count" yaml:"purged_count"`
	SkippedCount         int              `json:"skipped_count" yaml:"skipped_count"`
	ScrubbedCount        int              `json:"scrubbed_count" yaml:"scrubbed_count"`
	GatesPassed          bool             `json:"gates_passed" yaml:"gates_passed"`
	Mutated              bool             `json:"mutated" yaml:"mutated"`
	Classifications      []ClassifiedPath `json:"classifications" yaml:"classifications"`
}

// BuildLivePurgeReport composes live audit telemetry from a dry-run plan and outcomes.
// It does not delete, rename, or scrub any path; mutation belongs to the live executor.
func BuildLivePurgeReport(plan *DryRunReport, outcomes LivePurgeOutcomes) *LivePurgeReport {
	if plan == nil {
		return &LivePurgeReport{
			Mode:        PurgeModeLive,
			DryRun:      false,
			GateResults: nonNilGateResults(outcomes.GateResults),
			Purged:      nonNilStrings(outcomes.Purged),
			Skipped:     nonNilStrings(outcomes.SkippedExtra),
			Scrubbed:    nonNilStrings(outcomes.Scrubbed),
		}
	}

	skipped := append([]string{}, plan.Preserved...)
	skipped = append(skipped, outcomes.SkippedExtra...)
	skipped = dedupeSorted(sortedCopy(skipped))

	gates := nonNilGateResults(outcomes.GateResults)
	purged := nonNilStrings(outcomes.Purged)
	scrubbed := nonNilStrings(outcomes.Scrubbed)

	return &LivePurgeReport{
		Mode:                 PurgeModeLive,
		DryRun:               false,
		Vendors:              append([]string{}, plan.Vendors...),
		GOOS:                 plan.GOOS,
		Home:                 plan.Home,
		Preserved:            append([]string{}, plan.Preserved...),
		Candidates:           append([]string{}, plan.Candidates...),
		ScrubCandidates:      append([]string{}, plan.ScrubCandidates...),
		Purged:               purged,
		Skipped:              skipped,
		Scrubbed:             scrubbed,
		GateResults:          gates,
		PreservedCount:       len(plan.Preserved),
		CandidatesCount:      len(plan.Candidates),
		ScrubCandidatesCount: len(plan.ScrubCandidates),
		PurgedCount:          len(purged),
		SkippedCount:         len(skipped),
		ScrubbedCount:        len(scrubbed),
		GatesPassed:          allGatesPassed(gates),
		Mutated:              outcomes.Mutated,
		Classifications:      append([]ClassifiedPath{}, plan.Classifications...),
	}
}

// CLIAuditMap returns the shared CLI JSON audit fields for dry-run mode.
func (r *DryRunReport) CLIAuditMap() map[string]any {
	if r == nil {
		return map[string]any{
			"mode":                   string(PurgeModeDryRun),
			"dry_run":                true,
			"preserved":              []string{},
			"candidates":             []string{},
			"scrub_candidates":       []string{},
			"purged":                 []string{},
			"skipped":                []string{},
			"gate_results":           []GateResult{},
			"preserved_count":        0,
			"candidates_count":       0,
			"scrub_candidates_count": 0,
			"purged_count":           0,
			"skipped_count":          0,
		}
	}
	return map[string]any{
		"mode":                   string(r.Mode),
		"dry_run":                r.DryRun,
		"vendors":                r.Vendors,
		"goos":                   r.GOOS,
		"home":                   r.Home,
		"preserved":              r.Preserved,
		"candidates":             r.Candidates,
		"scrub_candidates":       r.ScrubCandidates,
		"purged":                 r.Purged,
		"skipped":                r.Skipped,
		"gate_results":           r.GateResults,
		objects.FieldKeyEntries:  r.Classifications,
		"preserved_count":        r.PreservedCount,
		"candidates_count":       r.CandidatesCount,
		"scrub_candidates_count": r.ScrubCandidatesCount,
		"purged_count":           r.PurgedCount,
		"skipped_count":          r.SkippedCount,
	}
}

// CLIAuditMap returns the shared CLI JSON audit fields for live mode.
func (r *LivePurgeReport) CLIAuditMap() map[string]any {
	if r == nil {
		return map[string]any{
			"mode":                   string(PurgeModeLive),
			"dry_run":                false,
			"preserved":              []string{},
			"candidates":             []string{},
			"scrub_candidates":       []string{},
			"purged":                 []string{},
			"skipped":                []string{},
			"scrubbed":               []string{},
			"gate_results":           []GateResult{},
			"preserved_count":        0,
			"candidates_count":       0,
			"scrub_candidates_count": 0,
			"purged_count":           0,
			"skipped_count":          0,
			"scrubbed_count":         0,
			"gates_passed":           false,
			"mutated":                false,
		}
	}
	return map[string]any{
		"mode":                   string(r.Mode),
		"dry_run":                r.DryRun,
		"vendors":                r.Vendors,
		"goos":                   r.GOOS,
		"home":                   r.Home,
		"preserved":              r.Preserved,
		"candidates":             r.Candidates,
		"scrub_candidates":       r.ScrubCandidates,
		"purged":                 r.Purged,
		"skipped":                r.Skipped,
		"scrubbed":               r.Scrubbed,
		"gate_results":           r.GateResults,
		objects.FieldKeyEntries:  r.Classifications,
		"preserved_count":        r.PreservedCount,
		"candidates_count":       r.CandidatesCount,
		"scrub_candidates_count": r.ScrubCandidatesCount,
		"purged_count":           r.PurgedCount,
		"skipped_count":          r.SkippedCount,
		"scrubbed_count":         r.ScrubbedCount,
		"gates_passed":           r.GatesPassed,
		"mutated":                r.Mutated,
	}
}

func allGatesPassed(gates []GateResult) bool {
	if len(gates) == 0 {
		return false
	}
	for _, g := range gates {
		if !g.Passed {
			return false
		}
	}
	return true
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return append([]string{}, in...)
}

func nonNilGateResults(in []GateResult) []GateResult {
	if in == nil {
		return []GateResult{}
	}
	return append([]GateResult{}, in...)
}

func sortedCopy(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}
