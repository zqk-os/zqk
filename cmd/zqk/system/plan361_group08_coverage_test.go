package system

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/migration/parser"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type g08StubStorage struct {
	storage.ObjectStorageProvider
	objects map[string]map[string]any
	readErr error
	updErr  error
	listRes *storage.QueryResult
	listErr error
}

func (s *g08StubStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	if obj, ok := s.objects[id]; ok {
		return obj, nil
	}
	return nil, storage.ErrObjectNotFound
}

func (s *g08StubStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, obj map[string]any) error {
	if s.updErr != nil {
		return s.updErr
	}
	if s.objects == nil {
		s.objects = make(map[string]map[string]any)
	}
	s.objects[id] = obj
	return nil
}

func (s *g08StubStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *pkgctx.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	if s.listRes != nil {
		return s.listRes, nil
	}
	return &storage.QueryResult{}, nil
}

func g08Chdir(t *testing.T, dir string) {
	t.Helper()
	origWD, err := fileutil.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	t.Cleanup(func() {
		if chErr := fileutil.Chdir(origWD); chErr != nil {
			t.Errorf("restore wd: %v", chErr)
		}
	})
	if err := fileutil.Chdir(dir); err != nil {
		t.Fatalf("chdir %s: %v", dir, err)
	}
}

func TestPlan361Group08_FixCommandHelpers(t *testing.T) {
	if got := parseQueryHintToMap(""); len(got) != 0 {
		t.Fatalf("expected empty map, got %v", got)
	}
	parsed := parseQueryHintToMap("badpair&category=feature&status=planned&title_pattern=Demo&tags=alpha,beta&unknown=skip")
	if parsed[objects.FieldKeyCategory] != "feature" || parsed[objects.FieldKeyStatus] != "planned" || parsed["title_pattern"] != "Demo" {
		t.Fatalf("unexpected parsed map: %v", parsed)
	}
	tags, ok := parsed[objects.FieldKeyTags].([]string)
	if !ok || len(tags) != 2 || tags[0] != "alpha" || tags[1] != "beta" {
		t.Fatalf("unexpected parsed tags: %#v", parsed[objects.FieldKeyTags])
	}

	hint := buildQueryHintFromMap(map[string]any{
		objects.FieldKeyCategory: "feature",
		objects.FieldKeyTags:     []any{"a", 123, "b"},
		objects.FieldKeyStatus:   "planned",
		"title_pattern":          "Demo",
	})
	if hint != "category=feature&tags=a,b&status=planned&title_pattern=Demo" {
		t.Fatalf("unexpected query hint: %q", hint)
	}
	hintStrTags := buildQueryHintFromMap(map[string]any{
		objects.FieldKeyTags: []string{"x", "y"},
	})
	if hintStrTags != "tags=x,y" {
		t.Fatalf("unexpected string tags hint: %q", hintStrTags)
	}
	if emptyHint := buildQueryHintFromMap(map[string]any{}); emptyHint != "" {
		t.Fatalf("expected empty hint, got %q", emptyHint)
	}

	cliCmd := paths.CLICommandName
	if cliCmd == "" {
		cliCmd = paths.CLICommandNameDefault
	}
	if got := extractFieldNameFromCommand(cliCmd + " object update BLI-1 --field milestone_refs+=<MILESTONE_ID:status=planned>"); got != "milestone_refs" {
		t.Fatalf("expected milestone_refs, got %q", got)
	}
	if got := extractFieldNameFromCommand(cliCmd + " object update BLI-1 --field status=<STATUS_ID:x>"); got != "status" {
		t.Fatalf("expected status, got %q", got)
	}
	if got := extractFieldNameFromCommand("no field flag here"); got != "" {
		t.Fatalf("expected empty field name, got %q", got)
	}
}

func TestPlan361Group08_FixCommandExecutorSync(t *testing.T) {
	cliCmd := paths.CLICommandName
	if cliCmd == "" {
		cliCmd = paths.CLICommandNameDefault
	}

	if _, err := parseFixCommand("invalid command"); err == nil {
		t.Fatal("expected parse error for missing object ID")
	}
	if _, err := parseFixCommand(cliCmd + " object update BLI-123"); err == nil {
		t.Fatal("expected parse error for missing --field")
	}
	cmdEq, err := parseFixCommand(cliCmd + " object update BLI-123 --field priority_plan_ref=<PLAN_ID:status=planned>")
	if err != nil || cmdEq.Operator != "=" || cmdEq.Placeholder != "<PLAN_ID:status=planned>" {
		t.Fatalf("unexpected parseFixCommand(=): %+v err=%v", cmdEq, err)
	}
	cmdAdd, err := parseFixCommand(cliCmd + " object update BLI-123 --field milestone_refs+=value")
	if err != nil || cmdAdd.Operator != "+=" || cmdAdd.Placeholder != "" {
		t.Fatalf("unexpected parseFixCommand(+=): %+v err=%v", cmdAdd, err)
	}

	obj := map[string]any{}
	applyFixCommandFieldUpdate(obj, &FixCommand{Field: "status", Operator: "="}, "planned")
	if obj["status"] != "planned" {
		t.Fatalf("expected scalar update, got %v", obj["status"])
	}
	obj["refs_any"] = []any{"MIL-1"}
	applyFixCommandFieldUpdate(obj, &FixCommand{Field: "refs_any", Operator: "+="}, "MIL-2, , MIL-3")
	if got := obj["refs_any"].([]any); len(got) != 3 {
		t.Fatalf("expected 3 items in []any append, got %v", got)
	}
	obj["refs_str"] = []string{"MIL-1"}
	applyFixCommandFieldUpdate(obj, &FixCommand{Field: "refs_str", Operator: "+="}, "MIL-2")
	if got := obj["refs_str"].([]any); len(got) != 2 {
		t.Fatalf("expected 2 items in []string append, got %v", got)
	}
}

func TestPlan361Group08_ExecuteFixCommandBranches(t *testing.T) {
	realRoot := ProjectRootOrResolve("")
	root := newSystemWave2TempRoot(t)
	specsDir := filepath.Join(root, paths.ProcessInternalObjectSpecsDir)
	if err := fileutil.MkdirAll(specsDir, paths.DirPerm755); err != nil {
		t.Fatalf("mkdir specsDir: %v", err)
	}
	realSpecsDir := filepath.Join(realRoot, paths.ProcessInternalObjectSpecsDir)
	specLoader := objects.NewSpecLoader(realSpecsDir)
	ctx := cli.ContextForProjectAndProfile(root, "test")
	logger := logging.GetLoggerFromProfile("test")
	cliCmd := paths.CLICommandName
	if cliCmd == "" {
		cliCmd = paths.CLICommandNameDefault
	}

	stub := &g08StubStorage{
		objects: map[string]map[string]any{
			"BLI-10": {objects.FieldKeyID: "BLI-10", objects.FieldKeyKind: "backlog_item"},
		},
		listRes: &storage.QueryResult{
			Objects: []map[string]any{
				{objects.FieldKeyID: "MIL-1", objects.FieldKeyKind: "milestone", objects.FieldKeyStatus: "planned"},
			},
		},
	}
	fixCtx := &AutoFixContext{
		Ctx:    ctx,
		Obj:    &parser.ParsedObject{ID: "BLI-10", Kind: "backlog_item"},
		Kind:   "backlog_item",
		Logger: logger,
	}

	if ok, _ := executeFixCommand(ctx, fixCtx, Issue{FixCommand: "bad"}, stub, specLoader); ok {
		t.Fatal("expected parse failure")
	}
	if ok, _ := executeFixCommand(ctx, fixCtx, Issue{FixCommand: cliCmd + " object update BLI-10 --field milestone_refs+=MIL-1"}, stub, specLoader); ok {
		t.Fatal("expected no-placeholder failure")
	}
	if ok, _ := executeFixCommand(ctx, fixCtx, Issue{FixCommand: cliCmd + " object update BLI-10 --field milestone_refs+=<MILESTONE_ID:>"}, stub, specLoader); ok {
		t.Fatal("expected empty-query-hint failure")
	}
	if ok, _ := executeFixCommand(ctx, fixCtx, Issue{FixCommand: cliCmd + " object update BLI-10 --field unknown_field+=<MILESTONE_ID:status=planned>"}, stub, specLoader); ok {
		t.Fatal("expected spec resolution failure")
	}

	// Success path: resolve + read + update
	if ok, msg := executeFixCommand(ctx, fixCtx, Issue{FixCommand: cliCmd + " object update BLI-10 --field milestone_refs+=<MILESTONE_ID:status=planned>"}, stub, specLoader); !ok {
		t.Fatalf("expected executeFixCommand success, got: %s", msg)
	}
	// Scalar (=) resolution path
	if val, _, ok := resolveFixPlaceholderValue(fixCtx, &FixCommand{Field: "milestone_refs", Operator: "=", Placeholder: "<MILESTONE_ID:status=planned>"}, "raw", stub, specLoader); !ok || val != "MIL-1" {
		t.Fatalf("expected scalar candidate MIL-1, got val=%q ok=%v", val, ok)
	}
	// Read error path (missing object ID)
	if ok, msg := executeFixCommand(ctx, fixCtx, Issue{FixCommand: cliCmd + " object update BLI-999 --field milestone_refs+=<MILESTONE_ID:status=planned>"}, stub, specLoader); ok || !strings.Contains(msg, "Failed to read object") {
		t.Fatalf("expected read error, got ok=%v msg=%q", ok, msg)
	}
	// Update error path
	stub.updErr = errors.New("update boom")
	if ok, msg := executeFixCommand(ctx, fixCtx, Issue{FixCommand: cliCmd + " object update BLI-10 --field milestone_refs+=<MILESTONE_ID:status=planned>"}, stub, specLoader); ok || !strings.Contains(msg, "Failed to update object") {
		t.Fatalf("expected update error, got ok=%v msg=%q", ok, msg)
	}
	stub.updErr = nil

	// No candidates case
	emptyStub := &g08StubStorage{listRes: &storage.QueryResult{}}
	if _, msg, ok := resolveFixPlaceholderValue(fixCtx, &FixCommand{Field: "milestone_refs", Operator: "+=", Placeholder: "<MILESTONE_ID:status=planned>"}, "raw", emptyStub, specLoader); ok || !strings.Contains(msg, "No candidates") {
		t.Fatalf("expected no candidates message, got ok=%v msg=%q", ok, msg)
	}
}

func TestPlan361Group08_FixHashMismatchesBranches(t *testing.T) {
	emptyDir := t.TempDir()
	g08Chdir(t, emptyDir)
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	cmd := NewFixHashMismatchesCmd()
	if err := runFixHashMismatches(cmd, []string{"GOAL-1"}, "remove-stale-index", "", "", true); err == nil {
		t.Fatal("expected project root not found error")
	}

	root := newSystemWave2TempRoot(t)
	t.Setenv("ZQK_PROJECT_ROOT", root)
	stub := &g08StubStorage{
		listRes: &storage.QueryResult{
			Objects: []map[string]any{{objects.FieldKeyID: "GOAL-77"}},
		},
	}
	cmd2, _ := newSystemWave2CmdOut(t, root, "table", stub)

	if err := runFixHashMismatches(cmd2, nil, "remove-stale-index", filepath.Join(root, "does-not-exist.txt"), "", true); err == nil {
		t.Fatal("expected input file error")
	}
	if err := runFixHashMismatches(cmd2, nil, "remove-stale-index", "", objects.KindGoal, true); err != nil {
		t.Fatalf("expected listObjectIDsByKind + dry-run to succeed, got %v", err)
	}

	stub.listRes = &storage.QueryResult{}
	if err := runFixHashMismatches(cmd2, nil, "remove-stale-index", "", "", true); err == nil {
		t.Fatal("expected no object IDs provided error")
	}

	stub.listErr = errors.New("list error")
	if err := runFixHashMismatches(cmd2, nil, "remove-stale-index", "", objects.KindGoal, true); err == nil {
		t.Fatal("expected listObjectIDsByKind error")
	}

	// Test stdin reading path in readObjectIDs
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	origStdin := os.Stdin
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = origStdin
		_ = r.Close()
	})
	if _, err := w.WriteString("# comment\nBLI-1\nBLI-1\nBLI-2\n"); err != nil {
		t.Fatalf("write pipe: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close write pipe: %v", err)
	}
	ids, err := readObjectIDs(nil, "")
	if err != nil || len(ids) != 2 || ids[0] != "BLI-1" || ids[1] != "BLI-2" {
		t.Fatalf("expected 2 deduplicated IDs from stdin, got %v err=%v", ids, err)
	}
}

func TestPlan361Group08_FSWatcherDaemon(t *testing.T) {
	emptyDir := t.TempDir()
	g08Chdir(t, emptyDir)
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	cmd := NewFSWatcherDaemonCmd()
	if err := runFSWatcherDaemon(cmd, nil); err == nil {
		t.Fatal("expected project root not found error")
	}

	root := newSystemWave2TempRoot(t)
	g08Chdir(t, root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cmd2 := NewFSWatcherDaemonCmd()
	var out bytes.Buffer
	cmd2.SetOut(&out)
	cmd2.SetContext(pkgctx.WithCommandOutputWriter(ctx, &out))
	if err := runFSWatcherDaemon(cmd2, nil); err != nil {
		t.Fatalf("expected canceled watcher daemon to exit cleanly, got %v", err)
	}
	if !strings.Contains(out.String(), "Starting FSWatcher Daemon...") {
		t.Fatalf("expected startup banner, got %q", out.String())
	}
}

func TestPlan361Group08_GenerateFieldRegistry(t *testing.T) {
	tmp := t.TempDir()
	g08Chdir(t, tmp)

	cmd := NewGenerateFieldRegistryCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &out))
	if err := cmd.Execute(); err != nil {
		t.Fatalf("generate-field-registry execute: %v", err)
	}
	if !strings.Contains(out.String(), "Field ID registry generated at field_registry.json") {
		t.Fatalf("unexpected output: %q", out.String())
	}
	if !fileutil.Exists(filepath.Join(tmp, "field_registry.json")) {
		t.Fatal("expected field_registry.json to be created")
	}

	// Error path: field_registry.json is an existing directory
	errDir := t.TempDir()
	if err := fileutil.MkdirAll(filepath.Join(errDir, "field_registry.json"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir field_registry.json: %v", err)
	}
	g08Chdir(t, errDir)
	cmdErr := NewGenerateFieldRegistryCmd()
	if err := cmdErr.Execute(); err == nil {
		t.Fatal("expected SaveRegistry error when target is a directory")
	}
}

func TestPlan361Group08_GenerateAPIBuildersBranches(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	g08Chdir(t, root)
	cmd := newSystemWave2CmdOnly(t, root, "table", nil)
	cmd.Flags().Bool("verbose", true, "")
	if err := cmd.Flags().Set("verbose", "true"); err != nil {
		t.Fatalf("set verbose: %v", err)
	}

	// Output dir creation failure (path under a regular file)
	blocker := filepath.Join(root, "blocker")
	if err := fileutil.WriteFile(blocker, []byte("x"), paths.FilePerm600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := runGenerateAPIBuilders(cmd, filepath.Join(root, "specs"), filepath.Join(blocker, "out"), false); err == nil {
		t.Fatal("expected MkdirAll error")
	}

	// ReadDir non-IsNotExist error (apiSpecsDir is a file)
	outDir := filepath.Join(root, "pkg", "specbuilder", "api_builders")
	if err := runGenerateAPIBuilders(cmd, blocker, outDir, false); err == nil {
		t.Fatal("expected ReadDir error when apiSpecsDir is a file")
	}

	// Success path with overwrite=true, subdir skipped, valid _api.yaml
	specsDir := filepath.Join(root, paths.ProcessInternalAPISpecsDir)
	if err := fileutil.MkdirAll(filepath.Join(specsDir, "subdir"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	if err := fileutil.WriteFile(filepath.Join(specsDir, "sample_api.yaml"), []byte("name: sample\nversion: 1.0.0\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write sample_api.yaml: %v", err)
	}
	if err := runGenerateAPIBuilders(cmd, "", "", true); err != nil {
		t.Fatalf("expected default-dir generation to succeed, got %v", err)
	}
}

func TestPlan361Group08_GeneratePipelineOutcomeKeysBranches(t *testing.T) {
	root := newSystemWave2TempRoot(t)
	g08Chdir(t, root)

	defaultReg := filepath.Join(root, paths.ProcessInternalPipelineOutcomeKeysFile)
	if err := fileutil.MkdirAll(filepath.Dir(defaultReg), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir defaultReg dir: %v", err)
	}
	if err := fileutil.WriteFile(defaultReg, []byte("schema_version: 1\nkeys:\n  - gamma_ok\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write defaultReg: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(root, "pkg", "pipeline"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir pkg/pipeline: %v", err)
	}

	// nil context + empty flags -> falls back to Getwd()
	cmdNoCtx := NewGeneratePipelineOutcomeKeysCmd()
	cmdNoCtx.Flags().String("registry", "", "")
	cmdNoCtx.Flags().String("output", "", "")
	if err := runGeneratePipelineOutcomeKeys(cmdNoCtx, nil); err != nil {
		t.Fatalf("runGeneratePipelineOutcomeKeys(nil ctx, defaults): %v", err)
	}
	if !fileutil.Exists(filepath.Join(root, "pkg", "pipeline", "outcome_keys.go")) {
		t.Fatal("expected outcome_keys.go in cwd")
	}

	// nil context + relative flags
	cmdRel := NewGeneratePipelineOutcomeKeysCmd()
	cmdRel.Flags().String("registry", paths.ProcessInternalPipelineOutcomeKeysFile, "")
	cmdRel.Flags().String("output", "rel_out.go", "")
	if err := runGeneratePipelineOutcomeKeys(cmdRel, nil); err != nil {
		t.Fatalf("runGeneratePipelineOutcomeKeys(nil ctx, rel): %v", err)
	}

	// ProjectRoot set + empty flags + output is a directory (WriteFile error)
	errRoot := newSystemWave2TempRoot(t)
	regFile := filepath.Join(errRoot, paths.ProcessInternalPipelineOutcomeKeysFile)
	if err := fileutil.MkdirAll(filepath.Dir(regFile), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir regFile dir: %v", err)
	}
	if err := fileutil.WriteFile(regFile, []byte("schema_version: 1\nkeys:\n  - delta_ok\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write regFile: %v", err)
	}
	if err := fileutil.MkdirAll(filepath.Join(errRoot, "pkg", "pipeline", "outcome_keys.go"), paths.DirPerm755); err != nil {
		t.Fatalf("mkdir outcome_keys.go dir: %v", err)
	}
	cmdErr := NewGeneratePipelineOutcomeKeysCmd()
	cmdErr.Flags().String("registry", "", "")
	cmdErr.Flags().String("output", "", "")
	cli.SetContext(cmdErr, cli.ContextForProjectRoot(errRoot))
	if err := runGeneratePipelineOutcomeKeys(cmdErr, nil); err == nil {
		t.Fatal("expected WriteFile error when output path is a directory")
	}

	// Empty keys triggers GenerateOutcomeKeysGoSource error
	t.Run("empty_keys_codegen_error", func(t *testing.T) {
		badReg := filepath.Join(t.TempDir(), "empty_keys.yaml")
		if err := fileutil.WriteFile(badReg, []byte("schema_version: 1\nkeys:\n  - \"---\"\n"), paths.FilePerm600); err != nil {
			t.Fatalf("write badReg: %v", err)
		}
		c := NewGeneratePipelineOutcomeKeysCmd()
		c.Flags().String("registry", badReg, "")
		c.Flags().String("output", filepath.Join(t.TempDir(), "out.go"), "")
		cli.SetContext(c, cli.ContextForProjectRoot(root))
		if err := runGeneratePipelineOutcomeKeys(c, nil); err == nil {
			t.Fatal("expected GenerateOutcomeKeysGoSource error")
		}
	})

	// Empty ProjectRoot with valid cwd falls back to Getwd()
	t.Run("empty_project_root_getwd_fallback", func(t *testing.T) {
		c := NewGeneratePipelineOutcomeKeysCmd()
		c.Flags().String("registry", "", "")
		c.Flags().String("output", "", "")
		emptyCtx := cli.ContextForProjectRoot(root)
		emptyCtx.ProjectRoot = ""
		cli.SetContext(c, emptyCtx)
		if err := runGeneratePipelineOutcomeKeys(c, nil); err != nil {
			t.Fatalf("empty ProjectRoot fallback: %v", err)
		}
	})

	// Deleted CWD with empty ProjectRoot exercises Getwd/Abs error branches
	t.Run("deleted_cwd_getwd_errors", func(t *testing.T) {
		t.Setenv("ZQK_PROJECT_ROOT", "")
		t.Setenv("ZQK_TEST_ROOT", "")
		goneDir := filepath.Join(t.TempDir(), "gone")
		if err := fileutil.MkdirAll(goneDir, paths.DirPerm755); err != nil {
			t.Fatalf("mkdir goneDir: %v", err)
		}
		g08Chdir(t, goneDir)
		if err := fileutil.RemoveAll(goneDir); err != nil {
			t.Fatalf("remove goneDir: %v", err)
		}
		runCase := func(reg, out string) {
			c := NewGeneratePipelineOutcomeKeysCmd()
			c.Flags().String("registry", reg, "")
			c.Flags().String("output", out, "")
			emptyCtx := cli.ContextForProjectRoot(errRoot)
			emptyCtx.ProjectRoot = ""
			cli.SetContext(c, emptyCtx)
			if err := runGeneratePipelineOutcomeKeys(c, nil); err == nil {
				t.Fatalf("expected error for deleted cwd (reg=%q out=%q)", reg, out)
			}
		}
		runCase("", "")
		runCase(regFile, "")
		runCase("rel.yaml", filepath.Join(errRoot, "out.go"))
		runCase(regFile, "rel_out.go")
	})

	t.Run("resolve_outcome_key_path_empty_root", func(t *testing.T) {
		g08Chdir(t, root)
		gotDefault, err := resolveOutcomeKeyPath("", "", paths.ProcessInternalPipelineOutcomeKeysFile)
		if err != nil {
			t.Fatalf("resolveOutcomeKeyPath(empty, empty): %v", err)
		}
		if !filepath.IsAbs(gotDefault) {
			t.Fatalf("expected abs path, got %q", gotDefault)
		}
		gotRel, err := resolveOutcomeKeyPath("rel_out.go", "", paths.ProcessInternalPipelineOutcomeKeysFile)
		if err != nil {
			t.Fatalf("resolveOutcomeKeyPath(rel, empty): %v", err)
		}
		if !strings.HasSuffix(gotRel, filepath.Join("", "rel_out.go")) {
			t.Fatalf("expected rel_out.go suffix, got %q", gotRel)
		}
	})
}

func TestPlan361Group08_GitAnalyzeAndQueryCommit(t *testing.T) {
	nonGit := t.TempDir()
	g08Chdir(t, nonGit)
	nonGitRoot := newSystemWave2TempRoot(t)
	cmdNonGit := NewGitCmd()
	analyzeSub, _, _ := cmdNonGit.Find([]string{"analyze"})
	analyzeSub.SetContext(cli.WithStorageProvider(context.Background(), &g08StubStorage{}))
	cli.SetContext(analyzeSub, cli.ContextForProjectRoot(nonGitRoot))
	if err := runGitAnalyze(analyzeSub, nil); err == nil {
		t.Fatal("expected error outside git repo")
	}

	repo := t.TempDir()
	g08Chdir(t, repo)
	runGit := func(args ...string) {
		t.Helper()
		c := testkit.ManagedCommand(t, context.Background(), "git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")
	if err := fileutil.WriteFile(filepath.Join(repo, "hello.txt"), []byte("hi\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write hello.txt: %v", err)
	}
	runGit("add", "hello.txt")
	runGit("commit", "-m", "feat: initial commit")
	if err := fileutil.WriteFile(filepath.Join(repo, "hello.txt"), []byte("hi again\n"), paths.FilePerm600); err != nil {
		t.Fatalf("write hello.txt 2: %v", err)
	}
	runGit("add", "hello.txt")
	runGit("commit", "-m", "feat: second commit")

	root := newSystemWave2TempRoot(t)
	gitCmd := NewGitCmd()
	analyzeCmd, _, err := gitCmd.Find([]string{"analyze"})
	if err != nil {
		t.Fatalf("find analyze: %v", err)
	}
	var outTbl bytes.Buffer
	analyzeCmd.SetOut(&outTbl)
	analyzeCmd.SetContext(cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(context.Background(), &outTbl), &g08StubStorage{}))
	cli.SetContext(analyzeCmd, cli.ContextForProjectRoot(root))
	if err := analyzeCmd.Flags().Set("link", "false"); err != nil {
		t.Fatalf("set --link: %v", err)
	}
	if err := analyzeCmd.Flags().Set("recent", "1"); err != nil {
		t.Fatalf("set --recent: %v", err)
	}
	if err := runGitAnalyze(analyzeCmd, nil); err != nil {
		t.Fatalf("runGitAnalyze table: %v", err)
	}

	if err := analyzeCmd.Flags().Set("format", "json"); err != nil {
		t.Fatalf("set --format: %v", err)
	}
	var outJSON bytes.Buffer
	analyzeCmd.SetOut(&outJSON)
	analyzeCmd.SetContext(cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(context.Background(), &outJSON), &g08StubStorage{}))
	if err := runGitAnalyze(analyzeCmd, nil); err != nil {
		t.Fatalf("runGitAnalyze json: %v", err)
	}

	// Test runGitQuery with work-item-id and --commit flag
	queryCmd, _, err := gitCmd.Find([]string{"query"})
	if err != nil {
		t.Fatalf("find query: %v", err)
	}
	stub := &g08StubStorage{
		objects: map[string]map[string]any{
			"BLI-1": {
				objects.FieldKeyID:           "BLI-1",
				objects.FieldKeyKind:         objects.KindBacklogItem,
				objects.FieldKeyCommitHashes: []any{"abc123"},
			},
		},
		listRes: &storage.QueryResult{
			Objects: []map[string]any{
				{objects.FieldKeyFilePath: "a.go", objects.FieldKeyCommitHash: "abc123"},
			},
		},
	}
	var qOut bytes.Buffer
	queryCmd.SetOut(&qOut)
	queryCmd.SetContext(cli.WithStorageProvider(pkgctx.WithCommandOutputWriter(context.Background(), &qOut), stub))
	cli.SetContext(queryCmd, cli.ContextForProjectRoot(root))
	if err := runGitQuery(queryCmd, []string{"BLI-1"}); err != nil {
		t.Fatalf("runGitQuery workItem table: %v", err)
	}
	if err := queryCmd.Flags().Set("format", "json"); err != nil {
		t.Fatalf("set query format json: %v", err)
	}
	if err := runGitQuery(queryCmd, []string{"BLI-1"}); err != nil {
		t.Fatalf("runGitQuery workItem json: %v", err)
	}
	if err := queryCmd.Flags().Set("commit", "HEAD"); err != nil {
		t.Fatalf("set --commit: %v", err)
	}
	if err := runGitQuery(queryCmd, nil); err != nil {
		t.Fatalf("runGitQuery --commit HEAD: %v", err)
	}
	_ = time.Millisecond
}
