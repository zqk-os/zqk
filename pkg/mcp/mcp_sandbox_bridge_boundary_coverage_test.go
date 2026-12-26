package mcp

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/interactive"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	instancebuilders "github.com/zqk-os/zqk/pkg/specbuilder/instance_builders"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type errByteWriter struct {
	err error
}

func (e errByteWriter) Write([]byte) (int, error) {
	return 0, e.err
}

type failingInteractiveStore struct {
	session *interactive.InteractiveSessionState
}

func (f *failingInteractiveStore) GenerateSessionID() string { return "sess-gen" }
func (f *failingInteractiveStore) GetSession(string) (*interactive.InteractiveSessionState, bool) {
	return f.session, f.session != nil
}
func (f *failingInteractiveStore) CreateSession(string, *interactive.LoopState) string {
	return "sess-created"
}
func (f *failingInteractiveStore) CreateSessionWithBuilder(string, *interactive.LoopState, any, string) string {
	return "sess-builder"
}
func (f *failingInteractiveStore) UpdateSession(string, *interactive.LoopState) error {
	return errors.New("update session boom")
}
func (f *failingInteractiveStore) DeleteSession(string) {}

type failingInstanceBuilder struct {
	instancebuilders.InstanceBuilder
}

func (failingInstanceBuilder) Build() (map[string]any, error) {
	return nil, errors.New("build boom")
}

func writeFakeCLIScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := fileutil.WriteExecutableFile(p, []byte(body)); err != nil {
		t.Fatalf("write fake cli script: %v", err)
	}
	return p
}

func TestCLIBridge_CovBoundary(t *testing.T) {
	initCtx := &pkgctx.CliInitializationContext{ProjectRoot: t.TempDir()}
	secCtx := pkgctx.NewSystemSecurityContext()

	// Missing command path error in ExecuteCLICommandViaMCPWithContext.
	if _, err := ExecuteCLICommandViaMCPWithContext(context.Background(), map[string]any{}, secCtx, initCtx); err == nil {
		t.Fatal("expected error for missing command path")
	}

	// Empty PATH and unset stable binary path triggers findFullZqkBinary "" & findExecutableBinary refusal.
	emptyBinDir := t.TempDir()
	t.Setenv("PATH", emptyBinDir)
	t.Setenv(zqkenv.StableBinaryPath().Name(), "")
	if got := findFullZqkBinary(); got != "" {
		t.Fatalf("expected empty findFullZqkBinary under empty PATH, got %q", got)
	}
	if _, err := findExecutableBinary(); err == nil {
		t.Fatal("expected findExecutableBinary error under empty PATH")
	}
	if _, err := ExecuteCLICommandViaMCPWithContext(context.Background(), map[string]any{"_command_path": "system status"}, secCtx, initCtx); err == nil {
		t.Fatal("expected ExecuteCLICommandViaMCPWithContext error when binary missing")
	}

	// With server != nil and missing binary, hits server subprocess findExecutableBinary error.
	srv := NewServer()
	srv.SetProjectRoot(initCtx.ProjectRoot)
	if _, err := executeCLICommandWithContextForServer(context.Background(), map[string]any{"_command_path": "system status"}, secCtx, initCtx.ProjectRoot, nil, srv); err == nil {
		t.Fatal("expected executeCLICommandWithContextForServer error when binary missing")
	}

	// With fake safe CLI script via ZQK_STABLE_BINARY_PATH and nil server + permission cache.
	scriptPath := writeFakeCLIScript(t, emptyBinDir, "zqk-fake-cli", "#!/bin/sh\necho '{\"ok\":true}'\n")
	t.Setenv(zqkenv.StableBinaryPath().Name(), scriptPath)
	pc := NewPermissionCache(nil)
	res, err := executeCLICommandWithContext(context.Background(), map[string]any{"_command_path": "system status"}, secCtx, initCtx.ProjectRoot, pc)
	if err != nil || res == nil {
		t.Fatalf("expected executeCLICommandWithContext success, got %v err=%v", res, err)
	}

	// logMCPCLIDiagnostic long stderr truncation (>500 runes).
	logMCPCLIDiagnostic(scriptPath, initCtx.ProjectRoot, []string{"status"}, 0, strings.Repeat("e", 550), errors.New("exit 1"))
}

func TestToolsInteractiveHandlers_CovBoundary(t *testing.T) {
	fieldRegistry := objects.GetGlobalFieldRegistry()
	generator := interactive.NewTemplateGenerator(fieldRegistry)
	loop := interactive.NewTemplateLoop(generator)
	store := &failingInteractiveStore{}

	// ProcessLoop failure on unknown kind with nil loopState and non-nil loopState.
	if _, _, err := advanceInteractiveLoop(context.Background(), store, loop, "s1", "nonexistent_kind_xyz", "1.0.0", nil, nil, map[string]any{}); err == nil {
		t.Fatal("expected ProcessLoop error for unknown kind")
	}
	if _, _, err := advanceInteractiveLoop(context.Background(), store, loop, "s1", "nonexistent_kind_xyz", "1.0.0", &interactive.LoopState{ProvidedValues: map[string]any{}}, nil, map[string]any{"a": "b"}); err == nil {
		t.Fatal("expected ProcessLoop error for unknown kind with existing loopState")
	}

	// UpdateSession failure path.
	if _, _, err := advanceInteractiveLoop(context.Background(), store, loop, "s1", "goal", "1.0.0", &interactive.LoopState{ProvidedValues: map[string]any{"title": "t"}}, nil, map[string]any{}); err == nil {
		t.Fatal("expected UpdateSession error")
	}

	// nil builder uses CreateSession.
	if sid, state, err := advanceInteractiveLoop(context.Background(), store, loop, "s1", "goal", "1.0.0", nil, nil, map[string]any{}); err != nil || sid != "sess-created" || state == nil {
		t.Fatalf("expected CreateSession path, got sid=%q state=%v err=%v", sid, state, err)
	}

	// Failing Build() return triggers error in createInteractiveObjectViaBuilder.
	srv := NewServer()
	srv.SetProjectRoot(t.TempDir())
	if _, err := createInteractiveObjectViaBuilder(context.Background(), srv, store, "s1", "goal", failingInstanceBuilder{}); err == nil {
		t.Fatal("expected build error")
	}

	// Unwritable TMPDIR triggers CreateTemp errors in createInteractiveObjectViaTemplate.
	blockerFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := fileutil.WriteStandardFile(blockerFile, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	t.Setenv("TMPDIR", blockerFile)
	if _, err := createInteractiveObjectViaTemplate(context.Background(), srv, store, "s1", "goal", &interactive.LoopState{FilledTemplate: "id: x"}); err == nil {
		t.Fatal("expected CreateTemp error in createInteractiveObjectViaTemplate")
	}
}

func TestCompleteInteractiveAndExternalTools_CovBoundary(t *testing.T) {
	root := t.TempDir()
	scriptPath := writeFakeCLIScript(t, root, "zqk-fake-interactive", "#!/bin/sh\necho '{\"created\":true}'\n")
	t.Setenv(zqkenv.StableBinaryPath().Name(), scriptPath)

	srv := NewServer()
	srv.SetProjectRoot(root)
	srv.SetSecurityContext(pkgctx.NewSystemSecurityContext())
	store := &failingInteractiveStore{}
	out, err := completeInteractiveCLICreation(context.Background(), srv, store, "sess-ok", "goal", filepath.Join(root, "tmp.yaml"), "kind: goal\n")
	if err != nil {
		t.Fatalf("completeInteractiveCLICreation: %v", err)
	}
	if m, ok := out.(map[string]any); !ok || m["filled_template"] != "kind: goal\n" {
		t.Fatalf("expected filled_template in response, got %#v", out)
	}

	// HandleGetSignedUrl missing secret env error.
	t.Setenv(zqkenv.MCPExternalSecretKey().Name(), "")
	if _, err := HandleGetSignedUrl(context.Background(), map[string]any{"path": "README.md", "ttl_seconds": float64(60)}); err == nil {
		t.Fatal("expected missing secret env error")
	}
	// HandleGetSignedUrl negative ttl error.
	t.Setenv(zqkenv.MCPExternalSecretKey().Name(), "secret-key-for-test")
	if _, err := HandleGetSignedUrl(context.Background(), map[string]any{"path": "README.md", "ttl_seconds": float64(-1)}); err == nil {
		t.Fatal("expected invalid ttl error")
	}

	// HandleFetchChunk on past-EOF offset exercises chunking completion; directory path triggers chunking error.
	_, _ = HandleFetchChunk(context.Background(), map[string]any{
		"path": "go.mod", "chunk_size": float64(1024), "chunk_index": float64(9999),
	})
	if _, err := HandleFetchChunk(context.Background(), map[string]any{
		"path": "pkg", "chunk_size": float64(1024), "chunk_index": float64(0),
	}); err == nil {
		t.Fatal("expected chunking failed error when reading directory")
	}
}

func TestMCPSpecGeneratorAndSchemaHandlers_CovBoundary(t *testing.T) {
	srv := NewServer()
	gen := NewMCPSpecGenerator(srv)

	// Invalid spec error in GenerateFromSpecs.
	if err := gen.GenerateFromSpecs([]*MCPSpec{{Name: ""}}); err == nil {
		t.Fatal("expected GenerateFromSpecs invalid spec error")
	}

	// Unregistered tool handler error.
	badToolSpec := &MCPSpec{
		Name: "spec-bad-tool", Version: "1.0.0",
		Tools: []ToolSpec{{
			Name: "t1", Description: "desc", Handler: "nonexistent_handler_xyz",
			Properties: map[string]PropertySpec{
				"p": {Type: "array", Description: "d", Default: "x", Enum: []string{"x"}, Items: &PropertySpec{Type: "string"}},
			},
		}},
	}
	if err := gen.GenerateFromSpec(badToolSpec); err == nil {
		t.Fatal("expected unregistered tool handler error")
	}

	// Unknown schema handler error.
	badSchemaSpec := &MCPSpec{
		Name: "spec-bad-schema", Version: "1.0.0",
		SchemaHandlers: []SchemaHandlerSpec{{URIPattern: "schema://x", Handler: "unknown_schema_handler"}},
	}
	if err := gen.GenerateFromSpec(badSchemaSpec); err == nil {
		t.Fatal("expected unknown schema handler error")
	}

	// MCPSpecLoader directory traversal with subdir, non-yaml file, and invalid yaml file.
	loader := NewMCPSpecLoader()
	if _, err := loader.LoadSpec(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("expected LoadSpec missing file error")
	}
	specDir := t.TempDir()
	if err := fileutil.EnsureDir(filepath.Join(specDir, "subdir")); err != nil {
		t.Fatalf("mkdir subdir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(specDir, "ignore.txt"), []byte("hi")); err != nil {
		t.Fatalf("write txt: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(specDir, "bad.yaml"), []byte("name: \"\"\n")); err != nil {
		t.Fatalf("write bad yaml: %v", err)
	}
	if _, err := loader.LoadSpecs(specDir); err == nil {
		t.Fatal("expected LoadSpecs validation error on bad.yaml")
	}

	// SchemaHandlers boundary paths: nil schemaHandlers map, nil rootCmd, unknown kind.
	srv.schemaHandlers = nil
	srv.RegisterSchemaHandler("schema://custom", func(*Server, string) (any, error) { return "ok", nil }, false)
	if _, err := srv.handleCLIOntology(); err == nil {
		t.Fatal("expected handleCLIOntology error when root command nil")
	}
	if _, err := srv.handleObjectSchema("nonexistent_kind_xyz"); err == nil {
		t.Fatal("expected handleObjectSchema error for unknown kind")
	}
}

func TestPruneStaleEntries_CovBoundary(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	rep, err := PruneStaleEntries(PruneOptions{Global: true, DryRun: true})
	if err != nil || rep == nil {
		t.Fatalf("PruneStaleEntries global default home: %v", err)
	}
	if hasZQKMCPArgs([]string{"mcp"}) {
		t.Fatal("expected hasZQKMCPArgs false for len<2")
	}
}

func TestSandboxFileGuards_CovBoundary(t *testing.T) {
	root := t.TempDir()
	if _, err := readGuardedWorkspaceFileWithRoot(root, "."); err == nil {
		t.Fatal("expected error reading project root as file")
	}
	// Symlink to project root rejected on read and write.
	linkToRoot := filepath.Join(root, "rootlink")
	if err := fileutil.Symlink(root, linkToRoot); err != nil {
		t.Fatalf("symlink root: %v", err)
	}
	if _, err := readGuardedWorkspaceFileWithRoot(root, "rootlink"); err == nil {
		t.Fatal("expected error reading symlink to project root")
	}
	if err := writeGuardedWorkspaceFileWithRoot(root, "rootlink", "x"); err == nil {
		t.Fatal("expected error writing symlink to project root")
	}
	if err := writeGuardedWorkspaceFileWithRoot(root, ".", "x"); err == nil {
		t.Fatal("expected error writing project root")
	}
	// Symlink escaping root rejected on read.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := fileutil.WriteStandardFile(outside, []byte("secret")); err != nil {
		t.Fatalf("write outside: %v", err)
	}
	escapeLink := filepath.Join(root, "escape.txt")
	if err := fileutil.Symlink(outside, escapeLink); err != nil {
		t.Fatalf("symlink outside: %v", err)
	}
	if _, err := readGuardedWorkspaceFileWithRoot(root, "escape.txt"); err == nil {
		t.Fatal("expected symlink escape denial")
	}
	// EnsureDir error on write when parent is a regular file.
	blocker := filepath.Join(root, "fileparent")
	if err := fileutil.WriteStandardFile(blocker, []byte("x")); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	if err := writeGuardedWorkspaceFileWithRoot(root, "fileparent/child.txt", "data"); err == nil {
		t.Fatal("expected EnsureDir error when parent is a file")
	}
	// Invalid .go file triggers AST parse warning/swallow in handleAgentReadCodeTool.
	if err := fileutil.WriteStandardFile(filepath.Join(root, "broken.go"), []byte("package ???\n")); err != nil {
		t.Fatalf("write broken.go: %v", err)
	}
	srv := NewServer()
	srv.SetProjectRoot(root)
	if _, err := srv.handleAgentReadCodeTool(context.Background(), map[string]any{"path": "broken.go"}); err != nil {
		t.Fatalf("expected handleAgentReadCodeTool to return content on parse error, got %v", err)
	}
}

func TestSandboxPipelineAndAllowlist_CovBoundary(t *testing.T) {
	root := t.TempDir()
	// resolveSandboxBashWorkDir: credential path + nonexistent fallback.
	if _, _, err := resolveSandboxBashWorkDir(root, map[string]any{"dir": filepath.Join(paths.ProjectDataDir, "keystore")}); err == nil {
		t.Fatal("expected credential denylist error for keystore workdir")
	}
	if _, msg, err := resolveSandboxBashWorkDir(root, map[string]any{"dir": "no-such-subdir"}); err != nil || !strings.Contains(msg, "falling back") {
		t.Fatalf("expected fallback message, got %q err=%v", msg, err)
	}
	// stageHighRiskBashCommand error when projectRoot is a file.
	rootFile := filepath.Join(root, "not-a-dir")
	if err := fileutil.WriteStandardFile(rootFile, []byte("x")); err != nil {
		t.Fatalf("write rootFile: %v", err)
	}
	if _, err := stageHighRiskBashCommand(rootFile, "git reset --hard"); err == nil {
		t.Fatal("expected NewStagingWAL error when projectRoot is file")
	}
	// formatBashExecutionResult timeout branch.
	deadCtx, deadCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer deadCancel()
	if got := formatBashExecutionResult(deadCtx, "", "", context.DeadlineExceeded); !strings.Contains(got, "timed out") {
		t.Fatalf("expected timeout message, got %q", got)
	}

	// executeSandboxSegments with opOr (false || echo ok).
	segs, err := parseAndValidateSandboxAllowlist("false || echo recovered")
	if err != nil {
		t.Fatalf("parseAndValidateSandboxAllowlist: %v", err)
	}
	var outBuf, errBuf bytes.Buffer
	if err := executeSandboxSegments(context.Background(), segs, sandboxedBashEnv(os.Environ()), root, &outBuf, &errBuf); err != nil {
		t.Fatalf("executeSandboxSegments opOr: %v", err)
	}
	if !strings.Contains(outBuf.String(), "recovered") {
		t.Fatalf("expected recovered stdout, got %q", outBuf.String())
	}

	// closeSandboxPipeFile on already-closed file + runSandboxPipeline empty/single-empty/start-fail/stderr-write-err.
	pr, pw, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatalf("os.Pipe: %v", pipeErr)
	}
	_ = pr.Close()
	_ = pw.Close()
	closeSandboxPipeFile(&pr)
	if err := runSandboxPipeline(context.Background(), nil, nil, root, &outBuf, &errBuf); err != nil {
		t.Fatalf("empty pipeline: %v", err)
	}
	if err := runSandboxPipeline(context.Background(), []sandboxCommandSegment{{}}, nil, root, &outBuf, &errBuf); err != nil {
		t.Fatalf("single empty segment: %v", err)
	}
	if _, _, _, _, err := prepareSandboxPipelineCmds(context.Background(), []sandboxCommandSegment{{tokens: []string{"echo", "a"}}, {}}, nil, root, &outBuf); err == nil {
		t.Fatal("expected empty command in pipeline error")
	}
	if err := runSandboxPipeline(context.Background(), []sandboxCommandSegment{
		{tokens: []string{"echo", "a"}},
		{tokens: []string{"zqk_nonexistent_cmd_xyz_boundary"}},
	}, nil, root, &outBuf, errByteWriter{err: errors.New("stderr fail")}); err == nil {
		t.Fatal("expected start failure on nonexistent second stage")
	}
	// Multi-stage pipeline where stage writes to stderr and stderr writer fails (swallowed).
	_ = runSandboxPipeline(context.Background(), []sandboxCommandSegment{
		{tokens: []string{"ls", "definitely-missing-file-xyz"}},
		{tokens: []string{"cat"}},
	}, nil, root, &outBuf, errByteWriter{err: errors.New("stderr write boom")})
}

func TestSandboxAllowlistLexer_CovBoundary(t *testing.T) {
	root := t.TempDir()
	// Empty trailing segment after ';'
	if _, err := parseAndValidateSandboxAllowlist("echo hi; "); err != nil {
		t.Fatalf("expected valid trailing semicolon segment, got %v", err)
	}
	// Env assignment without '='
	if err := checkSandboxEnvAssignments([]string{"BADENV"}); err == nil {
		t.Fatal("expected disallowed env assignment error")
	}
	// checkSandboxCommandPaths with credential workDir & token forms.
	if err := checkSandboxCommandPaths("ls", root, filepath.Join(paths.ProjectDataDir, "keystore")); err == nil {
		t.Fatal("expected credential workDir denial")
	}
	absRoot, evalRoot, err := resolveSandboxRoots(root)
	if err != nil {
		t.Fatalf("resolveSandboxRoots: %v", err)
	}
	if err := checkSandboxTokenPath("ls", "", absRoot, evalRoot, absRoot); err != nil {
		t.Fatalf("empty token: %v", err)
	}
	if err := checkSandboxTokenPath("git", "-C"+filepath.Join(paths.ProjectDataDir, "keystore"), absRoot, evalRoot, absRoot); err == nil {
		t.Fatal("expected git -C keystore denial")
	}
	if err := checkSandboxTokenPath("git", "-Csub", absRoot, evalRoot, absRoot); err != nil {
		t.Fatalf("expected git -Csub allowed, got %v", err)
	}
	if err := checkCandidatePathArg("grep", paths.ProjectDataDir, paths.ProjectDataDir, absRoot, evalRoot, absRoot, true); err == nil {
		t.Fatal("expected grep on project data dir denied")
	}
	if isExplicitPathLike("") {
		t.Fatal("expected empty arg not path-like")
	}
	if _, err := validateSandboxPathArg("~otheruser/file", absRoot, evalRoot, absRoot); err == nil {
		t.Fatal("expected ~otheruser denial")
	}
	// Strict lexer errors: empty command around |, trailing backslash in double quotes, trailing &&, non-strict &, default op.
	for _, bad := range []string{"| echo hi", `echo "abc\`, "echo hi &&"} {
		if _, err := parseSandboxCommand(bad, true); err == nil {
			t.Fatalf("expected strict parse error for %q", bad)
		}
	}
	if segs, err := parseSandboxCommand("echo a & echo b", false); err != nil || len(segs) != 2 {
		t.Fatalf("expected non-strict & split, got %v err=%v", segs, err)
	}
	if op, _, err := parseSegmentOperator([]rune("x"), 0, false); err != nil || op != opNone {
		t.Fatalf("expected opNone for non-op rune, got %q err=%v", op, err)
	}
	if env, toks := parseCommandSegment(""); len(env) != 0 || len(toks) != 0 {
		t.Fatalf("expected empty parseCommandSegment, got %v %v", env, toks)
	}
	if exe := extractBaseExecutable(""); exe != "" {
		t.Fatalf("expected empty extractBaseExecutable, got %q", exe)
	}
}
