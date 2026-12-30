package cleanup

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/git"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"gopkg.in/yaml.v3"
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
// It prefers the semantically newest/most-progressed existing blob (by updated_at,
// terminal/work_done status, and percent_complete) before falling back to git state,
// CAS index, and filesystem mtime so stale blobs never revert completed objects.
func SelectKeeperCASPath(candidatePaths []string, objectID string, cas CASIndexProvider, projectRoot string) string {
	if len(candidatePaths) == 0 {
		return ""
	}
	if len(candidatePaths) == 1 {
		return candidatePaths[0]
	}

	topPaths := filterSemanticallyNewestPaths(candidatePaths)
	if len(topPaths) == 1 {
		return topPaths[0]
	}
	if len(topPaths) == 0 {
		topPaths = candidatePaths
	}

	indexedPath := findIndexedCASPath(topPaths, objectID, cas)
	if keeper := chooseKeeperByGit(topPaths, indexedPath, projectRoot); keeper != "" {
		return keeper
	}
	if indexedPath != "" {
		return indexedPath
	}
	return chooseNewestPath(topPaths)
}

type casSemanticRank struct {
	exists          bool
	hasUpdatedAt    bool
	updatedAt       time.Time
	workDone        bool
	terminal        bool
	percentComplete float64
	statusRank      int
}

func filterSemanticallyNewestPaths(candidatePaths []string) []string {
	ranks := make([]casSemanticRank, len(candidatePaths))
	var best casSemanticRank
	hasBest := false

	for i, p := range candidatePaths {
		r := readCASSemanticRank(p)
		ranks[i] = r
		if !r.exists {
			continue
		}
		if !hasBest || compareCASSemanticRank(r, best) > 0 {
			best = r
			hasBest = true
		}
	}
	if !hasBest {
		return nil
	}

	top := make([]string, 0, len(candidatePaths))
	for i, p := range candidatePaths {
		if ranks[i].exists && compareCASSemanticRank(ranks[i], best) == 0 {
			top = append(top, p)
		}
	}
	return top
}

func readCASSemanticRank(path string) casSemanticRank {
	if _, err := fileutil.Stat(path); err != nil {
		return casSemanticRank{}
	}
	rank := casSemanticRank{exists: true}
	raw, err := fileutil.ReadFile(path)
	if err != nil {
		return rank
	}
	var doc map[string]any
	if err := yaml.Unmarshal(raw, &doc); err != nil || doc == nil {
		return rank
	}

	if ts, ok := parseCASUpdatedAt(doc[objects.FieldKeyUpdatedAt]); ok {
		rank.hasUpdatedAt = true
		rank.updatedAt = ts
	}
	kind, _ := doc[objects.FieldKeyKind].(string)
	status, _ := doc[objects.FieldKeyStatus].(string)
	checker := objects.GetGlobalStatusChecker()
	if checker != nil && status != "" {
		rank.workDone = checker.IsWorkDone(kind, status)
		rank.terminal = checker.IsTerminal(kind, status)
	} else if status != "" {
		rank.workDone = objects.IsSuccessLifecycleTerminal(status)
		rank.terminal = rank.workDone
	}
	rank.percentComplete = parseCASPercentComplete(doc[objects.FieldKeyPercentComplete])
	rank.statusRank = casStatusProgressRank(status, rank.workDone, rank.terminal)
	return rank
}

func compareCASSemanticRank(a, b casSemanticRank) int {
	if a.exists != b.exists {
		if a.exists {
			return 1
		}
		return -1
	}
	if a.hasUpdatedAt && b.hasUpdatedAt {
		if a.updatedAt.After(b.updatedAt) {
			return 1
		}
		if b.updatedAt.After(a.updatedAt) {
			return -1
		}
	}
	if a.workDone != b.workDone {
		if a.workDone {
			return 1
		}
		return -1
	}
	if a.terminal != b.terminal {
		if a.terminal {
			return 1
		}
		return -1
	}
	if a.percentComplete != b.percentComplete {
		if a.percentComplete > b.percentComplete {
			return 1
		}
		return -1
	}
	if a.statusRank != b.statusRank {
		if a.statusRank > b.statusRank {
			return 1
		}
		return -1
	}
	if a.hasUpdatedAt != b.hasUpdatedAt {
		if a.hasUpdatedAt {
			return 1
		}
		return -1
	}
	return 0
}

func parseCASUpdatedAt(raw any) (time.Time, bool) {
	switch v := raw.(type) {
	case time.Time:
		if !v.IsZero() {
			return v, true
		}
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return time.Time{}, false
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02 15:04:05Z07:00",
			"2006-01-02 15:04:05-07:00",
			"2006-01-02 15:04:05",
		} {
			if t, err := time.Parse(layout, s); err == nil {
				return t, true
			}
		}
	}
	return time.Time{}, false
}

func parseCASPercentComplete(raw any) float64 {
	switch v := raw.(type) {
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case float64:
		return v
	case string:
		s := strings.TrimSpace(strings.TrimSuffix(v, "%"))
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	}
	return 0
}

func casStatusProgressRank(status string, workDone, terminal bool) int {
	if workDone {
		return 5
	}
	if terminal {
		return 4
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "testing", "review", "pending_verification":
		return 3
	case objects.ObjectStatusInProgress:
		return 2
	case objects.ObjectStatusPlanned, objects.ObjectStatusActive, "grooming", "approved", "validated":
		return 1
	default:
		return 0
	}
}

func findIndexedCASPath(candidatePaths []string, objectID string, cas CASIndexProvider) string {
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
func ReconcileCASIndexMapping(cas CASIndexProvider, kind, objectID, keepFilePath string) error {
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
	rawCAS, _ := cas.(*storage.ContentAddressableStorage)
	done, err := writeQueue.EnqueueUpdateWithCallback(kind, objectID, hash, rawCAS)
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
	cas := resolveCASForKind(context.Background(), ctx.ProjectRoot, kindDir, kind) // Background: request-or-shutdown derived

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
