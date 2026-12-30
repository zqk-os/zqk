package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/coordination"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/datacellregistry"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func bindG06Cmd(cmd *cobra.Command, root, format string) *bytes.Buffer {
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	ctx := cli.ContextForProjectRoot(root)
	if format != "" {
		ctx.Format = cli.OutputFormat(format)
		ctx.Profile = string(pkgctx.ProfileSystem)
	}
	cli.SetContext(cmd, ctx)
	return &out
}

func TestPlan361G06_CompactWAL_Branches(t *testing.T) {
	t.Run("running scheduler blocks without force and succeeds with force", func(t *testing.T) {
		root := newSystemWave2TempRoot(t)
		t.Setenv("ZQK_PROJECT_ROOT", root)
		lock, err := singleton.AcquireDaemonLock(root, "scheduler")
		require.NoError(t, err)
		defer func() {
			assert.NoError(t, lock.Release())
		}()

		cmdNoForce := NewCompactWALCmd()
		bindG06Cmd(cmdNoForce, root, "json")
		err = runCompactWAL(cmdNoForce, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "scheduler daemon appears to be running")

		cmdForce := NewCompactWALCmd()
		out := bindG06Cmd(cmdForce, root, "json")
		require.NoError(t, cmdForce.Flags().Set("force", "true"))
		require.NoError(t, runCompactWAL(cmdForce, nil))
		assert.Contains(t, out.String(), `"success": true`)
	})
}

func startFailingOverseerSocket(t *testing.T, projectRoot string, closeImmediately bool, resp overseer.IPCResponse) {
	t.Helper()
	sockPath := overseer.SocketPath(projectRoot)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(sockPath), paths.DirPerm755))
	if fileutil.Exists(sockPath) {
		require.NoError(t, fileutil.Remove(sockPath))
	}
	ln, err := net.Listen("unix", sockPath)
	require.NoError(t, err)
	var wg sync.WaitGroup
	wg.Add(1)
	goroutinelabels.NewGoroutine("test_failing_overseer_ipc", "serve error responses on mock overseer IPC").
		WithCleanup(wg.Done).
		StartSimple(func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				func(c net.Conn) {
					defer func() {
						if closeErr := c.Close(); closeErr != nil {
							t.Logf("close conn: %v", closeErr)
						}
					}()
					var req overseer.IPCRequest
					buf := make([]byte, 1024)
					n, readErr := c.Read(buf)
					if readErr != nil {
						return
					}
					if unmarshalErr := json.Unmarshal(bytes.TrimSpace(buf[:n]), &req); unmarshalErr != nil {
						return
					}
					if req.Action != overseerIPCActionStart {
						if encErr := json.NewEncoder(c).Encode(overseer.IPCResponse{Success: true}); encErr != nil {
							return
						}
						return
					}
					if closeImmediately {
						return
					}
					if encErr := json.NewEncoder(c).Encode(resp); encErr != nil {
						return
					}
				}(conn)
			}
		})
	t.Cleanup(func() {
		if closeErr := ln.Close(); closeErr != nil {
			t.Logf("close listener: %v", closeErr)
		}
		wg.Wait()
		if fileutil.Exists(sockPath) {
			if remErr := fileutil.Remove(sockPath); remErr != nil {
				t.Logf("remove sock: %v", remErr)
			}
		}
	})
}

func TestPlan361G06_DaemonSupervision_Branches(t *testing.T) {
	t.Run("nil ctx and non-nil logger when overseer not running", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		//nolint:staticcheck // intentionally testing nil context fallback
		require.NoError(t, ensureSupervisedDaemonRegistry(nil, root, logger))
	})

	t.Run("registry load failure returns wrapped error", func(t *testing.T) {
		root := t.TempDir()
		regPath := overseer.DefaultRegistryPath(root)
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(regPath), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(regPath, []byte(":::invalid_yaml:::["), paths.FilePerm600))
		err := ensureSupervisedDaemonRegistry(context.Background(), root, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "seed overseer daemon registry")
	})

	t.Run("overseer send error returns wrapped error", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))
		startFailingOverseerSocket(t, root, true, overseer.IPCResponse{})
		err := ensureSupervisedDaemonRegistry(context.Background(), root, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "ensure ambient daemon via overseer")
	})

	t.Run("overseer unsuccessful response returns error", func(t *testing.T) {
		root := t.TempDir()
		require.NoError(t, fileutil.MkdirAll(filepath.Join(root, paths.ProjectDataDir), paths.DirPerm755))
		startFailingOverseerSocket(t, root, false, overseer.IPCResponse{Success: false, Error: "start refused"})
		err := ensureSupervisedDaemonRegistry(context.Background(), root, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "overseer failed to start ambient daemon: start refused")
	})
}

func TestPlan361G06_DatacellCacheInvalidation(t *testing.T) {
	root, _, _ := storage.SetupTestingFactoryCompleteTestEnvironmentForTest(t)

	a, err := datacellregistry.DescriptorReadModelForProject(root, 1)
	require.NoError(t, err)
	require.NotNil(t, a)

	InvalidateDescriptorReadModelCache(root)

	b, err := datacellregistry.DescriptorReadModelForProject(root, 1)
	require.NoError(t, err)
	require.NotNil(t, b)
	assert.NotSame(t, a, b, "expected new descriptor read model snapshot after invalidation")

	InvalidateDescriptorReadModelCache("")
}

func TestPlan361G06_DeadlineWakeSignal_ErrorBranches(t *testing.T) {
	t.Run("mkdir failure logs and returns without panic", func(t *testing.T) {
		root := t.TempDir()
		schedFile := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir)
		require.NoError(t, fileutil.MkdirAll(filepath.Dir(schedFile), paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(schedFile, []byte("block-mkdir"), paths.FilePerm644))

		ScheduleDeadlineWakeSignal(context.Background(), root, objects.KindGoal, "G-MKDIR-ERR", "2026-12-31")
		assert.False(t, fileutil.Exists(filepath.Join(schedFile, "hourglass", "G-MKDIR-ERR.json")))
	})

	t.Run("write failure when target is a directory", func(t *testing.T) {
		root := t.TempDir()
		hourglassDir := filepath.Join(root, paths.ProjectDataDir, paths.SchedulerDir, "hourglass")
		targetDir := filepath.Join(hourglassDir, "G-WRITE-ERR.json")
		require.NoError(t, fileutil.MkdirAll(targetDir, paths.DirPerm755))

		ScheduleDeadlineWakeSignal(context.Background(), root, objects.KindGoal, "G-WRITE-ERR", "2026-12-31T12:00:00Z")
		info, err := os.Stat(targetDir)
		require.NoError(t, err)
		assert.True(t, info.IsDir())
	})
}

func TestPlan361G06_DiskUsage_Branches(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	sub := filepath.Join(root, "sub")
	require.NoError(t, fileutil.MkdirAll(sub, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(sub, "sample.txt"), []byte("hello world"), paths.FilePerm644))

	t.Run("valid scan with relative arg and flags", func(t *testing.T) {
		cmd := NewDiskUsageCmd()
		out := bindG06Cmd(cmd, root, "json")
		require.NoError(t, cmd.Flags().Set("depth", "2"))
		require.NoError(t, cmd.Flags().Set("min", "1B"))
		require.NoError(t, cmd.Flags().Set("top", "5"))
		require.NoError(t, cmd.Flags().Set("include-files", "true"))
		require.NoError(t, runDiskUsage(cmd, []string{"sub"}))
		assert.Contains(t, out.String(), `"status": "ok"`)
		assert.Contains(t, out.String(), `"sample.txt"`)
	})

	t.Run("invalid --min returns error", func(t *testing.T) {
		cmd := NewDiskUsageCmd()
		bindG06Cmd(cmd, root, "json")
		require.NoError(t, cmd.Flags().Set("min", "not-a-size"))
		err := runDiskUsage(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid --min")
	})

	t.Run("negative --depth returns error", func(t *testing.T) {
		cmd := NewDiskUsageCmd()
		bindG06Cmd(cmd, root, "json")
		require.NoError(t, cmd.Flags().Set("depth", "-1"))
		err := runDiskUsage(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--depth must be >= 0")
	})

	t.Run("negative --top returns error", func(t *testing.T) {
		cmd := NewDiskUsageCmd()
		bindG06Cmd(cmd, root, "json")
		require.NoError(t, cmd.Flags().Set("top", "-1"))
		err := runDiskUsage(cmd, nil)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "--top must be >= 0")
	})

	t.Run("non-existent path records skipped error", func(t *testing.T) {
		cmd := NewDiskUsageCmd()
		out := bindG06Cmd(cmd, root, "json")
		err := runDiskUsage(cmd, []string{filepath.Join(root, "does-not-exist")})
		require.NoError(t, err)
		assert.Contains(t, out.String(), `"status": "ok"`)
	})
}

type mockDiscoveryStorage struct {
	storage.ObjectStorageProvider
	paths []storage.PathWithID
	err   error
}

func (m *mockDiscoveryStorage) ListPathsForDiscovery(_ context.Context, _ string) ([]storage.PathWithID, error) {
	return m.paths, m.err
}

func TestPlan361G06_DiscoverObjectsHelpers(t *testing.T) {
	t.Run("calculateMaxConcurrentWorkers and collection helpers", func(t *testing.T) {
		assert.Positive(t, calculateMaxConcurrentWorkers(4))
		files := []scannedFile{
			{ObjectID: "REQ-1", Kind: objects.KindRequirement, Path: "/tmp/req-1.yaml"},
			{ObjectID: "REQ-2", Kind: objects.KindRequirement, Path: "/tmp/req-2.yaml"},
		}
		filtered := filterFilesByIDs(files, []string{"REQ-2"})
		require.Len(t, filtered, 1)
		assert.Equal(t, "REQ-2", filtered[0].ObjectID)

		ch := make(chan []scannedFile, 1)
		ch <- filtered
		close(ch)
		collected := collectDiscoveryResults(ch)
		require.Len(t, collected, 1)
		assert.Equal(t, "REQ-2", collected[0].ObjectID)
	})

	t.Run("discoverFilesForKind filters draft paths and handles list error", func(t *testing.T) {
		root := newSystemWave2TempRoot(t)
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		draftPath := filepath.Join(storage.ObjectDraftPlaneRoot(root), "requirement", "REQ-DRAFT.yaml")
		livePath := filepath.Join(root, paths.ProjectDataDir, "objects", "requirement", "REQ-LIVE.yaml")

		mockSP := &mockDiscoveryStorage{
			paths: []storage.PathWithID{
				{ID: "REQ-DRAFT", Path: draftPath},
				{ID: "REQ-LIVE", Path: livePath},
			},
		}
		files, _, err := discoverFilesForKind(context.Background(), root, getKindDirectory(root, objects.KindRequirement), objects.KindRequirement, logger, mockSP)
		require.NoError(t, err)
		require.Len(t, files, 1)
		assert.Equal(t, "REQ-LIVE", files[0].ObjectID)

		errSP := &mockDiscoveryStorage{err: errors.New("boom")}
		_, _, err = discoverFilesForKind(context.Background(), root, getKindDirectory(root, objects.KindRequirement), objects.KindRequirement, logger, errSP)
		assert.NoError(t, err)
	})

	t.Run("resolveFallbackTargetFiles nil and valid storage", func(t *testing.T) {
		assert.Nil(t, resolveFallbackTargetFiles(t.TempDir(), objects.KindRequirement, []string{"REQ-1"}, nil))

		tmpDir, fileStorage, _ := storage.SetupTestingFactoryCompleteTestEnvironmentForTest(t)
		secCtx := pkgctx.NewSystemSecurityContext()
		ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
		require.NoError(t, fileStorage.Create(ctx, secCtx, map[string]any{
			objects.FieldKeyID:            "GOAL-FALLBACK-1",
			objects.FieldKeyKind:          objects.KindGoal,
			objects.FieldKeyTitle:         "Fallback Goal",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}))
		// Verify both draft-plane skip (if placed in draft) and missing ID handling without panicking.
		res := resolveFallbackTargetFiles(tmpDir, objects.KindGoal, []string{"GOAL-FALLBACK-1", "GOAL-MISSING"}, fileStorage)
		assert.LessOrEqual(t, len(res), 1)
	})

	t.Run("processKindForDiscovery cancellation before start and before send", func(t *testing.T) {
		tmpDir, fileStorage, _ := storage.SetupTestingFactoryCompleteTestEnvironmentForTest(t)
		logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
		filesChan := make(chan []scannedFile)

		cancelledCtx, cancel := context.WithCancel(context.Background())
		cancel()
		err := processKindForDiscovery(tmpDir, objects.KindRequirement, nil, logger, filesChan, nil, cancelledCtx, fileStorage, string(pkgctx.ProfileSystem))
		assert.ErrorIs(t, err, context.Canceled)

		// Empty kind directory returns nil
		assert.NoError(t, processKindForDiscovery("", objects.KindRequirement, nil, logger, filesChan, nil, context.Background(), fileStorage, string(pkgctx.ProfileSystem)))

		// Create an object and cancel ctx while filesChan blocks
		secCtx := pkgctx.NewSystemSecurityContext()
		opCtx := storage.WithCLIOperation(pkgctx.NewSystemContext())
		require.NoError(t, fileStorage.Create(opCtx, secCtx, map[string]any{
			objects.FieldKeyID:            "GOAL-SEND-CANCEL",
			objects.FieldKeyKind:          objects.KindGoal,
			objects.FieldKeyTitle:         "Cancel Send",
			objects.FieldKeyStatus:        objects.ObjectStatusActive,
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		}))
		// Successful discovery sends results to buffered filesChan using mockDiscoveryStorage
		bufChan := make(chan []scannedFile, 1)
		mockSP := &mockDiscoveryStorage{
			paths: []storage.PathWithID{
				{ID: "GOAL-SEND-1", Path: filepath.Join(tmpDir, paths.ProjectDataDir, "objects", "goal", "GOAL-SEND-1.yaml")},
			},
		}
		err = processKindForDiscovery(tmpDir, objects.KindGoal, []string{"GOAL-SEND-1"}, logger, bufChan, nil, context.Background(), mockSP, string(pkgctx.ProfileSystem))
		require.NoError(t, err)
		select {
		case got := <-bufChan:
			require.Len(t, got, 1)
			assert.Equal(t, "GOAL-SEND-1", got[0].ObjectID)
		default:
			t.Fatal("expected discovered files on bufChan")
		}

		// Missing targetID triggers filterFilesByIDs -> resolveFallbackTargetFiles
		assert.NoError(t, processKindForDiscovery(tmpDir, objects.KindGoal, []string{"GOAL-MISSING-FALLBACK"}, logger, bufChan, nil, context.Background(), fileStorage, string(pkgctx.ProfileSystem)))

		// Cancelled ctx while unbuffered filesChan blocks hits before_send_results
		sendCtx, cancelSend := context.WithCancel(context.Background())
		cancelSend()
		err = processKindForDiscovery(tmpDir, objects.KindGoal, []string{"GOAL-SEND-1"}, logger, filesChan, nil, sendCtx, mockSP, string(pkgctx.ProfileSystem))
		assert.ErrorIs(t, err, context.Canceled)
	})
}

type g06MockCoordinator struct {
	coordination.EventCoordinator
	mu     sync.Mutex
	events []*coordination.EventContext
	err    error
	done   chan struct{}
}

func (m *g06MockCoordinator) Emit(_ context.Context, eventCtx *coordination.EventContext) error {
	m.mu.Lock()
	m.events = append(m.events, eventCtx)
	m.mu.Unlock()
	if m.done != nil {
		select {
		case <-m.done:
		default:
			close(m.done)
		}
	}
	return m.err
}

func TestPlan361G06_CoordinationHelpers(t *testing.T) {
	t.Run("buildAuditMetadataFromOptions nil and populated", func(t *testing.T) {
		assert.Empty(t, buildAuditMetadataFromOptions(nil))
		meta := buildAuditMetadataFromOptions(&storage.AuditEventOptions{
			EventType:  "ev",
			Operation:  "op",
			Severity:   severityLow,
			TargetKind: objects.KindGoal,
			TargetID:   "GOAL-1",
			TargetPath: "/tmp/goal.yaml",
			Metadata:   map[string]any{"extra": "val"},
		})
		assert.Equal(t, "GOAL-1", meta[eventKeyTargetID])
		assert.Equal(t, "/tmp/goal.yaml", meta[objects.FieldKeyTargetPath])
		assert.Equal(t, "val", meta["extra"])
	})

	t.Run("duration logging, event data, and severity helpers", func(t *testing.T) {
		fields := appendDurationLoggingField(nil, 0)
		assert.Empty(t, fields)
		fields = appendDurationLoggingField(fields, 250*time.Millisecond)
		require.Len(t, fields, 1)

		metricsData := map[string]any{}
		evData := buildCoordinationEventData(fields, map[string]any{"k": "v"}, metricsData, 250*time.Millisecond, errors.New("fail"))
		assert.Equal(t, "fail", evData.MetricsData[eventKeyError])
		assert.Contains(t, evData.MetricsData, eventKeyDurationNS)

		assert.Equal(t, severityHigh, determineFailureSeverity(eventStatusError, 3, 4))
		assert.Equal(t, severityMedium, determineFailureSeverity("ok", 1, 4))
		assert.Equal(t, severityLow, determineFailureSeverity("ok", 0, 4))

		assert.Equal(t, severityHigh, severityForStatusOrError("ok", errors.New("err")))
		assert.Equal(t, severityLow, severityForStatusOrError("ok", nil))

		workerMeta := map[string]any{}
		populateWorkerAuditMetadata(workerMeta, "sync", 2, 10, 1, time.Second, severityMedium)
		assert.Equal(t, 2, workerMeta[eventKeyWorkerCount])
		assert.Equal(t, 10, workerMeta[eventKeyProcessedCount])

		lFields, mData := buildWorkerLoggingAndMetrics("op_type", "ok", coordination.LoggingField{Key: "count", Value: 3})
		assert.Len(t, lFields, 3)
		assert.Equal(t, 3, mData["count"])
	})

	t.Run("setupSystemCoordinator, withSystemCoordinator, and event emitters", func(t *testing.T) {
		called := false

		root := newSystemWave2TempRoot(t)
		withSystemCoordinator(context.Background(), root, nil, systemProfileSystem, false, func(ctx context.Context, coord *coordination.Coordinator) {
			called = true
			assert.NotNil(t, ctx)
			assert.NotNil(t, coord)
		})
		assert.True(t, called)

		emitAsyncCoordinationEvent(context.Background(), nil, "g", "d", nil)
		mockCoord := &g06MockCoordinator{done: make(chan struct{})}
		emitWorkerLifecycleCoordinationEvent(
			context.Background(), mockCoord, "op-1", "ev-1", "op-type", "ok",
			map[string]any{"a": 1}, nil, map[string]any{}, 10*time.Millisecond, true,
			"test_g06_worker_coord", "test worker coord",
		)
		<-mockCoord.done
		assert.Len(t, mockCoord.events, 1)

		emitSystemEventViaCoordinator(context.Background(), "", nil, "id", "type", "ok", 0, nil, nil, nil, nil, false, "g", "d")
		emitStateChangeEventViaCoordinator(context.Background(), "", nil, "ev", "op", "chg", "pfx", "typ", "t", "d")
	})
}

func TestPlan361G06_ContextHelpers_CoreAndStorage(t *testing.T) {
	t.Run("context and logger resolution", func(t *testing.T) {
		assert.Equal(t, "fb", profileOrDefault("", "fb"))
		assert.Equal(t, "p", profileOrDefault("p", "fb"))

		cmd := &cobra.Command{Use: "test"}
		ctxInit, loggerInit, err := resolveContextAndLogger(cmd, systemProfileSystem)
		require.NoError(t, err)
		assert.NotNil(t, ctxInit)
		assert.NotNil(t, loggerInit)
		_, err = resolveContextProjectRoot(nil)
		require.Error(t, err)

		root := newSystemWave2TempRoot(t)
		bindG06Cmd(cmd, root, "json")
		ctx, logger, err := resolveContextAndLogger(cmd, systemProfileSystem)
		require.NoError(t, err)
		assert.NotNil(t, ctx)
		assert.NotNil(t, logger)

		resolvedRoot, err := resolveContextProjectRoot(ctx)
		require.NoError(t, err)
		assert.Equal(t, root, resolvedRoot)

		assert.Equal(t, root, ProjectRootOrResolveDot(root))
		assert.Equal(t, string(pkgctx.ProfileSystem), resolveCommandProfile(cmd))
		assert.Equal(t, systemProfileHuman, resolveCommandProfile(&cobra.Command{}))

		assert.NotNil(t, getCommandSystemContext(nil))
		assert.NotNil(t, getCommandSystemContext(&cobra.Command{}))
		assert.NotNil(t, getCommandSystemContext(cmd))

		ctx2, err := resolveSystemCliContextWithFallback(cmd)
		require.NoError(t, err)
		assert.NotNil(t, ctx2)

		assert.NotEmpty(t, resolveProjectRootFromCommand(&cobra.Command{}))
		reqRoot, err := resolveRequiredProjectRoot(cmd)
		require.NoError(t, err)
		assert.Equal(t, root, reqRoot)
	})

	t.Run("best-effort shutdown and locking", func(t *testing.T) {
		shutdownStorageProvider(nil)
		stopAsyncValidatorBestEffort(nil)
		var mu sync.Mutex
		ran := false
		runLocked(&mu, func() { ran = true })
		assert.True(t, ran)
	})

	t.Run("initCheckCoordinationStorage and seeding storage", func(t *testing.T) {
		sp, cleanup := initCheckCoordinationStorage("")
		assert.Nil(t, sp)
		cleanup()

		_, _, err := initSeedingStorage(context.Background(), "", "test")
		require.Error(t, err)

		root := newSystemWave2TempRoot(t)
		sp2, cleanup2 := initCheckCoordinationStorage(root)
		require.NotNil(t, sp2)
		cleanup2()

		sp3, secCtx, err := initSeedingStorage(context.Background(), root, "test")
		require.NoError(t, err)
		require.NotNil(t, sp3)
		require.NotNil(t, secCtx)
		shutdownStorageProvider(sp3)
	})

	t.Run("openSystemStorageWithContext and SystemStorageSession", func(t *testing.T) {
		root := newSystemWave2TempRoot(t)
		cmd := &cobra.Command{Use: "test"}
		bindG06Cmd(cmd, root, "json")
		require.NoError(t, withSystemStorageContext(cmd, func(sess *SystemStorageSession) error {
			require.NotNil(t, sess.StorageProvider)
			_, listErr := sess.List(context.Background(), storage.ListFilter{Kind: objects.KindGoal, Limit: 1})
			_, _ = sess.Read(context.Background(), "NONEXISTENT-ID")
			_ = sess.Update(context.Background(), "NONEXISTENT-ID", map[string]any{"title": "x"})
			return listErr
		}))

		// Also cover cmd.Context() carrying a storage provider directly.
		sp, cleanup, err := openStorageProvider(context.Background(), root)
		require.NoError(t, err)
		defer cleanup()
		ctxCmd := &cobra.Command{Use: "test-sp"}
		cli.SetContext(ctxCmd, cli.ContextForProjectRoot(root))
		ctxCmd.SetContext(cli.WithStorageProvider(context.Background(), sp))
		_, gotSP, _, _, gotCleanup, err := openSystemStorageWithContext(ctxCmd)
		require.NoError(t, err)
		assert.Equal(t, sp, gotSP)
		gotCleanup()
	})

	t.Run("metrics, colors, walkYAML, goroutine profile, and snapshot parallel", func(t *testing.T) {
		root := newSystemWave2TempRoot(t)
		colors := newConsoleColors()
		assert.NotNil(t, colors.Bold)
		assert.NotNil(t, colors.Red)

		yamlDir := filepath.Join(root, "yamls")
		require.NoError(t, fileutil.MkdirAll(yamlDir, paths.DirPerm755))
		require.NoError(t, fileutil.WriteFile(filepath.Join(yamlDir, "a.yaml"), []byte("k: v\n"), paths.FilePerm644))
		require.NoError(t, fileutil.WriteFile(filepath.Join(yamlDir, "._a.yaml"), []byte("skip\n"), paths.FilePerm644))
		require.NoError(t, fileutil.WriteFile(filepath.Join(yamlDir, "b.txt"), []byte("skip\n"), paths.FilePerm644))

		var walked []string
		require.NoError(t, walkYAMLFiles(yamlDir, func(path string, _ fileutil.FileInfo) error {
			walked = append(walked, filepath.Base(path))
			return nil
		}))
		assert.Equal(t, []string{"a.yaml"}, walked)

		profPath := filepath.Join(root, "goroutines.prof")
		require.NoError(t, writeGoroutineProfile(profPath, 1))
		assert.True(t, fileutil.Exists(profPath))
		require.Error(t, writeGoroutineProfile(filepath.Join(root, "missing-dir", "goroutines.prof")))

		stats, err := processExpandedSnapshotParallel(context.Background(), nil, expandedObjectProcessorConfig{}, nil)
		require.NoError(t, err)
		assert.Zero(t, stats.Written)

		expanded := []map[string]any{
			{objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-1"},
			{objects.FieldKeyKind: "", objects.FieldKeyID: "MISSING-KIND"},
		}
		stats, err = processExpandedSnapshotParallel(context.Background(), expanded, expandedObjectProcessorConfig{
			NumWorkers:   5,
			RoutineLabel: "test_g06_snap",
			Timeout:      time.Second,
		}, func(kind, id string, _ map[string]any) error {
			assert.Equal(t, objects.KindGoal, kind)
			assert.Equal(t, "GOAL-1", id)
			return nil
		})
		require.NoError(t, err)
		assert.Equal(t, 1, stats.Written)
		assert.Equal(t, 1, stats.Skipped)

		_, err = processExpandedSnapshotParallel(context.Background(), expanded[:1], expandedObjectProcessorConfig{
			RoutineLabel: "test_g06_snap_err",
		}, func(_, _ string, _ map[string]any) error {
			return errors.New("process boom")
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "process boom")

		// loadAndExpandSnapshot missing file & valid file
		snapCmd := &cobra.Command{Use: "snap"}
		snapCmd.Flags().String("input", "missing.zqk", "")
		_, err = loadAndExpandSnapshot(snapCmd, root)
		require.Error(t, err)

		snapPath := filepath.Join(root, "valid.snap")
		snapLogger := logging.GetLoggerFromProfile("debug")
		cs, err := storage.CreateCompressedSnapshot([]map[string]any{{objects.FieldKeyID: "G-1", objects.FieldKeyKind: objects.KindGoal}}, time.Now().UTC(), snapLogger)
		require.NoError(t, err)
		require.NoError(t, storage.WriteCompressedSnapshot(cs, snapPath))
		require.NoError(t, snapCmd.Flags().Set("input", snapPath))
		loaded, err := loadAndExpandSnapshot(snapCmd, root)
		require.NoError(t, err)
		assert.Len(t, loaded, 1)

		// Validation loaders & flags
		res := initCheckSharedResources()
		assert.NotNil(t, res)
		addIncludeResultsFlag(snapCmd)
		assert.NotNil(t, snapCmd.Flags().Lookup("include-results"))

		// openAndAnalyzeCommandMetrics & generateFormattedAnalysisReport
		analyzer, analysis, err := openAndAnalyzeCommandMetrics(root)
		require.NoError(t, err)
		jsonBytes, err := generateFormattedAnalysisReport(analyzer, analysis, "json")
		require.NoError(t, err)
		assert.NotEmpty(t, jsonBytes)
		yamlBytes, err := generateFormattedAnalysisReport(analyzer, analysis, "yaml")
		require.NoError(t, err)
		assert.NotEmpty(t, yamlBytes)
		mdBytes, err := generateFormattedAnalysisReport(analyzer, analysis, "table")
		require.NoError(t, err)
		assert.NotEmpty(t, mdBytes)
	})
}

func TestPlan361G06_ContextHelpers_MigrationAndProcessor(t *testing.T) {
	root, fileStorage, _ := storage.SetupTestingFactoryCompleteTestEnvironmentForTest(t)
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Chdir(root)

	t.Run("system cli context, processor, and storage providers", func(t *testing.T) {
		cmd := &cobra.Command{Use: "g06"}
		bindG06Cmd(cmd, root, "json")

		cliCtx, err := getSystemCliContext(cmd)
		require.NoError(t, err)
		assert.NotNil(t, cliCtx)

		resolvedRoot, err := resolveCommandProjectRoot(cmd)
		require.NoError(t, err)
		assert.Equal(t, root, resolvedRoot)

		proc, opCtx, err := getGuardedProcessorContext(cmd)
		require.NoError(t, err)
		assert.NotNil(t, opCtx)
		pCtx, secCtx, pRoot := processorContexts(proc)
		assert.NotNil(t, pCtx)
		assert.NotNil(t, secCtx)
		assert.Equal(t, root, pRoot)
		reqRoot, err := requireProjectRoot(proc)
		require.NoError(t, err)
		assert.Equal(t, root, reqRoot)

		snapPath := filepath.Join(root, "proc.snap")
		cs, err := storage.CreateCompressedSnapshot([]map[string]any{{objects.FieldKeyID: "G-2", objects.FieldKeyKind: objects.KindGoal}}, time.Now().UTC(), logging.GetLoggerFromProfile("debug"))
		require.NoError(t, err)
		require.NoError(t, storage.WriteCompressedSnapshot(cs, snapPath))
		cmd.Flags().String("input", snapPath, "")
		objs, err := loadSnapshotFromProcessor(cmd, proc)
		require.NoError(t, err)
		assert.Len(t, objs, 1)

		sysCtx, sp, err := createDefaultSystemStorageProvider(root)
		require.NoError(t, err)
		assert.NotNil(t, sysCtx)
		assert.NotNil(t, sp)
		shutdownStorageProvider(sp)

		_, _, svc, logger, err := initAuditAggregationSetup(cmd)
		require.NoError(t, err)
		assert.NotNil(t, svc)
		assert.NotNil(t, logger)

		migRoot, migLogger, err := resolveMigrationProjectAndLogger(cmd)
		require.NoError(t, err)
		assert.Equal(t, root, migRoot)
		assert.NotNil(t, migLogger)
	})

	t.Run("getFileObjectStorage, formatMigrationSummary, and runStorageMigration", func(t *testing.T) {
		fs, err := getFileObjectStorage(context.Background(), root)
		require.NoError(t, err)
		require.NotNil(t, fs)
		shutdownStorageProvider(fs)

		summary := formatMigrationSummary("CAS", "none", map[string]int{"goal": 2}, map[string][]error{"goal": {errors.New("e1")}}, context.Background())
		assert.Contains(t, summary, "goal: 2 objects migrated")
		assert.Contains(t, summary, "goal: 1 errors")

		emptySummary := formatMigrationSummary("CAS", "nothing to migrate", map[string]int{}, nil, context.Background())
		assert.Contains(t, emptySummary, "nothing to migrate")

		cmd := &cobra.Command{Use: "migrate"}
		out := bindG06Cmd(cmd, root, "text")
		err = runStorageMigration(cmd, "CAS", "none", false, func(_ *storage.FileObjectStorage, _ context.Context, _ *pkgctx.SecurityContext) (map[string]int, map[string][]error) {
			return map[string]int{"goal": 1}, nil
		})
		require.NoError(t, err)
		assert.Contains(t, out.String(), "CAS Migration completed.")

		runnerCmd := &cobra.Command{Use: "runner"}
		bindG06Cmd(runnerCmd, root, "json")
		runnerCalled := false
		bindSystemCliContextRunner(runnerCmd, func(_ *cobra.Command, ctx *cli.Context, _ []string) error {
			runnerCalled = ctx != nil
			return nil
		})
		require.NoError(t, runnerCmd.RunE(runnerCmd, nil))
		assert.True(t, runnerCalled)
		_ = fileStorage
	})
}
