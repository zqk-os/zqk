package utility

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/system"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	specbuilders "github.com/zqk-os/zqk/pkg/specbuilder/builders"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newParallelLoggerHarness(t *testing.T) (scenarioHarness, context.Context) {
	t.Helper()
	t.Parallel()
	return newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true, logger: true}), context.Background()
}

func createTestFile(t *testing.T, path, content string, mtime time.Time) {
	t.Helper()
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(path), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(path, []byte(content), paths.FilePerm600))
	if !mtime.IsZero() {
		require.NoError(t, fileutil.Chtimes(path, mtime, mtime))
	}
}

func seedTestScenarioObj(t *testing.T, sb *ScenarioBuilder, id, title string, withConfig bool) {
	t.Helper()
	obj := map[string]any{
		objects.FieldKeyID:     id,
		objects.FieldKeyKind:   objects.KindScenario,
		objects.FieldKeyTitle:  title,
		objects.FieldKeyStatus: scenarioBuilderStatusProposed,
	}
	if withConfig {
		obj[objects.FieldKeyDataGenerationConfig] = map[string]any{
			"kinds":             []any{objects.KindGoal},
			"counts":            map[string]any{objects.KindGoal: 3},
			"default_count":     10,
			"diversity":         map[string]any{objects.KindGoal: 2},
			"default_diversity": 4,
			"link_probability":  0.5,
			"time_range":        "24h",
			"start_time":        "2026-01-01T00:00:00Z",
		}
	}
	require.NoError(t, sb.storage.Create(context.Background(), sb.secCtx, obj))
}

func TestPlan372G08_EnsureScenarioBuilderDirs(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "scenario-target")
	require.NoError(t, ensureScenarioBuilderDirs(dir))
	_, err := fileutil.Stat(datacell.ProcessPrimaryDir(dir))
	require.NoError(t, err)

	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	createTestFile(t, blockingFile, "x", time.Time{})
	err = ensureScenarioBuilderDirs(blockingFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create target directory")
}

func TestPlan372G08_ResolveScenarioBuilderProfile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, ensureScenarioBuilderDirs(dir))
	t.Chdir(dir)
	t.Cleanup(func() { cli.UnregisterStorageForProjectRoot(dir) })

	cmd := &cobra.Command{Use: "test"}
	cmd.SetContext(context.Background())
	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)
	assert.NotEmpty(t, resolveScenarioBuilderProfile(proc))

	proc.Context().Profile = "custom-profile"
	assert.Equal(t, "custom-profile", resolveScenarioBuilderProfile(proc))

	proc.Context().Profile = ""
	opCtx := pkgctx.WithLoggingContext(context.Background(), &pkgctx.LoggingContext{Profile: "op-profile"})
	cmd2 := &cobra.Command{Use: "test2"}
	cmd2.SetContext(opCtx)
	proc2, err := cli.NewProcessor(cmd2)
	require.NoError(t, err)
	proc2.Context().Profile = ""
	assert.Equal(t, "op-profile", resolveScenarioBuilderProfile(proc2))
}

func TestPlan372G08_RegisterAndHandleScenarioCache(t *testing.T) {
	prev := storage.GetCacheOperationHandler()
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true})
	t.Chdir(h.root)
	t.Cleanup(func() {
		storage.SetCacheOperationHandler(prev)
		cli.UnregisterStorageForProjectRoot(h.root)
	})
	cache := system.GetGlobalObjectIDCache()
	registerScenarioCacheHandler(h.builder, h.root, cache)

	handler := storage.GetCacheOperationHandler()
	require.NotNil(t, handler)

	objPath := filepath.Join(h.root, "obj.yaml")
	createTestFile(t, objPath, "id: GOAL-001\n", time.Time{})

	cases := []struct {
		name string
		ctx  *pkgctx.CacheContext
	}{
		{name: "update_empty_path", ctx: &pkgctx.CacheContext{Operation: pkgctx.CacheOperationUpdate, NewID: "GOAL-001"}},
		{name: "update_with_path", ctx: &pkgctx.CacheContext{Operation: pkgctx.CacheOperationUpdate, NewID: "GOAL-001", Kind: objects.KindGoal, FilePath: objPath}},
		{name: "invalidate", ctx: &pkgctx.CacheContext{Operation: pkgctx.CacheOperationInvalidate, OldID: "GOAL-001"}},
		{name: "invalidate_and_update", ctx: &pkgctx.CacheContext{Operation: pkgctx.CacheOperationInvalidateAndUpdate, OldID: "GOAL-001", NewID: "GOAL-002", Kind: objects.KindGoal, FilePath: objPath}},
		{name: "unknown_op", ctx: &pkgctx.CacheContext{Operation: pkgctx.CacheOperation("noop")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, handler(tc.ctx))
		})
	}
}

func TestPlan372G08_CreateScenarioBuilder(t *testing.T) {
	targetDir := filepath.Join(t.TempDir(), "sb-root")
	require.NoError(t, ensureScenarioBuilderDirs(targetDir))
	t.Chdir(targetDir)
	cmd := NewScenarioBuilderCmd()
	cmd.SetContext(context.Background())

	prev := storage.GetCacheOperationHandler()
	t.Cleanup(func() {
		storage.SetCacheOperationHandler(prev)
		cli.UnregisterStorageForProjectRoot(targetDir)
	})

	sb, err := createScenarioBuilder(cmd, targetDir)
	require.NoError(t, err)
	require.NotNil(t, sb)
	assert.Equal(t, targetDir, sb.config.TargetDir)

	blockingFile := filepath.Join(t.TempDir(), "file")
	createTestFile(t, blockingFile, "x", time.Time{})
	_, err = createScenarioBuilder(cmd, blockingFile)
	require.Error(t, err)
}

func TestPlan372G08_HandleCopyObjects(t *testing.T) {
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true})
	cmd := NewScenarioBuilderCmd()

	flagsDry := &ScenarioBuilderFlags{
		SourceProject:     h.root,
		TargetDir:         h.root,
		ObjectIDs:         []string{"GOAL-001", "BLI-001"},
		IDPrefixOverride:  "SCN",
		NamespaceOverride: "NS",
		FieldOverrides:    map[string]any{"status": "proposed"},
		DryRun:            true,
	}
	require.NoError(t, handleCopyObjects(cmd, h.builder, flagsDry))
	require.NotNil(t, h.builder.copyConfig)
	assert.Equal(t, []string{"GOAL-001", "BLI-001"}, h.builder.copyConfig.ObjectIDs)

	t.Chdir(t.TempDir())
	err := handleCopyObjects(cmd, h.builder, &ScenarioBuilderFlags{TargetDir: h.root})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not find source project root")
}

func TestPlan372G08_HandleLoadFromScenarioAndFlags(t *testing.T) {
	t.Parallel()
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true})
	seedTestScenarioObj(t, h.builder, "SCE-101", "alpha-scenario", true)

	require.NoError(t, handleLoadFromScenario(h.builder, "SCE-101", h.root))
	assert.Equal(t, "SCE-101", h.builder.scenarioID)

	targetByName := filepath.Join(t.TempDir(), "alpha-scenario")
	require.NoError(t, handleLoadFromScenario(h.builder, "SCE-MISSING", targetByName))
	assert.Equal(t, "SCE-101", h.builder.scenarioID)

	err := handleLoadFromScenario(h.builder, "SCE-MISSING", filepath.Join(t.TempDir(), "no-match"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load from scenario object")

	require.Error(t, configureBuilderFromFlags(h.builder, &ScenarioBuilderFlags{}))
	flags := &ScenarioBuilderFlags{
		Kinds:            []string{objects.KindGoal, objects.KindMilestone},
		Counts:           map[string]int{objects.KindGoal: 4},
		Diversity:        map[string]int{objects.KindGoal: 2},
		DefaultCount:     8,
		DefaultDiversity: 3,
		LinkProb:         0.25,
		TimeRange:        12 * time.Hour,
	}
	require.NoError(t, configureBuilderFromFlags(h.builder, flags))
	assert.Equal(t, 4, h.builder.config.Counts[objects.KindGoal])
	require.NoError(t, handleDryRun(h.builder, flags.Kinds))

	h.builder.config.Kinds = nil
	require.NoError(t, handleDryRun(h.builder, []string{objects.KindGoal}))
}

func TestPlan372G08_CopyFileAndDirectory(t *testing.T) {
	t.Parallel()
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true})

	srcDir := filepath.Join(t.TempDir(), "src")
	dstDir := filepath.Join(t.TempDir(), "dst")
	createTestFile(t, filepath.Join(srcDir, "keep.txt"), "hello", time.Time{})
	createTestFile(t, filepath.Join(srcDir, "sub", "nested.txt"), "world", time.Time{})
	createTestFile(t, filepath.Join(srcDir, ".hidden"), "skip", time.Time{})
	createTestFile(t, filepath.Join(srcDir, ".hiddendir", "f.txt"), "skip", time.Time{})

	require.NoError(t, h.builder.copyDirectory(srcDir, dstDir))
	data, err := fileutil.ReadFile(filepath.Join(dstDir, "sub", "nested.txt"))
	require.NoError(t, err)
	assert.Equal(t, "world", string(data))
	_, err = fileutil.Stat(filepath.Join(dstDir, ".hidden"))
	assert.True(t, fileutil.IsNotExist(err))

	require.Error(t, h.builder.copyDirectory(filepath.Join(t.TempDir(), "missing"), dstDir))
	require.Error(t, h.builder.copyDirectory(filepath.Join(srcDir, "keep.txt"), dstDir))
	require.Error(t, h.builder.copyFile(filepath.Join(srcDir, "missing.txt"), filepath.Join(dstDir, "x.txt")))
}

func TestPlan372G08_SetupInfrastructure(t *testing.T) {
	t.Parallel()
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true, logger: true})
	internalSrc := filepath.Join(h.root, paths.ProcessInternalDir)
	createTestFile(t, filepath.Join(internalSrc, "id_prefixes_config.yaml"), "prefixes: {}\n", time.Time{})

	h.builder.projectRoot = h.root
	require.NoError(t, h.builder.setupInfrastructure())

	profilePath := filepath.Join(h.root, "pkg", "cli", "profiles", ScenarioBuilderProfileName+".yaml")
	_, err := fileutil.Stat(profilePath)
	require.NoError(t, err)

	hBad := newScenarioHarness(t, scenarioHarnessOpts{})
	blocking := filepath.Join(t.TempDir(), "file")
	createTestFile(t, blocking, "x", time.Time{})
	hBad.builder.config.TargetDir = blocking
	require.Error(t, hBad.builder.setupInfrastructure())
}

func TestPlan372G08_InfrastructureConfigBootstrap(t *testing.T) {
	t.Parallel()
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true, logger: true})
	srcProj := t.TempDir()
	srcInternal := filepath.Join(srcProj, paths.ProcessInternalDir)
	tOld := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	tNew := time.Now().Add(-1 * time.Hour).Truncate(time.Second)
	createTestFile(t, filepath.Join(srcInternal, "id_prefixes_config.yaml"), "v1: true\n", tOld)
	createTestFile(t, filepath.Join(srcInternal, "paths_config.yaml"), "p: 1\n", tOld)

	h.builder.projectRoot = srcProj
	targetInternal := filepath.Join(h.root, paths.ProcessInternalDir)
	require.NoError(t, h.builder.copyBootstrapConfigFiles(targetInternal))

	// Second call when up-to-date should skip all files and return infraErrNoBootstrapConfigToCopy
	err := h.builder.copyBootstrapConfigFiles(targetInternal)
	require.Error(t, err)
	assert.Contains(t, err.Error(), infraErrNoBootstrapConfigToCopy)

	// Touch source newer -> triggers update path
	createTestFile(t, filepath.Join(srcInternal, "id_prefixes_config.yaml"), "v2: true\n", tNew)
	require.NoError(t, h.builder.copyBootstrapConfigFiles(targetInternal))

	hNoSrc := newScenarioHarness(t, scenarioHarnessOpts{logger: true})
	hNoSrc.builder.projectRoot = t.TempDir()
	hNoSrc.builder.config.TargetDir = filepath.Join(t.TempDir(), "sub")
	_, err = hNoSrc.builder.findBootstrapSourceDir(GetNoOpMetricRecorder())
	require.Error(t, err)
}

func TestPlan372G08_InfrastructureGenerators(t *testing.T) {
	t.Parallel()
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true, logger: true})

	specsDir := filepath.Join(h.root, "specs")
	count, err := h.builder.generateSpecs(specsDir)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, count, 0)

	specGen := specbuilders.NewSpecGenerator(specsDir)
	genCount, errCount := h.builder.generateSpecsFromOntologies(specGen, []string{"nonexistent_ontology_1", "nonexistent_ontology_2"})
	assert.Equal(t, 0, genCount)
	assert.Equal(t, 2, errCount)

	createTestFile(t, filepath.Join(specsDir, "sample.yaml"), "kind: goal\n", time.Time{})
	h.builder.reportGeneratedSpecFiles(specsDir)
	h.builder.reportGeneratedSpecFiles(filepath.Join(t.TempDir(), "missing"))

	lifecyclesDir := filepath.Join(h.root, "lifecycles")
	lcCount, err := h.builder.generateLifecycles(lifecyclesDir)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, lcCount, 0)

	blockingFile := filepath.Join(t.TempDir(), "file")
	createTestFile(t, blockingFile, "x", time.Time{})
	_, err = h.builder.generateSpecs(filepath.Join(blockingFile, "sub"))
	require.Error(t, err)
	_, err = h.builder.generateLifecycles(filepath.Join(blockingFile, "sub"))
	require.Error(t, err)
}

func TestPlan372G08_LifecycleCreator(t *testing.T) {
	h, ctx := newParallelLoggerHarness(t)

	// Missing lifecycles dir -> nil
	require.NoError(t, h.builder.createLifecycleObjects(ctx))

	lcDir := filepath.Join(h.root, paths.ProcessInternalLifecyclesDir)
	validYAML := `object_type: goal
extends: base_object
status_mapping:
  active: in_progress
statuses:
  - value: proposed
    display: Proposed
    origin: true
    description: Initial
    preconditions: ["has_title"]
  - value: completed
    display: Completed
    terminal: true
    archive: true
    system: true
transitions:
  - from: proposed
    to: completed
    description: Complete
    manual: true
    auto: false
    preconditions: ["all_done"]
percent_complete:
  method: status_based
  default_by_status:
    proposed: 0
    completed: 100
  milestone_based:
    m1: 50
`
	createTestFile(t, filepath.Join(lcDir, "goal_lifecycle.yaml"), validYAML, time.Time{})
	createTestFile(t, filepath.Join(lcDir, "bad1_lifecycle.yml"), ":::invalid_yaml", time.Time{})
	createTestFile(t, filepath.Join(lcDir, "ignored.txt"), "skip", time.Time{})
	createTestFile(t, filepath.Join(lcDir, "skip_lifecycle.yaml.bak"), "skip", time.Time{})
	require.NoError(t, fileutil.MkdirAll(filepath.Join(lcDir, "subdir"), paths.DirPerm755))

	require.NoError(t, h.builder.createLifecycleObjects(ctx))
	// Second run skips already existing LIFECYCLE-GOAL-001
	require.NoError(t, h.builder.createLifecycleObjects(ctx))

	assert.Equal(t, "BLI", getObjectTypeAbbreviationForLifecycle(scenarioBuilderKindBacklogItem))
	assert.Equal(t, "TEST-CASE", getObjectTypeAbbreviationForLifecycle("test_case"))
}

func TestPlan372G08_ScenarioLifecycleMethods(t *testing.T) {
	h, ctx := newParallelLoggerHarness(t)

	h.builder.config.Kinds = []string{objects.KindGoal}
	h.builder.config.Counts = map[string]int{objects.KindGoal: 5}
	cfg := h.builder.buildDataGenerationConfig()
	assert.Equal(t, []string{objects.KindGoal}, cfg["kinds"])

	require.NoError(t, h.builder.createOrUpdateScenarioObject(ctx, "Beta Scenario", ""))
	foundID, err := h.builder.findScenarioByName(ctx, "beta")
	require.NoError(t, err)
	assert.NotEmpty(t, foundID)

	byID, err := h.builder.findScenarioByName(ctx, foundID)
	require.NoError(t, err)
	assert.Equal(t, foundID, byID)

	require.NoError(t, h.builder.createOrUpdateScenarioObject(ctx, "Beta Scenario", foundID))
	require.NoError(t, h.builder.LoadFromScenarioObject(ctx, foundID))

	_, err = h.builder.findScenarioByName(ctx, "nonexistent-scenario-xyz")
	require.Error(t, err)
	require.Error(t, h.builder.LoadFromScenarioObject(ctx, "SCN-999999"))
}

func TestPlan372G08_CacheAndDirErrorPaths(t *testing.T) {
	prev := storage.GetCacheOperationHandler()
	t.Cleanup(func() { storage.SetCacheOperationHandler(prev) })

	targetWithFileProcess := t.TempDir()
	createTestFile(t, datacell.ProcessPrimaryDir(targetWithFileProcess), "x", time.Time{})
	err := ensureScenarioBuilderDirs(targetWithFileProcess)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to create process directory")

	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true})
	registerScenarioCacheHandler(h.builder, h.root, system.GetGlobalObjectIDCache())
	handler := storage.GetCacheOperationHandler()
	missingPath := filepath.Join(h.root, "does-not-exist.yaml")
	require.Error(t, handler(&pkgctx.CacheContext{Operation: pkgctx.CacheOperationUpdate, NewID: "GOAL-ERR", Kind: objects.KindGoal, FilePath: missingPath}))
	require.Error(t, handler(&pkgctx.CacheContext{Operation: pkgctx.CacheOperationInvalidateAndUpdate, OldID: "GOAL-ERR", NewID: "GOAL-ERR2", Kind: objects.KindGoal, FilePath: missingPath}))
}

func TestPlan372G08_HandleCopyObjectsNonDryRun(t *testing.T) {
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true, logger: true})
	cmd := NewScenarioBuilderCmd()
	flags := &ScenarioBuilderFlags{
		SourceProject: h.root,
		TargetDir:     h.root,
		ObjectIDs:     []string{"GOAL-MISSING"},
		DryRun:        false,
	}
	err := handleCopyObjects(cmd, h.builder, flags)
	assert.NotNil(t, h.builder.copyConfig)
	if err != nil {
		assert.NotEmpty(t, err.Error())
	}
}

func TestPlan372G08_InfrastructureEdgePaths(t *testing.T) {
	h, ctx := newParallelLoggerHarness(t)
	require.NotNil(t, ctx)
	createTestFile(t, filepath.Join(h.root, "pkg"), "blocking-file", time.Time{})
	h.builder.projectRoot = t.TempDir()
	require.NoError(t, h.builder.setupInfrastructure())

	srcFile := filepath.Join(t.TempDir(), "src.txt")
	createTestFile(t, srcFile, "data", time.Time{})
	blockingDir := filepath.Join(t.TempDir(), "file")
	createTestFile(t, blockingDir, "x", time.Time{})
	require.Error(t, h.builder.copyFile(srcFile, filepath.Join(blockingDir, "out.txt")))
	require.Error(t, h.builder.copyFile(srcFile, t.TempDir()))
}

func TestPlan372G08_ConfigEdgePaths(t *testing.T) {
	h := newScenarioHarness(t, scenarioHarnessOpts{processDir: true, configTargetDir: true, logger: true})
	projRoot := t.TempDir()
	createTestFile(t, filepath.Join(projRoot, paths.ProcessInternalDir, "namespaces_config.yaml"), "ns: {}\n", time.Time{})
	t.Chdir(projRoot)
	h.builder.projectRoot = ""
	found, err := h.builder.findBootstrapSourceDir(GetNoOpMetricRecorder())
	require.NoError(t, err)
	assert.Contains(t, found, paths.ProcessInternalDir)

	h.builder.notifyBootstrapFileCopied("f.yaml", "s", "t", time.Now(), true, func() error { return errors.New("reload err") })
	h.builder.coordinator = nil
	h.builder.notifyBootstrapFileCopied("f.yaml", "s", "t", time.Now(), false, nil)

	blocking := filepath.Join(t.TempDir(), "file")
	createTestFile(t, blocking, "x", time.Time{})
	require.Error(t, h.builder.copyConfigFile(filepath.Join(t.TempDir(), "missing"), filepath.Join(t.TempDir(), "out")))
	require.Error(t, h.builder.copyConfigFile(blocking, filepath.Join(blocking, "out")))
	require.Error(t, h.builder.copyConfigFile(blocking, t.TempDir()))
}

func TestPlan372G08_LifecycleAbbrevsAndReadDirError(t *testing.T) {
	h, ctx := newParallelLoggerHarness(t)
	badTarget := t.TempDir()
	h.builder.config.TargetDir = badTarget
	createTestFile(t, filepath.Join(badTarget, paths.ProcessInternalLifecyclesDir), "not-a-dir", time.Time{})
	err := h.builder.createLifecycleObjects(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read lifecycles directory")

	abbrevs := map[string]string{
		objects.KindAccount: "ACC", objects.KindWorkstream: "WS", objects.KindGoal: "GOAL",
		objects.KindMilestone: "MIL", objects.KindCriteria: "CRIT", objects.KindRequirement: "REQ",
		scenarioBuilderKindBacklogItem: "BLI", objects.KindDocEntry: "DOC", objects.KindBaseObject: "BASE",
	}
	for kind, want := range abbrevs {
		assert.Equal(t, want, getObjectTypeAbbreviationForLifecycle(kind))
	}
}
