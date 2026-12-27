package diskmaint

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// Reasons a matching candidate is kept.
const (
	SkipOpenByProcess        = "open_by_process"
	SkipOpenCheckUnavailable = "open_check_unavailable"
	SkipGitWorktree          = "git_worktree"
	SkipNotDirectory         = "not_directory"
	SkipSymlink              = "symlink"
	SkipProtectedPath        = "protected_path"
	SkipUnreadable           = "unreadable"
)

// ScratchRequest describes one scratch sweep.
type ScratchRequest struct {
	Roots    []string
	Patterns []string
	Cutoff   time.Time
	Probe    OpenFileProbe
	DryRun   bool
	// Protected paths are never removed, nor is any directory containing one.
	Protected []string
}

type scratchCandidate struct {
	path   string
	bytes  int64
	newest time.Time
}

// SweepScratch removes top-level directories under each root that match a
// pattern, whose newest file is older than Cutoff, and that no process holds
// open. A failed open-file check keeps every candidate.
func SweepScratch(ctx context.Context, req ScratchRequest) CategoryResult {
	res := CategoryResult{Category: CategoryScratch, Target: strings.Join(req.Roots, ","), DryRun: req.DryRun, Cutoff: req.Cutoff}
	var candidates []scratchCandidate
	for _, root := range req.Roots {
		candidates = append(candidates, collectScratch(ctx, &res, root, req)...)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		res.Error = ctxErr.Error()
		return res
	}
	if len(candidates) == 0 {
		return res
	}
	targets := make([]string, len(candidates))
	for i, c := range candidates {
		targets[i] = c.path
	}
	open, ok := probeOpen(ctx, &res, req.Probe, targets)
	if !ok {
		return res
	}
	for _, c := range candidates {
		if open.Holds(c.path) {
			res.skip(c.path, SkipOpenByProcess, "")
			continue
		}
		if !req.DryRun {
			if rmErr := fileutil.RemoveAll(c.path); rmErr != nil {
				res.Failures++
				res.skip(c.path, SkipUnreadable, rmErr.Error())
				continue
			}
		}
		res.addRemoval(Removal{Path: c.path, Bytes: c.bytes, LastUsed: c.newest, Reason: "stale scratch"})
	}
	return res
}

// probeOpen lists open files once. When that fails, every target is kept with
// SkipOpenCheckUnavailable and ok is false.
func probeOpen(ctx context.Context, res *CategoryResult, probe OpenFileProbe, targets []string) (open *OpenSet, ok bool) {
	err := errNoOpenFileProbe
	if probe != nil {
		open, err = probe.OpenPaths(ctx)
	}
	if err == nil {
		return open, true
	}
	res.Error = "open-file check failed; keeping everything: " + err.Error()
	for _, p := range targets {
		res.skip(p, SkipOpenCheckUnavailable, err.Error())
	}
	return nil, false
}

var errNoOpenFileProbe = errors.New("no open-file probe configured")

func collectScratch(ctx context.Context, res *CategoryResult, root string, req ScratchRequest) []scratchCandidate {
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		if !fileutil.IsNotExist(err) {
			res.Failures++
		}
		return nil
	}
	entries, err := fileutil.ReadDir(resolved)
	if err != nil {
		res.Failures++
		return nil
	}
	var out []scratchCandidate
	for _, e := range entries {
		if ctx.Err() != nil {
			return out
		}
		if !matchesAny(req.Patterns, e.Name()) {
			continue
		}
		c, ok := inspectScratch(res, filepath.Join(resolved, e.Name()), req)
		if !ok {
			continue
		}
		if !c.newest.Before(req.Cutoff) {
			res.Kept++
			continue
		}
		out = append(out, c)
	}
	return out
}

func inspectScratch(res *CategoryResult, path string, req ScratchRequest) (scratchCandidate, bool) {
	info, err := fileutil.Lstat(path)
	switch {
	case err != nil:
		res.skip(path, SkipUnreadable, err.Error())
		return scratchCandidate{}, false
	case info.Mode()&fs.ModeSymlink != 0:
		res.skip(path, SkipSymlink, "")
		return scratchCandidate{}, false
	case !info.IsDir():
		res.skip(path, SkipNotDirectory, "")
		return scratchCandidate{}, false
	}
	if _, gitErr := fileutil.Lstat(filepath.Join(path, ".git")); gitErr == nil {
		res.skip(path, SkipGitWorktree, "")
		return scratchCandidate{}, false
	}
	if p := overlappingProtected(path, req.Protected); p != "" {
		res.skip(path, SkipProtectedPath, p)
		return scratchCandidate{}, false
	}
	c := scratchCandidate{path: path, newest: info.ModTime()}
	sawFile := false
	walkErr := filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		fi, infoErr := d.Info()
		if infoErr != nil {
			return infoErr
		}
		if !sawFile || fi.ModTime().After(c.newest) {
			c.newest = fi.ModTime()
		}
		sawFile = true
		c.bytes += fi.Size()
		return nil
	})
	if walkErr != nil {
		res.skip(path, SkipUnreadable, walkErr.Error())
		return scratchCandidate{}, false
	}
	return c, true
}

func matchesAny(patterns []string, name string) bool {
	for _, p := range patterns {
		if ok, err := filepath.Match(p, name); err == nil && ok {
			return true
		}
	}
	return false
}

// overlappingProtected returns the first protected path equal to, inside, or
// containing path.
func overlappingProtected(path string, protected []string) string {
	for _, p := range protected {
		if p == "" {
			continue
		}
		clean := filepath.Clean(p)
		if isWithin(clean, path) || isWithin(path, clean) {
			return p
		}
	}
	return ""
}

func isWithin(child, parent string) bool {
	return child == parent || strings.HasPrefix(child, parent+string(filepath.Separator))
}
