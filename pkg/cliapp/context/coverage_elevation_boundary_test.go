package context

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/zqk-os/zqk/pkg/cli"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestBrandSettings_ErrorAndWorktreeValidationBoundaries(t *testing.T) {
	base := t.TempDir()

	// ResolveSnapshotBackupDir with empty projectRoot cleans relative path directly.
	s := &BrandSettings{KernelState: BrandSettingsKernelState{SnapshotBackupDir: "rel/../backups"}}
	if got := s.ResolveSnapshotBackupDir(""); got != "backups" {
		t.Fatalf("ResolveSnapshotBackupDir(\"\") = %q, want %q", got, "backups")
	}

	// LoadBrandSettingsFromFile on a directory triggers non-IsNotExist read error.
	if _, _, err := LoadBrandSettingsFromFile(base); err == nil {
		t.Fatal("expected read error when settingsPath is a directory")
	}

	// EnsureTestRootBrandSettingsFiles returns error when config path is blocked by a file.
	blockedRoot := filepath.Join(base, "blocked-test-root")
	if err := fileutil.MkdirAll(blockedRoot, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(blockedRoot, paths.ConfigDir), []byte("file"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zqkenv.TestRoot().Name(), blockedRoot)
	if err := EnsureTestRootBrandSettingsFiles(blockedRoot); err == nil {
		t.Fatal("expected EnsureDir error when config is a regular file")
	}
	t.Setenv(zqkenv.TestRoot().Name(), "")

	// Non-worktree hint root missing config/zqk.yaml returns LoadBrandSettings error.
	noCfgRoot := filepath.Join(base, "plain-no-cfg")
	if err := fileutil.MkdirAll(filepath.Join(noCfgRoot, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), noCfgRoot)
	if _, _, err := ResolveProjectRootFromSettings(noCfgRoot); err == nil {
		t.Fatal("expected missing brand settings error for non-worktree root")
	}
}

func TestResolveProjectRootFromSettings_WorktreeMisconfigBoundaries(t *testing.T) {
	wtBase := filepath.Join(fileutil.TempDir(), "zqk-worktrees", fmt.Sprintf("plan296-%d", os.Getpid()))
	t.Cleanup(func() {
		if err := fileutil.RemoveAll(wtBase); err != nil {
			t.Errorf("cleanup %s: %v", wtBase, err)
		}
	})

	// 1. Worktree with config/zqk.yaml lacking paths.project_root is rejected.
	wtNoBinding := filepath.Join(wtBase, "ATK-no-binding")
	if err := fileutil.EnsureDir(filepath.Join(wtNoBinding, paths.ProjectDataDir)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.EnsureDir(filepath.Join(wtNoBinding, paths.ConfigDir)); err != nil {
		t.Fatal(err)
	}
	cfgNoBinding := filepath.Join(wtNoBinding, paths.ConfigDir, paths.ZqkConfigFileName)
	if err := fileutil.WriteFile(cfgNoBinding, []byte("version: \"1.0.0\"\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), wtNoBinding)
	if _, _, err := ResolveProjectRootFromSettings(wtNoBinding); err == nil || !strings.Contains(err.Error(), "agent worktree") {
		t.Fatalf("expected agent worktree rejection for unbound worktree, got %v", err)
	}

	// 2. Worktree pointing paths.project_root at another agent worktree is rejected.
	wtTarget := filepath.Join(wtBase, "ATK-target")
	if err := fileutil.EnsureDir(filepath.Join(wtTarget, paths.ProjectDataDir)); err != nil {
		t.Fatal(err)
	}
	wtLoop := filepath.Join(wtBase, "ATK-points-to-wt")
	if err := fileutil.EnsureDir(filepath.Join(wtLoop, paths.ProjectDataDir)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.EnsureDir(filepath.Join(wtLoop, paths.ConfigDir)); err != nil {
		t.Fatal(err)
	}
	cfgLoop := filepath.Join(wtLoop, paths.ConfigDir, paths.ZqkConfigFileName)
	if err := fileutil.WriteFile(cfgLoop, []byte("paths:\n  project_root: "+wtTarget+"\n"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), wtLoop)
	if _, _, err := ResolveProjectRootFromSettings(wtLoop); err == nil || !strings.Contains(err.Error(), "agent worktree") {
		t.Fatalf("expected agent worktree target rejection, got %v", err)
	}
}

func TestContextBuilderAndProcessor_ValidationAndTreeBoundaries(t *testing.T) {
	t.Parallel()

	// Empty sequential builder returns unexpected chain result type error.
	if _, err := NewContextBuilder(ModeSequential).Build(); err == nil {
		t.Fatal("expected error from empty ModeSequential builder")
	}
	// Invalid format triggers validation error logging while preserving valid sibling context.
	res, err := NewContextBuilder(ModeSequential).
		AddContext(&Context{Format: "table"}, "valid").
		AddContext(&Context{Format: "bogus-format"}, "bad").
		Build()
	if err != nil || res == nil {
		t.Fatalf("expected sequential build with validation warning to return context, got res=%+v err=%v", res, err)
	}

	var nilBuilder *ContextBuilder
	if nilBuilder.findNodeByName("x") != nil {
		t.Fatal("nil findNodeByName must return nil")
	}
	if NewContextBuilder(ModeSequential).findNodeInTree(nil, "x") != nil {
		t.Fatal("findNodeInTree(nil) must return nil")
	}

	proc := NewContextProcessor(ModeHybrid)
	if _, err := proc.ProcessSequential([]*Context{nil}); err == nil {
		t.Fatal("expected error for all-nil ProcessSequential slice")
	}
	if _, err := proc.ProcessSequential([]*Context{{Format: "table"}, {Format: "bogus-format"}}); err != nil {
		t.Fatalf("ProcessSequential with invalid sibling format should still return context: %v", err)
	}
	if proc.buildChainFromNode(nil, 0, pkgctx.NewChainBuilder()) != nil {
		t.Fatal("buildChainFromNode(nil) must return nil")
	}

	// Multi-level tree with nil child Context triggers BFS queue + validation logging.
	tree := &ContextNode{
		Name:    "root",
		Mode:    ModeHierarchical,
		Context: &Context{Format: "table"},
		Children: []*ContextNode{
			{
				Name:    "child-a",
				Context: &Context{Verbose: true},
				Children: []*ContextNode{
					{Name: "grandchild", Context: &Context{Quiet: true}},
				},
			},
			{Name: "child-nil-ctx", Context: nil},
		},
	}
	if _, err := proc.ProcessNode(tree); err != nil {
		t.Fatalf("ProcessNode(ModeHierarchical) failed: %v", err)
	}
	tree.Mode = ModeHybrid
	if _, err := proc.ProcessNode(tree); err != nil {
		t.Fatalf("ProcessNode(ModeHybrid with defaultMode=ModeHybrid) failed: %v", err)
	}
	tree.Mode = ModeSequential
	if _, err := proc.ProcessNode(tree); err != nil {
		t.Fatalf("ProcessNode(ModeSequential) failed: %v", err)
	}
}

func TestContextProcessor_CloneAndMergeAllFieldBoundaries(t *testing.T) {
	t.Parallel()

	proc := NewContextProcessor(ModeSequential)
	clonedNil := proc.cloneContext(nil)
	if clonedNil == nil || clonedNil.layers == nil {
		t.Fatal("cloneContext(nil) must initialize layers map")
	}

	mergeProfileIntoTarget(clonedNil, nil)

	customResolver := paths.NewPathResolver("/custom/merged")
	target := &Context{}
	source := &Context{
		Format:                    "json",
		Verbose:                   true,
		Quiet:                     true,
		ProjectRoot:               "/merged/root",
		PriorityPlan:              "PRI-99",
		Workstream:                "WS-99",
		Milestone:                 "MS-99",
		StorageMaxPageSize:        500,
		StorageDefaultPageSize:    50,
		StorageEnableGrouping:     true,
		StorageMaxGroupSize:       25,
		CacheFreshnessEnabled:     true,
		CacheFreshnessTriggers:    []string{"create", "update"},
		CacheFreshnessMinInterval: 15,
		ErrorLogOutput:            "separate",
		pathResolver:              customResolver,
		layers: map[ContextLayer]map[string]any{
			LayerCommand: {"format": "json"},
		},
	}
	proc.mergeContext(target, source)
	if target.PriorityPlan != "PRI-99" || target.Workstream != "WS-99" || target.Milestone != "MS-99" {
		t.Fatalf("project metadata not merged: %+v", target)
	}
	if !target.CacheFreshnessEnabled || len(target.CacheFreshnessTriggers) != 2 || target.CacheFreshnessMinInterval != 15 {
		t.Fatalf("cache freshness fields not merged: %+v", target)
	}
	if target.ErrorLogOutput != "separate" || target.pathResolver != customResolver || target.layers[LayerCommand]["format"] != "json" {
		t.Fatalf("extra context fields not merged: %+v", target)
	}
}

func TestContextManager_ConfigFaultsAndProfileErrorBoundaries(t *testing.T) {
	base := t.TempDir()

	// Invalid user config YAML + invalid project config YAML are swallowed cleanly during LoadContext.
	fakeHome := filepath.Join(base, "home")
	userCfgDir := filepath.Join(fakeHome, paths.ProjectDataDir, paths.ConfigDir)
	if err := fileutil.MkdirAll(userCfgDir, paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(userCfgDir, "config.yaml"), []byte(":::[bad"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", fakeHome)

	projRoot := filepath.Join(base, "proj")
	if err := fileutil.MkdirAll(filepath.Join(projRoot, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.MkdirAll(filepath.Join(projRoot, paths.ConfigDir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(projRoot, paths.ConfigDir, paths.ZqkConfigFileName), []byte(":::[bad"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), projRoot)
	t.Setenv(zqkenv.TestRoot().Name(), "")

	cm := NewContextManager()
	cm.SetCommandFlag(contextKeyFormat, "bogus-format")
	initCtx := pkgctx.NewCliInitializationContext(ResolveProjectRoot, projRoot)
	loaded, err := cm.LoadContext(initCtx)
	if err != nil || loaded == nil || loaded.ProjectRoot != projRoot {
		t.Fatalf("expected LoadContext to survive optional bad configs, got loaded=%+v err=%v", loaded, err)
	}

	// readYAMLConfigFile on a directory returns a read error.
	if _, err := readYAMLConfigFile(base); err == nil {
		t.Fatal("expected readYAMLConfigFile error for directory path")
	}

	// Invalid profiles in user, project, and command layers propagate errors cleanly.
	for _, layerCase := range []struct {
		name  string
		setup func(*ContextManager)
	}{
		{name: "user", setup: func(m *ContextManager) { m.userConfig = map[string]any{contextKeyProfile: "no-such-profile-x"} }},
		{name: "project", setup: func(m *ContextManager) { m.projectConfig = map[string]any{contextKeyProfile: "no-such-profile-x"} }},
		{name: "command", setup: func(m *ContextManager) { m.SetCommandFlag(contextKeyProfile, "no-such-profile-x") }},
	} {
		m := NewContextManager()
		m.loadSystemDefaults()
		layerCase.setup(m)
		if _, err := m.buildPrecedenceChain(projRoot); err == nil {
			t.Errorf("layer %s: expected buildPrecedenceChain error for unknown profile", layerCase.name)
		}
	}

	// LoadContext propagates buildPrecedenceChain error and applyProfileAndFlagOverrides branches.
	cmBad := NewContextManager()
	cmBad.SetCommandFlag(contextKeyProfile, "no-such-profile-y")
	if _, err := cmBad.LoadContext(initCtx); err == nil {
		t.Fatal("expected LoadContext error for invalid command profile")
	}

	cmOverride := NewContextManager()
	cmOverride.SetCommandFlag(contextKeyProfile, "no-such-profile-z")
	if err := cmOverride.applyProfileAndFlagOverrides(&Context{}); err == nil {
		t.Fatal("expected applyProfileAndFlagOverrides error for unknown flag profile")
	}
	cmFlags := NewContextManager()
	cmFlags.SetCommandFlag(contextKeyVerbose, true)
	cmFlags.SetCommandFlag(contextKeyQuiet, true)
	outCtx := &Context{}
	if err := cmFlags.applyProfileAndFlagOverrides(outCtx); err != nil || !outCtx.Verbose || !outCtx.Quiet {
		t.Fatalf("expected explicit verbose+quiet override, got out=%+v err=%v", outCtx, err)
	}

	// createContextFromMap float64 min interval + error_log_output.
	mapCtx, err := cmFlags.createContextFromMap(map[string]any{
		contextKeyCacheFreshMinInt: float64(12),
		contextKeyErrorLogOutput:   "separate",
	}, LayerProject)
	if err != nil || mapCtx.CacheFreshnessMinInterval != 12 || mapCtx.ErrorLogOutput != "separate" {
		t.Fatalf("unexpected createContextFromMap result: ctx=%+v err=%v", mapCtx, err)
	}
}

func TestCommandPersistentFlags_PersistedRootErrorAndProfileSpecConversion(t *testing.T) {
	// Root persistent flags discovered from nested child command.
	rootCmd := &cobra.Command{Use: "root"}
	rootCmd.PersistentFlags().String("format", "table", "format")
	rootCmd.PersistentFlags().Bool("verbose", false, "verbose")
	rootCmd.PersistentFlags().Bool("quiet", false, "quiet")
	rootCmd.PersistentFlags().String("context", "", "profile")
	childCmd := &cobra.Command{Use: "child"}
	rootCmd.AddCommand(childCmd)

	if err := rootCmd.PersistentFlags().Set("format", "yaml"); err != nil {
		t.Fatal(err)
	}
	if err := rootCmd.PersistentFlags().Set("verbose", "true"); err != nil {
		t.Fatal(err)
	}
	if err := rootCmd.PersistentFlags().Set("quiet", "true"); err != nil {
		t.Fatal(err)
	}

	initCtx := pkgctx.NewCliInitializationContext(ResolveProjectRoot, ".")
	gotCtx, err := GetContextFromCommand(childCmd, initCtx)
	if err != nil {
		t.Fatalf("GetContextFromCommand(childCmd): %v", err)
	}
	if gotCtx.Format != "yaml" || !gotCtx.Verbose || !gotCtx.Quiet {
		t.Fatalf("expected persistent flags applied, got %+v", gotCtx)
	}

	// WritePersistedCurrentRoot returns EnsureDir error when workspace/.zqk is a regular file.
	wsDir := t.TempDir()
	projDir := filepath.Join(wsDir, "nested-proj")
	if err := fileutil.MkdirAll(filepath.Join(projDir, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteFile(filepath.Join(wsDir, paths.ProjectDataDir), []byte("blocker"), paths.FilePerm644); err != nil {
		t.Fatal(err)
	}
	if err := WritePersistedCurrentRoot(wsDir, projDir); err == nil {
		t.Fatal("expected EnsureDir error when workspace .zqk is a regular file")
	}

	// ProfileLoader nil guard + convertCLIProfileToSpec full field mapping.
	ApplyProfileSpecToContext(nil, nil)
	spec := convertCLIProfileToSpec(&cli.Profile{
		SchemaVersion: "1.0",
		Name:          "custom",
		Extends:       "base",
		Description:   "full spec",
		ResolvedSpec: map[string]any{
			contextKeyFormat:   "json",
			contextKeyVerbose:  true,
			contextKeyQuiet:    true,
			contextKeyFlags:    map[string]any{"k": "v"},
			contextKeyCommands: map[string]any{"list": true},
			contextKeyStorage:  map[string]any{"max_page_size": 100},
		},
	})
	if spec == nil || spec.ResolvedFormat != "json" || !spec.ResolvedVerbose || !spec.ResolvedQuiet ||
		spec.ResolvedFlags["k"] != "v" || spec.ResolvedCommands["list"] != true || spec.ResolvedStorage["max_page_size"] != 100 {
		t.Fatalf("unexpected converted ProfileSpec: %+v", spec)
	}
}
