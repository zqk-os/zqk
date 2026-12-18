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

// VendorID identifies a coding-agent vendor whose disposable session data may be purged.
type VendorID string

const (
	VendorAntigravity VendorID = "antigravity"
	VendorCursor      VendorID = "cursor"
	VendorClaude      VendorID = "claude"
)

// PathClass classifies catalog entries for fail-closed purge planning.
type PathClass string

const (
	PathDisposable   PathClass = "disposable"
	PathScrubInPlace PathClass = "scrub_in_place"
	PathNeverUnlink  PathClass = "never_unlink"
)

const (
	errUnknownVendorFmt = "unknown vendor %q (allowed: antigravity, cursor, claude)"
	errHomeRequired     = "home directory required for vendor purge dry-run"
)

// CatalogEntry is one OS-aware path pattern from the vendor-data purge catalog.
// Relative patterns expand under Home. Empty OS means all platforms.
type CatalogEntry struct {
	Vendor  VendorID
	Class   PathClass
	RelPath string
	OS      string
	Note    string
}

// DryRunOptions configures a non-mutating vendor purge plan.
type DryRunOptions struct {
	Home    string
	GOOS    string
	Vendors []string
}

// ClassifiedPath is one expanded path with its catalog class.
type ClassifiedPath struct {
	Path   string    `json:"path" yaml:"path"`
	Vendor VendorID  `json:"vendor" yaml:"vendor"`
	Class  PathClass `json:"class" yaml:"class"`
	Note   string    `json:"note,omitempty" yaml:"note,omitempty"`
}

// DryRunReport lists preserved (never-unlink) vs candidate (disposable wipe) paths.
// ScrubCandidates are shared SQLite/JSON targets that may be scrubbed in place but never unlinked.
// Dry-run never mutates the filesystem.
type DryRunReport struct {
	DryRun          bool             `json:"dry_run" yaml:"dry_run"`
	Vendors         []string         `json:"vendors" yaml:"vendors"`
	GOOS            string           `json:"goos" yaml:"goos"`
	Home            string           `json:"home" yaml:"home"`
	Preserved       []string         `json:"preserved" yaml:"preserved"`
	Candidates      []string         `json:"candidates" yaml:"candidates"`
	ScrubCandidates []string         `json:"scrub_candidates" yaml:"scrub_candidates"`
	Classifications []ClassifiedPath `json:"classifications" yaml:"classifications"`
}

// KnownVendors returns the ordered set of supported vendor identifiers.
func KnownVendors() []VendorID {
	return []VendorID{VendorAntigravity, VendorCursor, VendorClaude}
}

// ParseVendor validates and normalizes a vendor scope token (fail-closed).
func ParseVendor(raw string) (VendorID, error) {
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

	vendorSet := make(map[VendorID]struct{}, len(vendors))
	vendorNames := make([]string, 0, len(vendors))
	for _, v := range vendors {
		vendorSet[v] = struct{}{}
		vendorNames = append(vendorNames, string(v))
	}

	preserved := make([]string, 0)
	candidates := make([]string, 0)
	scrubCandidates := make([]string, 0)
	classified := make([]ClassifiedPath, 0)
	seen := make(map[string]struct{})

	for _, entry := range DefaultVendorPathCatalog() {
		if _, ok := vendorSet[entry.Vendor]; !ok {
			continue
		}
		if entry.OS != "" && entry.OS != goos {
			continue
		}
		expanded := filepath.Clean(filepath.Join(home, entry.RelPath))
		if !strings.HasPrefix(expanded, home+string(filepath.Separator)) && expanded != home {
			return nil, errfmt.Errorf("catalog path escapes home: %s", entry.RelPath)
		}
		key := entry.Class.String() + "\x00" + expanded
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}

		classified = append(classified, ClassifiedPath{
			Path:   expanded,
			Vendor: entry.Vendor,
			Class:  entry.Class,
			Note:   entry.Note,
		})
		switch entry.Class {
		case PathNeverUnlink:
			preserved = append(preserved, expanded)
		case PathDisposable:
			candidates = append(candidates, expanded)
		case PathScrubInPlace:
			scrubCandidates = append(scrubCandidates, expanded)
		default:
			return nil, errfmt.Errorf("unknown path class %q for %s", entry.Class, entry.RelPath)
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

	return &DryRunReport{
		DryRun:          true,
		Vendors:         vendorNames,
		GOOS:            goos,
		Home:            home,
		Preserved:       dedupeSorted(preserved),
		Candidates:      dedupeSorted(candidates),
		ScrubCandidates: dedupeSorted(scrubCandidates),
		Classifications: classified,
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

func (c PathClass) String() string {
	return string(c)
}

func resolveVendors(raw []string) ([]VendorID, error) {
	if len(raw) == 0 {
		return KnownVendors(), nil
	}
	out := make([]VendorID, 0, len(raw))
	seen := make(map[VendorID]struct{}, len(raw))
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
