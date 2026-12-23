package resourcehygiene

import (
	"bytes"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/safepath"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	// logsFallbackTargetBudgetPercent targets 75% of MaxBytes when the total-budget
	// tail-truncation fallback engages, leaving headroom before the next sweep while
	// bringing total directory footprint back under MaxBytes.
	logsFallbackTargetBudgetPercent int64 = 75
)

type logFallbackCandidate struct {
	path     string
	relSlash string
	size     int64
	perm     fileutil.FileMode
}

func logsFallbackTargetBytes(maxBytes int64) int64 {
	if maxBytes <= 0 {
		return 0
	}
	target := (maxBytes * logsFallbackTargetBudgetPercent) / 100
	if target <= 0 {
		return maxBytes
	}
	return target
}

func isTailTruncatableLogFile(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".log", ".jsonl", ".txt", ".stdout", ".stderr", ".stdio", ".out", ".err":
		return true
	default:
		return false
	}
}

// selectNewlineAlignedTail returns the longest trailing slice of data with length
// <= maxKeepBytes that begins on a newline boundary (or index 0 when already within
// budget). If no complete trailing line fits within maxKeepBytes, it returns nil so
// structured log and JSONL lines are never split mid-line.
func selectNewlineAlignedTail(data []byte, maxKeepBytes int64) []byte {
	if maxKeepBytes <= 0 || len(data) == 0 {
		return nil
	}
	if int64(len(data)) <= maxKeepBytes {
		return data
	}
	minStart := len(data) - int(maxKeepBytes)
	if data[minStart-1] == '\n' {
		return data[minStart:]
	}
	relNL := bytes.IndexByte(data[minStart:], '\n')
	if relNL < 0 {
		return nil
	}
	start := minStart + relNL + 1
	if start >= len(data) {
		return nil
	}
	return data[start:]
}

func resolveSafeLogCandidatePath(root, rel string) (string, bool) {
	safePath, err := safepath.JoinUnderRoot(root, rel)
	if err != nil {
		return "", false
	}
	return safePath, true
}

func collectLogsFallbackCandidates(
	logsDir string,
	skipPaths map[string]bool,
	sizeOverrides map[string]int64,
) ([]logFallbackCandidate, int64, error) {
	if strings.TrimSpace(logsDir) == "" || !isRealDir(logsDir) {
		return nil, 0, nil
	}
	cleanRoot := filepath.Clean(logsDir)

	var candidates []logFallbackCandidate
	var totalBytes int64

	walkErr := filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return errfmt.Errorf("walk logs directory %s: %w", path, err)
		}
		if d.IsDir() || (skipPaths != nil && skipPaths[path]) {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			info, infoErr := d.Info()
			if infoErr != nil {
				if fileutil.IsNotExist(infoErr) {
					return nil
				}
				return errfmt.Errorf("stat symlink %s: %w", path, infoErr)
			}
			totalBytes += info.Size()
			return nil
		}

		rel, relErr := filepath.Rel(cleanRoot, path)
		if relErr != nil {
			return errfmt.Errorf("resolve relative log path %s: %w", path, relErr)
		}
		safePath, ok := resolveSafeLogCandidatePath(cleanRoot, rel)
		if !ok {
			return nil
		}
		info, lstatErr := fileutil.Lstat(safePath)
		if lstatErr != nil {
			if fileutil.IsNotExist(lstatErr) {
				return nil
			}
			return errfmt.Errorf("lstat log candidate %s: %w", safePath, lstatErr)
		}
		size := info.Size()
		if sizeOverrides != nil {
			if override, ok := sizeOverrides[path]; ok {
				size = override
			}
		}
		totalBytes += size

		name := d.Name()
		if !info.Mode().IsRegular() || info.Mode()&fs.ModeSymlink != 0 || size <= 0 {
			return nil
		}
		if IsTempFileName(name) || isProtectedStewardFile(filepath.ToSlash(safePath), name) || !isTailTruncatableLogFile(name) {
			return nil
		}

		perm := info.Mode().Perm()
		if perm == 0 {
			perm = paths.FilePerm600
		}
		candidates = append(candidates, logFallbackCandidate{
			path:     safePath,
			relSlash: filepath.ToSlash(rel),
			size:     size,
			perm:     perm,
		})
		return nil
	})
	if walkErr != nil {
		return nil, 0, walkErr
	}

	sortLogFallbackCandidates(candidates)
	return candidates, totalBytes, nil
}

func sortLogFallbackCandidates(candidates []logFallbackCandidate) {
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].size != candidates[j].size {
			return candidates[i].size > candidates[j].size
		}
		return candidates[i].relSlash < candidates[j].relSlash
	})
}

func tailTruncateLogFile(
	logsDir string,
	cand logFallbackCandidate,
	targetBytes int64,
	dryRun bool,
) (int64, bool, error) {
	safePath, ok := resolveSafeLogCandidatePath(logsDir, filepath.FromSlash(cand.relSlash))
	if !ok {
		return cand.size, false, nil
	}
	info, lstatErr := fileutil.Lstat(safePath)
	if lstatErr != nil {
		if fileutil.IsNotExist(lstatErr) {
			return 0, false, nil
		}
		return cand.size, false, errfmt.Errorf("lstat log %s: %w", safePath, lstatErr)
	}
	if !info.Mode().IsRegular() || info.Mode()&fs.ModeSymlink != 0 {
		return cand.size, false, nil
	}

	data, readErr := fileutil.ReadFile(safePath)
	if readErr != nil {
		if fileutil.IsNotExist(readErr) {
			return 0, false, nil
		}
		return cand.size, false, errfmt.Errorf("read log %s: %w", safePath, readErr)
	}
	if targetBytes >= int64(len(data)) {
		return int64(len(data)), false, nil
	}

	kept := selectNewlineAlignedTail(data, targetBytes)
	newSize := int64(len(kept))
	if newSize >= cand.size {
		return cand.size, false, nil
	}
	if !dryRun {
		perm := cand.perm
		if perm == 0 {
			perm = paths.FilePerm600
		}
		if writeErr := fileutil.WriteFileAtomic(safePath, kept, perm); writeErr != nil {
			return cand.size, false, errfmt.Errorf("write truncated log %s: %w", safePath, writeErr)
		}
	}
	return newSize, true, nil
}

// enforceLogsTotalBudgetFallback brings an over-budget .zqk/logs directory back under
// maxBytes by deterministically tail-truncating eligible active regular log files
// (largest first, tie-broken lexicographically by relative path) on newline boundaries.
// Protected files, non-log files, directories, and symlinks are strictly preserved.
func enforceLogsTotalBudgetFallback(
	logsDir string,
	maxBytes int64,
	dryRun bool,
	skipPaths map[string]bool,
	sizeOverrides map[string]int64,
) (int, int64, error) {
	if maxBytes <= 0 || strings.TrimSpace(logsDir) == "" {
		return 0, 0, nil
	}
	candidates, totalBytes, err := collectLogsFallbackCandidates(logsDir, skipPaths, sizeOverrides)
	if err != nil || totalBytes <= maxBytes || len(candidates) == 0 {
		return 0, 0, err
	}

	effectiveTarget := logsFallbackTargetBytes(maxBytes)
	var eligibleBytes int64
	for _, c := range candidates {
		eligibleBytes += c.size
	}
	nonEligibleBytes := totalBytes - eligibleBytes
	if nonEligibleBytes >= effectiveTarget {
		effectiveTarget = maxBytes
	}
	availableForLogs := effectiveTarget - nonEligibleBytes
	var fairShare int64
	if availableForLogs > 0 {
		fairShare = availableForLogs / int64(len(candidates))
	}

	var reclaimedFiles int
	var reclaimedBytes int64
	truncatedSet := make(map[string]bool)

	applyTrim := func(idx int, keepTarget int64) error {
		cand := &candidates[idx]
		if keepTarget < 0 {
			keepTarget = 0
		}
		if cand.size <= keepTarget {
			return nil
		}
		newSize, mutated, trimErr := tailTruncateLogFile(logsDir, *cand, keepTarget, dryRun)
		if trimErr != nil {
			return trimErr
		}
		if !mutated || newSize >= cand.size {
			return nil
		}
		freed := cand.size - newSize
		cand.size = newSize
		totalBytes -= freed
		reclaimedBytes += freed
		if !truncatedSet[cand.path] {
			truncatedSet[cand.path] = true
			reclaimedFiles++
		}
		return nil
	}

	for i := range candidates {
		if totalBytes <= effectiveTarget {
			break
		}
		keepTarget := candidates[i].size - (totalBytes - effectiveTarget)
		if fairShare > 0 && len(candidates) > 1 && keepTarget < fairShare {
			keepTarget = fairShare
		}
		if trimErr := applyTrim(i, keepTarget); trimErr != nil {
			return reclaimedFiles, reclaimedBytes, trimErr
		}
	}

	if totalBytes > maxBytes {
		sortLogFallbackCandidates(candidates)
		for i := range candidates {
			if totalBytes <= maxBytes {
				break
			}
			keepTarget := candidates[i].size - (totalBytes - maxBytes)
			if trimErr := applyTrim(i, keepTarget); trimErr != nil {
				return reclaimedFiles, reclaimedBytes, trimErr
			}
		}
	}

	return reclaimedFiles, reclaimedBytes, nil
}
