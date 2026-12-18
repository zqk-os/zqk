// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package cleanup

import (
	"context"
	"database/sql"
	"path/filepath"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	errLiveGate1AliveFmt    = "cleanup: live purge refused: process group %d still alive (gate 1)"
	errLiveGate2OpenFDsFmt  = "cleanup: live purge refused: open agent FDs under %s (gate 2)"
	errLiveGate2ProbeErrFmt = "cleanup: live purge refused: agent FD probe under %s (gate 2): %w"
	errLiveGate3NotQuietFmt = "cleanup: live purge refused: path not quiescent %s (gate 3) (err=%v)"
	errLiveGate4SQLiteFmt   = "cleanup: live purge refused: sqlite lock probe failed (gate 4): %w"
	errLiveNilScrubDB       = "cleanup: live purge refused: nil scrub db (gate 4)"
)

// LiveOptions configures an explicit live (mutating) vendor purge.
// Dry-run remains the default operator path via DryRunPlan; LiveExecute is
// opt-in and MUST fail closed when any quiescence gate fails.
type LiveOptions struct {
	Home           string
	GOOS           string
	Vendors        []string
	QuietWindow    time.Duration
	ProcessGroupID int
	ScrubTargets   []LiveScrubTarget
}

// LiveScrubTarget is a shared SQLite DB scrubbed in place only after Gate 4 passes.
type LiveScrubTarget struct {
	DB          *sql.DB
	DeleteStmts []string
}

// LiveReport is the preserved-vs-purged audit telemetry from a live purge attempt.
type LiveReport struct {
	DryRun     bool     `json:"dry_run" yaml:"dry_run"`
	Vendors    []string `json:"vendors" yaml:"vendors"`
	GOOS       string   `json:"goos" yaml:"goos"`
	Home       string   `json:"home" yaml:"home"`
	Preserved  []string `json:"preserved" yaml:"preserved"`
	Purged     []string `json:"purged" yaml:"purged"`
	Scrubbed   int      `json:"scrubbed" yaml:"scrubbed"`
	Candidates []string `json:"candidates" yaml:"candidates"`
}

// LiveExecute runs Gates 1-4, then mutates only disposable/scrub targets.
// When any gate fails it returns an error and MUST NOT rename, unlink, or scrub.
func LiveExecute(ctx context.Context, opts LiveOptions) (*LiveReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	plan, err := DryRunPlan(DryRunOptions{
		Home:    opts.Home,
		GOOS:    opts.GOOS,
		Vendors: opts.Vendors,
	})
	if err != nil {
		return nil, err
	}

	quiet := opts.QuietWindow
	if quiet <= 0 {
		quiet = DefaultQuietWindow
	}

	if err := refuseLiveGate1(opts.ProcessGroupID); err != nil {
		return nil, err
	}

	roots := liveExistingRoots(plan)
	if err := refuseLiveGate2(ctx, roots); err != nil {
		return nil, err
	}
	if err := refuseLiveGate3(ctx, roots, quiet); err != nil {
		return nil, err
	}
	if err := refuseLiveGate4(ctx, opts.ScrubTargets); err != nil {
		return nil, err
	}

	catalog := NewVendorPathCatalog(plan.Home, plan.GOOS)
	purged := make([]string, 0)
	for _, cand := range plan.Candidates {
		if !pathExists(cand) {
			continue
		}
		if err := purgeLiveDisposable(ctx, cand, catalog); err != nil {
			return nil, err
		}
		purged = append(purged, cand)
	}

	scrubbed := 0
	for _, target := range opts.ScrubTargets {
		if err := ScrubSQLiteIfUnlocked(ctx, target.DB, target.DeleteStmts); err != nil {
			return nil, err
		}
		scrubbed++
	}

	return &LiveReport{
		DryRun:     false,
		Vendors:    append([]string{}, plan.Vendors...),
		GOOS:       plan.GOOS,
		Home:       plan.Home,
		Preserved:  append([]string{}, plan.Preserved...),
		Purged:     purged,
		Scrubbed:   scrubbed,
		Candidates: append([]string{}, plan.Candidates...),
	}, nil
}

func refuseLiveGate1(pgid int) error {
	if IsProcessGroupDead(pgid) {
		return nil
	}
	return errfmt.Errorf(errLiveGate1AliveFmt, pgid)
}

func refuseLiveGate2(ctx context.Context, roots []string) error {
	for _, root := range roots {
		busy, err := HasOpenAgentFDs(ctx, root)
		if err != nil {
			return errfmt.Errorf(errLiveGate2ProbeErrFmt, root, err)
		}
		if busy {
			return errfmt.Errorf(errLiveGate2OpenFDsFmt, root)
		}
	}
	return nil
}

func refuseLiveGate3(ctx context.Context, roots []string, quiet time.Duration) error {
	probe := pathQuiescerFn
	if probe == nil {
		probe = WaitPathQuiescent
	}
	for _, root := range roots {
		ok, err := probe(ctx, root, quiet)
		if err != nil || !ok {
			return errfmt.Errorf(errLiveGate3NotQuietFmt, root, err)
		}
	}
	return nil
}

func refuseLiveGate4(ctx context.Context, targets []LiveScrubTarget) error {
	for _, target := range targets {
		if target.DB == nil {
			return errfmt.Errorf("%s", errLiveNilScrubDB)
		}
		if err := ProbeSQLiteUnlocked(ctx, target.DB); err != nil {
			return errfmt.Errorf(errLiveGate4SQLiteFmt, err)
		}
	}
	return nil
}

func liveExistingRoots(plan *DryRunReport) []string {
	if plan == nil {
		return nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0)
	add := func(p string) {
		p = filepath.Clean(p)
		if p == "" || p == "." {
			return
		}
		if !pathExists(p) {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	for _, p := range plan.Candidates {
		add(p)
	}
	for _, p := range plan.ScrubCandidates {
		add(p)
	}
	return out
}

func pathExists(path string) bool {
	_, err := fileutil.Stat(path)
	return err == nil
}

func purgeLiveDisposable(ctx context.Context, cand string, catalog *VendorPathCatalog) error {
	info, err := fileutil.Stat(cand)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.IsDir() {
		// quiet already enforced by LiveExecute gates; pass 0 to avoid re-probe races.
		return AtomicPurgeChildrenFailClosed(ctx, cand, catalog, nil, 0)
	}
	parent := filepath.Dir(cand)
	preserve := NeverUnlinkChildNames(catalog, parent)
	preserve[filepath.Base(cand)] = false
	// For a disposable file, rename-away via AtomicPurgeChildren by preserving siblings only.
	entries, readErr := fileutil.ReadDir(parent)
	if readErr != nil {
		return readErr
	}
	for _, e := range entries {
		name := e.Name()
		if name == filepath.Base(cand) {
			continue
		}
		preserve[name] = true
	}
	return AtomicPurgeChildrenFailClosed(ctx, parent, catalog, preserve, 0)
}
