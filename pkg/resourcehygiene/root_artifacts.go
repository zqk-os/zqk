package resourcehygiene

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/git"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// DefaultRootArtifactMinAge is the default minimum age before an allowlisted
	// root build/test artifact is eligible for automated cleanup, protecting
	// active in-flight test or coverage runs.
	DefaultRootArtifactMinAge = 30 * time.Minute

	rootArtifactSuffixOut  = ".out"
	rootArtifactSuffixTest = ".test"
	rootArtifactMakeLog    = "make_test.log"
	rootArtifactDistDocs   = "dist-docs.tar.gz"
	gitMetadataEntryName   = ".git"

	// RootArtifactSkipSymlink indicates an allowlisted root name was skipped because it is a symlink.
	RootArtifactSkipSymlink = "symlink"
	// RootArtifactSkipNotRegular indicates an allowlisted root name was skipped because it is a directory or non-regular file.
	RootArtifactSkipNotRegular = "not_regular_file"
	// RootArtifactSkipGitTracked indicates an allowlisted root name was skipped because it is tracked in git.
	RootArtifactSkipGitTracked = "git_tracked"
	// RootArtifactSkipTooRecent indicates an allowlisted root name was skipped because its mtime is newer than MinAge.
	RootArtifactSkipTooRecent = "too_recent"
)

// RootBuildArtifactOptions configures allowlisted cleanup of ephemeral root test,
// coverage, and build artifacts directly under projectRoot.
type RootBuildArtifactOptions struct {
	// DryRun reports matched artifacts and reclaimable bytes without deleting files.
	DryRun bool
	// MinAge skips files modified more recently than now - MinAge.
	// Zero allows immediate cleanup; negative values fail closed with an error.
	MinAge time.Duration
	// Now optionally overrides the clock for deterministic testing.
	Now func() time.Time
}

// DefaultRootBuildArtifactOptions returns safe defaults for automated root artifact hygiene.
func DefaultRootBuildArtifactOptions() RootBuildArtifactOptions {
	return RootBuildArtifactOptions{
		DryRun: false,
		MinAge: DefaultRootArtifactMinAge,
	}
}

// RootBuildArtifactSkip records why an allowlisted root entry was preserved.
type RootBuildArtifactSkip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// RootBuildArtifactReport summarizes an allowlisted root build/test artifact sweep.
type RootBuildArtifactReport struct {
	DryRun         bool                    `json:"dry_run"`
	MatchedCount   int                     `json:"matched_count"`
	RemovedCount   int                     `json:"removed_count"`
	BytesReclaimed int64                   `json:"bytes_reclaimed"`
	Removed        []string                `json:"removed,omitempty"`
	WouldRemove    []string                `json:"would_remove,omitempty"`
	Skipped        []RootBuildArtifactSkip `json:"skipped,omitempty"`
}

// AllowlistedRootArtifactPatterns returns the human-readable allowlist of root
// ephemeral test/coverage/build artifact patterns managed by CleanRootBuildArtifacts.
func AllowlistedRootArtifactPatterns() []string {
	return []string{
		"*" + rootArtifactSuffixOut,
		"*" + rootArtifactSuffixTest,
		rootArtifactMakeLog,
		rootArtifactDistDocs,
	}
}

// IsAllowlistedRootArtifact reports whether a bare filename directly inside a
// project root matches the explicit ephemeral test/coverage/build allowlist:
//   - *.out (non-empty stem, e.g. coverage.out, cov.out)
//   - *.test (non-empty stem, e.g. pkg.test, zqk.test)
//   - make_test.log
//   - dist-docs.tar.gz
func IsAllowlistedRootArtifact(name string) bool {
	if name == "" || name != strings.TrimSpace(name) {
		return false
	}
	if name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return false
	}
	lower := strings.ToLower(name)
	switch {
	case lower == rootArtifactMakeLog:
		return true
	case lower == rootArtifactDistDocs:
		return true
	case strings.HasSuffix(lower, rootArtifactSuffixOut) && len(lower) > len(rootArtifactSuffixOut):
		return true
	case strings.HasSuffix(lower, rootArtifactSuffixTest) && len(lower) > len(rootArtifactSuffixTest):
		return true
	default:
		return false
	}
}

// CleanRootBuildArtifacts sweeps regular files directly at projectRoot that match
// the explicit allowlist (IsAllowlistedRootArtifact).
//
// Fail-closed guarantees:
//   - Rejects empty, relative, non-existent, or non-directory projectRoot paths.
//   - Rejects negative MinAge values.
//   - Never recurses into subdirectories (preserving pkg/, cmd/, bin/, and .zqk/ CAS state).
//   - Never deletes directories, symlinks, or non-regular filesystem entries.
//   - When projectRoot is a git repository, never deletes git-tracked files and fails
//     closed if the git index cannot be queried.
func CleanRootBuildArtifacts(projectRoot string, opts RootBuildArtifactOptions) (*RootBuildArtifactReport, error) {
	if opts.MinAge < 0 {
		return nil, errfmt.Errorf("root artifact cleanup: min age must be >= 0, got %s", opts.MinAge)
	}
	cleanRoot, err := validateRootArtifactDir(projectRoot)
	if err != nil {
		return nil, err
	}

	tracked, err := loadTrackedRootFilesIfGitRepo(cleanRoot)
	if err != nil {
		return nil, err
	}

	entries, err := fileutil.ReadDir(cleanRoot)
	if err != nil {
		return nil, errfmt.Errorf("root artifact cleanup: read project root: %w", err)
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	cutoff := nowFn().Add(-opts.MinAge)

	report := &RootBuildArtifactReport{DryRun: opts.DryRun}
	for _, entry := range entries {
		name := entry.Name()
		if !IsAllowlistedRootArtifact(name) {
			continue
		}
		if err := processRootArtifactEntry(cleanRoot, name, entry, tracked, opts, cutoff, report); err != nil {
			return nil, err
		}
	}

	return report, nil
}

func validateRootArtifactDir(projectRoot string) (string, error) {
	trimmed := strings.TrimSpace(projectRoot)
	if trimmed == "" {
		return "", errfmt.Errorf("root artifact cleanup: project root must not be empty")
	}
	if !filepath.IsAbs(trimmed) {
		return "", errfmt.Errorf("root artifact cleanup: project root must be an absolute path: %q", projectRoot)
	}
	cleanRoot := filepath.Clean(trimmed)
	info, err := fileutil.Stat(cleanRoot)
	if err != nil {
		return "", errfmt.Errorf("root artifact cleanup: stat project root: %w", err)
	}
	if !info.IsDir() {
		return "", errfmt.Errorf("root artifact cleanup: project root is not a directory: %q", cleanRoot)
	}
	return cleanRoot, nil
}

func loadTrackedRootFilesIfGitRepo(cleanRoot string) (map[string]bool, error) {
	if _, err := fileutil.Lstat(filepath.Join(cleanRoot, gitMetadataEntryName)); err != nil {
		if fileutil.IsNotExist(err) {
			return nil, nil
		}
		return nil, errfmt.Errorf("root artifact cleanup: inspect git metadata: %w", err)
	}

	data, err := git.NewFacade(cleanRoot).LSFiles()
	if err != nil {
		return nil, errfmt.Errorf("root artifact cleanup: query git tracked files (fail closed): %w", err)
	}

	tracked := make(map[string]bool)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.Contains(line, "/") {
			continue
		}
		tracked[line] = true
	}
	return tracked, nil
}

func processRootArtifactEntry(
	cleanRoot string,
	name string,
	entry os.DirEntry,
	tracked map[string]bool,
	opts RootBuildArtifactOptions,
	cutoff time.Time,
	report *RootBuildArtifactReport,
) error {
	if entry.Type()&os.ModeSymlink != 0 {
		report.Skipped = append(report.Skipped, RootBuildArtifactSkip{Path: name, Reason: RootArtifactSkipSymlink})
		return nil
	}
	if entry.IsDir() {
		report.Skipped = append(report.Skipped, RootBuildArtifactSkip{Path: name, Reason: RootArtifactSkipNotRegular})
		return nil
	}

	fullPath := filepath.Join(cleanRoot, name)
	info, err := fileutil.Lstat(fullPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return errfmt.Errorf("root artifact cleanup: lstat %s: %w", name, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		report.Skipped = append(report.Skipped, RootBuildArtifactSkip{Path: name, Reason: RootArtifactSkipSymlink})
		return nil
	}
	if info.IsDir() || !info.Mode().IsRegular() {
		report.Skipped = append(report.Skipped, RootBuildArtifactSkip{Path: name, Reason: RootArtifactSkipNotRegular})
		return nil
	}
	if tracked[name] {
		report.Skipped = append(report.Skipped, RootBuildArtifactSkip{Path: name, Reason: RootArtifactSkipGitTracked})
		return nil
	}
	if opts.MinAge > 0 && info.ModTime().After(cutoff) {
		report.Skipped = append(report.Skipped, RootBuildArtifactSkip{Path: name, Reason: RootArtifactSkipTooRecent})
		return nil
	}

	report.MatchedCount++
	report.BytesReclaimed += info.Size()
	if opts.DryRun {
		report.WouldRemove = append(report.WouldRemove, name)
		return nil
	}
	if err := fileutil.Remove(fullPath); err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return errfmt.Errorf("root artifact cleanup: remove %s: %w", name, err)
	}
	report.RemovedCount++
	report.Removed = append(report.Removed, name)
	return nil
}
