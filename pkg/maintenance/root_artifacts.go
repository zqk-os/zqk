package maintenance

import (
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/git"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// RootArtifactSkipTracked marks a candidate preserved because git tracks it.
	RootArtifactSkipTracked = "git-tracked"
	// RootArtifactSkipBinProtected marks a candidate under bin/ that must stay.
	RootArtifactSkipBinProtected = "bin-protected"
	// RootArtifactSkipNotRegular marks directories/specials that are out of scope.
	RootArtifactSkipNotRegular = "not-regular-file"
)

// RootArtifactSweepOptions configures safe project-root artifact cleanup.
type RootArtifactSweepOptions struct {
	DryRun bool
}

// RootArtifactSkip records why a matching name was preserved.
type RootArtifactSkip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// RootArtifactSweepResult summarizes a root artifact sweep.
type RootArtifactSweepResult struct {
	Removed     []string           `json:"removed,omitempty"`
	WouldRemove []string           `json:"would_remove,omitempty"`
	Skipped     []RootArtifactSkip `json:"skipped,omitempty"`
	DryRun      bool               `json:"dry_run"`
}

// RemovedCount returns how many artifacts were removed (or would be in dry-run).
func (r *RootArtifactSweepResult) RemovedCount() int {
	if r == nil {
		return 0
	}
	if r.DryRun {
		return len(r.WouldRemove)
	}
	return len(r.Removed)
}

// IsRootArtifactName reports whether a bare root basename matches sweep suffixes.
func IsRootArtifactName(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, `\`) {
		return false
	}
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".tar.gz"):
		return true
	case strings.HasSuffix(lower, ".out"):
		return true
	case strings.HasSuffix(lower, ".test"):
		return true
	default:
		return false
	}
}

// SweepRootArtifacts removes untracked root *.out / *.test / *.tar.gz files.
// Git-tracked files and anything under bin/ are never deleted.
func SweepRootArtifacts(projectRoot string, opts RootArtifactSweepOptions) (*RootArtifactSweepResult, error) {
	result := &RootArtifactSweepResult{DryRun: opts.DryRun}
	projectRoot = strings.TrimSpace(projectRoot)
	if projectRoot == "" {
		return result, nil
	}
	cleanRoot := filepath.Clean(projectRoot)

	entries, err := fileutil.ReadDir(cleanRoot)
	if err != nil {
		return nil, errfmt.Errorf("read project root for artifact sweep: %w", err)
	}

	tracked, trackingOK := loadTrackedRootNames(cleanRoot)
	if !trackingOK {
		// Fail closed: without a resolvable git index, never delete root artifacts.
		return result, nil
	}

	for _, entry := range entries {
		name := entry.Name()
		if !IsRootArtifactName(name) {
			continue
		}
		relPath := name
		fullPath := filepath.Join(cleanRoot, name)

		if isBinProtectedPath(cleanRoot, fullPath) {
			result.Skipped = append(result.Skipped, RootArtifactSkip{Path: relPath, Reason: RootArtifactSkipBinProtected})
			continue
		}
		if tracked[name] {
			result.Skipped = append(result.Skipped, RootArtifactSkip{Path: relPath, Reason: RootArtifactSkipTracked})
			continue
		}

		info, lerr := fileutil.Lstat(fullPath)
		if lerr != nil {
			if fileutil.IsNotExist(lerr) {
				continue
			}
			return nil, errfmt.Errorf("stat root artifact %s: %w", relPath, lerr)
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			// Preserve active symlinks and non-regular nodes at root.
			result.Skipped = append(result.Skipped, RootArtifactSkip{Path: relPath, Reason: RootArtifactSkipNotRegular})
			continue
		}

		if opts.DryRun {
			result.WouldRemove = append(result.WouldRemove, relPath)
			continue
		}
		if err := fileutil.Remove(fullPath); err != nil {
			return nil, errfmt.Errorf("remove root artifact %s: %w", relPath, err)
		}
		result.Removed = append(result.Removed, relPath)
	}

	return result, nil
}

func loadTrackedRootNames(projectRoot string) (map[string]bool, bool) {
	out := make(map[string]bool)
	facade := git.NewFacade(projectRoot)
	data, err := facade.LSFiles()
	if err != nil {
		return nil, false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, "/") {
			continue
		}
		out[line] = true
	}
	return out, true
}

func isBinProtectedPath(projectRoot, fullPath string) bool {
	rel, err := filepath.Rel(projectRoot, fullPath)
	if err != nil {
		return true
	}
	rel = filepath.ToSlash(rel)
	if rel == paths.RepoBinDir || strings.HasPrefix(rel, paths.RepoBinDir+"/") {
		return true
	}
	return false
}
