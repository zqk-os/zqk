package system

import (
	stdcontext "context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func cov85WriteReverseRefIndex(t *testing.T, root string, deps []string) {
	t.Helper()
	data, err := json.Marshal(map[string]any{"index": map[string][]string{"REQ-COV85-PARENT": deps}})
	if err != nil {
		t.Fatalf("marshal reverse-ref index: %v", err)
	}
	cacheDir := filepath.Join(root, paths.ProjectDataDir, paths.CacheDir)
	if err := fileutil.MkdirAll(cacheDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir cache dir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(cacheDir, reverseRefIndexFilename), data, 0o600); err != nil {
		t.Fatalf("write reverse-ref index: %v", err)
	}
}

func TestCov85CheckReverseRefOrphans_InventoryCapsIDsAndReportsRemainder(t *testing.T) {
	root := t.TempDir()
	total := reverseRefOrphanInventoryCap + 5
	deps := make([]string, 0, total+2)
	for i := 0; i < total; i++ {
		deps = append(deps, fmt.Sprintf("TDE-COV85-%04d", i))
	}
	deps = append(deps, "", "CRIT-COV85-LIVE")
	cov85WriteReverseRefIndex(t, root, deps)

	live := []CheckResult{{ObjectID: "CRIT-COV85-LIVE"}}
	inv := inventoryReverseRefOrphans(root, live)
	if inv.OrphanCount != total || len(inv.OrphanIDs) != reverseRefOrphanInventoryCap {
		t.Fatalf("inventory = count %d ids %d, want %d/%d", inv.OrphanCount, len(inv.OrphanIDs), total, reverseRefOrphanInventoryCap)
	}
	if inv.OrphanIDs[0] != "TDE-COV85-0000" {
		t.Fatalf("orphan IDs must be sorted, first = %q", inv.OrphanIDs[0])
	}

	results := appendReverseRefOrphanCheckResults(nil, inv)
	if len(results) != reverseRefOrphanInventoryCap+1 {
		t.Fatalf("results = %d, want %d", len(results), reverseRefOrphanInventoryCap+1)
	}
	last := results[len(results)-1]
	if last.ObjectID != "REVERSE-REF-ORPHAN-SCAN" || !strings.Contains(last.Issues[0].Message, "5 additional object id(s)") {
		t.Fatalf("remainder result = %+v", last)
	}

	var buf strings.Builder
	writeReverseRefOrphanSummary(&buf, inv)
	if !strings.Contains(buf.String(), fmt.Sprintf("… and %d more", total-8)) {
		t.Fatalf("summary missing truncation line: %q", buf.String())
	}
}

func TestCov85CheckReverseRefOrphans_CanceledContextAndUnreadableIndex(t *testing.T) {
	root := t.TempDir()
	cov85WriteReverseRefIndex(t, root, []string{"TDE-COV85-ORPHAN"})
	canceled, cancel := stdcontext.WithCancel(stdcontext.Background())
	cancel()

	if _, err := inventoryReverseRefOrphansWithContext(canceled, root, nil); !errors.Is(err, stdcontext.Canceled) {
		t.Fatalf("inventory with canceled ctx: want Canceled, got %v", err)
	}
	if _, err := repairReverseRefIndexCache(canceled, root, nil); !errors.Is(err, stdcontext.Canceled) {
		t.Fatalf("repair with canceled ctx: want Canceled, got %v", err)
	}
	if _, _, _, err := appendOutputCASAndReverseRefInventoriesWithContext(canceled, nil, root, nil); !errors.Is(err, stdcontext.Canceled) {
		t.Fatalf("append inventories with canceled ctx: want Canceled, got %v", err)
	}
	if _, err := filterCandidatesViaCASIndexes(canceled, root, []fileutil.DirEntry{nil}, []string{"TDE-COV85-ORPHAN"}); !errors.Is(err, stdcontext.Canceled) {
		t.Fatalf("CAS index filter with canceled ctx: want Canceled, got %v", err)
	}

	ctx, err := ensureNonCanceledContext(nil) //nolint:staticcheck // nil context is the documented fallback input
	if err != nil || ctx == nil {
		t.Fatalf("ensureNonCanceledContext(nil) = (%v, %v)", ctx, err)
	}

	cacheFile := filepath.Join(root, paths.ProjectDataDir, paths.CacheDir, reverseRefIndexFilename)
	if err := fileutil.WriteFile(cacheFile, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("corrupt reverse-ref index: %v", err)
	}
	if inv := inventoryReverseRefOrphans(root, nil); inv.OrphanCount != 0 {
		t.Fatalf("corrupt index must yield no orphans, got %+v", inv)
	}
}
