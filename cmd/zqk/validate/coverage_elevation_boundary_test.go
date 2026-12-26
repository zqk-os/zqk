package validate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"go/parser"
	"go/token"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/execwrap"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type failingValidateWriter struct{}

func (failingValidateWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("simulated validate output error")
}

type boundaryMockStorage struct {
	storage.ObjectStorageProvider
	mu            sync.Mutex
	readMap       map[string]map[string]any
	listCalls     int
	listFn        func(call int, filter storage.ListFilter) (*storage.QueryResult, error)
	updateErr     error
	updateReached chan string
}

func (m *boundaryMockStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if obj, ok := m.readMap[id]; ok {
		return obj, nil
	}
	return nil, errors.New("not found")
}

type validateListStorageCtx = *pkgctx.StorageContext

func (m *boundaryMockStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ validateListStorageCtx, filter storage.ListFilter) (*storage.QueryResult, error) {
	m.mu.Lock()
	m.listCalls++
	call := m.listCalls
	fn := m.listFn
	m.mu.Unlock()
	if fn != nil {
		return fn(call, filter)
	}
	return &storage.QueryResult{}, nil
}

func (m *boundaryMockStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, id string, _ map[string]any) error {
	if m.updateReached != nil {
		select {
		case m.updateReached <- id:
		default:
		}
	}
	return m.updateErr
}

func makeValidateCmdWithStorage(t *testing.T, cmd *cobra.Command, ctx context.Context, root string, sp storage.ObjectStorageProvider, buf *bytes.Buffer) {
	t.Helper()
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	baseCtx := pkgctx.WithCommandOutputWriter(ctx, buf)
	baseCtx = pkgctx.WithSecurityContext(baseCtx, pkgctx.NewSystemSecurityContext())
	if sp != nil {
		baseCtx = cli.WithStorageProvider(baseCtx, sp)
	}
	cmd.SetContext(baseCtx)
	cctx := cli.ContextForProjectRoot(root)
	cli.SetContext(cmd, cctx)
}

func TestCoverageElevation_RunValidateAgentErrorAndStampPaths(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	// 1. Empty project root error (agent.go:45-47)
	emptyCmd := NewValidateAgentCmd()
	err := RunValidateAgent(emptyCmd, nil, &cli.Processor{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "project root is required")

	// 2. FlagBag error (agent.go:52-54) & non-git findChangedGoFiles error (agent.go:63-65)
	var buf bytes.Buffer
	nonGitDir := t.TempDir()
	cmd := NewValidateAgentCmd()
	makeValidateCmdWithStorage(t, cmd, context.Background(), nonGitDir, &boundaryMockStorage{}, &buf)
	proc, err := cli.NewProcessor(cmd)
	require.NoError(t, err)

	err = RunValidateAgent(&cobra.Command{Use: "bare"}, nil, proc)
	require.Error(t, err)

	err = RunValidateAgent(cmd, nil, proc)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to scan changed files")

	// 3. Cryptographic stamp verification failure for both local-fallback and env-key modes (agent.go:111-113, 120-122)
	pub, _, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)

	t.Setenv("ZQK_AGENT_PUB_KEY", base64.StdEncoding.EncodeToString(pub))
	err = verifyAgentStamp(cmd, "not-a-valid-stamp", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cryptographic stamp verification failed")

	t.Setenv("ZQK_AGENT_PUB_KEY", hex.EncodeToString(pub))
	err = verifyAgentStamp(cmd, "not-a-valid-stamp", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cryptographic stamp verification failed")
}

func TestCoverageElevation_RunValidateAgentASTAndMatrixRejection(t *testing.T) {
	// 1. AST violation inside RunValidateAgent (agent.go:78-80)
	cmd1 := NewValidateAgentCmd()
	root1, buf1 := prepareQuickCmd(t, cmd1)
	assert.NotNil(t, buf1)
	badFile := filepath.Join(root1, "bad_status.go")
	badSrc := "package sample\nimport \"github.com/zqk-os/zqk/pkg/objects\"\nfunc Bad() { objects.FieldKeyStatus = \"active\" }\n"
	require.NoError(t, fileutil.WriteFile(badFile, []byte(badSrc), paths.FilePerm644))

	err := cmd1.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "compliance violation")

	// 2. Vetting matrix rejection inside RunValidateAgent (agent.go:84-86)
	cmd2 := NewValidateAgentCmd()
	root2, buf2 := prepareQuickCmd(t, cmd2)
	assert.NotNil(t, buf2)
	goodFile := filepath.Join(root2, "clean.go")
	require.NoError(t, fileutil.WriteFile(goodFile, []byte("package sample\nfunc Good() {}\n"), paths.FilePerm644))
	regDir := filepath.Join(root2, "docs", "quality")
	require.NoError(t, fileutil.MkdirAll(regDir, paths.DirPerm755))
	regYAML := "matrices:\n  codebase_vetting:\n    csv: docs/quality/codebase_vetting.csv\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(regDir, "matrix_registry.yaml"), []byte(regYAML), paths.FilePerm644))
	csvBody := "file_path,fully_vetted,fully_refactored_dry\nclean.go,no,no\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(regDir, "codebase_vetting.csv"), []byte(csvBody), paths.FilePerm644))

	err = cmd2.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not marked as fully_vetted=yes")
}

func TestCoverageElevation_AgentHelpersAndCommittedDiffFallback(t *testing.T) {
	// 1. verifyTargetArtifactChanges Rel error + matchesAnyTargetArtifact blank entry (agent.go:148-149, 164-165)
	t.Setenv("ZQK_TASK_ARTIFACTS", " , pkg/target.go")
	var buf bytes.Buffer
	cmd := NewValidateAgentCmd()
	cmd.SetOut(&buf)
	absUnrelated := filepath.Join(t.TempDir(), "other.go")
	err := verifyTargetArtifactChanges(cmd, "relative/root", []string{absUnrelated})
	require.Error(t, err)
	assert.True(t, matchesAnyTargetArtifact("pkg/target.go", []string{"", "   ", "pkg/target.go"}))

	// 2. getImpactedPackages Rel error skip (agent.go:339-340)
	pkgs := getImpactedPackages("relative/root", []string{absUnrelated})
	assert.Empty(t, pkgs)

	// 3. findChangedGoFiles HEAD~1..HEAD fallback when working tree is clean (agent.go:242-244)
	repoDir := t.TempDir()
	setupGitRepo(t, repoDir)
	committedGo := filepath.Join(repoDir, "committed.go")
	require.NoError(t, fileutil.WriteFile(committedGo, []byte("package main\nfunc Committed() {}\n"), paths.FilePerm644))

	cAdd := execwrap.Command("git", "add", "committed.go")
	cAdd.Dir = repoDir
	require.NoError(t, cAdd.Run())
	cCommit := execwrap.Command("git", "commit", "-m", "add go file")
	cCommit.Dir = repoDir
	require.NoError(t, cCommit.Run())

	changed, err := findChangedGoFiles(repoDir)
	require.NoError(t, err)
	assert.Contains(t, changed, committedGo)
}

func TestCoverageElevation_ASTCtorReturnWrapAndVettingCSVErrors(t *testing.T) {
	t.Parallel()

	// 1. Direct return-statement command ctor wrapping (command_ctor_ast.go:48-51 & agent.go:261-263)
	tmpDir := t.TempDir()
	wrapPath := filepath.Join(tmpDir, "cmd", "zqk", "wrap_ctor.go")
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(wrapPath), paths.DirPerm755))
	wrapSrc := "package sample\nimport \"github.com/spf13/cobra\"\nfunc NewOuterCmd() *cobra.Command {\n\treturn NewInnerCmd()\n}\nfunc NewInnerCmd() *cobra.Command { return nil }\n"
	require.NoError(t, fileutil.WriteFile(wrapPath, []byte(wrapSrc), paths.FilePerm644))

	fset := token.NewFileSet()
	astFile, err := parser.ParseFile(fset, wrapPath, nil, 0)
	require.NoError(t, err)
	err = checkCommandCtorPattern(wrapPath, astFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NewOuterCmd wrapping NewInnerCmd")

	err = checkASTViolations(wrapPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "NewOuterCmd wrapping NewInnerCmd")

	// 2. verifyVettingMatrix empty CSV header error & malformed CSV row error (agent.go:387-389, 418-420)
	regDir := filepath.Join(tmpDir, "docs", "quality")
	require.NoError(t, fileutil.MkdirAll(regDir, paths.DirPerm755))
	csvPath := filepath.Join(regDir, "codebase_vetting.csv")
	regYAML := "matrices:\n  codebase_vetting:\n    csv: docs/quality/codebase_vetting.csv\n"
	require.NoError(t, fileutil.WriteFile(filepath.Join(regDir, "matrix_registry.yaml"), []byte(regYAML), paths.FilePerm644))

	require.NoError(t, fileutil.WriteFile(csvPath, []byte(""), paths.FilePerm644))
	err = verifyVettingMatrix(tmpDir, []string{filepath.Join(tmpDir, "a.go")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read matrix CSV header")

	badRows := "file_path,fully_vetted,fully_refactored_dry\n\"unclosed,yes\n"
	require.NoError(t, fileutil.WriteFile(csvPath, []byte(badRows), paths.FilePerm644))
	err = verifyVettingMatrix(tmpDir, []string{filepath.Join(tmpDir, "a.go")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read CSV row")
}

func TestCoverageElevation_CompletionObjectAndPromptBoundaries(t *testing.T) {
	t.Setenv("ZQK_PROJECT_ROOT", "")
	t.Setenv("ZQK_TEST_ROOT", "")

	// 1. StorageServices failure in runVerifyCompletion and runStewardLoop (completion.go:62-64, steward.go:35-37)
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteSecureFile(filepath.Join(blockedRoot, paths.ProjectDataDir), []byte("not-a-dir")))

	bareCompletion := NewVerifyCompletionCmd()
	bareCompletion.SetContext(context.Background())
	cli.SetContext(bareCompletion, cli.ContextForProjectRoot(blockedRoot))
	assert.Error(t, runVerifyCompletion(bareCompletion, "BLI-1"))

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	bareSteward := NewStewardCmd()
	bareSteward.SetContext(canceledCtx)
	cli.SetContext(bareSteward, cli.ContextForProjectRoot(blockedRoot))
	assert.Error(t, runStewardLoop(bareSteward))

	// 2. runVerify: empty ID, []string machine_hints, and empty SHELL fallback to "sh" (object.go:33-35, 62-63, 87-89)
	t.Setenv("SHELL", "")
	mockStore := &boundaryMockStorage{
		readMap: map[string]map[string]any{
			"BLI-STRSLICE": {
				objects.FieldKeyKind:         objects.KindBacklogItem,
				objects.FieldKeyID:           "BLI-STRSLICE",
				objects.FieldKeyMachineHints: []string{"CMD: printf 'ok\\n'"},
			},
		},
	}
	objCmd := NewValidateObjectCmd()
	var buf bytes.Buffer
	makeValidateCmdWithStorage(t, objCmd, context.Background(), blockedRoot, mockStore, &buf)

	err := runVerify(objCmd, []string{"   "})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "object id must not be empty")

	err = runVerify(objCmd, []string{"BLI-STRSLICE"})
	require.NoError(t, err)
	assert.Contains(t, buf.String(), "Executing machine hint for BLI-STRSLICE")
}

func TestCoverageElevation_StewardLoopAllErrorAndDiscoveryBranches(t *testing.T) {
	origInterval := stewardTickerInterval
	t.Cleanup(func() { stewardTickerInterval = origInterval })

	// 1. Non-positive interval defaults to 10s + immediate cancel (steward.go:44-46)
	stewardTickerInterval = 0
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	cmdZero := NewStewardCmd()
	var bufZero bytes.Buffer
	makeValidateCmdWithStorage(t, cmdZero, canceledCtx, t.TempDir(), &boundaryMockStorage{}, &bufZero)
	require.NoError(t, runStewardLoop(cmdZero))

	// 2. writeStewardOutput error logging path (steward.go:124-126)
	errWriterCmd := NewStewardCmd()
	errWriterCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), failingValidateWriter{}))
	writeStewardOutput(errWriterCmd, logging.NewEventLogger(pkgctx.NewSystemContext()), "test msg\n")

	// 3. Full tick cycle: List error -> nil result -> empty ID + []any refs + child->parent BLI lookup + Update error
	stewardTickerInterval = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	updateCh := make(chan string, 4)
	mockStore := &boundaryMockStorage{
		updateErr:     errors.New("simulated promote error"),
		updateReached: updateCh,
		listFn: func(call int, filter storage.ListFilter) (*storage.QueryResult, error) {
			if filter.Kind == objects.KindBacklogItem {
				return &storage.QueryResult{
					Objects: []map[string]any{{objects.FieldKeyID: "BLI-CHILD-01"}},
				}, nil
			}
			switch call {
			case 1:
				return nil, errors.New("simulated list error")
			case 2:
				return nil, nil
			default:
				return &storage.QueryResult{
					Objects: []map[string]any{
						{objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyStatus: objects.ObjectStatusGrooming},
						{objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyID: "PRI-ANY-REF", objects.FieldKeyBacklogItemRefs: []any{"BLI-1"}},
						{objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyID: "PRI-CHILD-REF"},
					},
				}, nil
			}
		},
	}

	cmd := NewStewardCmd()
	var buf bytes.Buffer
	makeValidateCmdWithStorage(t, cmd, ctx, t.TempDir(), mockStore, &buf)

	done := make(chan error, 1)
	goroutinelabels.NewGoroutine("test_steward_boundary", "run steward boundary loop").StartSimple(func() {
		done <- runStewardLoop(cmd)
	})

	seen := map[string]bool{}
	deadline := time.After(2 * time.Second)
	for len(seen) < 2 {
		select {
		case id := <-updateCh:
			seen[id] = true
		case <-deadline:
			cancel()
			t.Fatalf("timed out waiting for steward promotions; seen=%v", seen)
		}
	}
	cancel()
	require.NoError(t, <-done)
	assert.True(t, seen["PRI-ANY-REF"])
	assert.True(t, seen["PRI-CHILD-REF"])
	assert.Contains(t, buf.String(), "Failed to promote plan")
}
