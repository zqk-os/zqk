package cleanup

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/git"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// InspectGitStatusForPaths inspects git tracking status for filePaths relative to projectRoot.
func InspectGitStatusForPaths(projectRoot string, filePaths []string) map[string]GitFileState {
	states := make(map[string]GitFileState, len(filePaths))
	if strings.TrimSpace(projectRoot) == "" || len(filePaths) == 0 {
		return states
	}
	if _, err := fileutil.Stat(filepath.Join(projectRoot, ".git")); err != nil {
		return states
	}

	relPaths, pathToClean := buildRelativePaths(projectRoot, filePaths)
	g := git.NewFacade(projectRoot)
	outLs, err := g.LSFiles(append([]string{"--"}, relPaths...)...)
	if err != nil {
		return states
	}
	trackedRels := parseTrackedPaths(string(outLs))

	outSt, stErr := g.StatusPorcelain(append([]string{"-uall", "--"}, relPaths...)...)
	if stErr != nil {
		logging.LogSwallowedError(stErr)
	}
	statusMap := parsePorcelainStatus(string(outSt))

	for _, rel := range relPaths {
		orig := pathToClean[rel]
		if !trackedRels[rel] {
			states[orig] = GitStateUntracked
			continue
		}
		if code, exists := statusMap[rel]; exists {
			if strings.Contains(code, "D") {
				states[orig] = GitStateDeletedTracked
			} else {
				states[orig] = GitStateModifiedTracked
			}
		} else {
			states[orig] = GitStateCleanTracked
		}
	}
	return states
}

func buildRelativePaths(projectRoot string, filePaths []string) ([]string, map[string]string) {
	relPaths := make([]string, 0, len(filePaths))
	pathToClean := make(map[string]string, len(filePaths))
	for _, p := range filePaths {
		clean := filepath.Clean(p)
		rel, err := filepath.Rel(projectRoot, clean)
		if err != nil {
			rel = clean
		}
		relPaths = append(relPaths, rel)
		pathToClean[rel] = clean
	}
	return relPaths, pathToClean
}

func parseTrackedPaths(raw string) map[string]bool {
	tracked := make(map[string]bool)
	for _, line := range strings.Split(raw, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			tracked[trimmed] = true
		}
	}
	return tracked
}

func parsePorcelainStatus(raw string) map[string]string {
	statusMap := make(map[string]string)
	for _, line := range strings.Split(raw, "\n") {
		if len(line) >= 4 {
			statusMap[strings.TrimSpace(line[3:])] = line[:2]
		}
	}
	return statusMap
}

// SelectKeeperCASPath chooses the authoritative keeper path among duplicate CAS blobs.
func SelectKeeperCASPath(candidatePaths []string, objectID string, cas *storage.ContentAddressableStorage, projectRoot string) string {
	if len(candidatePaths) == 0 {
		return ""
	}
	if len(candidatePaths) == 1 {
		return candidatePaths[0]
	}

	indexedPath := findIndexedCASPath(candidatePaths, objectID, cas)
	if keeper := chooseKeeperByGit(candidatePaths, indexedPath, projectRoot); keeper != "" {
		return keeper
	}
	if indexedPath != "" {
		return indexedPath
	}
	return chooseNewestPath(candidatePaths)
}

func findIndexedCASPath(candidatePaths []string, objectID string, cas *storage.ContentAddressableStorage) string {
	if cas == nil {
		return ""
	}
	idx := cas.GetIndex()
	if idx == nil || idx.Mappings == nil {
		return ""
	}
	h, ok := idx.Mappings[objectID]
	if !ok || h == "" {
		return ""
	}
	for _, p := range candidatePaths {
		base := filepath.Base(p)
		if strings.TrimSuffix(base, filepath.Ext(base)) == h {
			if _, err := fileutil.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

func chooseKeeperByGit(candidatePaths []string, indexedPath, projectRoot string) string {
	gitStates := InspectGitStatusForPaths(projectRoot, candidatePaths)
	if len(gitStates) == 0 {
		return ""
	}
	if indexedPath != "" {
		st := gitStates[indexedPath]
		if st == GitStateCleanTracked {
			return indexedPath
		}
		if st == GitStateDeletedTracked {
			if bestNew := chooseNewestUntracked(candidatePaths, gitStates); bestNew != "" {
				return bestNew
			}
		}
	}
	var cleanTracked []string
	for _, p := range candidatePaths {
		if gitStates[p] == GitStateCleanTracked {
			cleanTracked = append(cleanTracked, p)
		}
	}
	if len(cleanTracked) == 1 {
		return cleanTracked[0]
	}
	return ""
}

func chooseNewestUntracked(candidatePaths []string, gitStates map[string]GitFileState) string {
	var bestNew string
	var bestMTime time.Time
	for _, p := range candidatePaths {
		if gitStates[p] != GitStateUntracked {
			continue
		}
		fi, err := fileutil.Stat(p)
		if err != nil {
			continue
		}
		if bestNew == "" || fi.ModTime().After(bestMTime) {
			bestNew = p
			bestMTime = fi.ModTime()
		}
	}
	return bestNew
}

func chooseNewestPath(candidatePaths []string) string {
	keep := ""
	var keepMTime time.Time
	for _, p := range candidatePaths {
		fi, err := fileutil.Stat(p)
		if err != nil {
			continue
		}
		if keep == "" || fi.ModTime().After(keepMTime) {
			keepMTime = fi.ModTime()
			keep = p
		}
	}
	return keep
}

// ReconcileCASIndexMapping updates the CAS and listing indexes to point objectID at keepFilePath.
func ReconcileCASIndexMapping(cas *storage.ContentAddressableStorage, kind, objectID, keepFilePath string) error {
	base := filepath.Base(keepFilePath)
	if !strings.HasSuffix(base, ".yaml") || len(base) != 69 {
		return errfmt.Errorf("cannot extract hash from filename: %s", base)
	}
	hash := base[:64]

	if cas != nil {
		if idx := cas.GetIndex(); idx != nil {
			kindDir := filepath.Dir(idx.FilePath)
			relDir, relErr := filepath.Rel(kindDir, filepath.Dir(keepFilePath))
			var setErr error
			if relErr == nil && relDir != "." && relDir != "" {
				setErr = idx.SetMapping(objectID, hash, relDir)
			} else {
				setErr = idx.SetMapping(objectID, hash)
			}
			if setErr != nil {
				logging.LogSwallowedError(setErr)
			}
		}
	}

	writeQueue := caspkg.GetGlobalListingIndexWriteQueue()
	if writeQueue == nil {
		return errfmt.Errorf("CAS listing index write queue is unavailable")
	}
	done, err := writeQueue.EnqueueUpdateWithCallback(kind, objectID, hash, cas)
	if err != nil {
		return err
	}
	if updateErr := <-done; updateErr != nil {
		return updateErr
	}
	if flushErr := storage.FlushListingIndexForKind(kind); flushErr != nil {
		logging.LogSwallowedError(flushErr)
	}
	return nil
}

// CleanupHashDuplicatesForKind reconciles duplicate hash files for one kind.
func CleanupHashDuplicatesForKind(ctx *DuplicatesContext, kind, kindDir string, duplicates map[string][]string) (deleted, skipped int, errs []error) {
	if ctx == nil || !ctx.HashDuplicates || len(duplicates) == 0 {
		return 0, 0, nil
	}
	logger := resolveLogger(ctx.Logger)
	var cas *storage.ContentAddressableStorage
	if ctx.ProjectRoot != "" {
		if c, ok := GetCachedCASForKind(context.Background(), ctx.ProjectRoot, kind); ok { // Background: request-or-shutdown derived
			cas = c
		}
	}
	if cas == nil {
		cas = storage.NewContentAddressableStorage(kindDir, kind)
	}

	for objectID, candidatePaths := range duplicates {
		if len(candidatePaths) <= 1 {
			continue
		}
		keep := SelectKeeperCASPath(candidatePaths, objectID, cas, ctx.ProjectRoot)
		if keep == "" {
			continue
		}
		if err := ReconcileCASIndexMapping(cas, kind, objectID, keep); err != nil {
			errs = append(errs, errfmt.Errorf("failed to reconcile CAS index for %s/%s: %w", kind, objectID, err))
		}
		dd, ss, hashErrs := removeNonKeeperDuplicates(ctx, logger, kind, objectID, keep, candidatePaths)
		deleted += dd
		skipped += ss
		errs = append(errs, hashErrs...)
	}
	return deleted, skipped, errs
}

func removeNonKeeperDuplicates(
	ctx *DuplicatesContext,
	logger logging.Logger,
	kind, objectID, keep string,
	candidatePaths []string,
) (deleted, skipped int, errs []error) {
	for _, p := range candidatePaths {
		if p == keep {
			continue
		}
		trueID, idErr := ObjectIDFromHashFile(p, ctx.Verbose, logger)
		if idErr != nil || trueID == "" || trueID != objectID {
			logging.Fluent(logger).Warn("Skipping hash-duplicate delete: id mismatch or unreadable").
				File(p).ObjectID(objectID).String("parsed_id", trueID).WithError(idErr).Log()
			skipped++
			continue
		}
		if countSurvivingPaths(candidatePaths) <= 1 {
			logging.Fluent(logger).Warn("Skipping hash-duplicate delete: would remove sole surviving CAS file").
				File(p).ObjectID(objectID).Log()
			skipped++
			continue
		}
		ok, err := QuarantineOrDeleteDuplicateHashFile(ctx, kind, objectID, p)
		if err != nil {
			errs = append(errs, err)
			skipped++
			continue
		}
		if ok {
			deleted++
		}
	}
	return deleted, skipped, errs
}

func countSurvivingPaths(paths []string) int {
	surviving := 0
	for _, cand := range paths {
		if _, err := fileutil.Stat(cand); err == nil {
			surviving++
		}
	}
	return surviving
}
