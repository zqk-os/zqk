package swarm

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/bootstrap"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/swarm/pack"
	"github.com/zqk-os/zqk/pkg/swarminit"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/testutil"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type swarmBoundaryFailWriter struct {
	err error
}

func (w swarmBoundaryFailWriter) Write(_ []byte) (int, error) {
	return 0, w.err
}

func TestSwarmBoundary_TUIPortAndStatusErrors(t *testing.T) {
	t.Parallel()

	port := NewTUIPort()
	require.NotNil(t, port)

	mock := newCycle93MockStorage(nil)
	mock.listFn = func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
		return &storage.QueryResult{}, nil
	}
	mock.countFn = func(context.Context, *pkgctx.SecurityContext, storage.ListFilter) (int, error) {
		return 1, nil
	}
	payload, err := port.BuildSwarmStatus(context.Background(), mock, pkgctx.NewSystemSecurityContext())
	require.NoError(t, err)
	require.Contains(t, payload, "swarm")

	// runSwarmStatus error path when BuildSwarmStatus fails
	failStore := newCycle93MockStorage(nil)
	failStore.listFn = func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
		return nil, errors.New("status list boom")
	}
	cmd := NewStatusCmd()
	root := t.TempDir()
	cmd.SetContext(cli.WithStorageProvider(pkgctx.NewSystemContext(), failStore))
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	err = runSwarmStatus(cmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "status list boom")

	// summarizeSwarmUsage with unreadable usage ledger (directory at ledger file path)
	badLedgerRoot := t.TempDir()
	require.NoError(t, fileutil.EnsureDir(paths.LLMUsageLedgerPath(badLedgerRoot)))
	fs, err := storage.GetGlobalStorageProviderCache().GetOrCreate(context.Background(), badLedgerRoot)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, badLedgerRoot, fs)
	summary := summarizeSwarmUsage(fs)
	assert.Equal(t, 0, summary.TotalRuns)
}

func TestSwarmBoundary_DispatchAndSpawnErrorPaths(t *testing.T) {
	t.Run("dispatch_missing_flags_and_missing_root", func(t *testing.T) {
		bare := &cobra.Command{Use: "bare-dispatch"}
		require.Error(t, runDispatch(bare, nil))

		emptyDir := t.TempDir()
		origWd, err := fileutil.Getwd()
		require.NoError(t, err)
		defer func() { assert.NoError(t, fileutil.Chdir(origWd)) }()
		require.NoError(t, fileutil.Chdir(emptyDir))
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", "")

		cmd := NewDispatchCmd()
		cmd.SetContext(context.Background())
		err = cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "project root not found")
	})

	t.Run("spawn_missing_flags_unknown_config_and_empty_root_env", func(t *testing.T) {
		root := setupTestProjectRoot(t)

		bare := &cobra.Command{Use: "bare-spawn"}
		bare.SetContext(pkgctx.NewSystemContext())
		cli.SetContext(bare, cli.ContextForProjectRoot(root))
		require.Error(t, runSpawn(bare, nil))

		cmdMissing := NewSpawnCmd()
		cmdMissing.SetArgs([]string{"--team-config", "TCFG-NONEXISTENT-277"})
		cmdMissing.SetContext(pkgctx.NewSystemContext())
		cli.SetContext(cmdMissing, cli.ContextForProjectRoot(root))
		err := cmdMissing.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "swarm spawn failed")

		// resolveSwarmExecEnv fallback when proc.ProjectRoot() == ""
		cmdEmpty := NewSpawnCmd()
		cmdEmpty.SetContext(pkgctx.NewSystemContext())
		cli.SetContext(cmdEmpty, cli.ContextForProjectRoot(""))
		proc, err := cli.NewProcessor(cmdEmpty)
		require.NoError(t, err)
		env := resolveSwarmExecEnv(proc)
		assert.Equal(t, root, env.root)
		assert.NotNil(t, env.sec)
	})
}

func TestSwarmBoundary_HeartbeatOrphansFormatErrorAndLoopError(t *testing.T) {
	root := setupTestProjectRoot(t)

	// 4 orphan BLIs exercise >3 displayLimit truncation in onPulse
	orphanStore := newCycle93MockStorage(nil)
	orphanStore.listFn = func(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, f storage.ListFilter) (*storage.QueryResult, error) {
		if f.Kind == objects.KindBacklogItem {
			return &storage.QueryResult{
				Objects: []map[string]any{
					{objects.FieldKeyID: "BLI-ORPHAN-1", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: objects.ObjectStatusPlanned},
					{objects.FieldKeyID: "BLI-ORPHAN-2", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: objects.ObjectStatusPlanned},
					{objects.FieldKeyID: "BLI-ORPHAN-3", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: objects.ObjectStatusPlanned},
					{objects.FieldKeyID: "BLI-ORPHAN-4", objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyStatus: objects.ObjectStatusPlanned},
				},
			}, nil
		}
		return &storage.QueryResult{}, nil
	}

	var out bytes.Buffer
	cmdOrphan := NewHeartbeatCmd()
	cmdOrphan.SetArgs([]string{"--once"})
	ctxOrphan := cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &out), orphanStore)
	cmdOrphan.SetContext(ctxOrphan)
	cmdOrphan.SetOut(&out)
	cli.SetContext(cmdOrphan, cli.ContextForProjectRoot(root))
	require.NoError(t, cmdOrphan.Execute())
	assert.Contains(t, out.String(), "Orphan alerts (4):")

	// JSON format output write error logs warning without failing pulse
	cmdFmtErr := NewHeartbeatCmd()
	cmdFmtErr.SetArgs([]string{"--once", "-f", "json"})
	ctxFmtErr := cli.WithStorageProvider(
		pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), swarmBoundaryFailWriter{err: errors.New("write boom")}),
		orphanStore,
	)
	cmdFmtErr.SetContext(ctxFmtErr)
	cli.SetContext(cmdFmtErr, cli.ContextForProjectRoot(root))
	require.NoError(t, cmdFmtErr.Execute())

	// Continuous loop with pre-canceled context returns wrapped error
	canceledCtx, cancel := context.WithCancel(pkgctx.NewSystemContext())
	cancel()
	cmdLoopErr := NewHeartbeatCmd()
	cmdLoopErr.SetArgs([]string{"--once=false", "--cadence", "10ms"})
	cmdLoopErr.SetContext(cli.WithStorageProvider(canceledCtx, orphanStore))
	cmdLoopErr.SetOut(&bytes.Buffer{})
	cli.SetContext(cmdLoopErr, cli.ContextForProjectRoot(root))
	err := cmdLoopErr.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "swarm heartbeat failed")

	// Missing flags on bare command
	bare := &cobra.Command{Use: "bare-hb"}
	bare.SetContext(pkgctx.NewSystemContext())
	cli.SetContext(bare, cli.ContextForProjectRoot(root))
	require.Error(t, runHeartbeat(bare, nil))
}

func TestSwarmBoundary_InitHelpersAndFailureDetails(t *testing.T) {
	testutil.IsolateHome(t)
	logger := logging.GetLoggerFromProfile("test")

	// parseSwarmInitFlags missing flags
	_, err := parseSwarmInitFlags(&cobra.Command{Use: "bare-init"})
	require.Error(t, err)

	// swarmInitCmdFailureDetail: empty vs all populated
	assert.Contains(t, swarmInitCmdFailureDetail(nil, nil, "", ""), "failed with empty stderr")
	detail := swarmInitCmdFailureDetail(errors.New("exit 1"), context.DeadlineExceeded, "out-msg", "err-msg")
	assert.Contains(t, detail, "stderr=err-msg")
	assert.Contains(t, detail, "stdout=out-msg")
	assert.Contains(t, detail, "err=exit 1")
	assert.Contains(t, detail, "ctx=context deadline exceeded")

	// emitSwarmInitCompletionStatus: dryRun, empty personaRef, and AppendEvent write error
	emitSwarmInitCompletionStatus(t.TempDir(), swarmInitFlags{dryRun: true}, swarminit.Artifact{RunID: "RUN-1"}, logger)
	emitSwarmInitCompletionStatus(t.TempDir(), swarmInitFlags{agentID: "coord-1"}, swarminit.Artifact{RunID: "RUN-1"}, logger)

	badRoot := filepath.Join(t.TempDir(), "file-root")
	require.NoError(t, fileutil.WriteFile(badRoot, []byte("x"), paths.FilePerm644))
	emitSwarmInitCompletionStatus(badRoot, swarmInitFlags{
		agentID:    "coord-1",
		personaRef: "PER-DEFAULT-OPERATOR",
	}, swarminit.Artifact{RunID: "RUN-ERR", PipelineID: "PIP-1", OK: true}, logger)

	// swarmInitChatBootstrap with empty payloadPath uses default message
	chatFn := swarmInitChatBootstrap(t.TempDir())
	if chatErr := chatFn(context.Background(), "seat-empty-payload", agentfeed.PeerSeatRecord{PID: 99999999}, ""); chatErr != nil {
		assert.Contains(t, chatErr.Error(), "chat bootstrap seat-empty-payload")
	}

	// runSwarmInit with bare command (missing flags) and failing output writer
	projRoot := setupTestProjectRoot(t)
	bare := &cobra.Command{Use: "bare-init"}
	bare.SetContext(pkgctx.NewSystemContext())
	cli.SetContext(bare, cli.ContextForProjectRoot(projRoot))
	require.Error(t, runSwarmInit(bare, nil))

	cmdWriteErr := NewInitCmd()
	cmdWriteErr.SetArgs([]string{"--dry-run"})
	cmdWriteErr.SetContext(pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), swarmBoundaryFailWriter{err: errors.New("fmt fail")}))
	cli.SetContext(cmdWriteErr, cli.ContextForProjectRoot(projRoot))
	err = cmdWriteErr.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fmt fail")
}

func TestSwarmBoundary_RunStorageIngestAndLaunchErrorPaths(t *testing.T) {
	testutil.IsolateHome(t)
	logger := logging.NewEventLogger(context.Background())

	// executeSwarmRun on bare command hits flag default fallbacks + missing manifest error
	bare := &cobra.Command{Use: "bare-run"}
	bare.SetContext(context.Background())
	require.Error(t, executeSwarmRun(bare, []string{filepath.Join(t.TempDir(), "missing.yaml")}))

	// resolveSwarmStorage failure when project root is a regular file
	notADir := filepath.Join(t.TempDir(), "file-project-root")
	require.NoError(t, fileutil.WriteFile(notADir, []byte("x"), paths.FilePerm644))
	t.Setenv("ZQK_PROJECT_ROOT", notADir)
	t.Setenv("ZQK_TEST_ROOT", notADir)
	cmdFailStorage := NewRunCmd()
	_, _, _, _, err := resolveSwarmStorage(cmdFailStorage)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to initialize storage provider")

	// sortDigestKernelObjects unknown kind fallback preserves distinct-kind order
	unknownSorted := sortDigestKernelObjects(t.TempDir(), []map[string]any{
		{objects.FieldKeyKind: "zzz_custom_kind", objects.FieldKeyID: "Z-1"},
		{objects.FieldKeyKind: "aaa_custom_kind", objects.FieldKeyID: "A-1"},
		{objects.FieldKeyKind: "", objects.FieldKeyID: "EMPTY-1"},
	})
	require.Len(t, unknownSorted, 3)
	assert.Equal(t, "", unknownSorted[0][objects.FieldKeyKind])

	// ingestAndPersistSwarmPack: default parameter + MkdirAll error when output_dir collides with file
	fileBlocker := filepath.Join(t.TempDir(), "blocker-file")
	require.NoError(t, fileutil.WriteFile(fileBlocker, []byte("x"), paths.FilePerm644))
	pkgBadDir := &pack.SwarmPackage{
		Name: "bad-dir-pack",
		Parameters: map[string]pack.ParameterDef{
			"output_dir": {Default: filepath.Join(fileBlocker, "subdir")},
		},
	}
	_, _, _, _, err = ingestAndPersistSwarmPack(context.Background(), pkgctx.NewSystemSecurityContext(), newCycle93MockStorage(nil), t.TempDir(), filepath.Join(t.TempDir(), "swarm.yaml"), pkgBadDir, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create swarm output dir")

	// ingestAndPersistSwarmPack: metabolism ingestion failure (missing swarm.yaml in packDir)
	_, _, _, _, err = ingestAndPersistSwarmPack(context.Background(), pkgctx.NewSystemSecurityContext(), newCycle93MockStorage(nil), t.TempDir(), filepath.Join(t.TempDir(), "missing", "swarm.yaml"), &pack.SwarmPackage{Name: "missing-pack"}, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "metabolism ingestion failed")

	// launchSwarmBackground: OpenAppend fails when logPath is a directory
	badLogRoot := t.TempDir()
	logDirPath := filepath.Join(badLogRoot, paths.ProjectDataDir, paths.LogsDir, "swarm-orchestrate-dirlog.log")
	require.NoError(t, fileutil.EnsureDir(logDirPath))
	_, _, err = launchSwarmBackground(badLogRoot, "PRI-DIRLOG", "dirlog")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open swarm orchestrate log")
}

func TestSwarmBoundary_RunSwarmPackage_AutoLaunchAndPersistError(t *testing.T) {
	testutil.IsolateHome(t)
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
	})
	root := proj.Root
	testutil.RegisterMCPDaemonCleanup(t, root)
	require.NoError(t, bootstrap.ExtractTo(root, logging.GetLoggerFromProfile("test"), true))

	manifestFile := filepath.Join(root, "swarm.yaml")
	require.NoError(t, pack.EnsureSampleSwarm(manifestFile))

	// persistKernelObjects error propagated through runSwarmPackage
	failCreateStore := newCycle93MockStorage(nil)
	failCreateStore.readFn = func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
		return nil, errors.New("not found")
	}
	failCreateStore.listFn = func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
		return &storage.QueryResult{}, nil
	}
	failCreateStore.createFn = func(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
		if objects.GetString(obj, objects.FieldKeyKind) == objects.KindAccount {
			return nil
		}
		return errors.New("synthetic create failure")
	}
	cmdFailPersist := NewRunCmd()
	cmdFailPersist.SetOut(&bytes.Buffer{})
	cmdFailPersist.SetErr(&bytes.Buffer{})
	cmdFailPersist.SetContext(cli.WithStorageProvider(pkgctx.NewSystemContext(), failCreateStore))
	cli.SetContext(cmdFailPersist, cli.ContextForProjectRoot(root))
	err := runSwarmPackage(cmdFailPersist, manifestFile, false, "", true, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to persist synthesized")

	// activateSwarmPriorityPlan error propagated through runSwarmPackage
	failUpdateStore := newCycle93MockStorage(nil)
	failUpdateStore.readFn = func(context.Context, *pkgctx.SecurityContext, string) (map[string]any, error) {
		return nil, errors.New("not found")
	}
	failUpdateStore.listFn = func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
		return &storage.QueryResult{}, nil
	}
	failUpdateStore.createFn = func(context.Context, *pkgctx.SecurityContext, map[string]any) error {
		return nil
	}
	failUpdateStore.updateFn = func(context.Context, *pkgctx.SecurityContext, string, map[string]any) error {
		return errors.New("synthetic activate failure")
	}
	cmdFailActivate := NewRunCmd()
	cmdFailActivate.SetOut(&bytes.Buffer{})
	cmdFailActivate.SetErr(&bytes.Buffer{})
	cmdFailActivate.SetContext(cli.WithStorageProvider(pkgctx.NewSystemContext(), failUpdateStore))
	cli.SetContext(cmdFailActivate, cli.ContextForProjectRoot(root))
	err = runSwarmPackage(cmdFailActivate, manifestFile, false, "", true, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to activate priority plan")

	// launchSwarmBackground error propagated through runSwarmPackage when autoLaunch=true and logPath is a directory
	autoStore := newCycle93MockStorage(nil)
	autoStore.readFn = func(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
		if id == "PRI-SAMPLE_REFACTOR_SWARM" {
			return map[string]any{objects.FieldKeyID: id, objects.FieldKeyStatus: objects.ObjectStatusActive}, nil
		}
		return nil, errors.New("not found")
	}
	autoStore.listFn = func(context.Context, *pkgctx.SecurityContext, *pkgctx.StorageContext, storage.ListFilter) (*storage.QueryResult, error) {
		return &storage.QueryResult{}, nil
	}
	autoStore.createFn = func(context.Context, *pkgctx.SecurityContext, map[string]any) error {
		return nil
	}
	logCollision := filepath.Join(root, paths.ProjectDataDir, paths.LogsDir, "swarm-orchestrate-sample_refactor_swarm.log")
	require.NoError(t, fileutil.EnsureDir(logCollision))
	cmdFailLaunch := NewRunCmd()
	cmdFailLaunch.SetOut(&bytes.Buffer{})
	cmdFailLaunch.SetErr(&bytes.Buffer{})
	cmdFailLaunch.SetContext(cli.WithStorageProvider(pkgctx.NewSystemContext(), autoStore))
	cli.SetContext(cmdFailLaunch, cli.ContextForProjectRoot(root))
	err = runSwarmPackage(cmdFailLaunch, manifestFile, false, "", false, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open swarm orchestrate log")
}
