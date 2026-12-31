package storage

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/graph/provider"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type mockCompactionStoragePlan370 struct {
	ObjectStorageProvider
	listRes   *QueryResult
	listErr   error
	deleteRes *BulkResult
	deleteErr error
}

func (m *mockCompactionStoragePlan370) List(context.Context, *pkgctx.SecurityContext, *StorageContext, ListFilter) (*QueryResult, error) {
	return m.listRes, m.listErr
}

func (m *mockCompactionStoragePlan370) BulkDelete(context.Context, *pkgctx.SecurityContext, []string, bool) (*BulkResult, error) {
	return m.deleteRes, m.deleteErr
}

type mockGraphConnPlan370 struct {
	provider.GraphConnection
	err error
}

func (m *mockGraphConnPlan370) ExecuteQuery(context.Context, provider.Query) (*provider.QueryResult, error) {
	if m.err != nil {
		return nil, m.err
	}
	return &provider.QueryResult{}, nil
}

type mockPoolPlan370 struct {
	provider.ConnectionPool
	conn provider.GraphConnection
}

func (m *mockPoolPlan370) Execute(_ context.Context, fn func(provider.GraphConnection) error) error {
	return fn(m.conn)
}

func setupDarwinCASKindDirPlan370(t *testing.T, kind string) (string, string) {
	t.Helper()
	root := t.TempDir()
	kindDir := datacell.CellCASPrimaryDir(root, objects.GetDirectoryFromKind(kind))
	if err := fileutil.MkdirAll(kindDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	return root, kindDir
}

type toggleErrContextPlan370 struct {
	context.Context
	calls int
}

func (c *toggleErrContextPlan370) Err() error {
	c.calls++
	if c.calls >= 2 {
		return context.Canceled
	}
	return nil
}

func (c *toggleErrContextPlan370) Done() <-chan struct{} {
	return c.Context.Done()
}

func drainIgnoreCancelPlan370(t *testing.T, hr *HashRegistry) {
	t.Helper()
	if err := hr.Drain(context.Background()); err != nil && !errors.Is(err, context.Canceled) {
		t.Logf("drain returned: %v", err)
	}
}

func TestPlan370Group01_ChangeJournalCompactionService_Boundaries(t *testing.T) {
	ctx, secCtx, sCtx := pkgctx.NewSystemContext(), pkgctx.NewSystemSecurityContext(), pkgctx.GetStorageContext()
	start := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	sampleEntry := map[string]any{
		objects.FieldKeyID: "CHA-10", objects.FieldKeyKind: objects.KindChangeJournalEntry,
		objects.FieldKeyObjectRef: "backlog_item:BLI-1", objects.FieldKeyChangeType: "create",
		objects.FieldKeyCreatedAt: "2030-01-01T00:10:00Z", objects.FieldKeyCreatedBy: "ACC-SYS",
	}
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteStandardFile(blockingFile, []byte("x")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		store     ObjectStorageProvider
		outputDir string
		wantErr   bool
		wantCount int
	}{
		{"list_error", &mockCompactionStoragePlan370{listErr: errors.New("list boom")}, t.TempDir(), true, 0},
		{"empty_entries", &mockCompactionStoragePlan370{listRes: &QueryResult{}}, t.TempDir(), false, 0},
		{"compact_write_error", &mockCompactionStoragePlan370{listRes: &QueryResult{Objects: []map[string]any{sampleEntry}}}, blockingFile, true, 0},
		{"delete_error", &mockCompactionStoragePlan370{listRes: &QueryResult{Objects: []map[string]any{sampleEntry}}, deleteErr: errors.New("del boom")}, t.TempDir(), true, 1},
		{"partial_delete_failure", &mockCompactionStoragePlan370{listRes: &QueryResult{Objects: []map[string]any{sampleEntry}}, deleteRes: &BulkResult{FailureCount: 1}}, t.TempDir(), false, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := NewChangeJournalCompactionService(tc.store)
			res, err := svc.CompactWindow(ctx, secCtx, sCtx, start, end, tc.outputDir)
			if (err != nil) != tc.wantErr {
				t.Fatalf("CompactWindow err=%v, wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && res.EntryCount != tc.wantCount {
				t.Fatalf("EntryCount=%d, want %d", res.EntryCount, tc.wantCount)
			}
		})
	}
}

func TestPlan370Group01_GitPlumbing_AccessorsAndErrors(t *testing.T) {
	if _, err := NewGitPlumbingEngine(GitPlumbingOptions{StorageDir: ".zqk"}); err == nil {
		t.Fatal("expected error for empty RepoRoot")
	}
	repoRoot := t.TempDir()
	eng, err := NewGitPlumbingEngine(GitPlumbingOptions{RepoRoot: repoRoot, StorageDir: ".zqk", RefPrefix: "refs/zqk/test"})
	if err != nil {
		t.Fatalf("NewGitPlumbingEngine failed: %v", err)
	}
	if eng.RepoRoot() == "" || eng.RefPrefix() != "refs/zqk/test/" {
		t.Fatalf("unexpected RepoRoot=%q RefPrefix=%q", eng.RepoRoot(), eng.RefPrefix())
	}
}

func TestPlan370Group01_GraphSpecDerivedIndexes(t *testing.T) {
	ctx := context.Background()
	var nilGraph *GraphObjectStorage
	if err := nilGraph.EnsureSpecDerivedIndexes(ctx); err != nil {
		t.Fatalf("nil graph should return nil: %v", err)
	}
	var nilPool *PoolAwareGraphStorage
	if err := nilPool.EnsureSpecDerivedIndexes(ctx); err != nil {
		t.Fatalf("nil pool should return nil: %v", err)
	}
	cases := []struct {
		name    string
		err     error
		wantErr bool
	}{
		{"ok", nil, false},
		{"already_exists", errors.New("Index already exists"), false},
		{"query_failure", errors.New("syntax failure"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := NewGraphObjectStorage(&mockGraphConnPlan370{err: tc.err}, "")
			if err != nil {
				t.Fatal(err)
			}
			got := g.EnsureSpecDerivedIndexes(ctx)
			if (got != nil) != tc.wantErr {
				t.Fatalf("EnsureSpecDerivedIndexes err=%v, wantErr=%v", got, tc.wantErr)
			}
		})
	}
	pool := &PoolAwareGraphStorage{pool: &mockPoolPlan370{conn: &mockGraphConnPlan370{}}}
	if err := pool.EnsureSpecDerivedIndexes(ctx); err != nil {
		t.Fatalf("PoolAwareGraphStorage.EnsureSpecDerivedIndexes failed: %v", err)
	}
	nilConnPool := &PoolAwareGraphStorage{pool: &mockPoolPlan370{conn: nil}}
	if err := nilConnPool.EnsureSpecDerivedIndexes(ctx); err == nil {
		t.Fatal("expected error when pool yields nil connection")
	}
}

func TestPlan370Group01_DarwinCASVisibility_FilesAndLargeIndex(t *testing.T) {
	kind := objects.KindGoal
	root, kindDir := setupDarwinCASKindDirPlan370(t, kind)
	if err := darwinWaitCASKindVisible(context.Background(), root, kind, time.Now().Add(20*time.Millisecond)); runtime.GOOS == "darwin" && err == nil {
		t.Fatal("expected timeout when index file is missing")
	} else if runtime.GOOS != "darwin" && err != nil {
		t.Fatalf("expected nil on non-darwin, got %v", err)
	}
	cas := openWave6CASStore(kindDir, kind)
	if err := cas.Create("GOAL-1", []byte("id: GOAL-1\nkind: goal\n"), kindDir); err != nil {
		t.Fatalf("cas.Create failed: %v", err)
	}
	if err := darwinWaitCASKindVisible(context.Background(), root, kind, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("expected visible CAS file to succeed: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(kindDir, "."+kind+".index"), []byte(`{"mappings":{"BLI-2":"missinghash"}}`)); err != nil {
		t.Fatal(err)
	}
	if err := darwinWaitCASKindVisible(context.Background(), root, kind, time.Now().Add(20*time.Millisecond)); runtime.GOOS == "darwin" && err == nil {
		t.Fatal("expected timeout for missing CAS hash file")
	} else if runtime.GOOS != "darwin" && err != nil {
		t.Fatalf("expected nil on non-darwin, got %v", err)
	}
	pCtx, pCancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer pCancel()
	// Stream-enabled kinds (like backlog_item) are skipped by postFlushDarwinCASVisibilityIfNeeded.
	if err := postFlushDarwinCASVisibilityIfNeeded(pCtx, root, []string{kind}); err != nil {
		t.Fatalf("expected stream-enabled kind to be skipped: %v", err)
	}
	nonStreamKind := "persona"
	nonStreamDir := filepath.Join(root, ".zqk", "process", nonStreamKind)
	if err := fileutil.MkdirAll(nonStreamDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(nonStreamDir, "."+nonStreamKind+".index"), []byte(`{"mappings":{"PER-1":"missinghash"}}`)); err != nil {
		t.Fatal(err)
	}
	pCtx2, pCancel2 := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer pCancel2()
	if err := postFlushDarwinCASVisibilityIfNeeded(pCtx2, root, []string{nonStreamKind}); runtime.GOOS == "darwin" && err == nil {
		t.Fatal("expected postFlushDarwinCASVisibilityIfNeeded error on missing non-stream CAS file")
	} else if runtime.GOOS != "darwin" && err != nil {
		t.Fatalf("expected nil on non-darwin, got %v", err)
	}
}

func TestPlan370Group01_DarwinCASVisibility_LargeIndexAndStreamSkip(t *testing.T) {
	kind := objects.KindGoal
	root, kindDir := setupDarwinCASKindDirPlan370(t, kind)
	if err := fileutil.WriteStandardFile(filepath.Join(kindDir, "obj.yaml"), []byte("id: BLI-1\n")); err != nil {
		t.Fatal(err)
	}
	deepDir := filepath.Join(kindDir, "a", "b", "c", "d")
	if err := fileutil.MkdirAll(deepDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(deepDir, "deep.yaml"), []byte("id: deep\n")); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString(`{"mappings":{`)
	for i := range darwinCASVisibilityMaxFullStatMappings + 2 {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"BLI-%d":"h-%d"`, i, i)
	}
	b.WriteString(`}}`)
	if err := fileutil.WriteStandardFile(filepath.Join(kindDir, "."+kind+".index"), []byte(b.String())); err != nil {
		t.Fatal(err)
	}
	if err := darwinWaitCASKindVisible(context.Background(), root, kind, time.Now().Add(time.Second)); err != nil {
		t.Fatalf("large index should stabilize via directory fingerprint: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := postFlushDarwinCASVisibilityIfNeeded(ctx, root, []string{"", objects.KindChangeJournalEntry}); err != nil {
		t.Fatalf("stream kind skip should succeed: %v", err)
	}
}

func TestPlan370Group01_HashRegistry_AccessorsAndShutdown(t *testing.T) {
	dir := t.TempDir()
	hr := NewHashRegistry(context.Background(), "plan370_test", dir)
	hr.SetSkipShutdownCoordinatorCheck(true)
	if hr.GetProjectRoot() != "" {
		t.Fatalf("expected empty projectRoot, got %q", hr.GetProjectRoot())
	}
	if hr.GetStorage() != nil {
		t.Fatal("expected nil storage initially")
	}
	if err := fileutil.WriteStandardFile(hr.filePath, []byte("{bad json")); err != nil {
		t.Fatal(err)
	}
	hr.LoadAndSetHash("f1.yaml", "h1")
	if got := hr.GetHash("f1.yaml"); got != "h1" {
		t.Fatalf("GetHash=%q, want h1", got)
	}
	if !hr.HasHash("f1.yaml") {
		t.Fatal("expected HasHash true")
	}
	if all := hr.GetAllHashes(); len(all) != 1 {
		t.Fatalf("GetAllHashes len=%d, want 1", len(all))
	}
	hr.DeleteHash("f1.yaml")
	if hr.HasHash("f1.yaml") {
		t.Fatal("expected HasHash false after delete")
	}
	ShutdownHashRegistriesForProjectTesting(dir)
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := hr.Drain(cancelledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from Drain, got %v", err)
	}
}

func TestPlan370Group01_HashRegistry_PersistAndWorkerBoundaries(t *testing.T) {
	dir := t.TempDir()
	hr := NewHashRegistry(context.Background(), "plan370_persist", dir)
	defer drainIgnoreCancelPlan370(t, hr)
	if err := hr.Load(); err != nil { // non-existent file initializes empty map
		t.Fatalf("Load missing file failed: %v", err)
	}
	hr.SaveAsync() // exercises skipShutdownCoordinatorCheck==false & normal enqueue

	badFile := filepath.Join(dir, "file_not_dir")
	if err := fileutil.WriteStandardFile(badFile, []byte("x")); err != nil {
		t.Fatal(err)
	}
	hrBad := NewHashRegistry(context.Background(), "bad", filepath.Join(badFile, "sub"))
	defer drainIgnoreCancelPlan370(t, hrBad)
	if err := hrBad.Load(); err == nil {
		t.Fatal("expected Load error when parent is a file")
	}
	hrDir := NewHashRegistry(context.Background(), "dir_err", dir)
	defer drainIgnoreCancelPlan370(t, hrDir)
	if err := fileutil.MkdirAll(hrDir.filePath, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := hrDir.Load(); err == nil {
		t.Fatal("expected Load error when filePath is a directory")
	}
	if err := fileutil.WriteStandardFile(hr.filePath, []byte(`{"hashes":null}`)); err != nil {
		t.Fatal(err)
	}
	if err := hr.Load(); err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if err := hr.Load(); err != nil {
		t.Fatalf("second Load failed: %v", err)
	}
	hr.SetSkipShutdownCoordinatorCheck(true)
	if err := hr.SaveWithContext(nil); err != nil { //nolint:staticcheck // intentionally testing nil ctx fallback
		t.Fatalf("SaveWithContext(nil) failed: %v", err)
	}
	if err := hr.SaveWithContext(context.Background()); err != nil {
		t.Fatalf("SaveWithContext(bg) failed: %v", err)
	}
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := hr.SaveWithContext(cCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestPlan370Group01_HashRegistry_QueueFullAndWorkerClosed(t *testing.T) {
	dir := t.TempDir()
	hr := NewHashRegistry(context.Background(), "plan370_qfull", dir)
	hr.SetSkipShutdownCoordinatorCheck(true)
	hr.workerStartMu.Lock()
	hr.workerStartsClosed = true
	hr.workerStartMu.Unlock()
	hr.wakeWorkerIfNeeded()

	for range saveQueueCapacity {
		hr.saveQueue <- &saveRequest{data: map[string]string{}, done: make(chan error, 1)}
	}
	hr.SaveAsync()
	if err := hr.Save(); err == nil {
		t.Fatal("expected queue-full error from Save()")
	}
	if err := hr.SaveWithContext(context.Background()); err == nil {
		t.Fatal("expected queue-full error from SaveWithContext()")
	}
	if err := hr.InitiateShutdown(); err != nil {
		t.Fatalf("InitiateShutdown failed: %v", err)
	}
	hr.SaveAsync()
	if err := hr.Save(); err == nil {
		t.Fatal("expected error from Save() after shutdown")
	}
	if err := hr.SaveWithContext(context.Background()); err == nil {
		t.Fatal("expected error from SaveWithContext() after shutdown")
	}
}

func TestPlan370Group01_HashRegistryManager_Lifecycle(t *testing.T) {
	if GetGlobalHashRegistryManager() == nil {
		t.Fatal("GetGlobalHashRegistryManager returned nil")
	}
	mgr := &HashRegistryManager{registries: make(map[string]*HashRegistry)}
	if mgr.GetName() == "" || !mgr.IsCritical() {
		t.Fatal("unexpected GetName/IsCritical")
	}
	hr1 := NewHashRegistry(context.Background(), "mgr_k1", t.TempDir())
	hr2 := NewHashRegistry(context.Background(), "mgr_k2", t.TempDir())
	mgr.RegisterRegistry("mgr_k1", hr1)
	mgr.RegisterRegistry("mgr_k2", hr2)
	if !mgr.IsDrained() {
		t.Fatal("expected IsDrained() == true initially")
	}
	if len(mgr.GetAllRegistries()) != 2 {
		t.Fatalf("expected 2 registries")
	}
	hr1.saveQueue <- &saveRequest{data: map[string]string{}, done: make(chan error, 1)}
	if mgr.IsDrained() {
		t.Fatal("expected IsDrained() == false when queue non-empty")
	}
	if mgr.GetPendingCount() != 1 {
		t.Fatalf("GetPendingCount=%d, want 1", mgr.GetPendingCount())
	}
	if err := mgr.InitiateShutdown(); err != nil {
		t.Fatalf("InitiateShutdown failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := mgr.Drain(ctx); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}
	cCtx, cCancel := context.WithCancel(context.Background())
	cCancel()
	if err := mgr.Drain(cCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from Drain, got %v", err)
	}
}

func TestPlan370Group01_HashRegistry_WorkerTOCTOUAndWaitCancel(t *testing.T) {
	dir := t.TempDir()
	hr := NewHashRegistry(context.Background(), "plan370_toctou", dir)
	hr.SetSkipShutdownCoordinatorCheck(true)
	hr.ctx = &toggleErrContextPlan370{Context: context.Background()}
	hr.wakeWorkerIfNeeded()
	if hr.workerRunning.Load() != 0 {
		t.Fatal("expected workerRunning reset to 0 on TOCTOU cancel")
	}

	hrWait := NewHashRegistry(context.Background(), "plan370_wait", dir)
	hrWait.SetSkipShutdownCoordinatorCheck(true)
	hrWait.workerRunning.Store(1) // prevent real worker from draining req.done
	tCtx, tCancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer tCancel()
	if err := hrWait.SaveWithContext(tCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	time.AfterFunc(15*time.Millisecond, func() {
		if err := hrWait.InitiateShutdown(); err != nil {
			t.Logf("InitiateShutdown err: %v", err)
		}
	})
	if err := hrWait.SaveWithContext(context.Background()); err == nil {
		t.Fatal("expected error when hr.ctx cancelled during wait")
	}

	hrSaveWait := NewHashRegistry(context.Background(), "plan370_save_wait", dir)
	hrSaveWait.SetSkipShutdownCoordinatorCheck(true)
	hrSaveWait.workerRunning.Store(1)
	time.AfterFunc(15*time.Millisecond, func() {
		if err := hrSaveWait.InitiateShutdown(); err != nil {
			t.Logf("InitiateShutdown err: %v", err)
		}
	})
	if err := hrSaveWait.Save(); err == nil {
		t.Fatal("expected error when hr.ctx cancelled during Save wait")
	}
}
