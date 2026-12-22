package system

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/datacell"
	"github.com/zqk-os/zqk/pkg/hivemind"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/orchestration"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/specbuilder/builders"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func mediumCoverageRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Cleanup(func() {
		cache := storage.GetGlobalStorageProviderCache()
		provider, ok := cache.Get(root)
		if !ok || provider == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if err := provider.Shutdown(ctx); err != nil {
			t.Errorf("shutdown cached storage for %s: %v", root, err)
		}
		cache.Delete(root)
	})
	return root
}

func mediumWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := fileutil.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(path, []byte(content)); err != nil {
		t.Fatal(err)
	}
}

func mediumCommand(t *testing.T, cmd *cobra.Command, root string) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	cli.SetContext(cmd, cli.ContextForProjectRoot(root))
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	return &out
}

func TestDetectSpecChangesCoverage_CommandReportsMissingAndModifiedSpecs(t *testing.T) {
	root := mediumCoverageRoot(t)
	t.Setenv(zqkenv.Root().Name(), root)

	cmd := NewDetectSpecChangesCmd()
	mediumCommand(t, cmd, root)
	missing := filepath.Join(root, "missing-specs")
	cmd.SetArgs([]string{"--specs-dir", missing})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "specs directory not found") {
		t.Fatalf("missing specs directory error = %v", err)
	}

	for _, flag := range []string{"specs-dir", "generate", "new-version", "interactive"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("flag %s is not registered", flag)
		}
	}

	empty := filepath.Join(root, "empty-specs")
	if err := fileutil.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd = NewDetectSpecChangesCmd()
	mediumCommand(t, cmd, root)
	cmd.SetArgs([]string{"--specs-dir", empty})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("empty specs directory: %v", err)
	}

	specs := filepath.Join(root, "changed-specs")
	source, err := fileutil.ReadFile(filepath.Join("..", "..", "..", "packs", "work", "specs", "backlog_item.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	modified := strings.Replace(string(source), "description:", "description: 'Manually changed for coverage.'\noriginal_description:", 1)
	mediumWrite(t, filepath.Join(specs, "backlog_item.yaml"), modified)

	cmd = NewDetectSpecChangesCmd()
	mediumCommand(t, cmd, root)
	cmd.SetArgs([]string{"--specs-dir", specs})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("detect modified spec: %v", err)
	}

	changes, err := builders.NewSpecChangeDetector(specs).DetectChanges()
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) == 0 {
		t.Fatal("modified backlog_item spec was not detected as changed")
	}
	if changes[0].Ontology != "backlog_item" {
		t.Errorf("changed ontology = %q", changes[0].Ontology)
	}

	cmd = NewDetectSpecChangesCmd()
	mediumCommand(t, cmd, root)
	cmd.SetArgs([]string{"--specs-dir", specs, "--generate", "--interactive"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("interactive generation: %v", err)
	}
	if _, err := fileutil.Stat(filepath.Join(root, "pkg", "specbuilder", "builders")); !fileutil.IsNotExist(err) {
		t.Errorf("interactive mode wrote builder output: %v", err)
	}

	cmd = NewDetectSpecChangesCmd()
	mediumCommand(t, cmd, root)
	cmd.SetArgs([]string{"--specs-dir", specs, "--generate", "--new-version", "v9_9_9"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("generate requested version: %v", err)
	}

	cmd = NewDetectSpecChangesCmd()
	mediumCommand(t, cmd, root)
	cmd.SetArgs([]string{"--specs-dir", specs, "--generate"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("generate automatic version: %v", err)
	}
}

func TestDetectSpecChangesCoverage_FindProjectRoot(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.Root().Name(), root)
	got, err := findProjectRoot()
	if err != nil || got != root {
		t.Fatalf("findProjectRoot with configured root = %q, %v", got, err)
	}

	t.Setenv(zqkenv.Root().Name(), "")
	project := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(project, paths.ProjectDataDir), 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(project, "a", "b")
	if err := fileutil.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(nested)
	got, err = findProjectRoot()
	if err != nil {
		t.Fatalf("findProjectRoot from nested directory: %v", err)
	}
	resolvedGot, _ := filepath.EvalSymlinks(got)
	resolvedProject, _ := filepath.EvalSymlinks(project)
	if resolvedGot != resolvedProject {
		t.Errorf("findProjectRoot = %q, want %q", got, project)
	}

	gomod := t.TempDir()
	mediumWrite(t, filepath.Join(gomod, "go.mod"), "module example.com/coverage\n")
	if err := fileutil.MkdirAll(datacell.ProcessPrimaryDir(gomod), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gomod)
	got, err = findProjectRoot()
	if err != nil {
		t.Fatalf("findProjectRoot from go.mod directory: %v", err)
	}
	resolvedGot, _ = filepath.EvalSymlinks(got)
	resolvedProject, _ = filepath.EvalSymlinks(gomod)
	if resolvedGot != resolvedProject {
		t.Errorf("findProjectRoot from go.mod = %q, want %q", got, gomod)
	}

	isolated := t.TempDir()
	t.Chdir(isolated)
	if got, err := findProjectRoot(); err == nil {
		// Temporary directories on macOS live under /var, which may have an ancestor project.
		if _, statErr := fileutil.Stat(filepath.Join(got, paths.ProjectDataDir)); statErr != nil {
			t.Errorf("findProjectRoot returned %q without project data", got)
		}
	}
}

func TestHierarchicalFixBatchCoverage_DefaultsAndFailures(t *testing.T) {
	root := mediumCoverageRoot(t)
	fs, err := storage.NewFileObjectStorageForTesting(t, root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(root, fs))
	})
	logger := logging.GetLoggerFromProfile("system")

	batch := NewHierarchicalFixBatch(root, 0, objects.GetGlobalSpecLoader(), fs, logger)
	if batch.maxBatchSize != 1000 {
		t.Errorf("default maxBatchSize = %d, want 1000", batch.maxBatchSize)
	}
	if batch.projectRoot != root {
		t.Errorf("projectRoot = %q", batch.projectRoot)
	}
	sized := NewHierarchicalFixBatch(root, 1, objects.GetGlobalSpecLoader(), fs, logger)
	if sized.maxBatchSize != 1 {
		t.Errorf("configured maxBatchSize = %d, want 1", sized.maxBatchSize)
	}

	cliCtx := cli.ContextForProjectRoot(root)
	result, err := batch.ProcessHierarchicalFixes(cliCtx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Processed != 0 || result.Fixed != 0 || result.Failed != 0 || len(result.Errors) != 0 {
		t.Errorf("empty fix result = %+v", result)
	}

	issues := map[string][]Issue{
		"BLI-HFB-MISSING-1": {
			{Message: "goal_refs: missing goal", FixCommand: "zqk object update BLI-HFB-MISSING-1 --field goal_refs += <goal>"},
			{Message: "milestone_refs: missing milestone", FixCommand: "invalid"},
		},
		"BLI-HFB-MISSING-2": {
			{Message: "backlog_item_refs: missing item"},
			{Message: "priority_plan_ref: missing plan"},
			{Message: "unclassified issue"},
		},
	}
	result, err = sized.ProcessHierarchicalFixes(cliCtx, issues)
	if err != nil {
		t.Fatal(err)
	}
	if result.Failed != 5 {
		t.Errorf("failed = %d, want 5; result=%+v", result.Failed, result)
	}
	if result.Fixed != 0 {
		t.Errorf("fixed = %d, want 0", result.Fixed)
	}
	if len(result.Errors) != 5 {
		t.Errorf("errors = %v", result.Errors)
	}
	for _, msg := range result.Errors {
		if !strings.Contains(msg, "Failed to read object") {
			t.Errorf("unexpected error %q", msg)
		}
	}

	emptyBatch := sized.processLayerBatch(cliCtx, nil)
	if emptyBatch.Processed != 0 || emptyBatch.Failed != 0 {
		t.Errorf("empty layer batch = %+v", emptyBatch)
	}

	ctx := storage.WithCLIOperation(context.Background())
	storage.CreateCASVisible(t, fs, ctx, pkgctx.NewSystemSecurityContext(), map[string]any{
		objects.FieldKeyID:            "BLI-HFB-001",
		objects.FieldKeyKind:          objects.KindBacklogItem,
		objects.FieldKeyTitle:         "Hierarchical fix target",
		objects.FieldKeyDescription:   "Object used to verify hierarchical fix failure reporting.",
		objects.FieldKeyStatus:        "planned",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, "")
	result, err = batch.ProcessHierarchicalFixes(cliCtx, map[string][]Issue{
		"BLI-HFB-001": {{Message: "goal_refs: missing goal", FixCommand: "not a fix command"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Processed != 1 || result.Failed != 1 || result.Fixed != 0 {
		t.Errorf("unparseable fix result = %+v", result)
	}
	if len(result.Errors) != 1 || !strings.Contains(result.Errors[0], "Failed to fix BLI-HFB-001") {
		t.Errorf("unparseable fix errors = %v", result.Errors)
	}
	obj, err := fs.Read(context.Background(), pkgctx.NewSystemSecurityContext(), "BLI-HFB-001")
	if err != nil {
		t.Fatal(err)
	}
	if obj[objects.FieldKeyTitle] != "Hierarchical fix target" {
		t.Errorf("failed fix changed title to %v", obj[objects.FieldKeyTitle])
	}

	if got := getKindFromObject(map[string]any{objects.FieldKeyKind: "goal"}); got != "goal" {
		t.Errorf("kind = %q", got)
	}
	if got := getKindFromObject(map[string]any{objects.FieldKeyKind: 3}); got != "" {
		t.Errorf("non-string kind = %q", got)
	}
	if got := getKindFromObject(nil); got != "" {
		t.Errorf("nil object kind = %q", got)
	}
}

func TestSynthesizeCoverage_CommandAndMemoryStore(t *testing.T) {
	cmd := NewSynthesizeCmd()
	if cmd.Use != "synthesize [intent_id]" {
		t.Errorf("use = %q", cmd.Use)
	}
	if err := cmd.Args(cmd, nil); err == nil {
		t.Error("synthesize should require an intent id")
	}
	if err := cmd.Args(cmd, []string{"INTENT-1", "extra"}); err == nil {
		t.Error("synthesize should reject extra arguments")
	}

	root := mediumCoverageRoot(t)
	previous := orchestration.GetRegistry().GetManager()
	t.Cleanup(func() {
		if previous != nil {
			orchestration.GetRegistry().RegisterManager(previous)
		}
	})

	cmd = NewSynthesizeCmd()
	out := mediumCommand(t, cmd, root)
	cmd.SetArgs([]string{"INTENT-COVERAGE-001"})
	err := cmd.Execute()
	text := out.String()
	if !strings.Contains(text, "Initializing Capability Synthesis Orchestrator") && err == nil {
		t.Errorf("synthesis output = %q", text)
	}
	if err == nil && !strings.Contains(text, "Capability Synthesized") {
		t.Errorf("successful synthesis output = %q", text)
	}
	if err != nil && !strings.Contains(text, "ProcessIntent failed") && !strings.Contains(err.Error(), "policy") {
		t.Logf("synthesis returned %v; output %q", err, text)
	}
	if orchestration.GetRegistry().GetManager() == nil {
		t.Error("synthesize did not register an orchestrator manager")
	}

	if err := runSynthesize(cmd, nil); err == nil || !strings.Contains(err.Error(), "missing required argument") {
		t.Errorf("missing argument error = %v", err)
	}

	store := &dummyMemoryStore{}
	results, err := store.RetrieveSemantically(context.Background(), "query", 3)
	if err != nil || results != nil {
		t.Errorf("RetrieveSemantically = %v, %v", results, err)
	}
	graph, err := store.RetrieveGraphContext(context.Background(), "id", 1)
	if err != nil || graph != nil {
		t.Errorf("RetrieveGraphContext = %v, %v", graph, err)
	}
	results, err = store.QueryHybrid(context.Background(), "query", 2, hivemind.HybridConstraints{})
	if err != nil || results != nil {
		t.Errorf("QueryHybrid = %v, %v", results, err)
	}
	missing, err := store.FindObjectsMissingVectors(context.Background(), 10)
	if err != nil || missing != nil {
		t.Errorf("FindObjectsMissingVectors = %v, %v", missing, err)
	}
	if err := store.LinkVectorID(context.Background(), "OBJ-1", "VEC-1"); err != nil {
		t.Errorf("LinkVectorID = %v", err)
	}
}

func TestHydrateGraphCoverage_FlagsAndMissingSnapshot(t *testing.T) {
	cmd := NewHydrateGraphCmd()
	if cmd.Use == "" {
		t.Error("hydrate-graph command has no use string")
	}
	input, err := cmd.Flags().GetString("input")
	if err != nil || !strings.HasSuffix(input, "system-state.csnap") {
		t.Errorf("input default = %q, %v", input, err)
	}
	host, _ := cmd.Flags().GetString("graph-host")
	port, _ := cmd.Flags().GetInt("graph-port")
	if host != "localhost" || port != 7687 {
		t.Errorf("graph defaults = %s:%d", host, port)
	}

	root := mediumCoverageRoot(t)
	mediumCommand(t, cmd, root)
	cmd.SetArgs([]string{"--input", filepath.Join(root, "missing.csnap"), "--graph-host", "127.0.0.1", "--graph-port", "1"})
	err = cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("missing snapshot error = %v", err)
	}

	invalid := filepath.Join(root, "invalid.csnap")
	mediumWrite(t, invalid, "not a snapshot")
	cmd = NewHydrateGraphCmd()
	mediumCommand(t, cmd, root)
	cmd.SetArgs([]string{"--input", invalid, "--graph-host", "127.0.0.1", "--graph-port", "1"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("invalid snapshot should fail")
	}
}
