// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package cleanup

import (
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	errUnknownVendorFmt = "unknown vendor %q (allowed: antigravity, cursor, claude)"
	errHomeRequired     = "home directory required for vendor purge dry-run"
)

// DryRunOptions configures a non-mutating vendor purge plan.
type DryRunOptions struct {
	Home    string
	GOOS    string
	Vendors []string
}

// ClassifiedPath is one expanded path with its catalog class.
type ClassifiedPath struct {
	Path   string    `json:"path" yaml:"path"`
	Vendor Vendor    `json:"vendor" yaml:"vendor"`
	Class  PathClass `json:"class" yaml:"class"`
}

// DryRunReport lists preserved (never-unlink) vs candidate (disposable wipe) paths.
// ScrubCandidates are shared SQLite/JSON targets that may be scrubbed in place but never unlinked.
// Dry-run never mutates the filesystem. Audit telemetry fields (mode, counts, purged,
// skipped, gate_results) mirror the live report schema so CLI JSON stays stable.
type DryRunReport struct {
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
	GateResults          []GateResult     `json:"gate_results" yaml:"gate_results"`
	PreservedCount       int              `json:"preserved_count" yaml:"preserved_count"`
	CandidatesCount      int              `json:"candidates_count" yaml:"candidates_count"`
	ScrubCandidatesCount int              `json:"scrub_candidates_count" yaml:"scrub_candidates_count"`
	PurgedCount          int              `json:"purged_count" yaml:"purged_count"`
	SkippedCount         int              `json:"skipped_count" yaml:"skipped_count"`
	Classifications      []ClassifiedPath `json:"classifications" yaml:"classifications"`
}

// KnownVendors returns the ordered set of supported vendor identifiers.
func KnownVendors() []Vendor {
	return []Vendor{VendorAntigravity, VendorCursor, VendorClaude}
}

// ParseVendor validates and normalizes a vendor scope token (fail-closed).
func ParseVendor(raw string) (Vendor, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(VendorAntigravity):
		return VendorAntigravity, nil
	case string(VendorCursor):
		return VendorCursor, nil
	case string(VendorClaude):
		return VendorClaude, nil
	default:
		return "", errfmt.Errorf(errUnknownVendorFmt, raw)
	}
}

// DryRunPlan expands the vendor path catalog into preserved vs candidate lists.
// It does not delete, rename, or scrub any path.
func DryRunPlan(opts DryRunOptions) (*DryRunReport, error) {
	home := strings.TrimSpace(opts.Home)
	if home == "" {
		h, err := fileutil.UserHomeDir()
		if err != nil {
			return nil, errfmt.Errorf("%s: %w", errHomeRequired, err)
		}
		home = strings.TrimSpace(h)
	}
	if home == "" {
		return nil, errfmt.Errorf("%s", errHomeRequired)
	}
	home = filepath.Clean(home)

	goos := strings.TrimSpace(opts.GOOS)
	if goos == "" {
		goos = runtime.GOOS
	}

	vendors, err := resolveVendors(opts.Vendors)
	if err != nil {
		return nil, err
	}

	catalog := NewVendorPathCatalog(home, goos)
	vendorNames := make([]string, 0, len(vendors))
	preserved := make([]string, 0)
	candidates := make([]string, 0)
	scrubCandidates := make([]string, 0)
	classified := make([]ClassifiedPath, 0)

	for _, v := range vendors {
		vendorNames = append(vendorNames, string(v))
		for _, entry := range catalog.EntriesFor(v) {
			classified = append(classified, ClassifiedPath{
				Path:   entry.Path,
				Vendor: entry.Vendor,
				Class:  entry.Class,
			})
			switch entry.Class {
			case PathClassNeverUnlink:
				preserved = append(preserved, entry.Path)
			case PathClassDisposable:
				candidates = append(candidates, entry.Path)
			case PathClassScrubInPlace:
				scrubCandidates = append(scrubCandidates, entry.Path)
			default:
				return nil, errfmt.Errorf("unknown path class %q for %s", entry.Class, entry.Path)
			}
		}
	}

	sort.Strings(preserved)
	sort.Strings(candidates)
	sort.Strings(scrubCandidates)
	sort.Slice(classified, func(i, j int) bool {
		if classified[i].Path == classified[j].Path {
			return classified[i].Class < classified[j].Class
		}
		return classified[i].Path < classified[j].Path
	})

	preserved = dedupeSorted(preserved)
	candidates = dedupeSorted(candidates)
	scrubCandidates = dedupeSorted(scrubCandidates)

	return &DryRunReport{
		Mode:                 PurgeModeDryRun,
		DryRun:               true,
		Vendors:              vendorNames,
		GOOS:                 goos,
		Home:                 home,
		Preserved:            preserved,
		Candidates:           candidates,
		ScrubCandidates:      scrubCandidates,
		Purged:               []string{},
		Skipped:              append([]string{}, preserved...),
		GateResults:          []GateResult{},
		PreservedCount:       len(preserved),
		CandidatesCount:      len(candidates),
		ScrubCandidatesCount: len(scrubCandidates),
		PurgedCount:          0,
		SkippedCount:         len(preserved),
		Classifications:      classified,
	}, nil
}

func dedupeSorted(in []string) []string {
	if len(in) == 0 {
		return in
	}
	out := make([]string, 0, len(in))
	var prev string
	for i, s := range in {
		if i > 0 && s == prev {
			continue
		}
		out = append(out, s)
		prev = s
	}
	return out
}

func resolveVendors(raw []string) ([]Vendor, error) {
	if len(raw) == 0 {
		return KnownVendors(), nil
	}
	out := make([]Vendor, 0, len(raw))
	seen := make(map[Vendor]struct{}, len(raw))
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			v, err := ParseVendor(part)
			if err != nil {
				return nil, err
			}
			if _, ok := seen[v]; ok {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return nil, errfmt.Errorf(errUnknownVendorFmt, "")
	}
	return out, nil
}
