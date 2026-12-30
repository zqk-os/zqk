package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/daemon/singleton"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
	"github.com/zqk-os/zqk/pkg/systemcheck"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type g07ErrStorage struct {
	*memIdentityStorage
	listErr error
}

func (g *g07ErrStorage) List(ctx context.Context, secCtx *pkgctx.SecurityContext, storageCtx *pkgctx.StorageContext, filter storage.ListFilter) (*storage.QueryResult, error) {
	if g.listErr != nil {
		return nil, g.listErr
	}
	return g.memIdentityStorage.List(ctx, secCtx, storageCtx, filter)
}

func writeG07CheckResultsJSONL(t *testing.T, path string, results []systemcheck.CheckResult) {
	t.Helper()
	var buf bytes.Buffer
	for _, r := range results {
		line, err := json.Marshal(r)
		require.NoError(t, err)
		buf.Write(line)
		buf.WriteByte('\n')
	}
	require.NoError(t, fileutil.WriteFile(path, buf.Bytes(), paths.FilePerm644))
}

func TestPlan361G07_ExpandCheckSnapshotAndCompareCheckOutputs(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))

	baselinePath := filepath.Join(tmpDir, "baseline.jsonl")
	expandedPath := filepath.Join(tmpDir, "expanded.jsonl")
	diffPath := filepath.Join(tmpDir, "diff.json")

	writeG07CheckResultsJSONL(t, baselinePath, []systemcheck.CheckResult{
		{ObjectID: "OBJ-1", ObjectKind: "backlog_item", Status: "ok"},
		{ObjectID: "OBJ-2", ObjectKind: "backlog_item", Status: "ok"},
		{ObjectID: "OBJ-3", ObjectKind: "backlog_item", Status: "ok"},
	})
	writeG07CheckResultsJSONL(t, expandedPath, []systemcheck.CheckResult{
		{ObjectID: "OBJ-1", ObjectKind: "backlog_item", Status: "ok"},
		{ObjectID: "OBJ-2", ObjectKind: "backlog_item", Status: "warn", Issues: []systemcheck.Issue{{Tier: 2, Category: "policy", Message: "drift"}}},
		{ObjectID: "OBJ-4", ObjectKind: "backlog_item", Status: "ok"},
	})

	require.NoError(t, CompareCheckOutputs(baselinePath, expandedPath, diffPath, logger))
	diffBytes, err := fileutil.ReadFile(diffPath)
	require.NoError(t, err)

	var diff CheckDiff
	require.NoError(t, json.Unmarshal(diffBytes, &diff))
	assert.Equal(t, 3, diff.BaselineCount)
	assert.Equal(t, 3, diff.ExpandedCount)
	assert.Len(t, diff.Added, 1)
	assert.Len(t, diff.Removed, 1)
	assert.Len(t, diff.Modified, 1)

	err = CompareCheckOutputs(filepath.Join(tmpDir, "missing.jsonl"), expandedPath, diffPath, logger)
	require.Error(t, err)

	// Nonexistent snapshot fails fast in background without leaving open handles in tmpDir.
	require.NoError(t, ExpandCheckSnapshot(filepath.Join(tmpDir, "nonexistent.jsonl"), filepath.Join(tmpDir, "out.jsonl"), logger))
}

func TestPlan361G07_FieldResolver(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tmpDir := t.TempDir()
	specsDir := filepath.Join(tmpDir, "specs")
	require.NoError(t, fileutil.MkdirAll(specsDir, paths.DirPerm755))

	specYAML := "kind: test_item\nfields:\n  milestone_refs:\n    semantic_type: reference\n  priority_plan_ref:\n    semantic_type: reference\n  bad_field: not_a_map\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(specsDir, "test_item.yaml"), []byte(specYAML), paths.FilePerm644))

	mem := newMemIdentityStorage()
	require.NoError(t, mem.Create(ctx, pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:     "MIL-100",
		objects.FieldKeyKind:   "milestone",
		objects.FieldKeyStatus: "planned",
	}))
	require.NoError(t, mem.Create(ctx, pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:     "PRI-100",
		objects.FieldKeyKind:   "priority_plan",
		objects.FieldKeyStatus: "active",
	}))

	store := &g07ErrStorage{memIdentityStorage: mem}
	fr := NewFieldResolver(tmpDir, objects.NewSpecLoader(specsDir), store)

	_, err := fr.ResolveField(ctx, "test_item", "title", map[string]any{}, nil)
	require.Error(t, err)

	_, err = fr.ResolveField(ctx, "test_item", "status", map[string]any{"semantic_type": "enum"}, nil)
	require.Error(t, err)

	_, err = fr.ResolveField(ctx, "test_item", "qty", map[string]any{"semantic_type": "quantity"}, nil)
	require.Error(t, err)

	_, err = fr.ResolveField(ctx, "test_item", "title", map[string]any{"semantic_type": "reference"}, nil)
	require.Error(t, err)

	ids, err := fr.ResolveFieldFromSpec(ctx, "test_item", "milestone_refs", map[string]any{"status": "planned"})
	require.NoError(t, err)
	assert.Equal(t, []string{"MIL-100"}, ids)

	planIDs, err := fr.ResolveFieldFromSpec(ctx, "test_item", "priority_plan_ref", nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"PRI-100"}, planIDs)

	_, err = fr.ResolveFieldFromSpec(ctx, "missing_kind", "milestone_refs", nil)
	require.Error(t, err)

	_, err = fr.ResolveFieldFromSpec(ctx, "test_item", "missing_field", nil)
	require.Error(t, err)

	_, err = fr.ResolveFieldFromSpec(ctx, "test_item", "bad_field", nil)
	require.Error(t, err)

	store.listErr = errors.New("storage failure")
	_, err = fr.ResolveField(ctx, "test_item", "milestone_refs", map[string]any{"semantic_type": "reference"}, nil)
	require.Error(t, err)
}

func TestPlan361G07_EmergencyManager(t *testing.T) {
	emptyDir := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Chdir(emptyDir)

	emCmd := NewEmergencyManagerCmd()
	emCmd.SetContext(context.Background())
	err := runEmergencyManager(emCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root not found")

	// Alive scheduler branch: singleton lock + fresh keepalive file.
	aliveRoot := newSystemWave2TempRoot(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), aliveRoot)
	t.Chdir(aliveRoot)

	lock, lockErr := singleton.AcquireDaemonLock(aliveRoot, "scheduler")
	require.NoError(t, lockErr)
	t.Cleanup(func() {
		if relErr := lock.Release(); relErr != nil {
			t.Logf("lock release: %v", relErr)
		}
	})

	keepAlivePath := filepath.Join(aliveRoot, paths.ProjectDataDir, paths.SchedulerDir, scheduler.DefaultKeepAliveFileName)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(keepAlivePath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(keepAlivePath, []byte(time.Now().UTC().Format(time.RFC3339)), paths.FilePerm644))

	aliveCmd := NewEmergencyManagerCmd()
	out := bindWave2SystemCmd(aliveCmd, aliveRoot, "table")
	require.NoError(t, runEmergencyManager(aliveCmd, nil))
	assert.Contains(t, out.String(), "All critical systems are operational")

	// Recovery failure branch: scheduler down and no bin/zqk present.
	downRoot := newSystemWave2TempRoot(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), downRoot)
	t.Chdir(downRoot)
	downCmd := NewEmergencyManagerCmd()
	bindWave2SystemCmd(downCmd, downRoot, "table")
	err = runEmergencyManager(downCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scheduler recovery failed")
}

func TestPlan361G07_EnqueueValidationPipeline(t *testing.T) {
	tmpDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(tmpDir, paths.ProjectDataDir), paths.DirPerm755))
	testkit.RegisterTempProjectTeardown(t, tmpDir, nil)
	t.Setenv(zqkenv.ProjectRoot().Name(), tmpDir)
	t.Setenv(zqkenv.TestRoot().Name(), tmpDir)

	err := RunEnqueueValidationForObjectViaPipeline(tmpDir, "BLI-G07-1", "backlog_item", "file.yaml")
	require.NoError(t, err)
}

func TestPlan361G07_EnsureOnboardingRoadmap(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	tplPath := filepath.Join(root, "scripts", "scheduler_jobs", "onboarding_roadmap_seed.yaml")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(tplPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(tplPath, []byte("id: SCH-ONB\n"), paths.FilePerm600))

	fakeBin := filepath.Join(root, paths.CLICommandName)

	// list fails
	require.NoError(t, fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 1\n"), paths.FilePerm755))
	require.Error(t, EnsureOnboardingRoadmapJobInProject(root, logger))

	// list returns invalid JSON
	require.NoError(t, fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\necho '{bad'\n"), paths.FilePerm755))
	require.Error(t, EnsureOnboardingRoadmapJobInProject(root, logger))

	// list returns null objects, create returns already exists
	scriptAlready := "#!/bin/sh\nif [ \"$2\" = \"list\" ]; then echo '{\"objects\":null}'; else echo 'already exists'; exit 1; fi\n"
	require.NoError(t, fileutil.WriteFile(fakeBin, []byte(scriptAlready), paths.FilePerm755))
	require.NoError(t, EnsureOnboardingRoadmapJobInProject(root, logger))

	// list returns empty objects, create fails with unexpected error
	scriptFail := "#!/bin/sh\nif [ \"$2\" = \"list\" ]; then echo '{\"objects\":[]}'; else echo 'boom'; exit 1; fi\n"
	require.NoError(t, fileutil.WriteFile(fakeBin, []byte(scriptFail), paths.FilePerm755))
	require.Error(t, EnsureOnboardingRoadmapJobInProject(root, logger))
}

func TestPlan361G07_FeatureFlags(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), root)

	for _, perm := range []string{"write:config", "write:*", "*"} {
		t.Setenv(zqkenv.MCPAccountID().Name(), "ACC-ADMIN")
		t.Setenv(zqkenv.MCPPermissions().Name(), perm)
		sec := getSecurityContextForFeatureFlags()
		assert.Equal(t, "ACC-ADMIN", sec.AccountID)
		assert.True(t, hasPermission(sec, "write:config"))
	}
	assert.False(t, hasPermission(&pkgctx.SecurityContext{Permissions: []string{"read:*"}}, "write:system"))

	t.Setenv(zqkenv.MCPAccountID().Name(), "")
	t.Setenv(zqkenv.MCPPermissions().Name(), "")
	cmd := NewFeatureFlagsCmd()
	out := bindWave2SystemCmd(cmd, root, "table")
	cmd.SetArgs([]string{"list"})
	require.NoError(t, cmd.Execute())
	assert.Contains(t, out.String(), "Feature Flags")

	// SetEnabled error path when .zqk/agent-runtime is a regular file instead of a directory.
	badRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(badRoot, paths.ProjectDataDir), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(badRoot, paths.ProjectDataDir, paths.AgentRuntimeDir), []byte("blocker"), paths.FilePerm644))
	t.Setenv(zqkenv.ProjectRoot().Name(), badRoot)
	err := runFeatureFlags(cmd, cli.ContextForProjectRoot(badRoot), []string{"enable", "async_validation"})
	require.Error(t, err)
}

func TestPlan361G07_DoctorHelpers(t *testing.T) {
	t.Parallel()
	uninitRoot := t.TempDir()
	_, err := runDoctorCmdForTest(t, uninitRoot, allPassDoctorDeps(), nil)
	require.Error(t, err)

	root := setupInitializedDoctorProject(t)
	_, err = runDoctorCmdForTest(t, root, allPassDoctorDeps(), map[string]string{doctorFlagCheck: "invalid_check_g07"})
	require.Error(t, err)

	yamlOut, err := runDoctorCmdForTest(t, root, allPassDoctorDeps(), map[string]string{"format": "yaml"})
	require.NoError(t, err)
	assert.Contains(t, yamlOut, "overall_status: pass")

	jsonlOut, err := runDoctorCmdForTest(t, root, allPassDoctorDeps(), map[string]string{"format": "jsonl"})
	require.NoError(t, err)
	assert.Contains(t, jsonlOut, `"overall_status":"pass"`)

	deps := defaultDoctorDeps()
	assert.NotNil(t, deps.checkDaemons)
	assert.NotNil(t, deps.remediateHygiene)

	chk := mapDiskReportToDoctorCheck(pkgsystem.DiskSpaceReport{
		Status:      pkgsystem.DiskStatusPass,
		Detail:      "ok",
		Remediation: "",
	})
	assert.Equal(t, doctorCheckDisk, chk.Name)
	assert.Equal(t, DoctorStatusPass, chk.Status)

	cmd := NewDoctorCmd()
	require.NotNil(t, cmd)
	cli.SetContext(cmd, cli.ContextForProjectRoot(uninitRoot))
	require.Error(t, cmd.RunE(cmd, nil))

	ctx := context.Background()
	if _, remErr := remediateDoctorHygiene(ctx, root); remErr != nil {
		t.Logf("remediateDoctorHygiene: %v", remErr)
	}
	if _, remErr := remediateDoctorMigrateAuditorKey(ctx, root); remErr != nil {
		t.Logf("remediateDoctorMigrateAuditorKey: %v", remErr)
	}
	if _, remErr := remediateDoctorAlignment(ctx, root); remErr != nil {
		t.Logf("remediateDoctorAlignment: %v", remErr)
	}
	if _, remErr := remediateDoctorDaemons(ctx, root); remErr != nil {
		t.Logf("remediateDoctorDaemons: %v", remErr)
	}
}

func TestPlan361G07_FixCommandExecutor(t *testing.T) {
	t.Parallel()
	executor := setupRunningFixExecutor(t, 1)
	executor.SetProgressCallback(func(_ FixCommandProgress) {})

	// Resolve error path (invalid object kind with placeholder + query hint + field)
	errCh := make(chan error, 1)
	executor.SetErrorCallback(func(_ *FixCommandTask, err error) {
		errCh <- err
	})
	require.NoError(t, executor.Enqueue(&FixCommandTask{
		ObjectID:   "BLI-ERR",
		ObjectKind: "nonexistent_kind_g07",
		FixCommand: "zqk object update BLI-ERR --field milestone_refs+=<MILESTONE_ID:status=planned>",
	}))
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case err := <-errCh:
		require.Error(t, err)
	case <-timer.C:
		t.Fatal("timeout waiting for resolve error callback")
	}

	// Approval error path
	executor.SetApprovalCallback(func(_ *FixCommandTask) (bool, error) {
		return false, errors.New("approval failed")
	})
	require.NoError(t, executor.Enqueue(&FixCommandTask{
		ObjectID:   "BLI-APPR-ERR",
		ObjectKind: "backlog_item",
		FixCommand: "noop",
	}))
	timer2 := time.NewTimer(5 * time.Second)
	defer timer2.Stop()
	select {
	case err := <-errCh:
		require.Error(t, err)
	case <-timer2.C:
		t.Fatal("timeout waiting for approval error callback")
	}

	// Approval rejected path + resolvePlaceholders no-hint / no-field branches
	var wg sync.WaitGroup
	wg.Add(1)
	executor.SetApprovalCallback(func(_ *FixCommandTask) (bool, error) {
		wg.Done()
		return false, nil
	})
	require.NoError(t, executor.Enqueue(&FixCommandTask{
		ObjectID:   "BLI-REJ",
		ObjectKind: "backlog_item",
		FixCommand: "noop <MILESTONE_ID>",
	}))
	wg.Wait()

	// resolvePlaceholders direct edge cases
	res, err := executor.resolvePlaceholders(&FixCommandTask{
		ObjectID:   "BLI-NOFIELD",
		ObjectKind: "backlog_item",
		FixCommand: "echo <MILESTONE_ID:status=planned>",
	})
	require.NoError(t, err)
	assert.Equal(t, "echo <MILESTONE_ID:status=planned>", res)

	// Queue full path (0 workers => unbuffered queue, no consumer)
	fullExec := NewFixCommandExecutor(t.TempDir(), 0)
	require.NoError(t, fullExec.Start())
	t.Cleanup(func() {
		if stopErr := fullExec.Stop(); stopErr != nil {
			t.Logf("fullExec stop: %v", stopErr)
		}
	})
	err = fullExec.Enqueue(&FixCommandTask{ObjectID: "BLI-FULL", ObjectKind: "backlog_item", FixCommand: "noop"})
	assert.Equal(t, ErrFixCommandQueueFull, err)
}
