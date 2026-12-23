package system

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSystemCheck_OrphanScanScalingAndCancellation(t *testing.T) {
	t.Run("StaticFloor_LinearScalingAndSinglePass", testOrphanScanStaticFloorLinearScaling)
	t.Run("OperationalDynamic_OrphanAndDriftAccuracy", testOrphanScanOperationalAccuracy)
	t.Run("NegativeAdversarial_FailClosedContextCancellation", testOrphanScanFailClosedCancellation)
}

func testOrphanScanStaticFloorLinearScaling(t *testing.T) {
	tmp := t.TempDir()
	kinds := []string{
		objects.KindGoal,
		objects.KindRequirement,
		objects.KindCriteria,
		objects.KindBacklogItem,
		objects.KindTestCase,
	}

	const perKind = 600 // 3,000 total CAS objects across 5 kinds
	seedIndexedCASWorkspace(t, tmp, kinds, perKind)
	seedLegacyNestedProcessDir(t, tmp, 400)

	start := time.Now()
	results, err := detectOrphanedFilesWithContext(context.Background(), nil, tmp, nil, false)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("detectOrphanedFilesWithContext failed: %v", err)
	}
	if len(results) != 0 {
		t.Fatalf("expected 0 orphans on clean indexed workspace, got %d (first=%+v)", len(results), results[0])
	}
	if elapsed > 2*time.Second {
		t.Fatalf("orphan scan exceeded linear budget: took %v for %d files (want <= 2s)", elapsed, len(kinds)*perKind)
	}

	verifyVisibilitySeparationScaling(t)
	verifyAgentIdentityBoundedReads(t, tmp)
}

func verifyVisibilitySeparationScaling(t *testing.T) {
	t.Helper()
	synthetic := make([]CheckResult, 0, 10000)
	kinds := []string{
		objects.KindGoal,
		objects.KindRequirement,
		objects.KindCriteria,
		objects.KindBacklogItem,
		objects.KindAuditEvent,
	}
	for i := 0; i < 10000; i++ {
		synthetic = append(synthetic, CheckResult{
			ObjectID:   fmt.Sprintf("OBJ-%05d", i),
			ObjectKind: kinds[i%len(kinds)],
			Status:     objects.ObjectStatusActive,
		})
	}

	start := time.Now()
	pub, internal := separateByVisibility(synthetic)
	elapsed := time.Since(start)
	if len(pub)+len(internal) != len(synthetic) {
		t.Fatalf("visibility partition lost entries: pub=%d internal=%d total=%d", len(pub), len(internal), len(synthetic))
	}
	if len(internal) == 0 || len(pub) == 0 {
		t.Fatalf("expected both public and internal buckets populated: pub=%d internal=%d", len(pub), len(internal))
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("separateByVisibility exceeded O(kinds) budget: took %v for 10,000 results", elapsed)
	}
}

type countingAgentIdentityStorage struct {
	storage.ObjectStorageProvider
	objects      map[string]map[string]any
	sessions     []map[string]any
	accountReads atomic.Int64
	roleReads    atomic.Int64
}

func (c *countingAgentIdentityStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if filter.Kind == objects.KindZqkSession {
		return &storage.QueryResult{Objects: c.sessions}, nil
	}
	return &storage.QueryResult{}, nil
}

func (c *countingAgentIdentityStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if strings.HasPrefix(id, "ACC-") {
		c.accountReads.Add(1)
	} else if strings.HasPrefix(id, "ROLE-") {
		c.roleReads.Add(1)
	}
	if obj, ok := c.objects[id]; ok {
		return obj, nil
	}
	return nil, storage.ErrObjectNotFound
}

func verifyAgentIdentityBoundedReads(t *testing.T, projectRoot string) {
	t.Helper()
	t.Setenv("ZQK_AGENT_ID", "")
	t.Setenv("ZQK_ACCOUNT_ID", "")
	t.Setenv("ZQK_PARENT_SESSION_ID", "")

	seatsDir := filepath.Dir(agentSeatsStatePath(projectRoot))
	if err := fileutil.EnsureDir(seatsDir); err != nil {
		t.Fatalf("EnsureDir seatsDir: %v", err)
	}
	state := AgentSeatsState{
		Seats: []AgentSeatBinding{
			{SeatName: "worker-alpha", AccountID: "ACC-WORKER-ALPHA"},
			{SeatName: "worker-beta", AccountID: "ACC-WORKER-BETA"},
		},
	}
	rawState, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("Marshal AgentSeatsState: %v", err)
	}
	if err := fileutil.WriteStandardFile(agentSeatsStatePath(projectRoot), rawState); err != nil {
		t.Fatalf("WriteStandardFile agent_seats.json: %v", err)
	}

	spy := &countingAgentIdentityStorage{
		objects: map[string]map[string]any{
			"ACC-WORKER-ALPHA": {objects.FieldKeyID: "ACC-WORKER-ALPHA", objects.FieldKeyRoles: []string{"ROLE-SCOPED"}},
			"ACC-WORKER-BETA":  {objects.FieldKeyID: "ACC-WORKER-BETA", objects.FieldKeyRoles: []string{"ROLE-SCOPED"}},
			"ROLE-SCOPED":      {objects.FieldKeyID: "ROLE-SCOPED", objects.FieldKeyPermissions: []string{"read:*", "write:backlog_item"}},
		},
	}
	const sessionCount = 150
	for i := 0; i < sessionCount; i++ {
		sid := fmt.Sprintf("SES-SCALE-%04d", i)
		sess := map[string]any{
			objects.FieldKeyID:          sid,
			objects.FieldKeyStatus:      "active",
			objects.FieldKeySessionType: "agent_worker",
			objects.FieldKeyAgentID:     "worker-alpha",
			objects.FieldKeyAccountID:   pkgctx.SystemAccountID,
		}
		spy.sessions = append(spy.sessions, sess)
		spy.objects[sid] = sess
	}

	warnings, err := checkAgentHostWriteStarAccountsWithContext(context.Background(), projectRoot, spy)
	if err != nil {
		t.Fatalf("checkAgentHostWriteStarAccountsWithContext failed: %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("expected 0 warnings when seats are provisioned non-admin, got %d", len(warnings))
	}
	if got := spy.accountReads.Load(); got > 4 {
		t.Fatalf("expected O(distinct accounts) reads <= 4 across %d sessions, got %d", sessionCount, got)
	}
}

func testOrphanScanOperationalAccuracy(t *testing.T) {
	tmp := t.TempDir()
	kind := objects.KindBacklogItem
	dirName := objects.GetDirectoryFromKind(kind)
	kindDir := filepath.Join(tmp, paths.ProcessDir, dirName)
	if err := fileutil.EnsureDir(kindDir); err != nil {
		t.Fatalf("EnsureDir kindDir: %v", err)
	}

	cas := storage.NewContentAddressableStorage(kindDir, kind)
	idx := cas.GetIndex()
	for i := 0; i < 10; i++ {
		oid := fmt.Sprintf("BLI-VALID-%03d", i)
		hash := writeCASBlob(t, kindDir, oid, kind)
		if err := idx.SetMapping(oid, hash); err != nil {
			t.Fatalf("SetMapping %s: %v", oid, err)
		}
	}

	// Genuine unindexed CAS hash orphan (index is not sparse: 10 indexed vs 12 disk).
	orphanHash := writeCASBlob(t, kindDir, "BLI-ORPHAN-CAS-001", kind)
	orphanCASPath := filepath.Join(kindDir, orphanHash+".yaml")

	// Genuine untracked traditional YAML file.
	tradPath := filepath.Join(kindDir, "BLI-ORPHAN-TRAD-001.yaml")
	if err := fileutil.WriteStandardFile(tradPath, []byte("id: BLI-ORPHAN-TRAD-001\nkind: backlog_item\nstatus: originated\n")); err != nil {
		t.Fatalf("WriteStandardFile traditional orphan: %v", err)
	}

	// Stale index drift: ID mapped to an old hash while a new hash file exists on disk.
	driftID := "BLI-DRIFT-SCALE-001"
	if err := idx.SetMapping(driftID, strings.Repeat("aa", 32)); err != nil {
		t.Fatalf("SetMapping drift old hash: %v", err)
	}
	driftHash := writeCASBlob(t, kindDir, driftID, kind)

	// Ignored internal/hidden subdirectories must not trigger false positives.
	internalDir := filepath.Join(kindDir, "_internal")
	if err := fileutil.EnsureDir(internalDir); err != nil {
		t.Fatalf("EnsureDir _internal: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(internalDir, "ignored.yaml"), []byte("id: IGNORED\n")); err != nil {
		t.Fatalf("WriteStandardFile _internal: %v", err)
	}

	results, err := detectOrphanedFilesWithContext(context.Background(), nil, tmp, nil, false)
	if err != nil {
		t.Fatalf("detectOrphanedFilesWithContext failed: %v", err)
	}
	assertOperationalOrphanResults(t, results, orphanCASPath, tradPath, driftID)

	// Verify --auto-fix reindexes drift without deleting files.
	if _, err := detectOrphanedFilesWithContext(context.Background(), nil, tmp, nil, true); err != nil {
		t.Fatalf("detectOrphanedFilesWithContext autofix failed: %v", err)
	}
	reloaded := storage.NewContentAddressableStorage(kindDir, kind)
	if got := reloaded.GetIndex().Mappings[driftID]; got != driftHash {
		t.Fatalf("expected drift ID %s reindexed to %s, got %s", driftID, driftHash, got)
	}
	if !fileutil.Exists(orphanCASPath) || !fileutil.Exists(tradPath) {
		t.Fatal("orphan files must not be deleted during autofix")
	}

	verifyReverseRefOrphanAccuracyWithLegacyDir(t, tmp, kindDir)
}

func assertOperationalOrphanResults(t *testing.T, results []CheckResult, orphanCASPath, tradPath, driftID string) {
	t.Helper()
	var sawCASOrphan, sawTradOrphan, sawDriftTier4 bool
	for _, r := range results {
		switch {
		case filepath.Clean(r.FilePath) == filepath.Clean(orphanCASPath):
			sawCASOrphan = true
			if len(r.Issues) == 0 || r.Issues[0].Tier != 1 {
				t.Fatalf("expected Tier-1 orphan for CAS orphan, got %+v", r)
			}
		case filepath.Clean(r.FilePath) == filepath.Clean(tradPath):
			sawTradOrphan = true
			if len(r.Issues) == 0 || r.Issues[0].Tier != 1 {
				t.Fatalf("expected Tier-1 orphan for traditional orphan, got %+v", r)
			}
		case r.ObjectID == driftID:
			sawDriftTier4 = true
			if len(r.Issues) == 0 || r.Issues[0].Tier != 4 {
				t.Fatalf("expected Tier-4 drift for stale index entry, got %+v", r)
			}
		default:
			t.Fatalf("unexpected false-positive orphan result: %+v", r)
		}
	}
	if !sawCASOrphan || !sawTradOrphan || !sawDriftTier4 {
		t.Fatalf("missing expected findings: casOrphan=%v tradOrphan=%v driftTier4=%v", sawCASOrphan, sawTradOrphan, sawDriftTier4)
	}
}

func verifyReverseRefOrphanAccuracyWithLegacyDir(t *testing.T, projectRoot, _ string) {
	t.Helper()
	seedLegacyNestedProcessDir(t, projectRoot, 200)

	cacheDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.CacheDir)
	if err := fileutil.EnsureDir(cacheDir); err != nil {
		t.Fatalf("EnsureDir cacheDir: %v", err)
	}
	revIndex := map[string]any{
		"index": map[string][]string{
			"GOAL-ROOT-001": {"BLI-VALID-000", "BLI-MISSING-ORPHAN-999"},
		},
	}
	raw, err := json.Marshal(revIndex)
	if err != nil {
		t.Fatalf("Marshal revIndex: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(cacheDir, reverseRefIndexFilename), raw); err != nil {
		t.Fatalf("WriteStandardFile reverse-reference-index.json: %v", err)
	}

	inv, err := inventoryReverseRefOrphansWithContext(context.Background(), projectRoot, nil)
	if err != nil {
		t.Fatalf("inventoryReverseRefOrphansWithContext failed: %v", err)
	}
	if inv.OrphanCount != 1 || len(inv.OrphanIDs) != 1 || inv.OrphanIDs[0] != "BLI-MISSING-ORPHAN-999" {
		t.Fatalf("expected exactly BLI-MISSING-ORPHAN-999, got %+v", inv)
	}
}

func testOrphanScanFailClosedCancellation(t *testing.T) {
	tmp := t.TempDir()
	seedIndexedCASWorkspace(t, tmp, []string{objects.KindGoal, objects.KindCriteria}, 25)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := detectOrphanedFilesWithContext(canceledCtx, nil, tmp, nil, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("detectOrphanedFilesWithContext must fail closed with context.Canceled, got %v", err)
	}

	expiredCtx, cancelDeadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelDeadline()
	if _, err := detectOrphanedFilesWithContext(expiredCtx, nil, tmp, nil, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("detectOrphanedFilesWithContext must fail closed with context.DeadlineExceeded, got %v", err)
	}

	if _, err := checkAgentHostWriteStarAccountsWithContext(canceledCtx, tmp, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("checkAgentHostWriteStarAccountsWithContext must fail closed with context.Canceled, got %v", err)
	}

	if _, err := inventoryReverseRefOrphansWithContext(canceledCtx, tmp, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("inventoryReverseRefOrphansWithContext must fail closed with context.Canceled, got %v", err)
	}

	cmd := NewCheckCmd()
	cmd.SetContext(canceledCtx)
	cliCtx := cli.ContextForProjectAndProfile(tmp, "system")
	if err := outputResults(cmd, cliCtx, nil, nil, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("outputResults must fail closed with context.Canceled, got %v", err)
	}
}

func seedIndexedCASWorkspace(t *testing.T, projectRoot string, kinds []string, perKind int) {
	t.Helper()
	for _, kind := range kinds {
		dirName := objects.GetDirectoryFromKind(kind)
		if dirName == "" {
			t.Fatalf("kind %s has empty directory", kind)
		}
		kindDir := filepath.Join(projectRoot, paths.ProcessDir, dirName)
		if err := fileutil.EnsureDir(kindDir); err != nil {
			t.Fatalf("EnsureDir %s: %v", kindDir, err)
		}
		mappings := make(map[string]string, perKind)
		for i := 0; i < perKind; i++ {
			oid := fmt.Sprintf("SCALE-%s-%05d", strings.ToUpper(kind), i)
			hash := writeCASBlob(t, kindDir, oid, kind)
			mappings[oid] = hash
		}
		idxPayload := map[string]any{
			"version":  "1.0",
			"kind":     kind,
			"mappings": mappings,
		}
		rawIdx, err := json.Marshal(idxPayload)
		if err != nil {
			t.Fatalf("Marshal index %s: %v", kind, err)
		}
		indexPath := filepath.Join(kindDir, fmt.Sprintf(".%s.index", kind))
		if err := fileutil.WriteStandardFile(indexPath, rawIdx); err != nil {
			t.Fatalf("WriteStandardFile %s: %v", indexPath, err)
		}
	}
}

func writeCASBlob(t *testing.T, kindDir, oid, kind string) string {
	t.Helper()
	body := fmt.Sprintf("id: %s\nkind: %s\nstatus: originated\ntitle: %s\n", oid, kind, oid)
	sum := sha256.Sum256([]byte(body))
	hash := hex.EncodeToString(sum[:])
	filePath := filepath.Join(kindDir, hash+".yaml")
	if err := fileutil.WriteStandardFile(filePath, []byte(body)); err != nil {
		t.Fatalf("WriteStandardFile %s: %v", filePath, err)
	}
	return hash
}

func seedLegacyNestedProcessDir(t *testing.T, projectRoot string, count int) {
	t.Helper()
	nestedDir := filepath.Join(datacell.ProcessPrimaryDir(projectRoot), "process", "goals")
	if err := fileutil.EnsureDir(nestedDir); err != nil {
		t.Fatalf("EnsureDir nestedDir: %v", err)
	}
	for i := 0; i < count; i++ {
		oid := fmt.Sprintf("LEGACY-GOAL-%05d", i)
		if hash := writeCASBlob(t, nestedDir, oid, objects.KindGoal); hash == "" {
			t.Fatalf("empty hash for legacy blob %s", oid)
		}
	}
}
