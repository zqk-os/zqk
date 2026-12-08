package context

import (
	"path/filepath"
	"strings"
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type foreignChainable struct {
	precedence int
	depth      int
}

func (f *foreignChainable) GetPrecedence() int                 { return f.precedence }
func (f *foreignChainable) SetPrecedence(p int)                { f.precedence = p }
func (f *foreignChainable) GetDepth() int                      { return f.depth }
func (f *foreignChainable) SetDepth(d int)                     { f.depth = d }
func (f *foreignChainable) Validate() []pkgctx.ValidationError { return nil }
func (f *foreignChainable) Merge(target pkgctx.ChainableContext) pkgctx.ChainableContext {
	return f
}

func TestBrandSettings_ProjectRootAndLoadingEdges(t *testing.T) {
	base := t.TempDir()
	// 1. Empty pRoot with .zqk/config, config, and plain dir
	s := &BrandSettings{}
	if got := s.ProjectRoot(filepath.Join(base, paths.ProjectDataDir, "config")); got != base {
		t.Errorf("ProjectRoot(.zqk/config) = %q, want %q", got, base)
	}
	if got := s.ProjectRoot(filepath.Join(base, "config")); got != base {
		t.Errorf("ProjectRoot(config) = %q, want %q", got, base)
	}
	if got := s.ProjectRoot(base); got != base {
		t.Errorf("ProjectRoot(base) = %q, want %q", got, base)
	}

	// 2. KernelState.ProjectRoot fallback (absolute)
	absTarget := filepath.Join(base, "seated")
	sKernel := &BrandSettings{KernelState: BrandSettingsKernelState{ProjectRoot: absTarget}}
	if got := sKernel.ProjectRoot(base); got != absTarget {
		t.Errorf("ProjectRoot(KernelState abs) = %q, want %q", got, absTarget)
	}

	// 3. Relative pRoot without .zqk falls back to inferred root (.zqk/config, config, plain)
	sRel := &BrandSettings{Paths: BrandSettingsPaths{ProjectRoot: "missing_subdir"}}
	if got := sRel.ProjectRoot(filepath.Join(base, paths.ProjectDataDir, "config")); got != base {
		t.Errorf("ProjectRoot(rel fallback .zqk/config) = %q, want %q", got, base)
	}
	if got := sRel.ProjectRoot(filepath.Join(base, "config")); got != base {
		t.Errorf("ProjectRoot(rel fallback config) = %q, want %q", got, base)
	}
	if got := sRel.ProjectRoot(base); got != base {
		t.Errorf("ProjectRoot(rel fallback base) = %q, want %q", got, base)
	}

	// 4. Relative pRoot with .zqk present is accepted
	validSub := filepath.Join(base, "valid_sub")
	if err := fileutil.MkdirAll(filepath.Join(validSub, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir valid_sub: %v", err)
	}
	sRelValid := &BrandSettings{Paths: BrandSettingsPaths{ProjectRoot: "valid_sub"}}
	if got := sRelValid.ProjectRoot(base); got != validSub {
		t.Errorf("ProjectRoot(rel valid) = %q, want %q", got, validSub)
	}

	// 5. LoadBrandSettings & LoadBrandSettingsFromFile errors
	if _, err := LoadBrandSettings(""); err == nil {
		t.Error("expected error for empty projectRoot in LoadBrandSettings")
	}
	if _, _, err := LoadBrandSettingsFromFile(""); err == nil {
		t.Error("expected error for empty settingsPath in LoadBrandSettingsFromFile")
	}
	if _, _, err := LoadBrandSettingsFromFile(filepath.Join(base, "nope.yaml")); err == nil {
		t.Error("expected missing file error")
	}
	badYAML := filepath.Join(base, "bad.yaml")
	if err := fileutil.WriteFile(badYAML, []byte(":::[invalid"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if _, _, err := LoadBrandSettingsFromFile(badYAML); err == nil {
		t.Error("expected YAML parse error")
	}

	// 6. Valid YAML with KernelState.ProjectRoot and missing .zqk -> error
	noZqkDir := filepath.Join(base, "no_zqk")
	if err := fileutil.MkdirAll(noZqkDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir no_zqk: %v", err)
	}
	noZqkFile := filepath.Join(noZqkDir, "zqk.yaml")
	if err := fileutil.WriteFile(noZqkFile, []byte("kernel_state:\n  project_root: "+noZqkDir+"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write no_zqk yaml: %v", err)
	}
	if _, _, err := LoadBrandSettingsFromFile(noZqkFile); err == nil {
		t.Error("expected error when derived root lacks .zqk")
	}

	// 7. EnsureTestRootBrandSettingsFiles
	testRoot := t.TempDir()
	t.Setenv("ZQK_TEST_ROOT", testRoot)
	// Non-matching root is a no-op
	if err := EnsureTestRootBrandSettingsFiles(t.TempDir()); err != nil {
		t.Fatalf("EnsureTestRootBrandSettingsFiles(non-match): %v", err)
	}
	// Matching root creates config/zqk-test.yaml and is idempotent
	if err := EnsureTestRootBrandSettingsFiles(testRoot); err != nil {
		t.Fatalf("EnsureTestRootBrandSettingsFiles(match): %v", err)
	}
	if !fileutil.Exists(filepath.Join(testRoot, paths.ConfigDir, paths.ZqkTestConfigFileName)) {
		t.Fatal("expected config/zqk-test.yaml to be created")
	}
	if err := EnsureTestRootBrandSettingsFiles(testRoot); err != nil {
		t.Fatalf("EnsureTestRootBrandSettingsFiles(idempotent): %v", err)
	}
}

func TestResolveProjectRootFromSettings_AgentWorktreeGuards(t *testing.T) {
	base := t.TempDir()
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	// No project root found
	if _, _, err := ResolveProjectRootFromSettings(base); err == nil {
		t.Error("expected project root not found error")
	}

	// startPath inside an agent worktree (ATK-* under temp dir) without seated kernel
	wtStart := filepath.Join(base, "ATK-agent-1")
	if err := fileutil.MkdirAll(wtStart, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir wtStart: %v", err)
	}
	if _, _, err := ResolveProjectRootFromSettings(wtStart); err == nil || !strings.Contains(err.Error(), "agent worktree") {
		t.Errorf("expected agent worktree error for startPath, got %v", err)
	}

	// ZQK_PROJECT_ROOT pointing to an agent worktree without seated kernel
	t.Setenv("ZQK_PROJECT_ROOT", wtStart)
	if _, _, err := ResolveProjectRootFromSettings(base); err == nil || !strings.Contains(err.Error(), "agent worktree") {
		t.Errorf("expected agent worktree error for envRoot, got %v", err)
	}

	// Valid seated project root with .zqk and config/zqk.yaml
	validRoot := filepath.Join(base, "seated_proj")
	if err := fileutil.MkdirAll(filepath.Join(validRoot, paths.ProjectDataDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir seated .zqk: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(validRoot, paths.ConfigDir), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir seated config: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(validRoot, paths.ConfigDir, paths.ZqkConfigFileName), []byte("version: \"1.0.0\"\n"), paths.FilePerm644); err != nil {
		t.Fatalf("write seated config: %v", err)
	}
	t.Setenv("ZQK_PROJECT_ROOT", validRoot)
	gotRoot, gotSettings, err := ResolveProjectRootFromSettings(validRoot)
	if err != nil || gotRoot != validRoot || gotSettings == nil {
		t.Errorf("expected valid ResolveProjectRootFromSettings, got root=%q settings=%v err=%v", gotRoot, gotSettings, err)
	}
}

func TestAdapters_MergeNilForeignAndLayers(t *testing.T) {
	// ToChainableContext across all layers + nil + unknown
	if got := ToChainableContext(nil, LayerSystem); got != nil {
		t.Fatalf("expected nil for nil Context, got %v", got)
	}
	baseCtx := &Context{Format: "json", layers: map[ContextLayer]map[string]any{}}
	for _, tc := range []struct {
		layer ContextLayer
		want  int
	}{
		{LayerSystem, 0},
		{LayerUser, 25},
		{LayerProject, 50},
		{LayerCommand, 75},
		{ContextLayer(99), 100},
	} {
		ch := ToChainableContext(baseCtx, tc.layer)
		if ch.GetPrecedence() != tc.want {
			t.Errorf("layer %d precedence = %d, want %d", tc.layer, ch.GetPrecedence(), tc.want)
		}
	}

	// ContextChainAdapter.Merge edge cases
	a := NewContextChainAdapter(baseCtx, 50, 1)
	if a.Merge(nil) != a {
		t.Error("expected Merge(nil) to return receiver")
	}
	if a.Merge(&foreignChainable{}) != a {
		t.Error("expected Merge(foreign) to return receiver")
	}
	nilTarget := NewContextChainAdapter(nil, 10, 0)
	merged := a.Merge(nilTarget).(*ContextChainAdapter)
	if merged.GetPrecedence() != 10 || merged.GetContext().Format != "json" {
		t.Errorf("unexpected merged chain adapter: prec=%d fmt=%q", merged.GetPrecedence(), merged.GetContext().Format)
	}

	// ContextNodeAdapter.Merge edge cases
	if ToChainableContextNode(nil, 0) != nil {
		t.Error("expected nil from ToChainableContextNode(nil)")
	}
	nodeA := NewContextNodeAdapter(&ContextNode{Context: baseCtx, Name: "a"}, 50, 1)
	if nodeA.Merge(nil) != nodeA {
		t.Error("expected node Merge(nil) to return receiver")
	}
	if nodeA.Merge(&foreignChainable{}) != nodeA {
		t.Error("expected node Merge(foreign) to return receiver")
	}
	nilNodeTarget := NewContextNodeAdapter(&ContextNode{Context: nil, Name: "empty"}, 10, 0)
	mergedNode := nodeA.Merge(nilNodeTarget).(*ContextNodeAdapter)
	if mergedNode.GetPrecedence() != 10 || mergedNode.GetNode().Context.Format != "json" {
		t.Errorf("unexpected merged node adapter: prec=%d", mergedNode.GetPrecedence())
	}
}

func TestConfigMapYAMLAndProcessorEdgePaths(t *testing.T) {
	// applyConfigMapToContext full field coverage including float64 storage sizes and brand map
	ctx := &Context{layers: make(map[ContextLayer]map[string]any)}
	cfg := map[string]any{
		contextKeyFormat:          "yaml",
		contextKeyVerbose:         true,
		contextKeyQuiet:           false,
		contextKeyProfile:         "human",
		contextKeyPriorityPlan:    "PRI-1",
		contextKeyWorkstream:      "WS-1",
		contextKeyMilestone:       "MS-1",
		contextKeyProductName:     "TopProd",
		contextKeyExecutableName:  "topbin",
		contextKeyNamespacePrefix: "top:",
		contextKeyBrand: map[string]any{
			contextKeyProductName:     "BrandProd",
			contextKeyExecutableName:  "brandbin",
			contextKeyNamespacePrefix: "brand:",
		},
		contextKeyStorage: map[string]any{
			contextKeyMaxPageSize:     float64(250),
			contextKeyDefaultPageSize: float64(50),
			contextKeyEnableGrouping:  true,
			contextKeyMaxGroupSize:    float64(25),
		},
		contextKeyCacheFreshEnabled: true,
		contextKeyCacheFreshTrig:    []any{"git_commit", "file_save"},
	}
	applyConfigMapToContext(ctx, cfg)
	if ctx.PriorityPlan != "PRI-1" || ctx.Workstream != "WS-1" || ctx.Milestone != "MS-1" {
		t.Errorf("unexpected plan/ws/ms: %+v", ctx)
	}
	if ctx.ProductName != "BrandProd" || ctx.ExecutableName != "brandbin" || ctx.NamespacePrefix != "brand:" {
		t.Errorf("brand overrides not applied: %+v", ctx)
	}
	if ctx.StorageMaxPageSize != 250 || ctx.StorageDefaultPageSize != 50 || !ctx.StorageEnableGrouping || ctx.StorageMaxGroupSize != 25 {
		t.Errorf("storage float64 config not applied: %+v", ctx)
	}

	// createContextFromMap empty map and cache_freshness_triggers
	cm := NewContextManager()
	if got, err := cm.createContextFromMap(nil, LayerUser); err != nil || got != nil {
		t.Errorf("expected nil, nil for empty map; got %v, %v", got, err)
	}
	delete(cfg, contextKeyProfile)
	built, err := cm.createContextFromMap(cfg, LayerProject)
	if err != nil || !built.CacheFreshnessEnabled || len(built.CacheFreshnessTriggers) != 2 {
		t.Errorf("createContextFromMap failed: built=%+v err=%v", built, err)
	}

	// readYAMLConfigFile: missing, empty, invalid, valid nested
	dir := t.TempDir()
	if m, err := readYAMLConfigFile(filepath.Join(dir, "missing.yaml")); err != nil || len(m) != 0 {
		t.Errorf("missing yaml: m=%v err=%v", m, err)
	}
	emptyYAML := filepath.Join(dir, "empty.yaml")
	if err := fileutil.WriteFile(emptyYAML, []byte(""), paths.FilePerm644); err != nil {
		t.Fatalf("write empty yaml: %v", err)
	}
	if m, err := readYAMLConfigFile(emptyYAML); err != nil || len(m) != 0 {
		t.Errorf("empty yaml: m=%v err=%v", m, err)
	}
	badYAML := filepath.Join(dir, "bad.yaml")
	if err := fileutil.WriteFile(badYAML, []byte(":::[bad"), paths.FilePerm644); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if _, err := readYAMLConfigFile(badYAML); err == nil {
		t.Error("expected parse error for bad yaml")
	}
	cloned := cloneYAMLMap(map[string]any{"nested": map[string]any{"arr": []any{map[string]any{"k": "v"}, []any{"x"}}}})
	if len(cloned) != 1 || cloneYAMLMap(nil) == nil || cloneYAMLSlice(nil) != nil {
		t.Error("unexpected cloneYAMLMap/cloneYAMLSlice behavior")
	}

	// ContextBuilderPattern.MustBuild panic on invalid mode
	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected MustBuild to panic on invalid builder mode")
			}
		}()
		p := NewContextBuilderPattern()
		p.builder.SetMode(ProcessingMode(99))
		_ = p.MustBuild()
	}()

	// ContextProcessor.ProcessNode & mergeProfileIntoTarget fallback
	proc := NewContextProcessor(ModeSequential)
	if _, err := proc.ProcessNode(nil); err == nil {
		t.Error("expected error for nil ProcessNode")
	}
	if _, err := proc.ProcessNode(&ContextNode{Context: built, Mode: ProcessingMode(99)}); err == nil {
		t.Error("expected error for unknown ProcessNode mode")
	}
	if _, err := proc.ProcessNode(&ContextNode{Context: built, Mode: ModeHybrid}); err != nil {
		t.Errorf("ProcessNode(ModeHybrid): %v", err)
	}
	target := &Context{layers: make(map[ContextLayer]map[string]any)}
	src := &Context{
		Profile:                "nonexistent-profile-xyz",
		Format:                 "json",
		Verbose:                true,
		StorageMaxPageSize:     100,
		StorageDefaultPageSize: 20,
		StorageEnableGrouping:  true,
		StorageMaxGroupSize:    10,
	}
	mergeProfileIntoTarget(target, src)
	if target.Format != "json" || !target.Verbose || target.StorageMaxPageSize != 100 || target.StorageMaxGroupSize != 10 {
		t.Errorf("mergeProfileIntoTarget fallback failed: %+v", target)
	}
}
