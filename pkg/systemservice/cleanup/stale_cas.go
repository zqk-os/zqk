package cleanup

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/systemcheck"
)

// RunStaleCASForResults reconciles stale CAS versions, duplicate blobs, and missing index mappings
// discovered in system-check results.
func RunStaleCASForResults(
	projectRoot string,
	results []systemcheck.CheckResult,
	logger logging.Logger,
	onCacheInvalidate func(projectRoot string),
) StaleCASResult {
	logger = resolveLogger(logger)
	kindsSet := collectAffectedCASDuplicateKinds(projectRoot, results)
	healMissingCASIndexMappings(projectRoot, results, logger)

	if len(kindsSet) == 0 {
		return StaleCASResult{}
	}
	kinds := make([]string, 0, len(kindsSet))
	for k := range kindsSet {
		kinds = append(kinds, k)
	}
	var deleteForKinds []string
	if cfg := storage.GetGlobalBlockingCheckConfig(); cfg != nil {
		deleteForKinds = cfg.GetBypassKinds()
	}
	total, errs := RunHashDuplicatesCleanupForKinds(projectRoot, kinds, false, false, logger, nil, deleteForKinds, onCacheInvalidate)
	if total > 0 {
		logging.Fluent(logger).Info("Stale CAS cleanup completed").
			String("kinds", strings.Join(kinds, ", ")).
			Int("files_quarantined", total).
			Log()
	}
	for _, e := range errs {
		if e != nil {
			logging.Fluent(logger).Warn("Stale CAS cleanup reported error").WithError(e).Log()
		}
	}
	if projectRoot != "" && total > 0 && onCacheInvalidate != nil {
		onCacheInvalidate(projectRoot)
	}
	clearResolvedDuplicateIssues(results, kinds)
	return StaleCASResult{KindsRun: kinds, FilesHandled: total}
}

func collectAffectedCASDuplicateKinds(projectRoot string, results []systemcheck.CheckResult) map[string]bool {
	kindsSet := make(map[string]bool)
	for _, r := range results {
		for _, issue := range r.Issues {
			if isStaleOrDuplicateCASIssue(issue.Message) && r.ObjectKind != "" {
				kindsSet[r.ObjectKind] = true
			}
		}
	}
	if strings.TrimSpace(projectRoot) != "" {
		casDupInv := caspkg.InventoryCASDuplicateIDs(context.Background(), projectRoot) // Background: request-or-shutdown derived
		for _, hit := range casDupInv.Hits {
			if hit.Kind != "" {
				kindsSet[hit.Kind] = true
			} else if hit.Dir != "" {
				if k := objects.GetKindFromDirectory(hit.Dir); k != "" {
					kindsSet[k] = true
				}
			}
		}
	}
	return kindsSet
}

func isStaleOrDuplicateCASIssue(msg string) bool {
	return strings.Contains(msg, "Stale CAS version") ||
		strings.Contains(msg, "Duplicate CAS blob") ||
		strings.Contains(msg, "dual CAS blobs")
}

func healMissingCASIndexMappings(projectRoot string, results []systemcheck.CheckResult, logger logging.Logger) {
	if strings.TrimSpace(projectRoot) == "" {
		return
	}
	for _, r := range results {
		for _, issue := range r.Issues {
			isStaleIndex := strings.Contains(issue.Message, "stale index entry") || strings.Contains(issue.Message, "Missing CAS file")
			isMissingFile := strings.Contains(issue.Message, "no such file or directory") &&
				(strings.Contains(issue.Message, "failed to read file") || strings.Contains(issue.Message, "Missing CAS file"))
			if (!isStaleIndex && !isMissingFile) || r.ObjectKind == "" || r.ObjectID == "" {
				continue
			}
			relinkOrPruneIndexMapping(projectRoot, r.ObjectKind, r.ObjectID, logger)
		}
	}
}

func relinkOrPruneIndexMapping(projectRoot, kind, objectID string, logger logging.Logger) {
	dirName := objects.GetDirectoryFromKind(kind)
	if dirName == "" {
		return
	}
	kindDir := datacell.CellCASPrimaryDir(projectRoot, dirName)
	index := storage.NewContentAddressableStorage(kindDir, kind).GetIndex()
	if index == nil {
		return
	}
	discoveredPath, discoveredHash, scanErr := filecas.DiscoverCASFilePathByScanning(objectID, kindDir)
	if scanErr == nil && discoveredHash != "" && discoveredPath != "" {
		relDir, relErr := filepath.Rel(kindDir, filepath.Dir(discoveredPath))
		var setErr error
		var bucketKey string
		if relErr == nil && relDir != "." && relDir != "" {
			bucketKey = relDir
			setErr = index.SetMapping(objectID, discoveredHash, bucketKey)
		} else {
			setErr = index.SetMapping(objectID, discoveredHash)
		}
		if setErr == nil {
			logging.Fluent(logger).Info("Re-linked stale CAS index mapping to discovered on-disk hash file").
				String("object_id", objectID).
				String("kind", kind).
				String("discovered_hash", discoveredHash).
				String("bucket_key", bucketKey).
				Log()
			return
		}
	}
	if err := index.RemoveMapping(objectID); err == nil {
		logging.Fluent(logger).Info("Pruned stale or bad ID mapping from CAS index").
			String("object_id", objectID).
			String("kind", kind).
			Log()
	} else {
		logging.Fluent(logger).Warn("Failed to prune stale ID mapping from CAS index").
			String("object_id", objectID).
			String("kind", kind).
			WithError(err).
			Log()
	}
}

func clearResolvedDuplicateIssues(results []systemcheck.CheckResult, kinds []string) {
	cleanedKinds := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		cleanedKinds[k] = true
	}
	for i := range results {
		r := &results[i]
		if !cleanedKinds[r.ObjectKind] {
			continue
		}
		var remaining []systemcheck.Issue
		for _, iss := range r.Issues {
			if isStaleOrDuplicateCASIssue(iss.Message) {
				r.AutoFixed = append(r.AutoFixed, "reconciled duplicate CAS blob and healed index")
			} else {
				remaining = append(remaining, iss)
			}
		}
		r.Issues = remaining
	}
}
