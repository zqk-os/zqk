package system

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactive"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/scheduler/hostservice"
	"github.com/zqk-os/zqk/pkg/service"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestPlan361G16_SpecWriterFieldOps_LiveAndValidation(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.spec_writer.g16",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	root := project.Root

	t.Chdir(root)
	// Directory at expected field definition path triggers fileutil.ReadFile error.
	require.NoError(t, fileutil.MkdirAll(filepath.Join(root, "backlog_item_field_dir_err.yaml"), paths.DirPerm755))
	_, err := loadFieldOperationDefinition("backlog_item", "dir_err")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read field definition file")

	require.NoError(t, fileutil.WriteFile(
		filepath.Join(root, "backlog_item_field_custom_g16.yaml"),
		[]byte("type: string\ndescription: Plan 361 G16 test field\n"),
		paths.FilePerm600,
	))

	cmd := &cobra.Command{Use: "field"}
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	require.NoError(t, cmd.Flags().Parse([]string{"backlog_item"}))

	// Live create (dryRun=false) exercises ApplyFieldOperations, RefreshMaterializedSpecIndex,
	// InvalidateDescriptorReadModelCache, and final logging.
	require.NoError(t, runFieldOperation(cmd, root, "custom_g16", "create", false, "plan361", "", "", false, false, false))

	// Live delete of nonexistent field exercises ApplyFieldOperations error path.
	err = runFieldOperation(cmd, root, "nonexistent_g16", "delete", false, "plan361", "", "", false, false, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to apply field operation")

	// Invalid ontology validation after field operation exercises valErrs > 0 path.
	t.Cleanup(ensureRepoSpecsForFieldRegistry(t))
	requireFieldRegistryReloaded(t)
	valErr := validateSpecAfterFieldOperation("goal")
	require.Error(t, valErr)
	assert.Contains(t, valErr.Error(), "spec validation failed")
}

func TestPlan361G16_Start_DepsAndPaths(t *testing.T) {
	t.Parallel()
	defaults := defaultStartDeps()
	require.NotNil(t, defaults.resolveServiceManager)
	require.NotNil(t, defaults.executable)
	require.NotNil(t, defaults.absPath)
	require.NotNil(t, defaults.resolveHostEntry)
	require.NotNil(t, defaults.runCommand)
	require.NotNil(t, defaults.ensureAmbientDaemon)

	var recorded [][]string
	happy := startDeps{
		resolveServiceManager: func() *service.Manager { return service.NewManager() },
		executable:            func() (string, error) { return "/usr/local/bin/zqk", nil },
		absPath:               func(string) (string, error) { return "/tmp/project", nil },
		resolveHostEntry:      func(string) (hostservice.Entry, error) { return hostservice.Entry{RootID: "r1"}, nil },
		runCommand: func(exe string, args ...string) ([]byte, error) {
			recorded = append(recorded, append([]string{exe}, args...))
			return []byte("ok"), nil
		},
		ensureAmbientDaemon: func(string, logging.Logger) error { return nil },
	}
	runStart(happy)
	require.Len(t, recorded, 1)
	assert.Equal(t, []string{"/usr/local/bin/zqk", "scheduler", "service", "start", "--root", "/tmp/project"}, recorded[0])

	var errRecorded [][]string
	errCase := startDeps{
		resolveServiceManager: func() *service.Manager { return nil },
		executable:            func() (string, error) { return "", errors.New("exe err") },
		absPath:               func(string) (string, error) { return "", errors.New("abs err") },
		resolveHostEntry:      func(string) (hostservice.Entry, error) { return hostservice.Entry{}, errors.New("not installed") },
		runCommand: func(exe string, args ...string) ([]byte, error) {
			errRecorded = append(errRecorded, append([]string{exe}, args...))
			return []byte("failed"), errors.New("cmd err")
		},
		ensureAmbientDaemon: func(string, logging.Logger) error { return errors.New("ambient err") },
	}
	runStart(errCase)
	require.Len(t, errRecorded, 2)
	assert.Equal(t, []string{"zqk", "scheduler", "service", "install", "--root", "."}, errRecorded[0])
	assert.Equal(t, []string{"zqk", "scheduler", "service", "start", "--root", "."}, errRecorded[1])
}

func seedStarterRemoveTestGraph(t *testing.T, sp storage.ObjectStorageProvider) {
	t.Helper()
	ctx := storage.WithCLIOperation(context.Background())
	secCtx := pkgctx.NewSystemSecurityContext()

	objs := []map[string]any{
		{
			objects.FieldKeyID:            "PRI-STARTER-COMMUNITY-001",
			objects.FieldKeyKind:          objects.KindPriorityPlan,
			objects.FieldKeyTitle:         "Starter Plan",
			objects.FieldKeyStatus:        "active",
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		},
		{
			objects.FieldKeyID:            "BLI-STARTER-COMMUNITY-001",
			objects.FieldKeyKind:          objects.KindBacklogItem,
			objects.FieldKeyTitle:         "Starter BLI",
			objects.FieldKeyStatus:        "planned",
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
		},
		{
			objects.FieldKeyID:              "TST-STARTER-COMMUNITY-001",
			objects.FieldKeyKind:            objects.KindTestCase,
			objects.FieldKeyTitle:           "Starter Test",
			objects.FieldKeyStatus:          "active",
			objects.FieldKeyBacklogItemRefs: []string{"BLI-STARTER-COMMUNITY-001"},
			objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		},
		{
			objects.FieldKeyID:              "BLI-USER-G16-001",
			objects.FieldKeyKind:            objects.KindBacklogItem,
			objects.FieldKeyTitle:           "User BLI referencing starter",
			objects.FieldKeyStatus:          "planned",
			objects.FieldKeyPriorityPlanRef: "PRI-STARTER-COMMUNITY-001",
			objects.FieldKeySchemaVersion:   objects.DefaultSchemaVersion,
		},
	}
	for _, obj := range objs {
		storage.CreateCASVisible(t, sp, ctx, secCtx, obj, obj[objects.FieldKeyStatus].(string))
	}
}

func TestPlan361G16_StarterRemove_LiveAndDryRunWithUnlinks(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.starter_remove.g16",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })
	t.Setenv(zqkenv.ProjectRoot().Name(), project.Root)
	t.Setenv(zqkenv.TestRoot().Name(), project.Root)

	seedStarterRemoveTestGraph(t, project.FileStorage)

	dryCmd := NewStarterRemoveCmd()
	dryOut := bindWave2SystemCmd(dryCmd, project.Root, "table")
	require.NoError(t, dryCmd.Flags().Set("dry-run", "true"))
	require.NoError(t, runStarterRemove(dryCmd, nil))
	assert.Contains(t, dryOut.String(), "[dry-run] Would remove 3 starter object(s) and unlink references from")
	assert.Contains(t, dryOut.String(), "BLI-USER-G16-001 (backlog_item): priority_plan_ref")
	assert.Contains(t, dryOut.String(), "Would remove starter objects:")

	liveCmd := NewStarterRemoveCmd()
	liveOut := bindWave2SystemCmd(liveCmd, project.Root, "table")
	require.NoError(t, liveCmd.Flags().Set("reason-code", "Plan 361 Group 16 starter spine removal verification"))
	require.NoError(t, runStarterRemove(liveCmd, nil))
	assert.Contains(t, liveOut.String(), "Removed 3 starter object(s) and unlinked references from")
	assert.Contains(t, liveOut.String(), "Removed starter objects:")

	_, readErr := project.FileStorage.Read(context.Background(), pkgctx.NewSystemSecurityContext(), "PRI-STARTER-COMMUNITY-001")
	require.Error(t, readErr)

	userObj, err := project.FileStorage.Read(context.Background(), pkgctx.NewSystemSecurityContext(), "BLI-USER-G16-001")
	require.NoError(t, err)
	assert.Empty(t, objects.GetString(userObj, objects.FieldKeyPriorityPlanRef))

	jsonCmd := NewStarterRemoveCmd()
	jsonOut := bindWave2SystemCmd(jsonCmd, project.Root, "json")
	require.NoError(t, writeStarterRemoveOutput(jsonCmd, StarterRemoveReport{
		DryRun:  true,
		Message: "json-report",
	}))
	assert.Contains(t, jsonOut.String(), "json-report")
}

func TestPlan361G16_Status_MCPFormatYAMLAndExtractProjectName(t *testing.T) {
	t.Run("extractProjectName", func(t *testing.T) {
		assert.Equal(t, "zqk-demo", extractProjectName("project:\n  name: \"zqk-demo\"\nother:\n  name: ignore\n"))
		assert.Equal(t, "alpha", extractProjectName("project:\n  name: 'alpha'\n"))
		assert.Equal(t, "", extractProjectName("project:\nother:\n  name: nope\n"))
		assert.Equal(t, "", extractProjectName("no_project: true\n"))
	})

	root := newSystemWave2TempRoot(t)
	t.Chdir(root)

	mcpCmd := NewStatusCmd()
	var mcpOut bytes.Buffer
	mcpCmd.SetOut(&mcpOut)
	mcpCmd.SetErr(&mcpOut)
	mcpCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &mcpOut))
	cli.SetContext(mcpCmd, cli.ContextForProjectAndProfile(root, "mcp"))
	require.NoError(t, runStatus(mcpCmd, true))
	assert.Contains(t, mcpOut.String(), "\"status\"")

	yamlCmd := NewStatusCmd()
	yamlOut := bindWave2SystemCmd(yamlCmd, root, "yaml")
	require.NoError(t, runStatus(yamlCmd, false))
	assert.Contains(t, yamlOut.String(), "status:")

	tableCmd := NewStatusCmd()
	tableOut := bindWave2SystemCmd(tableCmd, root, "table")
	require.NoError(t, runStatus(tableCmd, false))
	assert.Contains(t, tableOut.String(), "ZQK Project Status")
}

func TestPlan361G16_StreamGC_PruneAndErrors(t *testing.T) {
	tmpDir := t.TempDir()
	t.Chdir(tmpDir)

	kinds := storage.StreamStorageEnabledKindsList()
	require.GreaterOrEqual(t, len(kinds), 2)
	orphanKind := kinds[0]
	errKind := kinds[1]

	orphanDir := filepath.Join(tmpDir, paths.ProjectDataDir, paths.StreamsDir, orphanKind)
	require.NoError(t, fileutil.MkdirAll(orphanDir, paths.DirPerm755))
	orphanFile := filepath.Join(orphanDir, "2020-01-01_stream.json")
	require.NoError(t, fileutil.WriteFile(orphanFile, []byte("{\"id\":\"orphan\"}\n"), paths.FilePerm600))

	// A regular file where a kind directory is expected triggers a ReadDir error (ENOTDIR).
	errKindFile := filepath.Join(tmpDir, paths.ProjectDataDir, paths.StreamsDir, errKind)
	require.NoError(t, fileutil.WriteFile(errKindFile, []byte("not-a-dir"), paths.FilePerm600))

	cmd := NewStreamGCCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	require.NoError(t, cmd.Execute())

	output := out.String()
	assert.Contains(t, output, "Kind: "+orphanKind+", Files Removed: 1")
	assert.Contains(t, output, "Encountered per-file errors in 1 kinds.")
	assert.Contains(t, output, "Successfully pruned 1 orphaned stream files")

	_, statErr := fileutil.Stat(orphanFile)
	require.Error(t, statErr)
}

func TestPlan361G16_StreamingTemplateCache_NilAndPreload(t *testing.T) {
	nilCache := NewStreamingTemplateCache(nil)
	assert.EqualValues(t, 0, nilCache.kindStamp())
	_, err := nilCache.GetAllKinds()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "field registry not set")
	require.Error(t, nilCache.PreloadAllKinds())
	nilCache.ClearCache()

	t.Cleanup(ensureRepoSpecsForFieldRegistry(t))
	requireFieldRegistryReloaded(t)
	cache := NewStreamingTemplateCache(objects.GetGlobalFieldRegistry())
	require.NoError(t, cache.PreloadAllKinds())

	t1, err := cache.GetTemplateWithTokens("criteria")
	require.NoError(t, err)
	cache.ClearCache()
	t2, err := cache.GetTemplateWithTokens("criteria")
	require.NoError(t, err)
	assert.NotSame(t, t1, t2)
}

func TestPlan361G16_StreamingTemplateUpdateLoop_Boundaries(t *testing.T) {
	t.Cleanup(ensureRepoSpecsForFieldRegistry(t))
	requireFieldRegistryReloaded(t)

	sp := newMockObjectStorageProvider()
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	gen := interactive.NewTemplateGenerator(objects.GetGlobalFieldRegistry())
	ulp := NewUpdateLoopProcessor(gen, sp)

	_, err := ulp.ProcessUpdateLoop(ctx, secCtx, "BLI-MISSING", nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read object")

	require.NoError(t, sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID: "BLI-NO-KIND",
	}))
	_, err = ulp.ProcessUpdateLoop(ctx, secCtx, "BLI-NO-KIND", nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing or invalid kind field")

	require.NoError(t, sp.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:    "BLI-G16-LOOP",
		objects.FieldKeyKind:  objects.KindBacklogItem,
		objects.FieldKeyTitle: "Original",
	}))

	state, err := ulp.ProcessUpdateLoop(ctx, secCtx, "BLI-G16-LOOP",
		[]string{objects.FieldKeyID, objects.FieldKeyTitle, objects.FieldKeyDescription},
		map[string]any{
			objects.FieldKeyID:          "CHANGED-IMMUTABLE",
			objects.FieldKeyDescription: "Added description",
		},
	)
	require.NoError(t, err)
	assert.Equal(t, []string{objects.FieldKeyDescription}, state.ChangedFields)
	assert.Contains(t, state.PreviewDiff, "(none) -> \"Added description\"")
	assert.Equal(t, "No changes", ulp.generatePreviewDiff(state.ExistingObject, state.ProvidedValues, nil))

	assert.True(t, valuesEqual(nil, nil))
	assert.False(t, valuesEqual(nil, "x"))
	assert.False(t, valuesEqual("x", nil))
	assert.True(t, valuesEqual(42, "42"))

	assert.Equal(t, "(none)", formatValue(nil))
	assert.Equal(t, "\"hi\"", formatValue("hi"))
	assert.Equal(t, "[2 items]", formatValue([]any{1, 2}))
	assert.Equal(t, "{object}", formatValue(map[string]any{"a": 1}))
	assert.Equal(t, "7", formatValue(7))

	elicit := ulp.GetFieldsToElicit(&UpdateLoopState{
		Kind:           "nonexistent_kind_g16",
		FieldsToUpdate: []string{objects.FieldKeyID, objects.FieldKeyTitle},
		ProvidedValues: map[string]any{},
	})
	assert.Empty(t, elicit)
}

func TestPlan361G16_Sync_HealthCheckPlatformAndPlans(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git not installed: %v", err)
	}
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.sync.g16",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	logger := logging.NewEventLogger(ctx)

	// Active plan fallback when no in_progress plan exists.
	storage.CreateCASVisible(t, project.FileStorage, storage.WithCLIOperation(ctx), secCtx, map[string]any{
		objects.FieldKeyID:            "PRI-ACTIVE-G16",
		objects.FieldKeyKind:          objects.KindPriorityPlan,
		objects.FieldKeyTitle:         "Active Plan",
		objects.FieldKeyStatus:        "active",
		"active_order":                1,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "active")
	plan, err := findCurrentPriorityPlan(ctx, project.FileStorage)
	require.NoError(t, err)
	assert.Equal(t, "PRI-ACTIVE-G16", plan[objects.FieldKeyID])

	// Git hosting platform detection across GitHub, GitLab, and unknown remotes.
	initSyncGitRepo(t, project.Root)
	runSyncGit(t, project.Root, "remote", "add", "origin", "https://github.com/org/repo.git")
	platform, err := detectGitHostingPlatform(project.Root)
	require.NoError(t, err)
	assert.Equal(t, "github", platform)

	runSyncGit(t, project.Root, "remote", "set-url", "origin", "https://gitlab.com/org/repo.git")
	platform, err = detectGitHostingPlatform(project.Root)
	require.NoError(t, err)
	assert.Equal(t, "gitlab", platform)

	runSyncGit(t, project.Root, "remote", "set-url", "origin", "https://example.com/org/repo.git")
	_, err = detectGitHostingPlatform(project.Root)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown Git hosting platform")

	// runSystemHealthCheck with fake projectRoot/zqk script.
	fakeZQK := filepath.Join(project.Root, paths.CLICommandName)
	writeFakeZQK := func(scriptBody string) {
		require.NoError(t, fileutil.WriteFile(fakeZQK, []byte("#!/bin/sh\n"+scriptBody+"\n"), paths.DirPerm755))
	}

	writeFakeZQK(`echo '{"summary":{"blocking_issues":2,"warnings":0,"public_blocking":1,"internal_blocking":1}}'; exit 1`)
	err = runSystemHealthCheck(project.Root, logger, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tier 1 (blocking) violations detected: 2")

	writeFakeZQK(`echo '{"summary":{"blocking_issues":0,"warnings":2}}'`)
	require.NoError(t, runSystemHealthCheck(project.Root, logger, false))

	writeFakeZQK(`echo '{"summary":{"blocking_issues":0,"warnings":0}}'`)
	require.NoError(t, runSystemHealthCheck(project.Root, logger, false))

	writeFakeZQK(`echo '{invalid-json}'`)
	require.NoError(t, runSystemHealthCheck(project.Root, logger, false))

	writeFakeZQK(`echo '{unclosed'`)
	require.NoError(t, runSystemHealthCheck(project.Root, logger, false))

	// PR/MR CLI missing in PATH.
	gitPath, err := exec.LookPath("git")
	require.NoError(t, err)
	t.Setenv("PATH", t.TempDir())
	err = createGitHubPR(project.Root, "main", "t", "b", logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "GitHub CLI (gh) not found")

	err = createGitLabMR(project.Root, "main", "t", "b", logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "GitLab CLI (glab) not found")

	// Fake gh and glab binaries in PATH (preserving git) to cover PR/MR creation success & failure paths.
	binDir := t.TempDir()
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+filepath.Dir(gitPath))
	ghPath := filepath.Join(binDir, "gh")
	glabPath := filepath.Join(binDir, "glab")

	require.NoError(t, fileutil.WriteFile(ghPath, []byte("#!/bin/sh\necho https://github.com/org/repo/pull/1\n"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(glabPath, []byte("#!/bin/sh\necho https://gitlab.com/org/repo/-/merge_requests/1\n"), paths.DirPerm755))

	require.NoError(t, createGitHubPR(project.Root, "main", "t", "b", logger))
	require.NoError(t, createGitLabMR(project.Root, "main", "t", "b", logger))

	// Non-dry-run createPullRequest with empty branchName and empty title/body.
	runSyncGit(t, project.Root, "remote", "set-url", "origin", "https://github.com/org/repo.git")
	require.NoError(t, createPullRequest(project.Root, project.FileStorage, ctx, plan, "", "", "", logger, false))

	// Fake gh/glab failing.
	require.NoError(t, fileutil.WriteFile(ghPath, []byte("#!/bin/sh\necho gh boom >&2; exit 1\n"), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(glabPath, []byte("#!/bin/sh\necho glab boom >&2; exit 1\n"), paths.DirPerm755))
	err = createGitHubPR(project.Root, "main", "t", "b", logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create GitHub PR")
	err = createGitLabMR(project.Root, "main", "t", "b", logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create GitLab MR")
}

func TestPlan361G16_Sync_GitPushAndPullWithBareRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git not installed: %v", err)
	}
	bareDir := t.TempDir()
	runSyncGit(t, bareDir, "init", "--bare", "-b", "main")

	repoDir := t.TempDir()
	initSyncGitRepo(t, repoDir)
	runSyncGit(t, repoDir, "remote", "add", "origin", bareDir)
	runSyncGit(t, repoDir, "push", "-u", "origin", "main")

	logger := logging.NewEventLogger(context.Background())
	cmd := &cobra.Command{Use: "sync"}
	var out bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))

	// Dry-run push with no commits ahead.
	require.NoError(t, gitPush(cmd, repoDir, false, logger, true))

	// Create a local commit so dry-run push sees commits ahead, then real push & pull.
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(repoDir, "ahead.txt"), []byte("ahead\n")))
	runSyncGit(t, repoDir, "add", "ahead.txt")
	runSyncGit(t, repoDir, "commit", "-m", "ahead commit")

	require.NoError(t, gitPush(cmd, repoDir, false, logger, true))
	assert.Contains(t, out.String(), "ahead commit")

	require.NoError(t, gitPush(cmd, repoDir, false, logger, false))
	require.NoError(t, gitPull(repoDir, false, logger, false))
}
