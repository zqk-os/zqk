package system

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/systemcheckwake"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type g04ExitCodeErr struct {
	code int
	msg  string
}

func (e g04ExitCodeErr) Error() string { return e.msg }
func (e g04ExitCodeErr) ExitCode() int { return e.code }

type g04CheckCallback struct {
	concurrency.NoOpOperationCallback
	completeID string
	data       any
	duration   time.Duration
	completes  int
	errorID    string
	err        error
	errors     int
}

func (c *g04CheckCallback) OnComplete(operationID string, data any, duration time.Duration) {
	c.completes++
	c.completeID = operationID
	c.data = data
	c.duration = duration
}

func (c *g04CheckCallback) OnError(operationID string, err error) {
	c.errors++
	c.errorID = operationID
	c.err = err
}

func TestPlan361G04_OperationLifecycle(t *testing.T) {
	cb := &g04CheckCallback{}
	reportSystemCheckCallback(cb, "op-warn", g04ExitCodeErr{code: 3, msg: "warnings"}, 3*time.Second)
	if cb.completes != 1 || cb.completeID != "op-warn" || cb.errors != 0 {
		t.Fatalf("expected warning exit code 3 to complete, got %+v", cb)
	}
	verdictMap, ok := cb.data.(map[string]any)
	if !ok || verdictMap["verdict"] != "warnings" {
		t.Fatalf("expected verdict=warnings, got %#v", cb.data)
	}

	reportSystemCheckCallback(cb, "op-err", g04ExitCodeErr{code: 1, msg: "fatal"}, time.Second)
	if cb.errors != 1 || cb.errorID != "op-err" {
		t.Fatalf("expected exit code 1 to report error, got %+v", cb)
	}

	// Empty projectRoot or nil storageProvider must return cleanly without panic.
	emitSystemCheckOperationResult("", nil, "op-noop-1", "system", nil, time.Second)
	emitSystemCheckOperationResult(t.TempDir(), nil, "op-noop-2", "system", nil, time.Second)

	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "cmd.system.g04.lifecycle",
	})
	t.Cleanup(func() {
		if err := projecttemp.RunIsolatedRootStrip(proj.Root); err != nil {
			t.Logf("cleanup strip: %v", err)
		}
	})
	provider, err := storage.NewFileObjectStorageForTest(proj.Root)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	testkit.RegisterStorageTestCleanup(t, proj.Root, provider)

	emitSystemCheckOperationResult(proj.Root, provider, "op-emit-ok", "system", nil, 2*time.Second)
	emitSystemCheckOperationResult(proj.Root, provider, "op-emit-warn", "system", g04ExitCodeErr{code: 3, msg: "warn"}, time.Second)
}

func TestPlan361G04_NotifyWakePaths(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()
	// nil cmd and unchanged --notify flag return early.
	maybeNotifySystemCheckWake(nil, tmpDir, nil)
	unchangedCmd := NewCheckCmd()
	maybeNotifySystemCheckWake(unchangedCmd, tmpDir, nil)

	cmd := NewCheckCmd()
	if err := cmd.Flags().Set("notify", "primary"); err != nil {
		t.Fatalf("set --notify flag: %v", err)
	}
	cli.SetContext(cmd, cli.ContextForProjectAndProfile(tmpDir, "human"))

	// Unconfigured primary orchestrator hits ResolveNotifyAgent error path safely.
	maybeNotifySystemCheckWake(cmd, tmpDir, nil)

	// Explicit agent ID with malformed wake config falls back to DefaultConfig.
	cfgPath := systemcheckwake.ConfigPath(tmpDir)
	if err := fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir config dir: %v", err)
	}
	if err := fileutil.WriteFile(cfgPath, []byte("{bad-json"), paths.FilePerm644); err != nil {
		t.Fatalf("write malformed config: %v", err)
	}
	if err := cmd.Flags().Set("notify", "AGT-TEST-001"); err != nil {
		t.Fatalf("set --notify explicit agent: %v", err)
	}

	// Empty results -> thresholds clear, no wake error.
	maybeNotifySystemCheckWake(cmd, tmpDir, nil)

	// Blocking + warning/info/recommendation issues -> Notify trips and exercises wake dispatch path.
	results := []CheckResult{{
		ObjectID: "GOAL-1",
		Status:   objects.ObjectStatusError,
		Issues: []Issue{
			{Tier: 1, Category: "integrity", Message: "blocking"},
			{Tier: 2, Category: "instance_validation", Message: "warn"},
			{Tier: 3, Category: "reference", Message: "info"},
			{Tier: 4, Category: "guidance", Message: "rec"},
		},
	}}
	maybeNotifySystemCheckWake(cmd, tmpDir, results)
}

type g04StubHashRegistry struct {
	hashes  map[string]string
	getErr  bool
	saveErr error
}

func (s *g04StubHashRegistry) Load() error { return nil }
func (s *g04StubHashRegistry) Save() error { return s.saveErr }
func (s *g04StubHashRegistry) GetHash(id string) string {
	if s.getErr {
		return "0000000000000000deadbeef"
	}
	return s.hashes[id]
}
func (s *g04StubHashRegistry) SetHash(id, hash string) {
	if s.hashes == nil {
		s.hashes = make(map[string]string)
	}
	s.hashes[id] = hash
}
func (s *g04StubHashRegistry) DeleteHash(id string)            { delete(s.hashes, id) }
func (s *g04StubHashRegistry) HasHash(id string) bool          { _, ok := s.hashes[id]; return ok }
func (s *g04StubHashRegistry) GetAllHashes() map[string]string { return s.hashes }

func TestPlan361G04_UpdateHashInRegistryPaths(t *testing.T) {
	tmpDir := t.TempDir()
	cliCtx := cli.ContextForProjectAndProfile(tmpDir, "system")
	stdCtx := pkgctx.NewSystemContext()

	objPath := filepath.Join(tmpDir, "GOAL-G04.yaml")
	if err := fileutil.WriteFile(objPath, []byte("id: GOAL-G04\nkind: goal\ntitle: Test\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write obj yaml: %v", err)
	}
	t.Setenv("ZQK_DEBUG_VALIDATION_OBJECT_IDS", "GOAL-G04")

	// nil registry falls back to updateHashInRegistry and persists .hashes.
	obj := &parser.ParsedObject{ID: "GOAL-G04", Kind: objects.KindGoal}
	if err := updateHashInRegistryWithInstance(stdCtx, cliCtx, obj, objPath, objects.KindGoal, nil); err != nil {
		t.Fatalf("nil registry fallback failed: %v", err)
	}

	// Missing file returns read error.
	if err := updateHashInRegistryWithInstance(stdCtx, cliCtx, obj, filepath.Join(tmpDir, "missing.yaml"), objects.KindGoal, &g04StubHashRegistry{}); err == nil {
		t.Fatal("expected error for missing file")
	}

	// Filename mismatch warns but succeeds when content ID matches.
	otherPath := filepath.Join(tmpDir, "custom_name.yaml")
	if err := fileutil.WriteFile(otherPath, []byte("id: GOAL-G04\nkind: goal\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write custom_name.yaml: %v", err)
	}
	if err := updateHashInRegistryWithInstance(stdCtx, cliCtx, obj, otherPath, objects.KindGoal, &g04StubHashRegistry{}); err != nil {
		t.Fatalf("expected filename mismatch to succeed with warning, got: %v", err)
	}

	// Content ID mismatch returns error.
	mismatchPath := filepath.Join(tmpDir, "GOAL-OTHER.yaml")
	if err := fileutil.WriteFile(mismatchPath, []byte("id: GOAL-OTHER\nkind: goal\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write mismatch file: %v", err)
	}
	if err := updateHashInRegistryWithInstance(stdCtx, cliCtx, obj, mismatchPath, objects.KindGoal, &g04StubHashRegistry{}); err == nil {
		t.Fatal("expected content ID mismatch error")
	}

	// GetHash mismatch returns verification error.
	if err := updateHashInRegistryWithInstance(stdCtx, cliCtx, obj, objPath, objects.KindGoal, &g04StubHashRegistry{getErr: true}); err == nil {
		t.Fatal("expected hash verification error")
	}

	// Save error is propagated.
	if err := updateHashInRegistryWithInstance(stdCtx, cliCtx, obj, objPath, objects.KindGoal, &g04StubHashRegistry{saveErr: errors.New("disk full")}); err == nil {
		t.Fatal("expected Save error")
	}
}

type g04ScopeStorageStub struct {
	storage.ObjectStorageProvider
	listResults map[string]*storage.QueryResult
	listErr     error
	pathsByKey  map[string]string
}

func (s *g04ScopeStorageStub) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	if res, ok := s.listResults[filter.Kind]; ok {
		return res, nil
	}
	return &storage.QueryResult{}, nil
}

func (s *g04ScopeStorageStub) GetFilePathForObject(id, kind string) (string, error) {
	if p, ok := s.pathsByKey[kind+":"+id]; ok {
		return p, nil
	}
	return "", errors.New("not found")
}

func TestPlan361G04_ScopeDiscoveryHelpers(t *testing.T) {
	t.Parallel()

	tmpDir := t.TempDir()

	// TargetIDs branch in supplementalSystemCheckKinds + includeSupplementalDiscoveryKinds.
	kinds := supplementalSystemCheckKinds(&AsyncCheckContext{
		TargetIDs: []string{"SCH-1", "AGI-2", "GOAL-3"},
	})
	if len(kinds) == 0 {
		t.Fatalf("expected supplemental kinds for SCH/AGI target IDs, got %v", kinds)
	}
	merged := includeSupplementalDiscoveryKinds([]string{objects.KindGoal, objects.KindSchedulerJob}, []string{objects.KindSchedulerJob, objects.KindAgentInstruction})
	if len(merged) != 3 {
		t.Fatalf("expected 3 deduplicated kinds, got %v", merged)
	}

	// localStreamLocation rewrites foreign checkout stream path and leaves non-stream paths intact.
	foreign := "/other/checkout/" + paths.ProjectDataDir + "/streams/agent_instruction/AGI-1.yaml"
	rewritten := localStreamLocation(tmpDir, foreign)
	wantRewritten := filepath.Join(tmpDir, paths.ProjectDataDir, "streams", "agent_instruction", "AGI-1.yaml")
	if rewritten != wantRewritten {
		t.Fatalf("localStreamLocation = %q, want %q", rewritten, wantRewritten)
	}
	plain := "/some/other/path.yaml"
	if got := localStreamLocation(tmpDir, plain); got != plain {
		t.Fatalf("localStreamLocation(non-stream) = %q, want %q", got, plain)
	}

	// runtimeDeltaCurrent overlay fallback for KindSchedulerJob.
	overlayPath := runtimeDeltaCurrentObjectPath(tmpDir, objects.KindSchedulerJob, "SCH-OVERLAY")
	if err := fileutil.MkdirAll(filepath.Dir(overlayPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir overlay dir: %v", err)
	}
	if err := fileutil.WriteFile(overlayPath, []byte("id: SCH-OVERLAY\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write overlay file: %v", err)
	}

	stub := &g04ScopeStorageStub{
		listResults: map[string]*storage.QueryResult{
			objects.KindSchedulerJob: {
				Objects: []map[string]any{
					{objects.FieldKeyID: ""},
					{objects.FieldKeyID: "SCH-OVERLAY"},
					{objects.FieldKeyID: "SCH-OVERLAY"},
					{objects.FieldKeyID: "SCH-DRAFT"},
					{objects.FieldKeyID: "SCH-SKIP"},
				},
			},
		},
		pathsByKey: map[string]string{
			objects.KindSchedulerJob + ":SCH-DRAFT": filepath.Join(storage.ObjectDraftPlaneRoot(tmpDir), "scheduler_job", "SCH-DRAFT.yaml"),
		},
	}

	if got := discoverSupplementalSystemCheckObjects(context.Background(), &AsyncCheckContext{ProjectRoot: tmpDir}, nil, kinds); got != nil {
		t.Fatalf("expected nil for nil provider, got %v", got)
	}
	discovered := discoverSupplementalSystemCheckObjects(nil, &AsyncCheckContext{ //nolint:staticcheck // intentionally testing nil context handling
		ProjectRoot: tmpDir,
		TargetIDs:   []string{"SCH-OVERLAY", "SCH-DRAFT"},
	}, stub, []string{objects.KindSchedulerJob, objects.KindAgentInstruction})
	if len(discovered) != 1 || discovered[0].ObjectID != "SCH-OVERLAY" || discovered[0].Path != overlayPath {
		t.Fatalf("unexpected discovered objects: %+v", discovered)
	}

	// appendSupplementalDiscovery: empty extra returns original channel; non-empty appends extra.
	in := make(chan []scannedFile, 1)
	in <- []scannedFile{{ObjectID: "GOAL-1"}}
	close(in)
	if same := appendSupplementalDiscovery(context.Background(), in, nil); same != in {
		t.Fatal("expected same channel when extra is empty")
	}
	out := appendSupplementalDiscovery(context.Background(), in, []scannedFile{{ObjectID: "SCH-OVERLAY"}})
	var batches [][]scannedFile
	for b := range out {
		batches = append(batches, b)
	}
	if len(batches) != 2 || batches[1][0].ObjectID != "SCH-OVERLAY" {
		t.Fatalf("unexpected appended batches: %+v", batches)
	}
}
