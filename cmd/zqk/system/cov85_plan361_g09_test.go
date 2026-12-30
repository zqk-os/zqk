package system

import (
	stdcontext "context"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type g09MockCoordinator struct {
	emitted []*coordination.EventContext
	emitErr error
}

func (m *g09MockCoordinator) Emit(_ stdcontext.Context, eventCtx *coordination.EventContext) error {
	m.emitted = append(m.emitted, eventCtx)
	return m.emitErr
}

func (m *g09MockCoordinator) Subscribe(_ coordination.OperationalEventSubscriber) string {
	return "g09-sub"
}

func (m *g09MockCoordinator) Unsubscribe(_ string) {}

func TestPlan361G09_MigrateAuditStreamCmd(t *testing.T) {
	cmd := NewMigrateAuditStreamCmd()
	require.Equal(t, "migrate-audit-stream", cmd.Use)
	require.NotNil(t, cmd.Args)

	// 1. Empty project root: no legacy data, returns nil.
	root := t.TempDir()
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	require.NoError(t, runMigrateAuditStream(cmd, nil))

	// 2. Legacy audit stream segment present: migrated to canonical path.
	legacyDir := filepath.Join(root, paths.ProjectDataDir, paths.AuditStreamsDir)
	require.NoError(t, fileutil.MkdirAll(legacyDir, paths.DirPerm755))
	legacyFile := filepath.Join(legacyDir, "audit_stream_2026-03-03.jsonl")
	require.NoError(t, fileutil.WriteFile(legacyFile, []byte(`{"id":"AUD-1"}`+"\n"), paths.FilePerm644))

	require.NoError(t, runMigrateAuditStream(cmd, nil))
	canonicalFile := filepath.Join(root, paths.ProjectDataDir, paths.StreamsDir, "audit_event", "2026-03-03_stream.json")
	assert.True(t, fileutil.Exists(canonicalFile), "expected migrated file at %s", canonicalFile)

	// 3. Error path: .zqk/audit_streams is a regular file, so ReadDir fails.
	badRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(badRoot, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(badRoot, paths.ProjectDataDir, paths.AuditStreamsDir), []byte("not a dir"), paths.FilePerm644))
	badCmd := NewMigrateAuditStreamCmd()
	cli.SetContext(badCmd, cli.ContextForProjectRoot(badRoot))
	err := runMigrateAuditStream(badCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "migrate audit stream")
}

func TestPlan361G09_IDQueueCoordination_EmitAndErrorPaths(t *testing.T) {
	t.Cleanup(func() { coordination.ResetGlobalCoordinator() })

	mock := &g09MockCoordinator{}
	coordination.SetGlobalCoordinator(mock)

	ctx := stdcontext.Background()
	emitIDQueueEventViaCoordinator(ctx, "enqueue", "id_queued", "success", nil)
	require.Len(t, mock.emitted, 1)
	ev := mock.emitted[0]
	assert.Equal(t, operationIDIDQueueManager, ev.OperationID)
	assert.True(t, ev.EmitLogging)
	assert.True(t, ev.EmitAudit)
	assert.True(t, ev.EmitMetrics)
	assert.False(t, ev.EmitOperational)
	_, hasErrMetric := ev.EventData.MetricsData[eventKeyError]
	assert.False(t, hasErrMetric)

	emitIDQueueEventViaCoordinator(ctx, "dequeue", "id_failed", "error", errors.New("queue full"))
	require.Len(t, mock.emitted, 2)
	errEv := mock.emitted[1]
	assert.Equal(t, "queue full", errEv.EventData.AuditMetadata[eventKeyError])
	assert.Equal(t, true, errEv.EventData.MetricsData[eventKeyError])

	mock.emitErr = errors.New("emit failed")
	emitIDQueueEventViaCoordinator(ctx, "flush", "id_flushed", "error", nil)
	require.Len(t, mock.emitted, 3)
}

func TestPlan361G09_HostDaemons_ProductCLIAndSchedulerAndLogReport(t *testing.T) {
	root := t.TempDir()

	// Fallback to os.Executable when ZQK_BIN is unset and root has no bin.
	t.Setenv(zqkenv.Bin().Name(), "")
	t.Setenv(zqkenv.StableBinaryPath().Name(), "")
	gotCLI := productCLI(root)
	assert.NotEmpty(t, gotCLI)

	// Fake executable script via ZQK_BIN.
	okScript := filepath.Join(root, "fake-zqk-ok.sh")
	require.NoError(t, fileutil.WriteFile(okScript, []byte("#!/bin/sh\nexit 0\n"), 0o755))
	t.Setenv(zqkenv.Bin().Name(), okScript)
	assert.Equal(t, okScript, productCLI(root))

	out, err := schedulerServiceOutput(okScript, "start", root)
	require.NoError(t, err)
	assert.Empty(t, out)

	failScript := filepath.Join(root, "fake-zqk-fail.sh")
	require.NoError(t, fileutil.WriteFile(failScript, []byte("#!/bin/sh\necho boom\nexit 1\n"), 0o755))
	failOut, failErr := schedulerServiceOutput(failScript, "start", root)
	require.Error(t, failErr)
	assert.Contains(t, string(failOut), "boom")

	logger := logging.GetLoggerFromProfile(systemProfileHuman)
	units := defaultHostDaemons(root, logger)
	require.Len(t, units, 2)
	require.Equal(t, hostDaemonIDScheduler, units[0].ID)
	require.NoError(t, units[0].Start(root))
	require.NoError(t, units[0].Stop(root))

	// Cover install/start error logging path in scheduler unit.
	t.Setenv(zqkenv.Bin().Name(), failScript)
	failUnits := defaultHostDaemons(root, logger)
	require.Error(t, failUnits[0].Start(root))

	require.Equal(t, hostDaemonIDAmbient, units[1].ID)
	if startErr := units[1].Start(root); startErr != nil {
		t.Logf("ambient Start returned expected error in test env: %v", startErr)
	}
	if stopErr := units[1].Stop(root); stopErr != nil {
		t.Logf("ambient Stop returned expected non-running error: %v", stopErr)
	}

	logHostDaemonReport(logger, "start", hostDaemonReport{
		Started: []string{hostDaemonIDScheduler},
		Skipped: []string{hostDaemonIDAmbient},
		Stopped: []string{hostDaemonIDScheduler},
		Errors:  map[string]error{"test": errors.New("sample err")},
	})
}

func TestPlan361G09_VerifyMaintenanceJobsPresent(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileHuman)

	// 1. Zero scheduler_job objects -> returns error.
	emptyRoot := t.TempDir()
	jobsDir := filepath.Join(emptyRoot, paths.ProcessDir, objects.GetDirectoryFromKind(objects.KindSchedulerJob))
	require.NoError(t, fileutil.MkdirAll(jobsDir, paths.DirPerm755))
	err := verifyMaintenanceJobsPresent(emptyRoot, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "zero scheduler_job objects")

	// 2. One scheduler_job present -> succeeds and logs.
	jobContent := `id: SCH-G09-TEST-001
kind: scheduler_job
schema_version: 2.0.0
namespace_id: zqk:kernel
title: Test retention job
status: active
schedule: "0 * * * *"
command: zqk system check
`
	require.NoError(t, fileutil.WriteFile(filepath.Join(jobsDir, "SCH-G09-TEST-001.yaml"), []byte(jobContent), paths.FilePerm644))
	require.NoError(t, verifyMaintenanceJobsPresent(emptyRoot, logger))

	// 3. Invalid projectRoot (regular file) -> returns storage factory error.
	fileRoot := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, fileutil.WriteFile(fileRoot, []byte("x"), paths.FilePerm644))
	require.Error(t, verifyMaintenanceJobsPresent(fileRoot, logger))
}

func TestPlan361G09_HealthDigest_RemainingBranches(t *testing.T) {
	// 1. runSystemHealthDigest (non-WithNow wrapper) on temp root.
	root := t.TempDir()
	cmd := NewHealthDigestCmd()
	var buf strings.Builder
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetContext(pkgctx.WithCommandOutputWriter(stdcontext.Background(), &buf))
	require.NoError(t, runSystemHealthDigest(cmd, nil))
	assert.Contains(t, buf.String(), "Workspace Health Digest")

	// 2. validateMinAlignmentScore edge cases.
	for _, bad := range []float64{math.NaN(), math.Inf(1), -0.5, 100.5} {
		require.Error(t, validateMinAlignmentScore(bad))
	}
	require.NoError(t, validateMinAlignmentScore(0))
	require.NoError(t, validateMinAlignmentScore(100))

	// 4. evaluateHealthDigestGates nil digest.
	require.NoError(t, evaluateHealthDigestGates(nil, true, 90))

	// 5. parseHealthDigestSince week suffix and overflow branches.
	dur, err := parseHealthDigestSince("2w")
	require.NoError(t, err)
	assert.Equal(t, 14*24*time.Hour, dur)

	for _, bad := range []string{"999999999d", "999999999w", "0w", "-1w", "badw"} {
		_, parseErr := parseHealthDigestSince(bad)
		require.Error(t, parseErr, "expected error for %q", bad)
	}
}

func TestPlan361G09_InitIsolation_ForceOverwrite(t *testing.T) {
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(systemProfileHuman)

	require.NoError(t, writeRootIsolationFiles(root, false, logger))
	zqkCfg := filepath.Join(root, paths.ConfigDir, paths.ZqkConfigFileName)
	holdPath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "remote_hold.json")

	// Overwrite with sentinel content and verify force=true restores canonical files.
	require.NoError(t, fileutil.WriteFile(zqkCfg, []byte("custom: true\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(holdPath, []byte(`{"hold":false}`), paths.FilePerm644))

	require.NoError(t, writeRootIsolationFiles(root, true, logger))
	cfgBytes, err := fileutil.ReadFile(zqkCfg)
	require.NoError(t, err)
	assert.Contains(t, string(cfgBytes), "storage_mode")

	holdBytes, err := fileutil.ReadFile(holdPath)
	require.NoError(t, err)
	assert.Contains(t, string(holdBytes), `"hold": true`)

	// Error path: projectRoot is a regular file.
	fileRoot := filepath.Join(t.TempDir(), "file-root")
	require.NoError(t, fileutil.WriteFile(fileRoot, []byte("x"), paths.FilePerm644))
	require.Error(t, writeRootIsolationFiles(fileRoot, false, logger))

	// Error paths when target files are directories (warn-and-continue branches).
	dirConflictRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dirConflictRoot, paths.ConfigDir, paths.ZqkConfigFileName), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dirConflictRoot, paths.ConfigDir, paths.ZqkLocalConfigFileName), paths.DirPerm755))
	require.NoError(t, fileutil.MkdirAll(filepath.Join(dirConflictRoot, paths.ProjectDataDir, paths.StateDir, "remote_hold.json"), paths.DirPerm755))
	require.NoError(t, writeRootIsolationFiles(dirConflictRoot, true, logger))
}

func TestPlan361G09_InitStarterGraph_SeedIdempotentAndWhatsNextLite(t *testing.T) {
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(systemProfileHuman)

	require.NoError(t, seedStarterKernelGraph(root, logger))
	// Second call must be idempotent.
	require.NoError(t, seedStarterKernelGraph(root, logger))

	litePath := filepath.Join(root, paths.ProjectDataDir, paths.StateDir, "whats_next_lite.json")
	data, err := fileutil.ReadFile(litePath)
	require.NoError(t, err)
	assert.Contains(t, string(data), "PRI-STARTER-COMMUNITY-001")

	// Empty starter view branch (withStarter=false) and idempotent no-op when already present.
	rootNoStarter := t.TempDir()
	writeInitialWhatsNextLiteView(rootNoStarter, false)
	liteNoStarter := filepath.Join(rootNoStarter, paths.ProjectDataDir, paths.StateDir, "whats_next_lite.json")
	noStarterData, err := fileutil.ReadFile(liteNoStarter)
	require.NoError(t, err)
	assert.NotContains(t, string(noStarterData), "PRI-STARTER-COMMUNITY-001")

	// Calling again when file exists must preserve existing content.
	require.NoError(t, fileutil.WriteFile(liteNoStarter, []byte(`{"kept":true}`), paths.FilePerm644))
	writeInitialWhatsNextLiteView(rootNoStarter, true)
	keptData, err := fileutil.ReadFile(liteNoStarter)
	require.NoError(t, err)
	assert.Equal(t, `{"kept":true}`, string(keptData))
}

func TestPlan361G09_InitSnapshotHelpers_CorePaths(t *testing.T) {
	logger := logging.GetLoggerFromProfile(systemProfileHuman)
	root := t.TempDir()

	// 1. validateSnapshotFile
	require.Error(t, validateSnapshotFile(filepath.Join(root, "missing.json")))
	snapFile := filepath.Join(root, "snap.json")
	require.NoError(t, fileutil.WriteFile(snapFile, []byte("{}"), paths.FilePerm644))
	require.NoError(t, validateSnapshotFile(snapFile))

	// 2. unsetTestRoot
	t.Setenv(zqkenv.TestRoot().Name(), "/tmp/fake-test-root")
	restore := unsetTestRoot()
	assert.Empty(t, os.Getenv(zqkenv.TestRoot().Name()))
	restore()
	assert.Equal(t, "/tmp/fake-test-root", os.Getenv(zqkenv.TestRoot().Name()))

	// 3. setupSnapshotProjectDirectories & handleWipeMode
	require.NoError(t, handleWipeMode(root, false, false, logger))
	require.NoError(t, setupSnapshotProjectDirectories(root, false))
	require.Error(t, handleWipeMode(root, true, false, logger))
	require.NoError(t, handleWipeMode(root, true, true, logger))

	// 4. findOriginalProjectRootFromSnapshotPath & findOriginalProjectRoot
	scenarioSnap := filepath.Join(root, "test-scenarios", "s1", "snap.json")
	assert.Equal(t, root, findOriginalProjectRootFromSnapshotPath(scenarioSnap))
	foundRoot, err := findOriginalProjectRoot(scenarioSnap, logger)
	require.NoError(t, err)
	assert.Equal(t, root, foundRoot)

	// 5. Seed an object and test convertJSONSnapshotToObjects & compressed snapshot helpers.
	goalDir := filepath.Join(root, paths.ProcessDir, objects.GetDirectoryFromKind(objects.KindGoal))
	goalRel := filepath.Join(paths.ProcessDir, objects.GetDirectoryFromKind(objects.KindGoal), "GOAL-G09-SNAP.yaml")
	goalYAML := "id: GOAL-G09-SNAP\nkind: goal\ntitle: Snapshot Goal\nstatus: active\n"
	require.NoError(t, fileutil.MkdirAll(goalDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, goalRel), []byte(goalYAML), paths.FilePerm644))

	// Extra YAML file not indexed by ID (tests filePath fallback).
	fallbackRel := filepath.Join("extra", "GOAL-G09-FALLBACK.yaml")
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, "extra"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, fallbackRel), []byte("title: Fallback\n"), paths.FilePerm644))

	jsonSnap := &CheckSnapshot{
		Metadata: CheckSnapshotMetadata{ProjectRoot: root},
		Results: []CheckResult{
			{ObjectID: "GOAL-G09-SNAP", ObjectKind: objects.KindGoal, FilePath: goalRel},
			{ObjectID: "GOAL-G09-FALLBACK", ObjectKind: objects.KindGoal, FilePath: fallbackRel},
			{ObjectID: "GOAL-G09-MISSING", ObjectKind: objects.KindGoal},
		},
	}
	objs, err := convertJSONSnapshotToObjects(jsonSnap, logger)
	require.NoError(t, err)
	require.Len(t, objs, 2)
	assert.Equal(t, "GOAL-G09-FALLBACK", objs[1][objects.FieldKeyID])
	assert.Equal(t, objects.KindGoal, objs[1][objects.FieldKeyKind])

	// 6. Compressed snapshot round-trip: CreateCompressedSnapshot -> WriteCompressedSnapshot -> loadCompressedSnapshot -> convertCompressedSnapshotToObjects
	rawResults := []map[string]any{
		{"object_id": "GOAL-G09-SNAP", objects.FieldKeyObjectKind: objects.KindGoal, objects.FieldKeyFilePath: goalRel},
		{"object_id": "", objects.FieldKeyObjectKind: ""},
	}
	cs, err := storage.CreateCompressedSnapshot(rawResults, time.Now().UTC(), logger)
	require.NoError(t, err)
	csPath := filepath.Join(root, "snapshot.csnap")
	require.NoError(t, storage.WriteCompressedSnapshot(cs, csPath))

	expanded, err := loadCompressedSnapshot(csPath, logger)
	require.NoError(t, err)
	converted, err := convertCompressedSnapshotToObjects(expanded, root, logger)
	require.NoError(t, err)
	require.Len(t, converted, 1)
	assert.Equal(t, "GOAL-G09-SNAP", converted[0][objects.FieldKeyID])

	// Sanity check JSON marshaling of CheckSnapshot.
	_, mErr := json.Marshal(jsonSnap)
	require.NoError(t, mErr)

	// 7. Error & fallback paths: missing project_root, invalid YAML, missing file, bad csnap, findOriginalProjectRoot error.
	_, emptyRootErr := convertJSONSnapshotToObjects(&CheckSnapshot{}, logger)
	require.Error(t, emptyRootErr)

	badYAMLRel := filepath.Join("extra", "BAD.yaml")
	require.NoError(t, fileutil.WriteFile(filepath.Join(root, badYAMLRel), []byte(":::not-yaml\n\t["), paths.FilePerm644))
	_, _, secCtx, initErr := initOriginalProjectStorage(root)
	require.NoError(t, initErr)
	ctx, sp, _, spErr := initOriginalProjectStorage(root)
	require.NoError(t, spErr)
	_, badYAMLErr := readObjectFromOriginalProject(ctx, sp, secCtx, "BAD-1", badYAMLRel, root, logger)
	require.Error(t, badYAMLErr)
	_, missingFileErr := readObjectFromOriginalProject(ctx, sp, secCtx, "MISS-1", "extra/missing.yaml", root, logger)
	require.Error(t, missingFileErr)

	badCSnap := filepath.Join(root, "bad.csnap")
	require.NoError(t, fileutil.WriteFile(badCSnap, []byte("not-compressed"), paths.FilePerm644))
	_, badCSnapErr := loadCompressedSnapshot(badCSnap, logger)
	require.Error(t, badCSnapErr)

	origDir, wdErr := fileutil.Getwd()
	require.NoError(t, wdErr)
	t.Cleanup(func() {
		if chErr := fileutil.Chdir(origDir); chErr != nil {
			t.Errorf("restore cwd: %v", chErr)
		}
	})
	emptyDir := t.TempDir()
	require.NoError(t, fileutil.Chdir(emptyDir))
	_, noProjErr := findOriginalProjectRoot(filepath.Join(emptyDir, "snap.json"), logger)
	require.Error(t, noProjErr)
}
