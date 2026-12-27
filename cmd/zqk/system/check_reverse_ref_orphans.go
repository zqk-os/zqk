package system

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// appendOutputCASAndReverseRefInventories collects both CAS duplicate-ID and
// reverse-reference orphan inventories and appends their Tier-1 findings to results.
func appendOutputCASAndReverseRefInventories(cmd *cobra.Command, projectRoot string, results []CheckResult) ([]CheckResult, caspkg.CASDuplicateIDInventory, ReverseRefOrphanInventory) {
	out, casDup, revOrphan, err := appendOutputCASAndReverseRefInventoriesWithContext(commandContextOrBackground(cmd), cmd, projectRoot, results)
	if err != nil {
		return results, casDup, revOrphan
	}
	return out, casDup, revOrphan
}

func ensureNonCanceledContext(ctx context.Context) (context.Context, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return ctx, nil
}

func appendOutputCASAndReverseRefInventoriesWithContext(ctx context.Context, cmd *cobra.Command, projectRoot string, results []CheckResult) ([]CheckResult, caspkg.CASDuplicateIDInventory, ReverseRefOrphanInventory, error) {
	ctx, err := ensureNonCanceledContext(ctx)
	if err != nil {
		return nil, caspkg.CASDuplicateIDInventory{}, ReverseRefOrphanInventory{}, err
	}
	casDupInv := inventoryCASDuplicateIDsForOutput(cmd, projectRoot)
	results = appendCASDuplicateIDCheckResults(results, casDupInv)
	revOrphanInv, err := inventoryReverseRefOrphansForOutputWithContext(ctx, cmd, projectRoot, results)
	if err != nil {
		return nil, casDupInv, ReverseRefOrphanInventory{}, err
	}
	if revOrphanInv.OrphanCount > 0 && cmd != nil && shouldAutoFix(cmd) {
		if repairedInv, repairErr := repairReverseRefIndexCache(ctx, projectRoot, results); repairErr != nil {
			logging.LogSwallowedError(repairErr)
		} else {
			revOrphanInv = repairedInv
		}
	}
	results = appendReverseRefOrphanCheckResults(results, revOrphanInv)
	results = appendDraftPlaneDanglingRefCheckResults(cmd, projectRoot, results)
	return results, casDupInv, revOrphanInv, nil
}

// repairReverseRefIndexCache rebuilds only .zqk/cache/reverse-reference-index.json
// without mutating any CAS objects, lifecycle statuses, or WAL entries.
func repairReverseRefIndexCache(ctx context.Context, projectRoot string, results []CheckResult) (ReverseRefOrphanInventory, error) {
	ctx, err := ensureNonCanceledContext(ctx)
	if err != nil {
		return ReverseRefOrphanInventory{}, err
	}
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	kinds := DiscoverObjectKindsWithContext(ctx, processDir)
	revIndex := storage.GetGlobalReverseReferenceIndex()
	if err := revIndex.BuildFromScan(projectRoot, processDir, kinds); err != nil {
		return ReverseRefOrphanInventory{}, err
	}
	if err := revIndex.SaveCache(projectRoot); err != nil {
		return ReverseRefOrphanInventory{}, err
	}
	if projIdx := storage.GetReverseReferenceIndexForProject(projectRoot); projIdx != nil && projIdx != revIndex {
		if _, loadErr := projIdx.LoadCache(projectRoot); loadErr != nil {
			return ReverseRefOrphanInventory{}, loadErr
		}
	}
	return inventoryReverseRefOrphansWithContext(ctx, projectRoot, results)
}

const (
	reverseRefOrphanInventoryCap = 200
	reverseRefIndexFilename      = "reverse-reference-index.json"
)

// ReverseRefOrphanInventory records object IDs present in .zqk/cache/reverse-reference-index.json
// that have no live CAS object on disk.
type ReverseRefOrphanInventory struct {
	OrphanCount int      `json:"orphan_count"`
	OrphanIDs   []string `json:"orphan_ids,omitempty"`
}

func inventoryReverseRefOrphansForOutputWithContext(ctx context.Context, cmd *cobra.Command, projectRoot string, results []CheckResult) (ReverseRefOrphanInventory, error) {
	if projectRoot == emptyValue {
		return ReverseRefOrphanInventory{}, nil
	}
	if cmd != nil && (checkFastModeEnabled(cmd) || !systemCheckIsFullKernelScan(cmd)) {
		return ReverseRefOrphanInventory{}, nil
	}
	return inventoryReverseRefOrphansWithContext(ctx, projectRoot, results)
}

func inventoryReverseRefOrphans(projectRoot string, results []CheckResult) ReverseRefOrphanInventory {
	inv, err := inventoryReverseRefOrphansWithContext(context.Background(), projectRoot, results)
	if err != nil {
		return ReverseRefOrphanInventory{}
	}
	return inv
}

func inventoryReverseRefOrphansWithContext(ctx context.Context, projectRoot string, results []CheckResult) (ReverseRefOrphanInventory, error) {
	ctx, err := ensureNonCanceledContext(ctx)
	if err != nil {
		return ReverseRefOrphanInventory{}, err
	}
	if projectRoot == emptyValue {
		return ReverseRefOrphanInventory{}, nil
	}

	remaining := loadReverseRefOrphanCandidates(projectRoot, results)
	if len(remaining) == 0 {
		return ReverseRefOrphanInventory{}, nil
	}

	processDir := datacell.ProcessPrimaryDir(projectRoot)
	remaining, err = reconcileReverseRefCandidatesAgainstDisk(ctx, processDir, remaining)
	if err != nil {
		return ReverseRefOrphanInventory{}, err
	}
	if len(remaining) == 0 {
		return ReverseRefOrphanInventory{}, nil
	}

	sort.Strings(remaining)
	inv := ReverseRefOrphanInventory{
		OrphanCount: len(remaining),
	}
	if len(remaining) > reverseRefOrphanInventoryCap {
		inv.OrphanIDs = remaining[:reverseRefOrphanInventoryCap]
	} else {
		inv.OrphanIDs = remaining
	}
	return inv, nil
}

func loadReverseRefOrphanCandidates(projectRoot string, results []CheckResult) []string {
	revPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, reverseRefIndexFilename)
	data, err := fileutil.ReadFile(revPath)
	if err != nil {
		return nil
	}
	var cacheData struct {
		Index map[string][]string `json:"index"`
	}
	if err := json.Unmarshal(data, &cacheData); err != nil || len(cacheData.Index) == 0 {
		return nil
	}

	liveIDs := make(map[string]bool, len(results))
	for _, r := range results {
		if r.ObjectID != emptyValue {
			liveIDs[r.ObjectID] = true
		}
	}

	candidateSet := make(map[string]struct{})
	for _, deps := range cacheData.Index {
		for _, depID := range deps {
			if depID == emptyValue || liveIDs[depID] {
				continue
			}
			candidateSet[depID] = struct{}{}
		}
	}
	if len(candidateSet) == 0 {
		return nil
	}
	remaining := make([]string, 0, len(candidateSet))
	for id := range candidateSet {
		remaining = append(remaining, id)
	}
	return remaining
}

func reconcileReverseRefCandidatesAgainstDisk(ctx context.Context, processDir string, remaining []string) ([]string, error) {
	entries, readErr := fileutil.ReadDir(processDir)
	if readErr != nil && !fileutil.IsNotExist(readErr) {
		return remaining, readErr
	}
	if len(entries) == 0 {
		return remaining, nil
	}

	// Step 1: O(1) lookup against existing CAS .kind.index files before any raw blob scan.
	remaining, err := filterCandidatesViaCASIndexes(ctx, processDir, entries, remaining)
	if err != nil || len(remaining) == 0 {
		return remaining, err
	}

	// Step 2: Check directories matching inferred candidate kinds first, skipping legacy
	// nested mirror directories such as .zqk/process/process/ that hold no registered kind.
	inferredDirs, hasUnknownKind := collectTargetKindDirs(remaining)
	for _, e := range entries {
		if len(remaining) == 0 {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if name == emptyValue || name[0] == '_' || name[0] == '.' || name == "process" {
			continue
		}
		if !hasUnknownKind && !inferredDirs[name] {
			continue
		}
		kindDir := filepath.Join(processDir, name)
		found, scanErr := filecas.DiscoverCASFilePathsByScanning(remaining, kindDir)
		if scanErr != nil || len(found) == 0 {
			continue
		}
		remaining = subtractDiscoveredIDs(remaining, found)
	}
	return remaining, nil
}

func filterCandidatesViaCASIndexes(ctx context.Context, processDir string, entries []fileutil.DirEntry, remaining []string) ([]string, error) {
	for _, e := range entries {
		if len(remaining) == 0 {
			break
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if name == emptyValue || name[0] == '_' || name[0] == '.' || name == "process" {
			continue
		}
		kind := objects.GetKindFromDirectory(name)
		if kind == emptyValue {
			continue
		}
		kindDir := filepath.Join(processDir, name)
		cas := wave10OpenStorageCAS(kindDir, kind)
		if cas == nil || cas.GetIndex() == nil || len(cas.GetIndex().Mappings) == 0 {
			continue
		}
		mappings := cas.GetIndex().Mappings
		nextRemaining := make([]string, 0, len(remaining))
		for _, id := range remaining {
			if _, ok := mappings[id]; !ok {
				nextRemaining = append(nextRemaining, id)
			}
		}
		remaining = nextRemaining
	}
	return remaining, nil
}

func collectTargetKindDirs(ids []string) (map[string]bool, bool) {
	dirs := make(map[string]bool)
	hasUnknown := false
	for _, id := range ids {
		kind := storage.InferKindFromID(id)
		if kind == emptyValue {
			hasUnknown = true
			continue
		}
		dirs[kind] = true
		if dirName := objects.GetDirectoryFromKind(kind); dirName != emptyValue {
			dirs[dirName] = true
		}
	}
	return dirs, hasUnknown
}

func subtractDiscoveredIDs[V any](remaining []string, found map[string]V) []string {
	nextRemaining := make([]string, 0, len(remaining))
	for _, id := range remaining {
		if _, ok := found[id]; !ok {
			nextRemaining = append(nextRemaining, id)
		}
	}
	return nextRemaining
}

func appendReverseRefOrphanCheckResults(results []CheckResult, inv ReverseRefOrphanInventory) []CheckResult {
	if inv.OrphanCount == 0 {
		return results
	}
	fixCmd := paths.CLIUsage("system", "check", "--refresh-cache")
	revRelPath := filepath.Join(paths.ProjectDataDir, paths.CacheDir, reverseRefIndexFilename)
	for _, orphanID := range inv.OrphanIDs {
		results = append(results, CheckResult{
			ObjectID:   orphanID,
			ObjectKind: "system",
			FilePath:   revRelPath,
			Issues: []Issue{{
				Tier:        1,
				Category:    "cache_integrity",
				Message:     fmt.Sprintf("Object ID '%s' is present in %s but has no live CAS object on disk (possible silent object loss or stale cache). Rebuild with: %s", orphanID, reverseRefIndexFilename, fixCmd),
				AutoFixable: true,
				FixCommand:  fixCmd,
			}},
		})
	}
	if rem := inv.OrphanCount - len(inv.OrphanIDs); rem > 0 {
		results = append(results, CheckResult{
			ObjectID:   "REVERSE-REF-ORPHAN-SCAN",
			ObjectKind: "system",
			FilePath:   revRelPath,
			Issues: []Issue{{
				Tier:        1,
				Category:    "cache_integrity",
				Message:     fmt.Sprintf("%d additional object id(s) in %s have no live CAS object on disk. Rebuild with: %s", rem, reverseRefIndexFilename, fixCmd),
				AutoFixable: true,
				FixCommand:  fixCmd,
			}},
		})
	}
	return results
}

func writeReverseRefOrphanSummary(buf *strings.Builder, inv ReverseRefOrphanInventory) {
	if inv.OrphanCount == 0 {
		return
	}
	buf.WriteString("=== Reverse-reference index orphan IDs (Tier-1) ===\n")
	fmt.Fprintf(buf, strutil.GlyphFailureEmoji+" %d object id(s) remain in %s with no live CAS object on disk.\n", inv.OrphanCount, reverseRefIndexFilename)
	fmt.Fprintf(buf, "   Fix: %s\n", paths.CLIUsage("system", "check", "--refresh-cache"))
	maxShow := 8
	if len(inv.OrphanIDs) < maxShow {
		maxShow = len(inv.OrphanIDs)
	}
	for _, id := range inv.OrphanIDs[:maxShow] {
		fmt.Fprintf(buf, "      - %s\n", id)
	}
	if inv.OrphanCount > maxShow {
		fmt.Fprintf(buf, "      … and %d more\n", inv.OrphanCount-maxShow)
	}
	buf.WriteString("\n")
}
