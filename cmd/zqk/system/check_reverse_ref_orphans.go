package system

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/paths"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// appendOutputCASAndReverseRefInventories collects both CAS duplicate-ID and
// reverse-reference orphan inventories and appends their Tier-1 findings to results.
func appendOutputCASAndReverseRefInventories(cmd *cobra.Command, projectRoot string, results []CheckResult) ([]CheckResult, caspkg.CASDuplicateIDInventory, ReverseRefOrphanInventory) {
	casDupInv := inventoryCASDuplicateIDsForOutput(cmd, projectRoot)
	results = appendCASDuplicateIDCheckResults(results, casDupInv)
	revOrphanInv := inventoryReverseRefOrphansForOutput(cmd, projectRoot, results)
	results = appendReverseRefOrphanCheckResults(results, revOrphanInv)
	results = appendDraftPlaneDanglingRefCheckResults(cmd, projectRoot, results)
	return results, casDupInv, revOrphanInv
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

func inventoryReverseRefOrphansForOutput(cmd *cobra.Command, projectRoot string, results []CheckResult) ReverseRefOrphanInventory {
	if projectRoot == emptyValue {
		return ReverseRefOrphanInventory{}
	}
	if cmd != nil && (checkFastModeEnabled(cmd) || !systemCheckIsFullKernelScan(cmd)) {
		return ReverseRefOrphanInventory{}
	}
	return inventoryReverseRefOrphans(projectRoot, results)
}

func inventoryReverseRefOrphans(projectRoot string, results []CheckResult) ReverseRefOrphanInventory {
	if projectRoot == emptyValue {
		return ReverseRefOrphanInventory{}
	}
	revPath := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir, reverseRefIndexFilename)
	data, err := fileutil.ReadFile(revPath)
	if err != nil {
		return ReverseRefOrphanInventory{}
	}
	var cacheData struct {
		Index map[string][]string `json:"index"`
	}
	if err := json.Unmarshal(data, &cacheData); err != nil || len(cacheData.Index) == 0 {
		return ReverseRefOrphanInventory{}
	}

	liveIDs := make(map[string]bool, len(results))
	for _, r := range results {
		if r.ObjectID != emptyValue {
			liveIDs[r.ObjectID] = true
		}
	}

	candidateSet := make(map[string]bool)
	for _, deps := range cacheData.Index {
		for _, depID := range deps {
			if depID == emptyValue || liveIDs[depID] {
				continue
			}
			candidateSet[depID] = true
		}
	}
	if len(candidateSet) == 0 {
		return ReverseRefOrphanInventory{}
	}

	// Double-check remaining candidates against live CAS blobs on disk so excluded/internal
	// kinds not present in results never produce false positives.
	remaining := make([]string, 0, len(candidateSet))
	for id := range candidateSet {
		remaining = append(remaining, id)
	}
	processDir := datacell.ProcessPrimaryDir(projectRoot)
	if entries, readErr := fileutil.ReadDir(processDir); readErr == nil {
		for _, e := range entries {
			if len(remaining) == 0 {
				break
			}
			if !e.IsDir() {
				continue
			}
			name := e.Name()
			if name == emptyValue || name[0] == '_' || name[0] == '.' {
				continue
			}
			kindDir := filepath.Join(processDir, name)
			found, scanErr := filecas.DiscoverCASFilePathsByScanning(remaining, kindDir)
			if scanErr != nil || len(found) == 0 {
				continue
			}
			nextRemaining := make([]string, 0, len(remaining))
			for _, id := range remaining {
				if _, ok := found[id]; !ok {
					nextRemaining = append(nextRemaining, id)
				}
			}
			remaining = nextRemaining
		}
	}

	if len(remaining) == 0 {
		return ReverseRefOrphanInventory{}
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
	return inv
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
	fmt.Fprintf(buf, "❌ %d object id(s) remain in %s with no live CAS object on disk.\n", inv.OrphanCount, reverseRefIndexFilename)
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
