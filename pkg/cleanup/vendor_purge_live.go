// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 ZQK Authors. All rights reserved.
// Use of this source code is governed by an Apache-2.0 license.

package cleanup

import (
	"context"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	errLiveGate1Fmt          = "cleanup: gate 1 process-group drain failed (pgid=%d still live)"
	errLiveGate2Fmt          = "cleanup: gate 2 agent FD scan busy under %s"
	errLiveGate3Fmt          = "cleanup: gate 3 path not quiescent: %s (err=%v)"
	errLiveGate4Fmt          = "cleanup: gate 4 sqlite scrub deferred for %s: %w"
	errLivePurgeHomeRequired = "home directory required for live vendor purge"
	vscdbSuffix              = ".vscdb"
)

// scrubPathFn overrides scrub-in-place execution for deterministic tests and hosts
// that inject a SQLite driver. Pass nil via SetScrubPath to restore defaultScrubPath.
var scrubPathFn func(ctx context.Context, path string) error

// SetScrubPath overrides Gate 4 scrub-in-place application used by LivePurge.
// Pass nil to restore defaultScrubPath (no-op when targets are absent).
func SetScrubPath(fn func(ctx context.Context, path string) error) {
	scrubPathFn = fn
}

// LivePurgeOptions configures an opt-in mutating vendor purge after quiescence gates.
type LivePurgeOptions struct {
	Home          string
	GOOS          string
	Vendors       []string
	QuietWindow   time.Duration // Gate 3; defaults to DefaultQuietWindow when <= 0
	ProcessGroups []int         // Gate 1; all listed process groups must be drained
}

// LivePurgeReport is preserved-vs-purged audit telemetry from a live mutate.
type LivePurgeReport struct {
	DryRun          bool     `json:"dry_run" yaml:"dry_run"`
	Vendors         []string `json:"vendors" yaml:"vendors"`
	GOOS            string   `json:"goos" yaml:"goos"`
	Home            string   `json:"home" yaml:"home"`
	Preserved       []string `json:"preserved" yaml:"preserved"`
	Candidates      []string `json:"candidates" yaml:"candidates"`
	ScrubCandidates []string `json:"scrub_candidates" yaml:"scrub_candidates"`
	Purged          []string `json:"purged" yaml:"purged"`
	Scrubbed        []string `json:"scrubbed" yaml:"scrubbed"`
}

// ExecutePlan is an alias for LivePurge (CLI --execute wiring).
func ExecutePlan(ctx context.Context, opts LivePurgeOptions) (*LivePurgeReport, error) {
	return LivePurge(ctx, opts)
}

// LivePurge runs Gates 1-4 then mutates disposable/scrub catalog targets only.
// Never-unlink paths are never deleted. Dry-run planning remains available via DryRunPlan.
func LivePurge(ctx context.Context, opts LivePurgeOptions) (*LivePurgeReport, error) {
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
	if strings.TrimSpace(plan.Home) == "" {
		return nil, errfmt.Errorf("%s", errLivePurgeHomeRequired)
	}

	quiet := opts.QuietWindow
	if quiet <= 0 {
		quiet = DefaultQuietWindow
	}

	gateRoots := liveGateRoots(plan)
	if err := assertLiveGates(ctx, opts.ProcessGroups, gateRoots, quiet); err != nil {
		return nil, err
	}

	catalog := NewVendorPathCatalog(plan.Home, plan.GOOS)
	report := &LivePurgeReport{
		DryRun:          false,
		Vendors:         append([]string{}, plan.Vendors...),
		GOOS:            plan.GOOS,
		Home:            plan.Home,
		Preserved:       append([]string{}, plan.Preserved...),
		Candidates:      append([]string{}, plan.Candidates...),
		ScrubCandidates: append([]string{}, plan.ScrubCandidates...),
		Purged:          make([]string, 0),
		Scrubbed:        make([]string, 0),
	}

	// Gate 4 apply before disposable mutation so busy SQLite fails closed with no FS wipe.
	for _, scrubTarget := range plan.ScrubCandidates {
		applied, scrubErr := applyScrubTarget(ctx, scrubTarget)
		if scrubErr != nil {
			return nil, errfmt.Errorf(errLiveGate4Fmt, scrubTarget, scrubErr)
		}
		if applied {
			report.Scrubbed = append(report.Scrubbed, scrubTarget)
		}
	}

	for _, candidate := range plan.Candidates {
		purged, purgeErr := purgeDisposableTarget(ctx, candidate, catalog, quiet)
		if purgeErr != nil {
			return nil, purgeErr
		}
		if purged {
			report.Purged = append(report.Purged, candidate)
		}
	}

	return report, nil
}

func liveGateRoots(plan *DryRunReport) []string {
	roots := append([]string{}, plan.Candidates...)
	roots = append(roots, plan.ScrubCandidates...)
	sort.Strings(roots)
	return dedupeSorted(roots)
}

func assertLiveGates(ctx context.Context, processGroups []int, roots []string, quiet time.Duration) error {
	for _, pgid := range processGroups {
		if !IsProcessGroupDead(pgid) {
			return errfmt.Errorf(errLiveGate1Fmt, pgid)
		}
	}

	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		if _, err := fileutil.Stat(root); err != nil {
			if fileutil.IsNotExist(err) {
				continue
			}
			return err
		}
		busy, err := HasOpenAgentFDs(ctx, root)
		if err != nil {
			return errfmt.Errorf(errLiveGate2Fmt+": %w", root, err)
		}
		if busy {
			return errfmt.Errorf(errLiveGate2Fmt, root)
		}
	}

	probe := pathQuiescerFn
	if probe == nil {
		probe = WaitPathQuiescent
	}
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		if _, err := fileutil.Stat(root); err != nil {
			if fileutil.IsNotExist(err) {
				continue
			}
			return err
		}
		ok, err := probe(ctx, root, quiet)
		if err != nil || !ok {
			return errfmt.Errorf(errLiveGate3Fmt, root, err)
		}
	}
	return nil
}

func purgeDisposableTarget(ctx context.Context, target string, catalog *VendorPathCatalog, quiet time.Duration) (bool, error) {
	target = filepath.Clean(target)
	st, err := fileutil.Stat(target)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if class, ok := catalog.Classify(target); ok {
		switch class {
		case PathClassNeverUnlink, PathClassScrubInPlace:
			return false, errfmt.Errorf(errProtectedDirPurgeFmt, target)
		}
	}
	if st.IsDir() {
		if err := AtomicPurgeChildrenFailClosed(ctx, target, catalog, nil, quiet); err != nil {
			return false, err
		}
		return true, nil
	}
	if IsNeverUnlinkBasename(filepath.Base(target)) {
		return false, errfmt.Errorf(errProtectedDirPurgeFmt, target)
	}
	if err := removeDisposableFile(target); err != nil {
		return false, err
	}
	return true, nil
}

func removeDisposableFile(path string) error {
	dir := filepath.Dir(path)
	staging := filepath.Join(dir, trashDirPrefix+"file")
	if err := fileutil.MkdirAll(staging, paths.DirPerm700); err != nil {
		return err
	}
	dst := filepath.Join(staging, filepath.Base(path))
	if err := fileutil.Rename(path, dst); err != nil {
		_ = fileutil.RemoveAll(staging)
		return err
	}
	return fileutil.RemoveAll(staging)
}

func applyScrubTarget(ctx context.Context, target string) (bool, error) {
	target = filepath.Clean(target)
	st, err := fileutil.Stat(target)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}

	fn := scrubPathFn
	if fn == nil {
		// No scrubber injected: Gate 4 is vacuous (skip) so disposable purge can still proceed.
		// Hosts that register a SQLite driver should call SetScrubPath wrapping ScrubSQLiteIfUnlocked.
		return false, nil
	}

	if !st.IsDir() {
		if err := fn(ctx, target); err != nil {
			return false, err
		}
		return true, nil
	}

	applied := false
	walkErr := filepath.WalkDir(target, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if fileutil.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), vscdbSuffix) && d.Name() != pathStateVSCDB {
			return nil
		}
		if err := fn(ctx, path); err != nil {
			return err
		}
		applied = true
		return nil
	})
	if walkErr != nil {
		return false, walkErr
	}
	return applied, nil
}
