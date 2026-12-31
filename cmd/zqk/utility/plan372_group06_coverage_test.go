package utility

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/detector"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/validation"
)

func newWatcherFixture(t *testing.T) (*ConfigFileWatcher, string, string) {
	t.Helper()
	tmpDir := t.TempDir()
	internalDir := filepath.Join(tmpDir, paths.ProcessInternalDir)
	require.NoError(t, fileutil.MkdirAll(internalDir, paths.DirPerm755))
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	w := NewConfigFileWatcher(tmpDir, newTestCoordinator(), logger)
	return w, tmpDir, internalDir
}

func initCmdNoOut(t *testing.T, cmd *cobra.Command, root string) {
	t.Helper()
	initTestCmdContext(t, cmd, root, nil)
	var buf bytes.Buffer
	cmd.SetContext(pkgctx.WithCommandOutputWriter(cmd.Context(), &buf))
}

func attachOutputBuffer(t *testing.T, cmd *cobra.Command, root string) *bytes.Buffer {
	t.Helper()
	buf := new(bytes.Buffer)
	initTestCmdContext(t, cmd, root, nil)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(cmd.Context(), buf))
	return buf
}

func newConfiguredMigrateCmd(t *testing.T, source, target, phase string) *cobra.Command {
	t.Helper()
	cmd := NewMigrateCmd()
	require.NoError(t, cmd.Flags().Set("source", source))
	require.NoError(t, cmd.Flags().Set("target", target))
	require.NoError(t, cmd.Flags().Set("phase", phase))
	return cmd
}

func startWatcherWithPoll(t *testing.T, w *ConfigFileWatcher, interval time.Duration) context.Context {
	t.Helper()
	w.SetPollInterval(interval)
	ctx, cancel := context.WithCancel(pkgctx.NewSystemContext())
	t.Cleanup(cancel)
	require.NoError(t, w.Start(ctx))
	return ctx
}

func setupFakeMigrateBinary(t *testing.T, script string) string {
	t.Helper()
	binDir := t.TempDir()
	fakeBin := filepath.Join(binDir, "zqk-migrate")
	require.NoError(t, fileutil.WriteFile(fakeBin, []byte(script), paths.FilePerm755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return fakeBin
}

func TestScenarioBuilderConfig_AllFluentMethods(t *testing.T) {
	t.Parallel()
	sb := NewScenarioBuilder(t.TempDir(), nil, newTestCoordinator())
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	sb.config.Counts = nil
	sb.config.Diversity = nil
	sb.WithKinds("goal", "milestone").
		WithCount("goal", 12).
		WithDefaultCount(20).
		WithDiversity("goal", 0).
		WithDiversity("milestone", 99).
		WithDiversity("criteria", 6).
		WithDefaultDiversity(0).
		WithLinkProbability(-0.2).
		WithTimeRange(24 * time.Hour).
		WithStartTime(start)

	assert.Equal(t, []string{"goal", "milestone"}, sb.config.Kinds)
	assert.Equal(t, 12, sb.config.Counts["goal"])
	assert.Equal(t, 20, sb.config.DefaultCount)
	assert.Equal(t, 1, sb.config.Diversity["goal"])
	assert.Equal(t, 10, sb.config.Diversity["milestone"])
	assert.Equal(t, 6, sb.config.Diversity["criteria"])
	assert.Equal(t, 1, sb.config.DefaultDiversity)
	assert.Equal(t, 0.0, sb.config.LinkProbability)
	assert.Equal(t, 24*time.Hour, sb.config.TimeRange)
	assert.Equal(t, start, sb.config.StartTime)

	sb.WithDefaultDiversity(25).WithLinkProbability(2.5)
	assert.Equal(t, 10, sb.config.DefaultDiversity)
	assert.Equal(t, 1.0, sb.config.LinkProbability)
	sb.WithDefaultDiversity(4).WithLinkProbability(0.4)
	assert.Equal(t, 4, sb.config.DefaultDiversity)
	assert.Equal(t, 0.4, sb.config.LinkProbability)
}

func TestConfigFileWatcher_LifecycleAndPollFallback(t *testing.T) {
	t.Parallel()
	w, _, _ := newWatcherFixture(t)
	w.Stop() // no-op when not watching

	w.mu.Lock()
	w.pollInterval = 0
	w.mu.Unlock()
	assert.Equal(t, DefaultConfigPollInterval, w.getPollInterval())

	ctx := startWatcherWithPoll(t, w, 2*time.Millisecond)
	assert.Equal(t, 2*time.Millisecond, w.getPollInterval())
	err := w.Start(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already running")
	w.Stop()
}

func TestConfigFileWatcher_CreatedModifiedDeletedAndNilCoord(t *testing.T) {
	t.Parallel()
	w, _, internalDir := newWatcherFixture(t)
	ctx := pkgctx.NewSystemContext()
	cfgPath := filepath.Join(internalDir, "sample.yaml")

	reloads := 0
	w.RegisterFile("sample.yaml", "config_sample_changed", func() error {
		reloads++
		if reloads == 2 {
			return errors.New("reload boom")
		}
		return nil
	})
	// Missing and never existed -> no reload
	w.checkForChanges(ctx)
	assert.Equal(t, 0, reloads)

	// Created -> reload #1 (nil err)
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte("a: 1\n"), paths.FilePerm644))
	w.checkForChanges(ctx)
	assert.Equal(t, 1, reloads)

	// Modified -> reload #2 (returns err, logs warn)
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte("a: 12345\n"), paths.FilePerm644))
	w.checkForChanges(ctx)
	assert.Equal(t, 2, reloads)

	// Deleted -> emits deleted and clears MTime
	require.NoError(t, fileutil.Remove(cfgPath))
	w.checkForChanges(ctx)
	assert.True(t, w.watchedFiles["sample.yaml"].MTime.IsZero())

	// Nil coordinator path
	w.coordinator = nil
	w.emitFileChangeEvent(ctx, "sample.yaml", fileState{Path: cfgPath}, nil, configWatcherChangeDeleted)
}

func TestConfigFileWatcher_WatchLoopAndSetupDefaults(t *testing.T) {
	t.Parallel()
	w, _, internalDir := newWatcherFixture(t)
	existing := filepath.Join(internalDir, "id_prefixes_config.yaml")
	require.NoError(t, fileutil.WriteFile(existing, []byte("prefixes: {}\n"), paths.FilePerm644))

	w.SetupDefaultWatchers()
	for name, st := range w.watchedFiles {
		require.NotNil(t, st.ReloadFn, name)
		assert.NoError(t, st.ReloadFn())
	}

	triggered := make(chan struct{}, 1)
	w.RegisterFile("trigger.yaml", "config_trigger_changed", func() error {
		select {
		case triggered <- struct{}{}:
		default:
		}
		return nil
	})
	require.NoError(t, fileutil.WriteFile(filepath.Join(internalDir, "trigger.yaml"), []byte("x: 1\n"), paths.FilePerm644))

	startWatcherWithPoll(t, w, 2*time.Millisecond)
	<-triggered
}

func TestFixRegistration_HelpersAndEdgeBranches(t *testing.T) {
	t.Parallel()
	cmd := NewFixRegistrationCmd()
	require.NoError(t, cmd.Flags().Set("kind", "decision"))
	assert.NoError(t, cmd.Args(cmd, nil))

	assert.False(t, ensurePrefixForKind(nil, "decision", "DEC-"))
	cfg := &validation.IDPrefixesConfig{}
	assert.True(t, ensurePrefixForKind(cfg, "decision", "DEC-"))

	assert.Equal(t, "", getPrefixFromID("NOHYPHEN"))
	assert.Equal(t, "ADR-", getPrefixFromID("ADR-001"))

	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	validator, err := loadUtilityIDValidator()
	require.NoError(t, err)

	tmpRoot := t.TempDir()
	assert.Empty(t, findKindRegistrationIssues(tmpRoot, "unknown_kind_xyz", validator, logger))
	assert.Empty(t, findKindRegistrationIssues(tmpRoot, "decision", validator, logger))

	decDir := datacell.CellCASPrimaryDir(tmpRoot, "decisions")
	require.NoError(t, fileutil.MkdirAll(decDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(decDir, "BAD-001.yaml"), []byte(":::bad_yaml"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(decDir, "NOKIND-001.yml"), []byte("id: NOKIND-001\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(decDir, ".dot.yaml"), []byte("id: DOT-001\nkind: decision\n"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(decDir, "readme.txt"), []byte("ignore"), paths.FilePerm644))
	require.NoError(t, fileutil.WriteFile(filepath.Join(decDir, "DEC-001.yaml"), []byte("id: DEC-001\nkind: decision\n"), paths.FilePerm644))

	issues := findKindRegistrationIssues(tmpRoot, "decision", validator, logger)
	assert.Empty(t, issues)
}

func TestFixRegistration_ApplyFixErrorAndDedupe(t *testing.T) {
	t.Parallel()
	cmd := NewFixRegistrationCmd()
	logger := logging.GetLoggerFromProfile(string(pkgctx.ProfileSystem))
	tmpRoot := t.TempDir()

	issues := []registrationIssue{
		{ObjectID: "NOHYPHEN", Kind: "decision"},
		{ObjectID: "CUSTOM-001", Kind: "decision"},
		{ObjectID: "CUSTOM-002", Kind: "decision"},
	}
	// Missing id_prefixes config
	_, err := applyRegistrationFix(cmd, tmpRoot, issues, false, false, logger)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "id_prefixes config not found")

	// Invalid YAML in id_prefixes config
	cfgDir := filepath.Join(tmpRoot, paths.ProcessInternalConfigsDir)
	require.NoError(t, fileutil.MkdirAll(cfgDir, paths.DirPerm755))
	cfgPath := filepath.Join(cfgDir, paths.IdPrefixesConfigFile)
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte(":::invalid"), paths.FilePerm644))
	_, err = applyRegistrationFix(cmd, tmpRoot, issues, false, false, logger)
	require.Error(t, err)

	// Already-present prefix -> added is empty, no write error (fresh root avoids stampmemo cache)
	freshRoot := t.TempDir()
	freshCfgDir := filepath.Join(freshRoot, paths.ProcessInternalConfigsDir)
	require.NoError(t, fileutil.MkdirAll(freshCfgDir, paths.DirPerm755))
	freshCfgPath := filepath.Join(freshCfgDir, paths.IdPrefixesConfigFile)
	require.NoError(t, fileutil.WriteFile(freshCfgPath, []byte("kind_to_prefixes:\n  decision:\n    - CUSTOM-\n"), paths.FilePerm644))
	added, err := applyRegistrationFix(cmd, freshRoot, issues, false, true, logger)
	require.NoError(t, err)
	assert.Empty(t, added)
}

func TestRunMigrate_VerifyIntegrityFailure(t *testing.T) {
	setupFakeMigrateBinary(t, "#!/bin/sh\nexit 0\n")
	cmd := newConfiguredMigrateCmd(t, ".", "memgraph", "all")

	err := runMigrate(cmd, []string{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "integrity check failed")
}

func TestScenarioBuilderBuild_ErrorsAndBranches(t *testing.T) {
	h := newScenarioHarness(t, scenarioHarnessOpts{
		project:         &utilityProjectOpts{},
		targetSubdir:    "build-branches",
		processDir:      true,
		logger:          true,
		configTargetDir: true,
	})
	ctx := storage.WithSkipWriteBehind(context.Background())

	// Empty kinds error
	err := h.builder.Build(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no object kinds specified")

	// Unknown kind error
	h.builder.WithKinds("nonexistent_kind_xyz").WithCount("nonexistent_kind_xyz", 1)
	err = h.builder.Build(ctx)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to load spec")

	// Existing scenarioID + DefaultCount/DefaultDiversity + 10 objects progress branch
	h.builder.scenarioID = "SCN-EXISTING-001"
	h.builder.WithKinds(objects.KindGoal).
		WithCount(objects.KindGoal, 0).
		WithDefaultCount(10).
		WithDiversity(objects.KindGoal, 0).
		WithDefaultDiversity(7).
		WithLinkProbability(0.2)
	err = h.builder.Build(ctx)
	require.NoError(t, err)
	assert.Equal(t, 10, h.builder.generated[objects.KindGoal])
}

func TestScenarioBuilderBuild_AllKindSpecificFields(t *testing.T) {
	h := newScenarioHarness(t, scenarioHarnessOpts{logger: true, configTargetDir: true})
	kinds := []string{
		objects.KindAccount,
		scenarioBuilderKindBacklogItem,
		objects.KindGoal,
		objects.KindMilestone,
		objects.KindWorkstream,
		objects.KindRequirement,
		objects.KindCriteria,
		objects.KindTestCase,
		objects.KindAuditEvent,
		objects.KindChangeJournalEntry,
		objects.KindDocEntry,
	}
	for i, kind := range kinds {
		obj := h.builder.generateObject(kind, i, 8, nil, []string{"active"})
		assert.Equal(t, kind, obj[objects.FieldKeyKind], kind)
		assert.NotEmpty(t, obj[objects.FieldKeyTitle], kind)
	}
	assert.NoError(t, h.builder.createLinks(context.Background()))
}

func TestScenarioBuilderCommands_SourceRoutingAndErrors(t *testing.T) {
	proj := newUtilityTestProject(t, utilityProjectOpts{})
	targetDir := filepath.Join(proj.Root, "cmd-target")
	cmd := NewScenarioBuilderCmd()
	outBuf := attachOutputBuffer(t, cmd, proj.Root)
	require.NotNil(t, outBuf)

	sb := NewScenarioBuilder(targetDir, proj.FileStorage, newTestCoordinator())
	sb.logger = logging.NewEventLogger(pkgctx.NewSystemContext())

	// Missing data file error
	flags := &ScenarioBuilderFlags{DataFile: filepath.Join(proj.Root, "missing.yaml")}
	err := applyScenarioSourceFromFlags(cmd, sb, flags, targetDir)
	require.Error(t, err)

	// ScenarioID route (nonexistent scenario)
	flags = &ScenarioBuilderFlags{ScenarioID: "SCN-MISSING-999"}
	err = applyScenarioSourceFromFlags(cmd, sb, flags, targetDir)
	require.Error(t, err)

	// runScenarioBuilder missing target flag error
	badCmd := NewScenarioBuilderCmd()
	err = runScenarioBuilder(badCmd, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--target is required")
}

func TestScenarioBuilderCopy_HelpersAndBranches(t *testing.T) {
	h := newScenarioHarness(t, scenarioHarnessOpts{
		project:         &utilityProjectOpts{},
		targetSubdir:    "copy-helpers",
		processDir:      true,
		logger:          true,
		configTargetDir: true,
	})
	ctx := storage.WithSkipWriteBehind(context.Background())

	// validateCopyConfig empty
	require.Error(t, validateCopyConfig(&ScenarioCopyConfig{}))

	// openSourceStorage error via injectable factory
	origFactory := defaultSourceStorageFactoryProvider
	defaultSourceStorageFactoryProvider = func(_ context.Context, _ string) (*storage.StorageFactory, error) {
		return nil, errors.New("factory boom")
	}
	_, err := openSourceStorage(ctx, h.proj.Root)
	require.Error(t, err)
	_, err = setupCopyContext(ctx, &ScenarioCopyConfig{SourceProjectRoot: h.proj.Root}, h.builder.logger)
	require.Error(t, err)
	defaultSourceStorageFactoryProvider = origFactory

	// generateScenarioID variants
	idValidator, err := loadUtilityIDValidator()
	require.NoError(t, err)
	assert.Equal(t, "CUSTOM-001", h.builder.generateScenarioID("BLI-001", "backlog_item", &ScenarioCopyConfig{IDPrefixOverride: "CUSTOM-"}, idValidator))
	assert.Equal(t, "CUSTOM-RAW", h.builder.generateScenarioID("RAW", "backlog_item", &ScenarioCopyConfig{IDPrefixOverride: "CUSTOM-"}, idValidator))
	assert.Equal(t, "TEST-001", h.builder.generateScenarioID("BLI-001", "backlog_item", &ScenarioCopyConfig{}, idValidator))
	assert.Equal(t, "TEST-X", h.builder.generateScenarioID("X", "unknown_kind_xyz", &ScenarioCopyConfig{}, idValidator))

	// updateScenarioObject empty vs non-empty
	h.builder.scenarioID = ""
	updateScenarioObject(ctx, h.builder, &ScenarioCopyConfig{})
	h.builder.scenarioID = "SCN-NONEXISTENT-1"
	updateScenarioObject(ctx, h.builder, &ScenarioCopyConfig{ObjectIDs: []string{"BLI-001"}})
}

func TestScenarioBuilderCopy_HashPoliciesAndPII(t *testing.T) {
	h := newScenarioHarness(t, scenarioHarnessOpts{
		project:         &utilityProjectOpts{},
		targetSubdir:    "copy-policies",
		processDir:      true,
		logger:          true,
		configTargetDir: true,
	})
	ctx := storage.WithSkipWriteBehind(context.Background())

	// Seed BLI-001 in source project
	seedSourceBLI(t, h.proj.Root)

	cfg := &ScenarioCopyConfig{
		SourceProjectRoot: h.proj.Root,
		TargetDir:         h.root,
		ObjectIDs:         []string{"UNKNOWN-001", "BLI-999", "BLI-001"},
		FieldOverrides:    map[string]any{"status": "proposed"},
		SnapshotHashes:    map[string]string{"BLI-001": "stale-hash"},
	}

	// CaptureSnapshotHashes handles unknown kind & missing object gracefully
	require.NoError(t, h.builder.CaptureSnapshotHashes(ctx, cfg))
	assert.NotEmpty(t, cfg.SnapshotHashes["BLI-001"])

	// Test hash change policies: reject, reconstruct, include
	srcStore, err := openSourceStorage(ctx, h.proj.Root)
	require.NoError(t, err)
	obj := map[string]any{"id": "BLI-001", "kind": "backlog_item"}
	cfg.SnapshotHashes["BLI-001"] = "different-hash"

	cfg.ChangePolicy = "reject"
	_, ok := verifyObjectHash(ctx, h.builder, srcStore, "BLI-001", "backlog_item", cfg, obj)
	assert.False(t, ok)

	cfg.ChangePolicy = "reconstruct"
	_, ok = verifyObjectHash(ctx, h.builder, srcStore, "BLI-001", "backlog_item", cfg, obj)
	assert.True(t, ok)

	cfg.ChangePolicy = "include"
	_, ok = verifyObjectHash(ctx, h.builder, srcStore, "BLI-001", "backlog_item", cfg, obj)
	assert.True(t, ok)

	// filterPIIAndApplyOverrides excludes user_email and resets timestamps when PreserveState=false
	filtered := h.builder.filterPIIAndApplyOverrides(map[string]any{
		"id": "BLI-001", "status": "planned", "user_email": "x@y.com", "created_at": "2020-01-01T00:00:00Z",
	}, "backlog_item", nil, cfg)
	assert.NotContains(t, filtered, "user_email")
	assert.Equal(t, "proposed", filtered["status"])
	assert.Equal(t, "", filtered[objects.FieldKeyCreatedAt])
}

type stubScenarioStorage struct {
	storage.ObjectStorageProvider
	createErr error
	readSeq   []map[string]any
	readErr   error
	updateErr error
	created   []map[string]any
}

func (s *stubScenarioStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, obj map[string]any) error {
	if s.createErr != nil {
		return s.createErr
	}
	s.created = append(s.created, obj)
	return nil
}

func (s *stubScenarioStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
	if len(s.readSeq) > 0 {
		obj := s.readSeq[0]
		s.readSeq = s.readSeq[1:]
		return obj, nil
	}
	if s.readErr != nil {
		return nil, s.readErr
	}
	return map[string]any{}, nil
}

func (s *stubScenarioStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
	return s.updateErr
}

func TestPlan372G06_RunMigrate_AvailableSuccessAndFailure(t *testing.T) {
	origVerify := verifyMigrateBinaryAvailable
	t.Cleanup(func() { verifyMigrateBinaryAvailable = origVerify })
	verifyMigrateBinaryAvailable = func(_ *detector.BinaryDetector) bool { return true }

	fakeBin := setupFakeMigrateBinary(t, "#!/bin/sh\nexit 0\n")

	cmd := newConfiguredMigrateCmd(t, ".", "memgraph", "entity")
	cmd.Flags().Bool("verbose", false, "")
	require.NoError(t, cmd.Flags().Set("verbose", "true"))
	cmd.SetContext(context.Background())
	require.NoError(t, runMigrate(cmd, nil))

	// With system context and failing subprocess
	require.NoError(t, fileutil.WriteFile(fakeBin, []byte("#!/bin/sh\nexit 1\n"), paths.FilePerm755))
	cmd.SetContext(pkgctx.NewSystemContext())
	err := runMigrate(cmd, nil)
	require.ErrorContains(t, err, "migration failed")
}

func TestPlan372G06_FixRegistration_RunAndQuietBranches(t *testing.T) {
	proj := newUtilityTestProject(t, utilityProjectOpts{})
	cmd := NewFixRegistrationCmd()
	buf := attachOutputBuffer(t, cmd, proj.Root)

	decDir := datacell.CellCASPrimaryDir(proj.Root, "decisions")
	require.NoError(t, fileutil.MkdirAll(decDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(decDir, "BAD-001.yml"), []byte("id: BAD-001\nkind: decision\n"), paths.FilePerm644))

	cfgDir := filepath.Join(proj.Root, paths.ProcessInternalConfigsDir)
	require.NoError(t, fileutil.MkdirAll(cfgDir, paths.DirPerm755))
	cfgPath := filepath.Join(cfgDir, paths.IdPrefixesConfigFile)
	require.NoError(t, fileutil.WriteFile(cfgPath, []byte("kind_to_prefixes:\n  decision:\n    - DEC-\n"), paths.FilePerm644))

	// --fix --dry-run
	require.NoError(t, runFixRegistration(cmd, []string{"BAD-001"}, "", false, true, true, false))
	assert.Contains(t, buf.String(), "Dry run: would add 1 prefix(es)")

	// --fix --quiet
	buf.Reset()
	require.NoError(t, runFixRegistration(cmd, []string{"BAD-001"}, "", false, true, false, true))
	assert.Empty(t, buf.String())

	// --fix with missing config file -> error
	require.NoError(t, fileutil.Remove(cfgPath))
	require.ErrorContains(t, runFixRegistration(cmd, []string{"BAD-001"}, "", false, true, false, false), "id_prefixes config not found")
}

func TestPlan372G06_ScenarioBuilderBuild_ErrorAndDiversityBranches(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(datacell.ProcessPrimaryDir(root), paths.DirPerm755))
	stub := &stubScenarioStorage{}
	sb := NewScenarioBuilder(root, stub, newTestCoordinator())
	sb.logger = logging.NewEventLogger(pkgctx.NewSystemContext())
	ctx := context.Background()

	// TargetDir pointing to a file fails MkdirAll in Build and BuildFromObjects
	fileTarget := filepath.Join(t.TempDir(), "file-target")
	require.NoError(t, fileutil.WriteFile(fileTarget, []byte("x"), paths.FilePerm644))
	sb.config.TargetDir = fileTarget
	sb.config.Kinds = []string{objects.KindGoal}
	require.ErrorContains(t, sb.Build(ctx), "failed to create target directory")

	sb.copyConfig = &ScenarioCopyConfig{TargetDir: fileTarget, ObjectIDs: []string{"GOAL-001"}}
	require.ErrorContains(t, sb.Build(ctx), "failed to create target directory")

	// dataFileObjects branch + Create error continuation
	sb.copyConfig = nil
	sb.config.TargetDir = root
	sb.dataFileObjects = []map[string]any{{objects.FieldKeyKind: objects.KindGoal}}
	require.NoError(t, sb.Build(ctx))

	sb.generated = make(map[string]int)
	stub.createErr = errors.New("create boom")
	require.NoError(t, sb.generateObjectsForKind(ctx, objects.KindGoal, 2, 2))
	assert.Equal(t, 0, sb.generated[objects.KindGoal])

	// Low diversity branch for backlog_item, requirement, test_case
	for _, k := range []string{scenarioBuilderKindBacklogItem, objects.KindRequirement, objects.KindTestCase} {
		obj := sb.generateObject(k, 0, 2, &objects.Spec{SchemaVersion: objects.DefaultSchemaVersion}, []string{"draft"})
		assert.Equal(t, k, obj[objects.FieldKeyKind])
	}
}

func TestPlan372G06_ScenarioBuilderCommands_RunAndDataFileBranches(t *testing.T) {
	proj := newUtilityTestProject(t, utilityProjectOpts{resetCacheHandler: true, shutdownHashRegistries: true})
	targetDir := filepath.Join(t.TempDir(), "scn-cmd")

	// Dry-run with --kinds
	dryCmd := NewScenarioBuilderCmd()
	initCmdNoOut(t, dryCmd, proj.Root)
	require.NoError(t, dryCmd.Flags().Set("target", targetDir))
	require.NoError(t, dryCmd.Flags().Set("kinds", "goal"))
	require.NoError(t, dryCmd.Flags().Set("dry-run", "true"))
	require.NoError(t, runScenarioBuilder(dryCmd, nil))

	// Non-dry-run with --kinds and --count
	buildCmd := NewScenarioBuilderCmd()
	initCmdNoOut(t, buildCmd, proj.Root)
	require.NoError(t, buildCmd.Flags().Set("target", filepath.Join(t.TempDir(), "scn-build")))
	require.NoError(t, buildCmd.Flags().Set("kinds", "goal"))
	require.NoError(t, buildCmd.Flags().Set("count", "goal=1"))
	require.NoError(t, runScenarioBuilder(buildCmd, nil))

	// Dry-run with --object-ids
	copyCmd := NewScenarioBuilderCmd()
	initCmdNoOut(t, copyCmd, proj.Root)
	require.NoError(t, copyCmd.Flags().Set("target", targetDir))
	require.NoError(t, copyCmd.Flags().Set("object-ids", "GOAL-001"))
	require.NoError(t, copyCmd.Flags().Set("source-project", proj.Root))
	require.NoError(t, copyCmd.Flags().Set("dry-run", "true"))
	require.NoError(t, runScenarioBuilder(copyCmd, nil))

	// Empty data file and valid data file
	sb := NewScenarioBuilder(targetDir, setupTestStorageProvider(t, targetDir), newTestCoordinator())
	sb.logger = logging.NewEventLogger(pkgctx.NewSystemContext())
	emptyYAML := filepath.Join(t.TempDir(), "empty.yaml")
	require.NoError(t, fileutil.WriteFile(emptyYAML, []byte(""), paths.FilePerm644))
	require.ErrorContains(t, applyScenarioSourceFromFlags(dryCmd, sb, &ScenarioBuilderFlags{DataFile: emptyYAML}, targetDir), "no objects loaded from data file")

	validYAML := filepath.Join(t.TempDir(), "valid.yaml")
	require.NoError(t, fileutil.WriteFile(validYAML, []byte("- kind: goal\n  id: GOAL-DF-1\n  title: DF\n  status: active\n"), paths.FilePerm644))
	require.NoError(t, applyScenarioSourceFromFlags(dryCmd, sb, &ScenarioBuilderFlags{DataFile: validYAML}, targetDir))
	assert.Len(t, sb.dataFileObjects, 1)
}

func TestPlan372G06_ScenarioBuilderCopy_ErrorAndStubPaths(t *testing.T) {
	origFactory := defaultSourceStorageFactoryProvider
	t.Cleanup(func() { defaultSourceStorageFactoryProvider = origFactory })
	defaultSourceStorageFactoryProvider = func(_ context.Context, _ string) (*storage.StorageFactory, error) {
		return nil, errors.New("factory boom")
	}

	stub := &stubScenarioStorage{readErr: errors.New("read boom"), updateErr: errors.New("update boom")}
	sb := NewScenarioBuilder(t.TempDir(), stub, newTestCoordinator())
	sb.logger = logging.NewEventLogger(pkgctx.NewSystemContext())
	ctx := context.Background()

	cfg := &ScenarioCopyConfig{ObjectIDs: []string{"GOAL-1"}}
	require.ErrorContains(t, sb.CaptureSnapshotHashes(ctx, cfg), "failed to create source storage factory")
	require.ErrorContains(t, sb.CopyObjectsFromProject(ctx, cfg), "failed to create source storage factory")

	idVal, err := loadUtilityIDValidator()
	require.NoError(t, err)
	copyCtx := &CopyContext{SourceStorage: stub, IDValidator: idVal, CopiedObjects: map[string]string{}}
	require.NoError(t, copySingleObject(ctx, sb, copyCtx, "UNKNOWN-1", cfg))
	require.Error(t, copySingleObject(ctx, sb, copyCtx, "GOAL-1", cfg))

	stub.readErr = nil
	stub.createErr = errors.New("create boom")
	stub.readSeq = []map[string]any{{objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyTitle: "T"}}
	require.NoError(t, copySingleObject(ctx, sb, copyCtx, "GOAL-1", cfg))

	// updateReferences Read error and Update error
	stub.readSeq = []map[string]any{{objects.FieldKeyOwnerRef: "ACC-1"}}
	stub.readErr = errors.New("read err")
	require.NoError(t, sb.updateReferences(ctx, map[string]string{"ACC-1": "TEST-1", "G-2": "TEST-2"}, cfg))
}

func seedSourceBLI(t *testing.T, projRoot string) {
	t.Helper()
	itemsDir := filepath.Join(datacell.ProcessPrimaryDir(projRoot), "backlog_items")
	require.NoError(t, fileutil.MkdirAll(itemsDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(itemsDir, "BLI-001.yaml"),
		[]byte("id: BLI-001\nkind: backlog_item\ntitle: Source\nstatus: planned\nuser_email: a@b.com\n"), paths.FilePerm644))
}

func TestPlan372G06_ScenarioBuilderCopy_HappyPathAndRefs(t *testing.T) {
	h := newScenarioHarness(t, scenarioHarnessOpts{
		project:         &utilityProjectOpts{},
		targetSubdir:    "copy-happy",
		processDir:      true,
		logger:          true,
		configTargetDir: true,
	})
	ctx := storage.WithSkipWriteBehind(context.Background())
	seedSourceBLI(t, h.proj.Root)

	stub := &stubScenarioStorage{readSeq: []map[string]any{{
		objects.FieldKeyOwnerRef:     "ACC-1",
		objects.FieldKeyCriteriaRefs: []any{"CRIT-1", "CRIT-OTHER"},
	}}}
	h.builder.storage = stub
	cfg := &ScenarioCopyConfig{
		SourceProjectRoot: h.proj.Root,
		TargetDir:         h.root,
		ObjectIDs:         []string{"BLI-001", "BLI-MISSING"},
		NamespaceOverride: "test:ns",
		FieldOverrides:    map[string]any{"status": "proposed"},
	}
	require.NoError(t, h.builder.CopyObjectsFromProject(ctx, cfg))
	assert.Equal(t, 1, calculateTotalCopied(h.builder.generated))

	// updateReferences happy path for both string and []any refs
	require.NoError(t, h.builder.updateReferences(ctx, map[string]string{"ACC-1": "TEST-ACC-1", "CRIT-1": "TEST-CRIT-1"}, cfg))
}
