package system

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/brand"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/projecttemp"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestInitFailureCollection_ReportsMCPAndOnboardingFailures(t *testing.T) {
	logger := logging.GetLoggerFromProfile("system")
	root := t.TempDir()

	if got := collectMCPInstallFailures(root, &mcp.InstallResult{}, nil, logger); len(got) != 0 {
		t.Errorf("successful MCP install failures = %v", got)
	}
	result := &mcp.InstallResult{Targets: []mcp.InstallTarget{
		{IDE: "cursor", Path: filepath.Join(root, ".cursor", "mcp.json"), Action: "failed", Detail: "permission denied"},
		{IDE: "vscode", Path: "/outside/project/mcp.json", Action: "failed", Detail: "read only"},
		{IDE: "zed", Path: filepath.Join(root, "zed.json"), Action: "written"},
	}}
	got := collectMCPInstallFailures(root, result, errors.New("install aborted"), logger)
	want := []string{
		"MCP configuration: install aborted",
		"MCP config .cursor/mcp.json (cursor): permission denied",
		"MCP config /outside/project/mcp.json (vscode): read only",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MCP failures = %#v, want %#v", got, want)
	}

	if got := collectAgentOnboardFailures(nil, errors.New("onboard crashed"), logger); !reflect.DeepEqual(got, []string{"agent onboarding: onboard crashed"}) {
		t.Errorf("onboarding error = %v", got)
	}
	if got := collectAgentOnboardFailures(&agentonboard.Result{Status: agentonboard.ResultSuccess}, nil, logger); len(got) != 0 {
		t.Errorf("successful onboarding failures = %v", got)
	}
	blocked := &agentonboard.Result{
		Status: agentonboard.ResultBlocked,
		Stages: map[string]agentonboard.StageResult{
			"rules":  {Status: agentonboard.StageFailed, Detail: map[string]any{"write_failures": []any{".cursor/rules: denied", "", 3}}},
			"hooks":  {Status: agentonboard.StageFailed, Error: "hook a denied; hook b denied; "},
			"skills": {Status: "ok", Error: "ignored"},
			"empty":  {Status: agentonboard.StageFailed},
		},
	}
	got = collectAgentOnboardFailures(blocked, nil, logger)
	joined := strings.Join(got, "\n")
	for _, want := range []string{
		"agent-onboard stage rules: .cursor/rules: denied",
		"agent-onboard stage hooks: hook a denied",
		"agent-onboard stage hooks: hook b denied",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("onboarding failures missing %q: %v", want, got)
		}
	}
	if len(got) != 3 {
		t.Errorf("onboarding failures = %v, want 3 entries", got)
	}
	if got := collectAgentOnboardFailures(&agentonboard.Result{Status: agentonboard.ResultFailed}, nil, logger); !reflect.DeepEqual(got, []string{"agent-onboard finished with status failed"}) {
		t.Errorf("failed onboarding without stages = %v", got)
	}

	if got := writeFailureStrings([]string{"a", "b"}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("string slice failures = %v", got)
	}
	if got := writeFailureStrings("not a list"); got != nil {
		t.Errorf("unsupported failure value = %v", got)
	}
	if got := splitJoinedWriteFailures("   "); got != nil {
		t.Errorf("blank error = %v", got)
	}
	if got := splitJoinedWriteFailures(" single failure "); !reflect.DeepEqual(got, []string{"single failure"}) {
		t.Errorf("single failure = %v", got)
	}
	if got := splitJoinedWriteFailures("; ; "); !reflect.DeepEqual(got, []string{";"}) {
		t.Errorf("separator-only failure = %v", got)
	}
}

func TestInitProjectDetection_DistinguishesGreenfieldLegacyAndInitialized(t *testing.T) {
	logger := logging.GetLoggerFromProfile("system")

	empty := t.TempDir()
	if detectLegacyCodebase(empty) {
		t.Error("empty directory should not be a legacy codebase")
	}
	if detectLegacyCodebase(filepath.Join(empty, "missing")) {
		t.Error("missing directory should not be a legacy codebase")
	}

	tooling := t.TempDir()
	for _, name := range []string{".git", ".cursor", "CLAUDE.md", "docs", "zqk"} {
		path := filepath.Join(tooling, name)
		if strings.Contains(name, ".") && !strings.HasPrefix(name, ".") {
			if err := fileutil.WriteStandardFile(path, []byte("x")); err != nil {
				t.Fatal(err)
			}
		} else if err := fileutil.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := fileutil.MkdirAll(filepath.Join(tooling, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(tooling, "bin", "zqk"), []byte("bin")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(tooling, "bin", "zgrep"), []byte("bin")); err != nil {
		t.Fatal(err)
	}
	if detectLegacyCodebase(tooling) {
		t.Error("directory with only tooling files should remain greenfield")
	}
	if err := fileutil.WriteStandardFile(filepath.Join(tooling, "bin", "custom-tool"), []byte("bin")); err != nil {
		t.Fatal(err)
	}
	if !detectLegacyCodebase(tooling) {
		t.Error("bin directory with a non-ZQK binary should mark a legacy codebase")
	}

	source := t.TempDir()
	if err := fileutil.WriteStandardFile(filepath.Join(source, "main.go"), []byte("package main\n")); err != nil {
		t.Fatal(err)
	}
	if !detectLegacyCodebase(source) {
		t.Error("directory with source files should be a legacy codebase")
	}
	if err := fileutil.MkdirAll(filepath.Join(source, paths.ProjectDataDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if detectLegacyCodebase(source) {
		t.Error("directory that already has .zqk should not be detected as legacy")
	}

	if isKernelInitialized(empty) {
		t.Error("empty directory should not be initialized")
	}
	if err := checkGreenfieldAlreadyInitialized(empty, false, logger); err != nil {
		t.Errorf("empty directory greenfield check = %v", err)
	}

	partial := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(partial, paths.ProjectDataDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkGreenfieldAlreadyInitialized(partial, false, logger); err != nil {
		t.Errorf("partial .zqk directory should resume initialization: %v", err)
	}

	configured := t.TempDir()
	configPath := filepath.Join(configured, paths.ConfigDir, paths.ZqkConfigFileName)
	if err := fileutil.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(configPath, []byte("version: 1\n")); err != nil {
		t.Fatal(err)
	}
	if !isKernelInitialized(configured) {
		t.Error("project with config should be initialized")
	}
	if err := checkGreenfieldAlreadyInitialized(configured, false, logger); err == nil || !strings.Contains(err.Error(), "project already initialized") {
		t.Errorf("configured project check = %v", err)
	}
	if err := checkGreenfieldAlreadyInitialized(configured, true, logger); err != nil {
		t.Errorf("--force should allow reinitialization: %v", err)
	}

	withProcess := t.TempDir()
	processFile := filepath.Join(datacell.ProcessPrimaryDir(withProcess), "backlog", "BLI-1.yaml")
	if err := fileutil.MkdirAll(filepath.Dir(processFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(processFile, []byte("id: BLI-1\n")); err != nil {
		t.Fatal(err)
	}
	if !isKernelInitialized(withProcess) || !dirHasEntries(datacell.ProcessPrimaryDir(withProcess)) {
		t.Error("project with process objects should be initialized")
	}
	if err := checkGreenfieldAlreadyInitialized(withProcess, false, logger); err == nil {
		t.Error("project with process objects should reject greenfield init")
	}
	if dirHasEntries(filepath.Join(empty, "absent")) {
		t.Error("missing directory has no entries")
	}
}

func TestInitProjectRootAndSeedPath_ResolveExistingLocations(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	if got := determineProjectRoot(); got != root {
		t.Errorf("determineProjectRoot with project root = %q, want %q", got, root)
	}
	t.Setenv(zqkenv.ProjectRoot().Name(), filepath.Join(root, "missing"))
	if got := determineProjectRoot(); got == filepath.Join(root, "missing") {
		t.Errorf("missing project root should be ignored, got %q", got)
	}

	seed := filepath.Join(root, "seed.csnap")
	if err := fileutil.WriteStandardFile(seed, []byte("seed")); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveInitSeedPath(root, "  "); err == nil || got != "" {
		t.Errorf("blank seed path = %q, %v", got, err)
	}
	if got, err := resolveInitSeedPath(root, seed); err != nil || got != seed {
		t.Errorf("absolute seed path = %q, %v", got, err)
	}
	if _, err := resolveInitSeedPath(root, filepath.Join(root, "absent.csnap")); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("missing absolute seed error = %v", err)
	}
	if got, err := resolveInitSeedPath(root, "seed.csnap"); err != nil || filepath.Base(got) != "seed.csnap" {
		t.Errorf("relative seed path = %q, %v", got, err)
	}
	if _, err := resolveInitSeedPath(root, "nested/absent.csnap"); err == nil {
		t.Error("missing relative seed should fail")
	}

	provider, err := openInitStorage(context.Background(), root)
	if err != nil || provider == nil {
		t.Fatalf("openInitStorage = %v, %v", provider, err)
	}
	_ = provider.Shutdown(context.Background())
}

func TestDiscoveryDraft_SaveReadAndClear(t *testing.T) {
	root := t.TempDir()
	if hasDiscoveryDraft(root) {
		t.Error("new project should have no discovery draft")
	}
	if draft := readDiscoveryDraft(root); draft.ProjectType != "" {
		t.Errorf("missing draft = %+v", draft)
	}
	saveDiscoveryDraft(root, &discoveryDraft{ProjectType: "prototype", Vision: "Ship", Domain: "Technology"})
	if !hasDiscoveryDraft(root) {
		t.Error("saved draft should exist")
	}
	draft := readDiscoveryDraft(root)
	if draft.ProjectType != "prototype" || draft.Vision != "Ship" || draft.Domain != "Technology" {
		t.Errorf("loaded draft = %+v", draft)
	}
	clearDiscoveryDraft(root)
	if hasDiscoveryDraft(root) {
		t.Error("cleared draft should not exist")
	}
}

func TestPromptWizard_UsesInputOrDefault(t *testing.T) {
	outPath := filepath.Join(t.TempDir(), "prompt.txt")
	out, err := fileutil.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	if got := promptWizard(bufio.NewReader(strings.NewReader("  prototype \n")), out, "Project Type", "default"); got != "prototype" {
		t.Errorf("typed answer = %q", got)
	}
	if got := promptWizard(bufio.NewReader(strings.NewReader("\n")), out, "Domain", "Technology"); got != "Technology" {
		t.Errorf("blank answer = %q, want default", got)
	}
	if got := promptWizard(bufio.NewReader(strings.NewReader("Finance\n")), out, "Domain", ""); got != "Finance" {
		t.Errorf("answer without default = %q", got)
	}
	_ = out.Sync()
	data, err := fileutil.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Project Type [default]: ", "Domain [Technology]: ", "Domain: "} {
		if !strings.Contains(string(data), want) {
			t.Errorf("prompt output missing %q:\n%s", want, data)
		}
	}
}

func TestInitGeneratedFiles_CreateOntologiesAndGettingStartedGuide(t *testing.T) {
	root := t.TempDir()
	if err := createBaseOntologies(root); err != nil {
		t.Fatalf("createBaseOntologies: %v", err)
	}
	baseDir := filepath.Join(root, paths.ProjectDataDir, "ontologies", "base")
	org, err := fileutil.ReadFile(filepath.Join(baseDir, "organizational.yaml"))
	if err != nil || !strings.Contains(string(org), "id: organizational_base") {
		t.Errorf("organizational ontology = %q, %v", org, err)
	}
	partner, err := fileutil.ReadFile(filepath.Join(baseDir, "partnership.yaml"))
	if err != nil || !strings.Contains(string(partner), "id: partnership_base") {
		t.Errorf("partnership ontology = %q, %v", partner, err)
	}

	logger := logging.GetLoggerFromProfile("system")
	if err := generateGettingStartedGuide(root, logger); err != nil {
		t.Fatalf("generateGettingStartedGuide: %v", err)
	}
	guidePath := filepath.Join(root, "ZQK_GETTING_STARTED.md")
	guide, err := fileutil.ReadFile(guidePath)
	if err != nil {
		t.Fatalf("getting started guide missing: %v", err)
	}
	if !strings.Contains(string(guide), brand.ProductName()) {
		t.Errorf("guide does not mention product %q", brand.ProductName())
	}
	if err := fileutil.WriteStandardFile(guidePath, []byte("custom guide")); err != nil {
		t.Fatal(err)
	}
	if err := generateGettingStartedGuide(root, logger); err != nil {
		t.Fatalf("regenerate guide: %v", err)
	}
	if guide, _ := fileutil.ReadFile(guidePath); string(guide) != "custom guide" {
		t.Errorf("existing guide was overwritten: %q", guide)
	}

	processDir := filepath.Join(root, "process")
	if err := addMissingProcessDirectories(processDir); err != nil {
		t.Fatalf("addMissingProcessDirectories: %v", err)
	}
	if info, err := fileutil.Stat(processDir); err != nil || !info.IsDir() {
		t.Errorf("process directory was not created: %v", err)
	}
}

func TestLegacyDiscoverWizard_HandlesMissingAndPopulatedProcessDirectories(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.init.discover",
		SeedSchemaPlane: true,
	})
	logger := logging.GetLoggerFromProfile("system")
	processDir := datacell.ProcessPrimaryDir(project.Root)
	if _, err := fileutil.Stat(processDir); err == nil {
		if err := fileutil.RemoveAll(processDir); err != nil {
			t.Fatal(err)
		}
	}
	if err := runLegacyDiscoverWizard(project.Root, logger); err != nil {
		t.Errorf("discovery without process directory = %v", err)
	}

	secCtx := pkgctx.NewSystemSecurityContext()
	obj := map[string]any{
		objects.FieldKeyID:            "GOAL-DISCOVER-001",
		objects.FieldKeyKind:          objects.KindGoal,
		objects.FieldKeyTitle:         "Discoverable goal",
		objects.FieldKeyStatus:        "active",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	if err := project.FileStorage.Create(storage.WithCLIOperation(context.Background()), secCtx, obj); err != nil {
		t.Logf("create goal: %v", err)
	}
	if err := runLegacyDiscoverWizard(project.Root, logger); err != nil {
		t.Errorf("discovery with process directory = %v", err)
	}
}

func replaceStdinForTest(stdin *fileutil.File) func() {
	original := os.Stdin
	os.Stdin = stdin
	return func() { os.Stdin = original }
}

func TestInteractiveWizard_CreatesFoundationalObjectsFromInput(t *testing.T) {
	project := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cmd.system.init.wizard",
		SeedSchemaPlane: true,
	})
	t.Cleanup(func() { _ = projecttemp.RunIsolatedRootStrip(project.Root) })

	inputPath := filepath.Join(project.Root, "wizard-input.txt")
	input := strings.Join([]string{
		"prototype",
		"small team",
		"Technology",
		"A reliable release",
		"Deliver coverage",
		"Engineering",
		"quality, speed",
		"2026-12-31",
		"Launch",
	}, "\n") + "\n"
	if err := fileutil.WriteStandardFile(inputPath, []byte(input)); err != nil {
		t.Fatal(err)
	}
	stdin, err := fileutil.Open(inputPath)
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	restore := replaceStdinForTest(stdin)
	defer restore()

	if err := runInteractiveWizard(project.Root, logging.GetLoggerFromProfile("system")); err != nil {
		t.Fatalf("interactive wizard failed: %v", err)
	}
	if hasDiscoveryDraft(project.Root) {
		t.Error("successful wizard should clear the discovery draft")
	}

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	for kind, wantTitle := range map[string]string{
		objects.KindMission: "Deliver coverage",
		objects.KindVision:  "A reliable release",
	} {
		res, err := project.FileStorage.List(ctx, secCtx, pkgctx.NewStorageContext(), storage.ListFilter{Kind: kind})
		if err != nil {
			t.Fatalf("list %s: %v", kind, err)
		}
		found := false
		for _, obj := range res.Objects {
			if obj[objects.FieldKeyTitle] == wantTitle {
				found = true
			}
		}
		if !found {
			t.Errorf("wizard did not create %s titled %q: %#v", kind, wantTitle, res.Objects)
		}
	}
}
