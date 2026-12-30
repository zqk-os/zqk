package system

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type plan361CasStorageStub struct {
	*systemWave2FuncStorage
}

func (s *plan361CasStorageStub) GetContentAddressableStorage(string) (*filecas.ContentAddressableStorage, error) {
	return nil, nil
}

func TestPlan361Group11_OperationExecutorAndQueueShutdownCoordination(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	ctx := pkgctx.NewSystemContext()
	stub := &systemWave2FuncStorage{}

	// Operational worker_start event
	emitOperationExecutorEventViaCoordinator(
		ctx, root, stub, "OP-1", "worker_start", eventStatusComplete, 2, 5, 0, 10*time.Millisecond,
	)
	// Non-operational error event
	emitOperationExecutorEventViaCoordinator(
		ctx, root, stub, "OP-2", "batch_process", eventStatusError, 1, 2, 2, 5*time.Millisecond,
	)

	// Queue shutdown coordination: drain_start (no error) and drain_complete (with error)
	origCoord := coordination.GetCoordinator()
	t.Cleanup(func() { coordination.SetGlobalCoordinator(origCoord) })
	coordination.SetGlobalCoordinator(coordination.NewCoordinator(coordination.CoordinatorConfig{}))

	emitQueueShutdownEventViaCoordinator(ctx, "cas_index", "drain_start", 3, true, 5*time.Millisecond, nil)
	emitQueueShutdownEventViaCoordinator(ctx, "cas_index", "drain_complete", 1, false, 15*time.Millisecond, errors.New("drain timeout"))
}

func TestPlan361Group11_OrphanCleanupCoordination(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	ctx := pkgctx.NewSystemContext()
	casStub := &plan361CasStorageStub{systemWave2FuncStorage: &systemWave2FuncStorage{}}

	if got := resolveOrphanCleanupEventType(eventStatusError, "batch", 0); got != "orphan_cleanup_error" {
		t.Fatalf("expected orphan_cleanup_error, got %q", got)
	}
	if got := resolveOrphanCleanupEventType(eventStatusComplete, "batch", 2); got != "orphan_cleanup_error" {
		t.Fatalf("expected orphan_cleanup_error on failureCount>0, got %q", got)
	}
	if got := resolveOrphanCleanupEventType(eventStatusStart, "batch", 0); got != "orphan_cleanup_start" {
		t.Fatalf("expected orphan_cleanup_start, got %q", got)
	}
	if got := resolveOrphanCleanupEventType(eventStatusComplete, "worker_started", 0); got != "orphan_cleanup_start" {
		t.Fatalf("expected orphan_cleanup_start on worker_started, got %q", got)
	}
	if got := resolveOrphanCleanupEventType(eventStatusComplete, "batch", 0); got != "orphan_cleanup_complete" {
		t.Fatalf("expected orphan_cleanup_complete, got %q", got)
	}

	// >5 failed files (truncated) + error status + worker_stopped operational event
	manyFailed := []string{"f1", "f2", "f3", "f4", "f5", "f6"}
	emitOrphanCleanupEventViaCoordinator(
		ctx, root, casStub, "OC-1", "worker_stopped", eventStatusError, 6, 0, 6, 20*time.Millisecond, manyFailed,
	)
	// <=5 failed files + worker_started operational event
	emitOrphanCleanupEventViaCoordinator(
		ctx, root, casStub, "OC-2", "worker_started", eventStatusStart, 2, 1, 1, 5*time.Millisecond, []string{"f1"},
	)
	// No failed files + complete
	emitOrphanCleanupEventViaCoordinator(
		ctx, root, casStub, "OC-3", "batch", eventStatusComplete, 3, 3, 0, 2*time.Millisecond, nil,
	)
}

type g11ActiveShutdownCoordinator struct{}

func (g11ActiveShutdownCoordinator) RegisterQueue(caspkg.QueueShutdownHandler) {}
func (g11ActiveShutdownCoordinator) IsShutdownInitiated() bool                 { return false }

func TestPlan361Group11_OrphanCleanupFallback(t *testing.T) {
	prevCoord := caspkg.GlobalShutdownCoordinator
	caspkg.GlobalShutdownCoordinator = g11ActiveShutdownCoordinator{}
	t.Cleanup(func() { caspkg.GlobalShutdownCoordinator = prevCoord })

	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_PROJECT_ROOT", root)

	q := caspkg.NewCASOrphanCleanupQueueForTest(caspkg.GetObjectStorageMetrics())
	t.Cleanup(q.Shutdown)
	q.DisableBackgroundWorkerForTest()

	orphanFile := filepath.Join(t.TempDir(), "orphan.yaml")
	if err := q.EnqueueCleanup(orphanFile); err != nil {
		t.Fatalf("EnqueueCleanup: %v", err)
	}

	// Non-empty idle queue processes fallback batch
	cmdOK := NewOrphanCleanupFallbackCmd()
	if err := runOrphanCleanupFallbackWithQueue(cmdOK, q); err != nil {
		t.Fatalf("runOrphanCleanupFallbackWithQueue with queued item: %v", err)
	}

	// Empty queue returns nil cleanly
	if err := runOrphanCleanupFallbackWithQueue(cmdOK, q); err != nil {
		t.Fatalf("runOrphanCleanupFallbackWithQueue with empty queue: %v", err)
	}
}

func TestPlan361Group11_PathCacheCmd(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_PROJECT_ROOT", root)

	cmd := NewPathCacheCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))

	if err := runPathCache(cmd, nil); err != nil {
		t.Fatalf("runPathCache: %v", err)
	}
}

func TestPlan361Group11_PrepareOnboarding(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_PROJECT_ROOT", root)

	tplPath := filepath.Join(root, "scripts", "scheduler_jobs", "onboarding_roadmap_seed.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(tplPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir template dir: %v", err)
	}
	if err := fileutil.WriteFile(tplPath, []byte("id: SCH-ONB\ntitle: Onboarding Roadmap Seed\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write template: %v", err)
	}

	// Failing fake zqk binary -> EnsureOnboardingRoadmapJobInProject error
	fakeBin := filepath.Join(root, paths.CLICommandName)
	if err := fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\necho 'boom' >&2\nexit 1\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write failing fakeBin: %v", err)
	}
	cmdFail := NewPrepareOnboardingCmd()
	bindWave2SystemCmd(cmdFail, root, "table")
	if err := runPrepareOnboarding(cmdFail, nil); err == nil || !strings.Contains(err.Error(), "ensure onboarding roadmap job") {
		t.Fatalf("expected ensure onboarding roadmap job error, got %v", err)
	}

	// Succeeding fake zqk binary -> table and json formats + --with-maintenance
	if err := fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\necho '{\"objects\":[{\"id\":\"SCH-1\",\"title\":\"Onboarding Roadmap Seed\"}]}'\n"), paths.FilePerm755); err != nil {
		t.Fatalf("write ok fakeBin: %v", err)
	}
	cmdTable := NewPrepareOnboardingCmd()
	outTable := bindWave2SystemCmd(cmdTable, root, "table")
	if err := runPrepareOnboarding(cmdTable, nil); err != nil || !strings.Contains(outTable.String(), "Onboarding roadmap seed job ensured") {
		t.Fatalf("runPrepareOnboarding table: err=%v out=%q", err, outTable.String())
	}
	cmdJSON := NewPrepareOnboardingCmd()
	outJSON := bindWave2SystemCmd(cmdJSON, root, "json")
	if err := runPrepareOnboarding(cmdJSON, nil); err != nil || !strings.Contains(outJSON.String(), "onboarding_job_ensured") {
		t.Fatalf("runPrepareOnboarding json: err=%v out=%q", err, outJSON.String())
	}
	cmdMaintErr := NewPrepareOnboardingCmd()
	bindWave2SystemCmd(cmdMaintErr, root, "json")
	if err := cmdMaintErr.Flags().Set("with-maintenance", "true"); err != nil {
		t.Fatalf("set --with-maintenance: %v", err)
	}
	if err := runPrepareOnboarding(cmdMaintErr, nil); err == nil || !strings.Contains(err.Error(), "ensure retention jobs") {
		t.Fatalf("expected ensure retention jobs error without config, got %v", err)
	}

	maintCfgPath := filepath.Join(root, paths.ProcessInternalConfigsDir, "scheduler_maintenance_config.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(maintCfgPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir configs dir: %v", err)
	}
	if err := fileutil.WriteFile(maintCfgPath, []byte("required_jobs: []\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write maintenance config: %v", err)
	}
	cmdMaintOK := NewPrepareOnboardingCmd()
	outMaint := bindWave2SystemCmd(cmdMaintOK, root, "json")
	if err := cmdMaintOK.Flags().Set("with-maintenance", "true"); err != nil {
		t.Fatalf("set --with-maintenance: %v", err)
	}
	if err := runPrepareOnboarding(cmdMaintOK, nil); err != nil || !strings.Contains(outMaint.String(), "maintenance") {
		t.Fatalf("runPrepareOnboarding --with-maintenance: err=%v out=%q", err, outMaint.String())
	}
}

func TestPlan361Group11_PromptBuilder(t *testing.T) {
	root := newSystemWave2TempRoot(t)

	// Empty query error
	pbEmpty := NewPromptBuilderCmd()
	var emptyOut bytes.Buffer
	pbEmpty.SetOut(&emptyOut)
	okStub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, id string) (map[string]any, error) {
			return map[string]any{
				objects.FieldKeyID:         id,
				objects.FieldKeyPromptBody: "Follow onboarding rules and inspect GOAL-1797997114945770000-1235dd57.",
			}, nil
		},
	}
	pbEmpty.SetContext(cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(context.Background(), &emptyOut), okStub))
	cli.SetContext(pbEmpty, cli.ContextForProjectRoot(root))
	if err := pbEmpty.RunE(pbEmpty, nil); err == nil || !strings.Contains(err.Error(), "semantic query string") {
		t.Fatalf("expected empty query error, got %v", err)
	}

	// Success with embedded retrieval commands
	if err := pbEmpty.RunE(pbEmpty, []string{"architecture policies"}); err != nil || !strings.Contains(emptyOut.String(), "EMBEDDED RETRIEVAL COMMANDS") {
		t.Fatalf("prompt-builder success: err=%v out=%q", err, emptyOut.String())
	}

	// Storage Read error -> failed to build vectorized prompt
	pbErr := NewPromptBuilderCmd()
	var errOut bytes.Buffer
	pbErr.SetOut(&errOut)
	errStub := &systemWave2FuncStorage{
		readFn: func(_ context.Context, _ *storage.SecurityContext, _ string) (map[string]any, error) {
			return nil, errors.New("read failed")
		},
	}
	pbErr.SetContext(cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(context.Background(), &errOut), errStub))
	cli.SetContext(pbErr, cli.ContextForProjectRoot(root))
	if err := pbErr.RunE(pbErr, []string{"test query"}); err == nil || !strings.Contains(err.Error(), "failed to build vectorized prompt") {
		t.Fatalf("expected prompt build error, got %v", err)
	}
}

func TestPlan361Group11_QuarantineReport(t *testing.T) {
	// QuarantineRoot is a regular file (not a dir) -> error
	badRoot := newSystemWave2TempRoot(t)
	qPath := filepath.Join(badRoot, paths.ProjectDataDir, paths.SystemHealthDir, paths.QuarantineDir)
	if err := fileutil.MkdirAll(filepath.Dir(qPath), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	if err := fileutil.WriteFile(qPath, []byte("not a dir"), paths.FilePerm600); err != nil {
		t.Fatalf("write file at quarantine path: %v", err)
	}
	if _, err := BuildQuarantineReportData(badRoot); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("expected not a directory error, got %v", err)
	}

	// Populated quarantine directory: hash-duplicates (with file + kind dir) and corrupt kind dir
	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_PROJECT_ROOT", root)
	qRoot := filepath.Join(root, paths.ProjectDataDir, paths.SystemHealthDir, paths.QuarantineDir)
	dupesGoal := filepath.Join(qRoot, hashDupesSubdir, objects.KindGoal)
	corruptDir := filepath.Join(qRoot, "corrupt_kind")
	for _, d := range []string{dupesGoal, corruptDir} {
		if err := fileutil.MkdirAll(d, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	for _, f := range []string{
		filepath.Join(dupesGoal, "a.yaml"),
		filepath.Join(corruptDir, "b.yaml"),
		filepath.Join(qRoot, hashDupesSubdir, "ignore.txt"),
		filepath.Join(qRoot, "ignore_top.yaml"),
	} {
		if err := fileutil.WriteFile(f, []byte("id: X\n"), paths.FilePerm600); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}

	qrTable := NewQuarantineReportCmd()
	qrOut := bindWave2SystemCmd(qrTable, root, "table")
	if err := qrTable.Flags().Set("verbose", "true"); err != nil {
		t.Fatalf("set verbose: %v", err)
	}
	if err := runQuarantineReport(qrTable, nil); err != nil || !strings.Contains(qrOut.String(), "Total files: 2") || !strings.Contains(qrOut.String(), "Breakdown (hash-duplicates by kind)") {
		t.Fatalf("runQuarantineReport table: err=%v out=%q", err, qrOut.String())
	}

	qrJSON := NewQuarantineReportCmd()
	qrJSONOut := bindWave2SystemCmd(qrJSON, root, "json")
	if err := runQuarantineReport(qrJSON, nil); err != nil || !strings.Contains(qrJSONOut.String(), "hash-duplicates") {
		t.Fatalf("runQuarantineReport json: err=%v out=%q", err, qrJSONOut.String())
	}
}
