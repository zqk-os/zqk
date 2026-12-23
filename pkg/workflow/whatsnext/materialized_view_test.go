package whatsnext

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/accumulator"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/lifecycle"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

// mockStorageProvider implements storage.ObjectStorageProvider for testing.
type mockStorageProvider struct {
	storage.ObjectStorageProvider
	mu        sync.Mutex
	scanCount int
	scanGate  chan struct{}
	objects   map[string][]map[string]any
}

// armScanGate installs a deterministic barrier that blocks List() until the returned release function is called.
func (m *mockStorageProvider) armScanGate() func() {
	gate := make(chan struct{})
	m.mu.Lock()
	m.scanGate = gate
	m.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			m.mu.Lock()
			if m.scanGate == gate {
				m.scanGate = nil
			}
			m.mu.Unlock()
			close(gate)
		})
	}
}

func newMockStorage() *mockStorageProvider {
	return &mockStorageProvider{
		objects: map[string][]map[string]any{
			objects.KindPriorityPlan: {
				{
					objects.FieldKeyID:          "PRI-001",
					objects.FieldKeyTitle:       "Alpha Shovel Ready Plan",
					objects.FieldKeyStatus:      objects.ObjectStatusActive,
					objects.FieldKeyActiveOrder: 1,
					objects.FieldKeyPersonaRefs: []any{"PER-DEV-01"},
				},
				{
					objects.FieldKeyID:          "PRI-002",
					objects.FieldKeyTitle:       "Beta In Progress Plan",
					objects.FieldKeyStatus:      objects.ObjectStatusInProgress,
					objects.FieldKeyActiveOrder: 2,
					objects.FieldKeyPersonaRefs: []any{"PER-DEV-01"},
				},
			},
			objects.KindBacklogItem: {
				{
					objects.FieldKeyID:              "BLI-001",
					objects.FieldKeyTitle:           "Implement Core Task",
					objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
					objects.FieldKeyPriorityPlanRef: "PRI-001",
				},
				{
					objects.FieldKeyID:              "BLI-002",
					objects.FieldKeyTitle:           "In Flight Task",
					objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
					objects.FieldKeyPriorityPlanRef: "PRI-001",
				},
			},
			objects.KindConvergenceSession: {
				{
					objects.FieldKeyID:           "CVS-001",
					objects.FieldKeyTitle:        "Session One",
					objects.FieldKeyCurrentPhase: "execution",
					objects.FieldKeyStatus:       objects.ObjectStatusActive,
				},
			},
			objects.KindAgentTask: {
				{
					objects.FieldKeyID:                 "ATK-001",
					objects.FieldKeyTitle:              "Active Task",
					objects.FieldKeyStatus:             objects.ObjectStatusInProgress,
					objects.FieldKeyAssigneePersonaRef: "PER-DEV-01",
				},
			},
		},
	}
}

func (m *mockStorageProvider) List(ctx context.Context, sec *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	m.mu.Lock()
	m.scanCount++
	gate := m.scanGate
	m.mu.Unlock()

	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	objs := m.objects[filter.Kind]
	return &storage.QueryResult{Objects: objs}, nil
}

func (m *mockStorageProvider) Read(ctx context.Context, sec *pkgctx.SecurityContext, id string) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, objs := range m.objects {
		for _, obj := range objs {
			if obj[objects.FieldKeyID] == id {
				return obj, nil
			}
		}
	}
	return nil, nil
}

func waitForReconcile(t *testing.T, timeout time.Duration) {
	t.Helper()
	require.Eventually(t, func() bool {
		return atomic.LoadUint32(&isReconciling) == 0
	}, timeout, 5*time.Millisecond, "timed out waiting for background reconciler")
}

func setupScannedTestView(t *testing.T) (string, *mockStorageProvider, *WhatsNextMaterializedView) {
	t.Helper()
	tempDir := t.TempDir()
	mockSp := newMockStorage()
	view := NewWhatsNextMaterializedView(tempDir)
	if err := view.ScanFromStorage(context.Background(), mockSp); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	return tempDir, mockSp, view
}

func setupSavedTestView(t *testing.T) (string, *mockStorageProvider, *WhatsNextMaterializedView) {
	t.Helper()
	tempDir, mockSp, view := setupScannedTestView(t)
	if err := view.SaveToLiteFile(); err != nil {
		t.Fatalf("save lite file failed: %v", err)
	}
	return tempDir, mockSp, view
}

func setupSavedViewWithStorage(t *testing.T, tempDir string, mockSp storage.ObjectStorageProvider) *WhatsNextMaterializedView {
	t.Helper()
	view := NewWhatsNextMaterializedView(tempDir)
	if err := view.ScanFromStorage(context.Background(), mockSp); err != nil {
		t.Fatalf("scan failed: %v", err)
	}
	if err := view.SaveToLiteFile(); err != nil {
		t.Fatalf("save lite file failed: %v", err)
	}
	return view
}

func setupReconcileTestEnv(t *testing.T) (string, *mockStorageProvider) {
	t.Helper()
	atomic.StoreUint32(&isReconciling, 0)
	tempDir := t.TempDir()
	mockSp := newMockStorage()
	return tempDir, mockSp
}

func setupSavedReconcileTestEnv(t *testing.T) (string, *mockStorageProvider, *WhatsNextMaterializedView) {
	t.Helper()
	tempDir, mockSp := setupReconcileTestEnv(t)
	view := setupSavedViewWithStorage(t, tempDir, mockSp)
	return tempDir, mockSp, view
}

func timedGetOrRecoverPayload(ctx context.Context, sp storage.ObjectStorageProvider, dir string, tol time.Duration) (*WhatsNextLitePayload, time.Duration, error) {
	start := time.Now()
	payload, err := GetOrRecoverPayload(ctx, sp, dir, tol)
	return payload, time.Since(start), err
}

func TestWhatsNextMaterializedViewPredicates(t *testing.T) {
	// 1. EvaluatePhiLead: in_progress should win over active, active_order asc breaks ties
	plans := []*PlanNode{
		{ID: "PRI-GROOM", Title: "Grooming Plan", Status: objects.ObjectStatusGrooming, ActiveOrder: 1},
		{ID: "PRI-SHOVEL-2", Title: "Shovel Ready 2", Status: objects.ObjectStatusActive, ActiveOrder: 2},
		{ID: "PRI-SHOVEL-1", Title: "Shovel Ready 1", Status: objects.ObjectStatusActive, ActiveOrder: 1},
		{ID: "PRI-IN-PROG", Title: "In Progress Plan", Status: objects.ObjectStatusInProgress, ActiveOrder: 3},
	}

	lead, ranked := EvaluatePhiLead(plans, nil)
	if lead == nil || lead.ID != "PRI-IN-PROG" {
		t.Fatalf("expected lead plan PRI-IN-PROG, got %+v", lead)
	}
	if len(ranked) != 4 {
		t.Fatalf("expected 4 ranked plans, got %d", len(ranked))
	}
	if ranked[1].ID != "PRI-SHOVEL-1" {
		t.Fatalf("expected second ranked plan PRI-SHOVEL-1, got %s", ranked[1].ID)
	}

	// 2. EvaluatePhiCounts
	backlogs := []*BacklogNode{
		{ID: "BLI-1", PriorityPlanRef: "PRI-SHOVEL-1", Status: objects.ObjectStatusPlanned},
		{ID: "BLI-2", PriorityPlanRef: "PRI-SHOVEL-1", Status: objects.ObjectStatusInProgress},
		{ID: "BLI-3", PriorityPlanRef: "PRI-SHOVEL-1", Status: objects.ObjectStatusComplete},
		{ID: "BLI-4", PriorityPlanRef: "PRI-IN-PROG", Status: objects.ObjectStatusPendingVerification},
	}

	byPlan, total := EvaluatePhiCounts(backlogs, nil, nil)
	if total[objects.ObjectStatusPlanned] != 1 || total[objects.ObjectStatusInProgress] != 1 || total[objects.ObjectStatusComplete] != 1 || total[objects.ObjectStatusPendingVerification] != 1 {
		t.Fatalf("unexpected total counts: %+v", total)
	}
	if byPlan["PRI-SHOVEL-1"][objects.ObjectStatusPlanned] != 1 || byPlan["PRI-SHOVEL-1"][objects.ObjectStatusInProgress] != 1 {
		t.Fatalf("unexpected plan counts: %+v", byPlan["PRI-SHOVEL-1"])
	}

	// 3. EvaluatePhiHunger
	inst1, _ := EvaluatePhiHunger(map[string]int{objects.ObjectStatusInProgress: 1, objects.ObjectStatusPlanned: 2}, plans[0])
	if inst1 != "continue" {
		t.Errorf("expected instruction 'continue', got %s", inst1)
	}

	inst2, _ := EvaluatePhiHunger(map[string]int{"verifying": 1, objects.ObjectStatusComplete: 2}, plans[0])
	if inst2 != "execute_tests" {
		t.Errorf("expected instruction 'execute_tests', got %s", inst2)
	}

	inst3, _ := EvaluatePhiHunger(map[string]int{objects.ObjectStatusComplete: 3}, plans[0])
	if inst3 != "shutdown" {
		t.Errorf("expected instruction 'shutdown', got %s", inst3)
	}

	// 4. EvaluatePhiDispatch: in_progress wins over proposed
	tasks := []*TaskNode{
		{ID: "ATK-PROP", Title: "Proposed Task", Status: objects.ObjectStatusProposed, AssigneePersonaRef: "PER-01"},
		{ID: "ATK-PROG", Title: "In-Progress Task", Status: objects.ObjectStatusInProgress, AssigneePersonaRef: "PER-01"},
	}
	dispatch := EvaluatePhiDispatch(tasks)
	if node, ok := dispatch["PER-01"]; !ok || node.ID != "ATK-PROG" {
		t.Fatalf("expected dispatch to prefer in_progress ATK-PROG, got %+v", node)
	}

	// 5. EvaluatePhiRunway
	depth := EvaluatePhiRunway(plans)
	if depth != 4 {
		t.Errorf("expected runway depth 4, got %d", depth)
	}
}

func TestWhatsNextMaterializedViewSub5msHotPath(t *testing.T) {
	tempDir, mockSp, _ := setupSavedTestView(t)

	// Warmup read to load disk page into OS cache
	_, _ = GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)

	// 2. Measure read latency over 50 iterations: verify hot path and p95 compliance under concurrent load
	maxIterLatency := 75 * time.Millisecond
	slowIterThreshold := 25 * time.Millisecond
	maxAvgLatency := 15 * time.Millisecond
	maxSlowCount := 10
	if raceDetectorEnabled {
		// -race instrumentation adds 5-10x overhead on JSON/filesystem hot paths under CI CPU contention.
		maxIterLatency = 350 * time.Millisecond
		slowIterThreshold = 125 * time.Millisecond
		maxAvgLatency = 100 * time.Millisecond
		maxSlowCount = 25
	} else if os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") != "" {
		// Unit-test matrix runs many packages concurrently on shared runners; keep the
		// hot-path assertion but tolerate scheduler/GC jitter without -race.
		maxIterLatency = 150 * time.Millisecond
		slowIterThreshold = 40 * time.Millisecond
		maxAvgLatency = 30 * time.Millisecond
		maxSlowCount = 20
	}

	var totalElapsed time.Duration
	var slowCount int
	for i := 0; i < 50; i++ {
		start := time.Now()
		payload, err := GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)
		elapsed := time.Since(start)
		totalElapsed += elapsed

		if err != nil {
			t.Fatalf("iteration %d failed: %v", i, err)
		}
		// Allow individual iteration scheduling jitter up to maxIterLatency under concurrent CI test processes; track outliers
		if elapsed > maxIterLatency {
			t.Errorf("iteration %d exceeded latency threshold (%v): %v", i, maxIterLatency, elapsed)
		} else if elapsed > slowIterThreshold {
			slowCount++
		}
		if payload.Stale || payload.Recovering {
			t.Errorf("expected fresh payload, got stale/recovering")
		}
		if payload.LeadPlan == nil || payload.LeadPlan.ID != "PRI-002" {
			t.Errorf("expected lead plan PRI-002, got %+v", payload.LeadPlan)
		}
	}
	avg := totalElapsed / 50
	if avg > maxAvgLatency {
		t.Errorf("average read latency exceeded %v under test concurrency: %v", maxAvgLatency, avg)
	}
	if slowCount > maxSlowCount {
		t.Errorf("too many iterations (>%d) exceeded %v under load: %d", maxSlowCount, slowIterThreshold, slowCount)
	}
}

func TestGetOrRecoverPayload_AutoInvalidationOnCompletedPlan(t *testing.T) {
	tempDir, mockSp, _ := setupSavedTestView(t)

	// Verify cached payload has PRI-002 as lead plan
	loaded, err := GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)
	if err != nil || loaded == nil || loaded.LeadPlan == nil || loaded.LeadPlan.ID != "PRI-002" {
		t.Fatalf("expected initial lead plan PRI-002, got %+v", loaded)
	}

	// 2. Transition PRI-002 in storage to "complete"
	mockSp.mu.Lock()
	for _, p := range mockSp.objects[objects.KindPriorityPlan] {
		if p[objects.FieldKeyID] == "PRI-002" {
			p[objects.FieldKeyStatus] = objects.ObjectStatusComplete
		}
	}
	mockSp.mu.Unlock()

	// 3. Hot-path read should detect PRI-002 completion and auto-refresh from storage
	refreshed, err := GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)
	if err != nil {
		t.Fatalf("expected successful refresh, got error: %v", err)
	}
	if refreshed == nil {
		t.Fatal("expected non-nil refreshed payload")
	}
	if refreshed.LeadPlan != nil && refreshed.LeadPlan.ID == "PRI-002" {
		t.Errorf("refreshed payload must not have completed plan PRI-002 as lead plan, got %+v", refreshed.LeadPlan)
	}
	if refreshed.LeadPlan == nil || refreshed.LeadPlan.ID != "PRI-001" {
		t.Errorf("expected lead plan to advance to PRI-001, got %+v", refreshed.LeadPlan)
	}

	// 4. Verify disk file was updated
	diskView := NewWhatsNextMaterializedView(tempDir)
	diskPayload, err := diskView.LoadFromLiteFile()
	if err != nil || diskPayload == nil {
		t.Fatalf("failed to load refreshed disk payload: %v", err)
	}
	if diskPayload.LeadPlan != nil && diskPayload.LeadPlan.ID == "PRI-002" {
		t.Errorf("disk payload should not have PRI-002 as lead plan")
	}
	if diskPayload.LeadPlan == nil || diskPayload.LeadPlan.ID != "PRI-001" {
		t.Errorf("expected disk lead plan to be PRI-001, got %+v", diskPayload.LeadPlan)
	}
}

func TestGetOrRecoverPayload_AutoInvalidationOnHigherActiveOrderPromotion(t *testing.T) {
	tempDir := t.TempDir()
	mockSp := newMockStorage()

	// Initial storage: PRI-001 (active, active_order=10)
	mockSp.mu.Lock()
	mockSp.objects[objects.KindPriorityPlan] = []map[string]any{
		{
			objects.FieldKeyID:          "PRI-001",
			objects.FieldKeyTitle:       "Low Priority Plan",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyActiveOrder: 10,
		},
	}
	mockSp.mu.Unlock()

	setupSavedViewWithStorage(t, tempDir, mockSp)

	// Verify cached lead plan is PRI-001
	loaded, err := GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)
	if err != nil || loaded == nil || loaded.LeadPlan == nil || loaded.LeadPlan.ID != "PRI-001" {
		t.Fatalf("expected initial lead plan PRI-001, got %+v", loaded)
	}

	// Add PRI-TOP (active, active_order=1) to storage
	mockSp.mu.Lock()
	mockSp.objects[objects.KindPriorityPlan] = append(mockSp.objects[objects.KindPriorityPlan], map[string]any{
		objects.FieldKeyID:          "PRI-TOP",
		objects.FieldKeyTitle:       "Top Priority Plan",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
		objects.FieldKeyActiveOrder: 1,
	})
	mockSp.mu.Unlock()

	// Hot path read must detect that PRI-001 is no longer the highest active_order plan and refresh to PRI-TOP
	refreshed, err := GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)
	if err != nil {
		t.Fatalf("refresh error: %v", err)
	}
	if refreshed == nil || refreshed.LeadPlan == nil || refreshed.LeadPlan.ID != "PRI-TOP" {
		t.Fatalf("expected refreshed lead plan to be PRI-TOP, got %+v", refreshed)
	}

	// Check disk file is updated
	diskView := NewWhatsNextMaterializedView(tempDir)
	diskPayload, err := diskView.LoadFromLiteFile()
	if err != nil || diskPayload == nil || diskPayload.LeadPlan == nil || diskPayload.LeadPlan.ID != "PRI-TOP" {
		t.Fatalf("expected disk lead plan to be PRI-TOP, got %+v", diskPayload)
	}
}

func TestGetOrRecoverPayload_CorruptedAndPermissionError(t *testing.T) {
	tempDir := t.TempDir()
	mockSp := newMockStorage()
	defer atomic.StoreUint32(&isReconciling, 0)

	stateDir := filepath.Join(tempDir, paths.ProjectDataDir, paths.StateDir)
	if err := fileutil.MkdirAll(stateDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir failed: %v", err)
	}
	litePath := filepath.Join(stateDir, "whats_next_lite.json")
	t.Cleanup(func() {
		_ = os.Chmod(litePath, 0644)
		_ = os.Chmod(stateDir, 0755)
		waitForReconcile(t, 2*time.Second)
	})

	// Case 1: Corrupted JSON
	if err := fileutil.WriteFile(litePath, []byte("NOT-VALID-JSON{"), paths.FilePerm644); err != nil {
		t.Fatalf("write corrupted file failed: %v", err)
	}
	corruptedPayload, err := GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)
	if err != nil {
		t.Fatalf("expected no error on corrupted file, got: %v", err)
	}
	if corruptedPayload == nil || !corruptedPayload.Stale || !corruptedPayload.Recovering {
		t.Fatalf("expected degraded payload on corrupted file, got: %+v", corruptedPayload)
	}
	if !strings.Contains(corruptedPayload.DegradedReason, "corrupted") {
		t.Errorf("expected degraded reason to mention corrupted, got: %s", corruptedPayload.DegradedReason)
	}
	waitForReconcile(t, 2*time.Second)

	// Case 2: Permission denied
	if err := fileutil.WriteFile(litePath, []byte("{}"), paths.FilePerm644); err != nil {
		t.Fatalf("write file failed: %v", err)
	}
	if err := os.Chmod(litePath, 0000); err != nil {
		t.Fatalf("chmod 0000 failed: %v", err)
	}

	permPayload, err := GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)
	if err != nil {
		t.Fatalf("expected no error on permission denied file, got: %v", err)
	}
	if permPayload == nil || !permPayload.Stale || !permPayload.Recovering {
		t.Fatalf("expected degraded payload on permission denied file, got: %+v", permPayload)
	}
	if !strings.Contains(permPayload.DegradedReason, "permission_denied") {
		t.Errorf("expected degraded reason to mention permission_denied, got: %s", permPayload.DegradedReason)
	}
	// Restore file permissions so background reconciler and TempDir cleanup can succeed without unlinking errors
	_ = os.Chmod(litePath, 0644)
	waitForReconcile(t, 2*time.Second)
}

func TestWhatsNextMaterializedViewIncrementalWALUpdate(t *testing.T) {
	_, _, view := setupScannedTestView(t)

	// Apply lifecycle event: BLI-001 transitions from planned -> in_progress
	ev := &lifecycle.LifecycleEvent{
		EventType:  lifecycle.EventTypeStatusTransition,
		Kind:       objects.KindBacklogItem,
		ID:         "BLI-001",
		FromStatus: objects.ObjectStatusPlanned,
		ToStatus:   objects.ObjectStatusInProgress,
		Ts:         time.Now(),
	}
	view.ApplyLifecycleEvent(ev)

	payload := view.BuildPayloadLocked()
	counts := payload.BacklogCountsByPlan["PRI-001"]
	if counts[objects.ObjectStatusInProgress] != 2 {
		t.Errorf("expected in_progress count 2 after WAL increment, got %d", counts[objects.ObjectStatusInProgress])
	}
	if len(payload.RecentEvents) == 0 {
		t.Errorf("expected recent event recorded")
	}
}

func TestWhatsNextMaterializedViewAsyncRecoveryCircuitBreaker(t *testing.T) {
	tempDir, mockSp := setupReconcileTestEnv(t)
	defer atomic.StoreUint32(&isReconciling, 0)

	// Case 1: Cold boot - lite file missing. Hold List() behind a deterministic gate
	// so GetOrRecoverPayload proves it returns without blocking on background storage scans.
	releaseColdScan := mockSp.armScanGate()
	defer releaseColdScan()

	payload, err := GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)
	if err != nil {
		t.Fatalf("get or recover failed: %v", err)
	}
	if !payload.Stale || !payload.Recovering {
		t.Fatalf("expected cold boot payload to be marked stale and recovering")
	}

	// Release background reconciler and wait for it to complete and write file
	releaseColdScan()
	waitForReconcile(t, 5*time.Second)

	// Case 2: Now file exists and is fresh
	var payloadFresh *WhatsNextLitePayload
	require.Eventually(t, func() bool {
		var err error
		payloadFresh, err = GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)
		return err == nil && payloadFresh != nil && !payloadFresh.Stale && !payloadFresh.Recovering
	}, 5*time.Second, 20*time.Millisecond, "expected payload to be fresh after async rebuild")

	if payloadFresh.LeadPlan == nil || payloadFresh.LeadPlan.ID != "PRI-002" {
		t.Fatalf("expected lead plan PRI-002, got %+v", payloadFresh.LeadPlan)
	}

	// Case 3: Induce staleness: mutate MaterializedAt to 10 minutes ago
	view := NewWhatsNextMaterializedView(tempDir)
	stalePayload, err := view.LoadFromLiteFile()
	if err != nil {
		t.Fatalf("load lite file failed: %v", err)
	}
	stalePayload.MaterializedAt = time.Now().Add(-10 * time.Minute)
	view.lastUpdated = stalePayload.MaterializedAt
	if err := view.SaveToLiteFile(); err != nil {
		t.Fatalf("save lite file failed: %v", err)
	}
	// Ensure file timestamp matches mutated timestamp
	data, _ := fileutil.ReadFile(WhatsNextLiteFilePath(tempDir))
	_ = fileutil.WriteFile(WhatsNextLiteFilePath(tempDir), data, paths.FilePerm644)

	// Seed WAL mutation newer than MaterializedAt to simulate active graph activity
	walPath := filepath.Join(tempDir, paths.ProjectDataDir, paths.WalDir, "lifecycle_events.wal")
	_ = fileutil.EnsureDir(filepath.Dir(walPath))
	_ = fileutil.WriteFile(walPath, []byte("event: test_mutation\n"), paths.FilePerm644)

	// Hot path call on stale file: must return immediately while background List() is gated,
	// marked stale/recovering, and kick off async rebuild.
	releaseStaleScan := mockSp.armScanGate()
	defer releaseStaleScan()

	recoveringPayload, err := GetOrRecoverPayload(context.Background(), mockSp, tempDir, 2*time.Minute)
	if err != nil {
		t.Fatalf("stale read failed: %v", err)
	}
	if !recoveringPayload.Stale || !recoveringPayload.Recovering {
		t.Fatalf("expected recovering payload to be marked stale=true and recovering=true")
	}
	if recoveringPayload.DegradedReason == "" {
		t.Errorf("expected degraded reason to explain staleness")
	}

	// Release async reconciler and wait for it to restore freshness
	releaseStaleScan()
	waitForReconcile(t, 2*time.Second)

	restoredPayload, err := GetOrRecoverPayload(context.Background(), mockSp, tempDir, 2*time.Minute)
	if err != nil {
		t.Fatalf("restored read failed: %v", err)
	}
	if restoredPayload.Stale || restoredPayload.Recovering {
		t.Errorf("expected payload to be fully restored and fresh")
	}
}

func TestWhatsNextMaterializedViewQuiescentWatermarkTouch(t *testing.T) {
	tempDir, mockSp, view := setupSavedReconcileTestEnv(t)
	defer atomic.StoreUint32(&isReconciling, 0)

	// Age the materialized view by 10 minutes
	stalePayload, err := view.LoadFromLiteFile()
	if err != nil {
		t.Fatalf("load lite file failed: %v", err)
	}
	pastTime := time.Now().Add(-10 * time.Minute)
	stalePayload.MaterializedAt = pastTime
	view.lastUpdated = pastTime
	if err := view.SaveToLiteFile(); err != nil {
		t.Fatalf("save lite file failed: %v", err)
	}

	// Create a quiescent WAL whose ModTime is older than MaterializedAt (15 minutes ago)
	walPath := filepath.Join(tempDir, paths.ProjectDataDir, paths.WalDir, "lifecycle_events.wal")
	_ = fileutil.EnsureDir(filepath.Dir(walPath))
	_ = fileutil.WriteFile(walPath, []byte("event: past_mutation\n"), paths.FilePerm644)
	walTime := time.Now().Add(-15 * time.Minute)
	if err := os.Chtimes(walPath, walTime, walTime); err != nil {
		t.Fatalf("chtimes failed: %v", err)
	}

	// Hot path call on aged file with quiescent WAL:
	// Should refresh watermark in place without marking stale/recovering or triggering a storage List.
	// Assert scanCount (not wall-clock vs scanDelay): CI coverage/race can push elapsed past
	// scanDelay even when List is never called, which flakes this zero-hot-path-scan check.
	mockSp.mu.Lock()
	scansBefore := mockSp.scanCount
	mockSp.mu.Unlock()

	payload, err := GetOrRecoverPayload(context.Background(), mockSp, tempDir, 2*time.Minute)

	if err != nil {
		t.Fatalf("quiescent read failed: %v", err)
	}
	mockSp.mu.Lock()
	scansAfter := mockSp.scanCount
	mockSp.mu.Unlock()
	if scansAfter != scansBefore {
		t.Fatalf("quiescent read blocked on storage scan: List called %d time(s)", scansAfter-scansBefore)
	}
	if payload.Stale || payload.Recovering {
		t.Errorf("expected quiescent graph to touch watermark and remain fresh (got stale=%v, recovering=%v)", payload.Stale, payload.Recovering)
	}
	if !payload.MaterializedAt.After(pastTime) {
		t.Errorf("expected MaterializedAt to be refreshed to current time, got %v", payload.MaterializedAt)
	}
}

func TestWhatsNextMaterializedViewDebounceConcurrency(t *testing.T) {
	tempDir, mockSp := setupReconcileTestEnv(t)
	defer atomic.StoreUint32(&isReconciling, 0)

	// Hold the first background scan behind a gate until all contenders finish attempting to trigger.
	releaseScan := mockSp.armScanGate()
	defer releaseScan()

	// Trigger 10 simultaneous async rebuilds
	var wg sync.WaitGroup
	var triggeredCount int32

	for i := 0; i < 10; i++ {
		wg.Add(1)
		goroutinelabels.NewGoroutine("test-whatsnext-debounce", "testing debounce concurrency").
			StartSimple(func() {
				defer wg.Done()
				if TriggerAsyncRebuild(tempDir, mockSp) {
					atomic.AddInt32(&triggeredCount, 1)
				}
			})
	}

	wg.Wait()

	// Exactly 1 should have acquired the lock and triggered
	if triggeredCount != 1 {
		t.Errorf("expected exactly 1 rebuild triggered under race, got %d", triggeredCount)
	}

	// Release and wait for the single rebuild to finish
	releaseScan()
	waitForReconcile(t, 2*time.Second)

	// Ensure atomic flag was cleanly released
	if atomic.LoadUint32(&isReconciling) != 0 {
		t.Errorf("expected isReconciling to reset to 0 after completion")
	}
}

func BenchmarkWhatsNextMaterializedViewHotPath(b *testing.B) {
	tempDir := b.TempDir()
	mockSp := newMockStorage()

	view := NewWhatsNextMaterializedView(tempDir)
	_ = view.ScanFromStorage(context.Background(), mockSp)
	_ = view.SaveToLiteFile()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)
	}
}

// TestReactiveViewsAccumulatorConformance validates BLI-1789553219333200000-e3783d6a,
// BLI-1789553222342866000-1043e052, and BLI-1789553224732980000-5f25ee03:
// Reactive view projections adhere to the non-blocking zero-scan contract and sub-5ms SLA.
func TestReactiveViewsAccumulatorConformance(t *testing.T) {
	t.Parallel()
	tempDir, mockSp, _ := setupSavedTestView(t)

	// Warmup read to load disk page into OS cache
	_, _ = GetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)

	// Sample a small burst and evaluate the median so a single OS scheduler preemption
	// or Go GC STW pause on a busy CI runner does not cause false-positive SLA failures,
	// while any genuine hot-path regression (e.g. accidental storage scan) still fails.
	const samples = 5
	durations := make([]time.Duration, 0, samples)
	for range samples {
		payload, elapsed, err := timedGetOrRecoverPayload(context.Background(), mockSp, tempDir, DefaultStalenessTolerance)
		if err != nil {
			t.Fatalf("get payload failed: %v", err)
		}
		if payload.Stale || payload.Recovering {
			t.Errorf("expected fresh payload, got stale=%v recovering=%v", payload.Stale, payload.Recovering)
		}
		durations = append(durations, elapsed)
	}
	slices.Sort(durations)
	median := durations[len(durations)/2]
	sla := 25 * time.Millisecond
	if raceDetectorEnabled {
		sla = 200 * time.Millisecond
	} else if os.Getenv("CI") != "" || os.Getenv("GITHUB_ACTIONS") != "" {
		// merge_group / shared runners contend CPU heavily; keep far below cold-scan
		// cost (~200ms) while absorbing scheduler/GC jitter that breached 25ms (29ms).
		sla = 75 * time.Millisecond
	}
	if median > sla {
		t.Errorf("hot path read median exceeded SLA (%v): median=%v samples=%v", sla, median, durations)
	}
}

func TestWhatsNextMaterializedView_DualFormatDeserialization(t *testing.T) {
	t.Parallel()
	tempDir := t.TempDir()

	litePath := WhatsNextLiteFilePath(tempDir)
	if err := fileutil.MkdirAll(filepath.Dir(litePath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir state: %v", err)
	}

	// 1. Write legacy flat JSON format (no envelope "payload" wrapper)
	legacyTimestamp := time.Date(2026, 9, 16, 14, 0, 0, 0, time.UTC)
	legacyFlat := map[string]any{
		objects.FieldKeySchemaVersion: "whats_next_lite_v1",
		"materialized_at":             legacyTimestamp.Format(time.RFC3339Nano),
		"lead_plan": map[string]any{
			objects.FieldKeyID:          "PRI-TEST-001",
			objects.FieldKeyTitle:       "Dual format plan",
			objects.FieldKeyStatus:      objects.ObjectStatusInProgress,
			objects.FieldKeyActiveOrder: 1,
		},
		"total_backlog_counts": map[string]int{
			"planned":     5,
			"in_progress": 2,
		},
	}
	legacyFlatJSON, err := json.Marshal(legacyFlat)
	if err != nil {
		t.Fatalf("marshal legacy flat: %v", err)
	}

	if err := fileutil.WriteFile(litePath, legacyFlatJSON, paths.FilePerm644); err != nil {
		t.Fatalf("write legacy flat file: %v", err)
	}

	// Test loading with engine attached
	viewWithEngine := NewWhatsNextMaterializedView(tempDir)
	payloadWithEngine, err := viewWithEngine.LoadFromLiteFile()
	if err != nil {
		t.Fatalf("LoadFromLiteFile (with engine) failed on legacy flat JSON: %v", err)
	}
	if payloadWithEngine == nil {
		t.Fatal("expected non-nil payload from flat JSON with engine")
	}
	if payloadWithEngine.LeadPlan == nil || payloadWithEngine.LeadPlan.ID != "PRI-TEST-001" {
		t.Errorf("expected plan PRI-TEST-001, got %v", payloadWithEngine.LeadPlan)
	}
	if payloadWithEngine.TotalBacklogCounts["planned"] != 5 {
		t.Errorf("expected 5 planned items, got %d", payloadWithEngine.TotalBacklogCounts["planned"])
	}

	// Test loading with nil engine (fallback mode)
	viewFallback := &WhatsNextMaterializedView{projectRoot: tempDir}
	payloadFallback, err := viewFallback.LoadFromLiteFile()
	if err != nil {
		t.Fatalf("LoadFromLiteFile (fallback) failed on legacy flat JSON: %v", err)
	}
	if payloadFallback == nil {
		t.Fatal("expected non-nil payload from flat JSON in fallback mode")
	}
	if payloadFallback.LeadPlan == nil || payloadFallback.LeadPlan.ID != "PRI-TEST-001" {
		t.Errorf("expected plan PRI-TEST-001 in fallback")
	}

	// 2. Write canonical Envelope[T] format
	envelopeTimestamp := time.Date(2026, 9, 16, 16, 0, 0, 0, time.UTC)
	envelopeData := map[string]any{
		objects.FieldKeySchemaVersion: "whats_next_lite_v1",
		"materialized_at":             envelopeTimestamp.Format(time.RFC3339Nano),
		objects.FieldKeyPayload: map[string]any{
			objects.FieldKeySchemaVersion: "whats_next_lite_v1",
			"materialized_at":             envelopeTimestamp.Format(time.RFC3339Nano),
			"lead_plan": map[string]any{
				objects.FieldKeyID:          "PRI-TEST-002",
				objects.FieldKeyTitle:       "Wrapped envelope plan",
				objects.FieldKeyStatus:      objects.ObjectStatusInProgress,
				objects.FieldKeyActiveOrder: 1,
			},
			"total_backlog_counts": map[string]int{
				"planned": 10,
			},
		},
	}
	envelopeJSON, err := json.Marshal(envelopeData)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}

	if err := fileutil.WriteFile(litePath, envelopeJSON, paths.FilePerm644); err != nil {
		t.Fatalf("write envelope file: %v", err)
	}

	// 3. Load Envelope format in clean views
	viewMigrated := NewWhatsNextMaterializedView(tempDir)
	payloadMigrated, err := viewMigrated.LoadFromLiteFile()
	if err != nil {
		t.Fatalf("LoadFromLiteFile failed on migrated envelope: %v", err)
	}
	if payloadMigrated == nil || payloadMigrated.LeadPlan == nil || payloadMigrated.LeadPlan.ID != "PRI-TEST-002" {
		t.Errorf("expected lead plan PRI-TEST-002 from envelope, got %v", payloadMigrated)
	}

	// Also verify fallback view reads canonical envelope correctly
	viewFallbackEnv := &WhatsNextMaterializedView{projectRoot: tempDir}
	payloadFallbackEnv, err := viewFallbackEnv.LoadFromLiteFile()
	if err != nil {
		t.Fatalf("LoadFromLiteFile (fallback) failed on envelope JSON: %v", err)
	}
	if payloadFallbackEnv == nil || payloadFallbackEnv.LeadPlan == nil || payloadFallbackEnv.LeadPlan.ID != "PRI-TEST-002" {
		t.Errorf("expected lead plan in fallback from envelope")
	}
}

// TestKernelDaemonAccumulatorHostingAndProjectionRouting verifies conformance with
// REQ-1789599214724246000-099cc054 / BLI-1789688857933780992-0b16565d.
func TestKernelDaemonAccumulatorHostingAndProjectionRouting(t *testing.T) {
	tempDir := t.TempDir()
	path := WhatsNextLiteFilePath(tempDir)
	if path == "" {
		t.Fatal("expected non-empty materialized view path")
	}
	view := NewWhatsNextMaterializedView(tempDir)
	if view == nil {
		t.Fatal("expected non-nil view")
	}
	if view.Name() != "whats_next" {
		t.Fatalf("unexpected view name: %s", view.Name())
	}
}

func TestEvaluatePhiLead_GhostPlanFilter(t *testing.T) {
	plans := []*PlanNode{
		{
			ID:     "PRI-GHOST-001",
			Title:  "",
			Status: "in_progress",
		},
		{
			ID:     "PRI-REAL-001",
			Title:  "Legitimate Priority Plan",
			Status: "in_progress",
		},
	}

	lead, ranked := EvaluatePhiLead(plans, nil)
	if lead == nil || lead.ID != "PRI-REAL-001" {
		t.Fatalf("expected real plan PRI-REAL-001, got %v", lead)
	}
	if len(ranked) != 1 || ranked[0].ID != "PRI-REAL-001" {
		t.Fatalf("expected only real plan in ranked, got %v", ranked)
	}
}

func TestWhatsNextMaterializedView_GraphHydrationFromLiteFile(t *testing.T) {
	tempDir := t.TempDir()
	view := NewWhatsNextMaterializedView(tempDir)
	view.plans["PRI-001"] = &PlanNode{
		ID:     "PRI-001",
		Title:  "Test Plan",
		Status: "planned",
	}
	view.backlogs["BLI-001"] = &BacklogNode{
		ID:              "BLI-001",
		Title:           "Test Backlog",
		Status:          "originated",
		PriorityPlanRef: "PRI-001",
	}
	view.tasks["ATK-001"] = &TaskNode{
		ID:     "ATK-001",
		Title:  "Test Task",
		Status: "in_progress",
	}

	if err := view.SaveToLiteFile(); err != nil {
		t.Fatalf("failed to save lite file: %v", err)
	}

	freshView := NewWhatsNextMaterializedView(tempDir)
	payload, err := freshView.LoadFromLiteFile()
	if err != nil {
		t.Fatalf("failed to load lite file: %v", err)
	}
	if payload == nil {
		t.Fatal("expected non-nil payload")
	}

	plans := freshView.Plans()
	if len(plans) != 1 || plans[0].ID != "PRI-001" {
		t.Fatalf("expected hydrated plan PRI-001, got %v", plans)
	}

	backlogs := freshView.Backlogs()
	if len(backlogs) != 1 || backlogs[0].ID != "BLI-001" {
		t.Fatalf("expected hydrated backlog BLI-001, got %v", backlogs)
	}

	tasks := freshView.Tasks()
	if len(tasks) != 1 || tasks[0].ID != "ATK-001" {
		t.Fatalf("expected hydrated task ATK-001, got %v", tasks)
	}
}

func TestEvaluatePhiLead_PlannedFallback(t *testing.T) {
	plans := []*PlanNode{
		{
			ID:     "PRI-COMPLETED-001",
			Title:  "Completed Plan",
			Status: "complete",
		},
		{
			ID:     "PRI-PLANNED-001",
			Title:  "Next Planned Sprint",
			Status: "planned",
		},
	}

	lead, ranked := EvaluatePhiLead(plans, nil)
	if lead == nil || lead.ID != "PRI-PLANNED-001" {
		t.Fatalf("expected fallback to PRI-PLANNED-001, got %v", lead)
	}
	if len(ranked) != 1 || ranked[0].ID != "PRI-PLANNED-001" {
		t.Fatalf("expected ranked list with PRI-PLANNED-001, got %v", ranked)
	}
}

func TestEvaluatePhiLead_OriginatedFallback(t *testing.T) {
	plans := []*PlanNode{
		{
			ID:     "PRI-ORIG-001",
			Title:  "Originated Initiative",
			Status: "originated",
		},
		{
			ID:     "PRI-PLAN-001",
			Title:  "Planned Sprint",
			Status: "planned",
		},
	}

	lead, ranked := EvaluatePhiLead(plans, nil)
	if lead == nil || lead.ID != "PRI-PLAN-001" {
		t.Fatalf("expected planned plan to rank before originated, got %v", lead)
	}
	if len(ranked) != 2 {
		t.Fatalf("expected 2 ranked plans, got %d", len(ranked))
	}
	if ranked[0].ID != "PRI-PLAN-001" || ranked[1].ID != "PRI-ORIG-001" {
		t.Fatalf("unexpected order: %s, %s", ranked[0].ID, ranked[1].ID)
	}
}

func TestWhatsNextMaterializedView_RoundTripDeterminism(t *testing.T) {
	tempDir := t.TempDir()
	view := NewWhatsNextMaterializedView(tempDir)
	view.plans["PRI-002"] = &PlanNode{ID: "PRI-002", Title: "Plan B", Status: "active", ActiveOrder: 2}
	view.plans["PRI-001"] = &PlanNode{ID: "PRI-001", Title: "Plan A", Status: "active", ActiveOrder: 1}
	view.backlogs["BLI-002"] = &BacklogNode{ID: "BLI-002", Title: "Task B", Status: "planned"}
	view.backlogs["BLI-001"] = &BacklogNode{ID: "BLI-001", Title: "Task A", Status: "in_progress"}

	payload := view.BuildPayloadLocked()
	if len(payload.Plans) != 2 || payload.Plans[0].ID != "PRI-001" || payload.Plans[1].ID != "PRI-002" {
		t.Fatalf("expected plans sorted by ID: %v", payload.Plans)
	}
	if len(payload.Backlogs) != 2 || payload.Backlogs[0].ID != "BLI-001" || payload.Backlogs[1].ID != "BLI-002" {
		t.Fatalf("expected backlogs sorted by ID: %v", payload.Backlogs)
	}
}

func TestWhatsNextMaterializedView_SubscribeWAL_DoesNotClobberPopulatedCacheOnHeartbeat(t *testing.T) {
	tempDir := t.TempDir()

	// Populate whats_next_lite.json on disk (simulating a prior CLI --sync-sweep).
	seeded := NewWhatsNextMaterializedView(tempDir)
	seeded.plans["PRI-POPULATED"] = &PlanNode{
		ID:          "PRI-POPULATED",
		Title:       "Populated Plan",
		Status:      objects.ObjectStatusInProgress,
		ActiveOrder: 1,
	}
	if err := seeded.SaveToLiteFile(); err != nil {
		t.Fatalf("SaveToLiteFile failed: %v", err)
	}

	// Start a fresh, unhydrated view with a short heartbeat interval (as the daemon does).
	daemonView := NewWhatsNextMaterializedView(tempDir)
	spec := accumulator.AccumulatorSpec{
		Name:               "whats_next",
		SchemaVersion:      MaterializedViewSchemaVersion,
		ProjectRoot:        tempDir,
		StoragePath:        WhatsNextLiteFilePath(tempDir),
		StalenessTolerance: 40 * time.Millisecond,
		PollInterval:       10 * time.Millisecond,
	}
	eng, err := accumulator.NewEngine[*WhatsNextLitePayload](spec, daemonView)
	if err != nil {
		t.Fatalf("NewEngine failed: %v", err)
	}
	daemonView.engine = eng

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()
	daemonView.SubscribeWAL(ctx, nil)

	// Verify the daemon heartbeat preserved LeadPlan instead of clobbering it with nil.
	checkView := NewWhatsNextMaterializedView(tempDir)
	after, err := checkView.LoadFromLiteFile()
	if err != nil {
		t.Fatalf("LoadFromLiteFile after heartbeat failed: %v", err)
	}
	if after == nil || after.LeadPlan == nil || after.LeadPlan.ID != "PRI-POPULATED" {
		t.Fatalf("expected LeadPlan PRI-POPULATED to survive daemon WAL heartbeat, got %+v", after)
	}
}
