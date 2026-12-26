package app

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/brand"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/policyinterrupt"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestRootPersistentPreRunE_AuthGatedWarmupAndDrain(t *testing.T) {
	t.Run("static_floor_auth_before_warmup_and_defer_drain", func(t *testing.T) {
		verifyRootPreRunWarmupDrainAST(t)
	})

	t.Run("operational_dynamic_proof_warmup_drained_on_early_exit_and_repeated_runs", func(t *testing.T) {
		for iter := range 5 {
			t.Run(fmt.Sprintf("early_exit_iter_%d", iter), func(t *testing.T) {
				runPostAuthEarlyExitDrainCase(t)
			})
			t.Run(fmt.Sprintf("authenticated_run_iter_%d", iter), func(t *testing.T) {
				runAuthenticatedPreRunLifecycleCase(t)
			})
		}
	})

	t.Run("negative_adversarial_boundary_unauthenticated_no_storage_warmup", func(t *testing.T) {
		runUnauthenticatedWarmupBoundaryCases(t)
	})
}

func verifyRootPreRunWarmupDrainAST(t *testing.T) {
	t.Helper()
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, "root.go", nil, 0)
	require.NoError(t, err, "parse cmd/zqk/app/root.go")

	var preRunDecl *ast.FuncDecl
	otherWarmupCallers := []string{}
	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name == nil || fn.Body == nil {
			continue
		}
		if fn.Name.Name == "rootPersistentPreRunE" {
			preRunDecl = fn
			continue
		}
		if countSelectorCalls(fn.Body, "StartBackgroundStorageWarmup") > 0 {
			otherWarmupCallers = append(otherWarmupCallers, fn.Name.Name)
		}
	}
	require.NotNil(t, preRunDecl, "cmd/zqk/app/root.go must declare rootPersistentPreRunE")
	assert.Empty(t, otherWarmupCallers, "StartBackgroundStorageWarmup must only be invoked in rootPersistentPreRunE")

	positions := inspectRootPreRunPositions(preRunDecl.Body)
	require.NotEqual(t, token.NoPos, positions.authCallPos, "rootPersistentPreRunE must call AuthMiddleware")
	require.NotEqual(t, token.NoPos, positions.warmupCallPos, "rootPersistentPreRunE must call StartBackgroundStorageWarmup")
	require.NotEqual(t, token.NoPos, positions.fileLogCallPos, "rootPersistentPreRunE must call InitFileLogging")
	require.NotEqual(t, token.NoPos, positions.deferDrainPos, "rootPersistentPreRunE must defer draining <-objectStorageReady")
	require.NotEqual(t, token.NoPos, positions.guardsCallPos, "rootPersistentPreRunE must call runPreRunGuards")
	require.NotEqual(t, token.NoPos, positions.clearReadyPos, "rootPersistentPreRunE must clear objectStorageReady = nil after normal receive")

	assert.Less(t, positions.authCallPos, positions.warmupCallPos,
		"AuthMiddleware must execute before StartBackgroundStorageWarmup")
	assert.Less(t, positions.authCallPos, positions.fileLogCallPos,
		"AuthMiddleware must execute before InitFileLogging")
	assert.Less(t, positions.warmupCallPos, positions.deferDrainPos,
		"defer drain must be registered immediately after StartBackgroundStorageWarmup")
	assert.Less(t, positions.deferDrainPos, positions.guardsCallPos,
		"defer drain must be registered before post-auth early exit guards")
	assert.Less(t, positions.guardsCallPos, positions.clearReadyPos,
		"normal receive clears objectStorageReady after pre-run guards succeed")
}

type preRunASTPositions struct {
	authCallPos    token.Pos
	warmupCallPos  token.Pos
	fileLogCallPos token.Pos
	deferDrainPos  token.Pos
	guardsCallPos  token.Pos
	clearReadyPos  token.Pos
}

func inspectRootPreRunPositions(body *ast.BlockStmt) preRunASTPositions {
	var pos preRunASTPositions
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			recordPreRunCallPos(node, &pos)
		case *ast.DeferStmt:
			if containsChannelReceive(node.Call, "objectStorageReady") && pos.deferDrainPos == token.NoPos {
				pos.deferDrainPos = node.Pos()
			}
		case *ast.AssignStmt:
			if assignsNilToIdent(node, "objectStorageReady") && pos.clearReadyPos == token.NoPos {
				pos.clearReadyPos = node.Pos()
			}
		}
		return true
	})
	return pos
}

func recordPreRunCallPos(call *ast.CallExpr, pos *preRunASTPositions) {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		if fun.Name == "AuthMiddleware" && pos.authCallPos == token.NoPos {
			pos.authCallPos = call.Pos()
		}
		if fun.Name == "runPreRunGuards" && pos.guardsCallPos == token.NoPos {
			pos.guardsCallPos = call.Pos()
		}
	case *ast.SelectorExpr:
		if fun.Sel == nil {
			return
		}
		if fun.Sel.Name == "StartBackgroundStorageWarmup" && pos.warmupCallPos == token.NoPos {
			pos.warmupCallPos = call.Pos()
		}
		if fun.Sel.Name == "InitFileLogging" && pos.fileLogCallPos == token.NoPos {
			pos.fileLogCallPos = call.Pos()
		}
	}
}

func containsChannelReceive(node ast.Node, identName string) bool {
	found := false
	ast.Inspect(node, func(n ast.Node) bool {
		unary, ok := n.(*ast.UnaryExpr)
		if !ok || unary.Op != token.ARROW {
			return true
		}
		ident, ok := unary.X.(*ast.Ident)
		if ok && ident.Name == identName {
			found = true
			return false
		}
		return true
	})
	return found
}

func assignsNilToIdent(assign *ast.AssignStmt, identName string) bool {
	if len(assign.Lhs) != 1 || len(assign.Rhs) != 1 {
		return false
	}
	lhs, okL := assign.Lhs[0].(*ast.Ident)
	rhs, okR := assign.Rhs[0].(*ast.Ident)
	return okL && okR && lhs.Name == identName && rhs.Name == "nil"
}

func runPostAuthEarlyExitDrainCase(t *testing.T) {
	t.Helper()
	resetBrandForWarmupTest(t)
	projectRoot, ownerHome := seedAuthWarmupTestProject(t)

	err := policyinterrupt.AppendInterrupt(projectRoot, policyinterrupt.InterruptRecord{
		Severity:    policyinterrupt.SeverityCritical,
		AckRequired: true,
		DedupeKey:   "warmup-drain-early-exit",
		PolicyID:    "POL-TEST-WARMUP-DRAIN",
		Message:     "force post-auth pre-run guard exit",
	})
	require.NoError(t, err)

	configureWarmupTestEnv(t, ownerHome, projectRoot, "ACC-WARMUP-DRAIN-TEST", "")
	resetStaleGlobalRouterForTest(t)
	t.Cleanup(func() {
		assert.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(projectRoot, nil)))
	})

	cmd := findProtectedRootCommand(t, "feed", "steer")
	preRunErr := invokeRootPreRun(t, projectRoot, cmd, []string{"feed", "steer"})
	require.Error(t, preRunErr)
	assert.Contains(t, preRunErr.Error(), "critical policy interrupt requires acknowledgement")

	// Deferred <-objectStorageReady must have drained before rootPersistentPreRunE returned,
	// so the warmed provider is already registered rather than racing asynchronously.
	provider, cached := storage.GetGlobalStorageProviderCache().Get(projectRoot)
	assert.True(t, cached, "background storage warmup must have completed before early exit returned")
	assert.NotNil(t, provider)
	assert.Equal(t, filepath.Clean(projectRoot), logging.GlobalRouterProjectRoot())

	require.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(projectRoot, nil)))
	assert.Empty(t, logging.GlobalRouterProjectRoot(), "teardown must close global logger bound to projectRoot")
	_, stillCached := storage.GetGlobalStorageProviderCache().Get(projectRoot)
	assert.False(t, stillCached, "teardown must evict storage provider cache for projectRoot")
	require.NoError(t, fileutil.RemoveAll(projectRoot))
}

func runAuthenticatedPreRunLifecycleCase(t *testing.T) {
	t.Helper()
	resetBrandForWarmupTest(t)
	projectRoot, ownerHome := seedAuthWarmupTestProject(t)

	configureWarmupTestEnv(t, ownerHome, projectRoot, "", "")
	t.Setenv(zqkenv.TestRoot().Name(), projectRoot)
	resetStaleGlobalRouterForTest(t)
	t.Cleanup(func() {
		assert.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(projectRoot, nil)))
	})

	cmd := findProtectedRootCommand(t, "mutate")
	preRunErr := invokeRootPreRun(t, projectRoot, cmd, []string{"mutate"})
	require.NoError(t, preRunErr)

	assert.NotNil(t, cli.GetStorageProvider(cmd.Context()), "authenticated pre-run must attach warmed storage provider")
	_, cached := storage.GetGlobalStorageProviderCache().Get(projectRoot)
	assert.True(t, cached)
	assert.Equal(t, filepath.Clean(projectRoot), logging.GlobalRouterProjectRoot())

	require.NoError(t, storage.RunProjectTestTeardown(storage.TempProjectTeardown(projectRoot, nil)))
	assert.Empty(t, logging.GlobalRouterProjectRoot())
	require.NoError(t, fileutil.RemoveAll(projectRoot))
}

func runUnauthenticatedWarmupBoundaryCases(t *testing.T) {
	t.Helper()
	cases := []struct {
		name        string
		foreignHome bool
		apiKey      string
		cmdArgs     []string
		wantErrPart string
	}{
		{
			name:        "keyless_host_feed_steer",
			cmdArgs:     []string{"feed", "steer", "--no-wake", "--message", "unauthorized steer", "-f", "json"},
			wantErrPart: authcred.ErrSigningKeyUnavailable.Error(),
		},
		{
			name:        "foreign_keystore_host_feed_steer",
			foreignHome: true,
			cmdArgs:     []string{"feed", "steer", "--no-wake", "--message", "foreign steer", "-f", "json"},
			wantErrPart: "invalid credential signature",
		},
		{
			name:        "keyless_host_mutate",
			cmdArgs:     []string{"mutate"},
			wantErrPart: authcred.ErrSigningKeyUnavailable.Error(),
		},
		{
			name:        "invalid_api_key_mutate",
			apiKey:      "zqk_ak_invalid_warmup_boundary",
			cmdArgs:     []string{"mutate"},
			wantErrPart: "unauthorized",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetBrandForWarmupTest(t)
			projectRoot, _ := seedAuthWarmupTestProject(t)
			callerHome := t.TempDir()
			if tc.foreignHome {
				foreignProject := t.TempDir()
				t.Setenv(zqkenv.OSHome().Name(), callerHome)
				require.NoError(t, authcred.WriteSignedCredential(
					paths.CredentialsPath(foreignProject),
					foreignProject,
					pkgctx.SystemAccountID,
					0,
				))
			}

			configureWarmupTestEnv(t, callerHome, projectRoot, "", tc.apiKey)
			resetStaleGlobalRouterForTest(t)
			t.Cleanup(func() {
				assert.NoError(t, logging.CloseGlobalRouterForProjectRoot(projectRoot))
			})

			execErr := executeRootArgsForWarmupTest(t, projectRoot, tc.cmdArgs)
			require.Error(t, execErr)
			assert.Contains(t, strings.ToLower(execErr.Error()), strings.ToLower(tc.wantErrPart))

			_, warmed := storage.GetGlobalStorageProviderCache().Get(projectRoot)
			assert.False(t, warmed, "unauthenticated caller must not trigger storage warmup for temp project root")
			assert.Empty(t, logging.GlobalRouterProjectRoot(),
				"unauthenticated caller must not bind or leak global file logger onto temp project root")
			require.NoError(t, fileutil.RemoveAll(projectRoot),
				"temp project root must remove cleanly without racing .zqk warmup writers")
		})
	}
}

func seedAuthWarmupTestProject(t *testing.T) (projectRoot, ownerHome string) {
	t.Helper()
	ownerHome = t.TempDir()
	projectRoot = t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), ownerHome)

	specsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir, "kernel")
	require.NoError(t, fileutil.EnsureDir(specsDir))
	require.NoError(t, fileutil.EnsureDir(filepath.Join(projectRoot, paths.ProcessDir)))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(specsDir, "account.yaml"), []byte("schema: account\n")))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(specsDir, "role.yaml"), []byte("schema: role\n")))
	require.NoError(t, authcred.WriteSignedCredential(
		paths.CredentialsPath(projectRoot),
		projectRoot,
		pkgctx.SystemAccountID,
		0,
	))
	return projectRoot, ownerHome
}

func configureWarmupTestEnv(t *testing.T, homeDir, projectRoot, accountID, apiKey string) {
	t.Helper()
	t.Setenv(zqkenv.OSHome().Name(), homeDir)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.AccountID().Name(), accountID)
	t.Setenv(zqkenv.APIKey().Name(), apiKey)
	t.Setenv(zqkenv.MCPAccountID().Name(), "")
	t.Setenv(zqkenv.MCPDelegationToken().Name(), "")
	t.Setenv(zqkenv.AgentID().Name(), "")
	t.Setenv(zqkenv.Persona().Name(), "")
	t.Setenv(zqkenv.SessionID().Name(), "")
}

func findProtectedRootCommand(t *testing.T, pathArgs ...string) *cobra.Command {
	t.Helper()
	root := NewRootCommand()
	target, _, err := root.Find(pathArgs)
	require.NoError(t, err)
	require.NotNil(t, target)
	return target
}

func resetBrandForWarmupTest(t *testing.T) {
	t.Helper()
	origExecName := brand.ExecutableName()
	brand.SetExecutableName(paths.CLICommandName)
	t.Cleanup(func() {
		brand.SetExecutableName(origExecName)
	})
}

func resetStaleGlobalRouterForTest(t *testing.T) {
	t.Helper()
	if err := logging.CloseGlobalRouter(); err != nil {
		// Prior tests in the package may have initialized the global file router
		// on a temp directory that was already removed; CloseGlobalRouter still
		// resets the global singleton state before closing the stale file handle.
		if !strings.Contains(err.Error(), "no such file or directory") && !strings.Contains(err.Error(), "file already closed") {
			require.NoError(t, err)
		}
	}
}

func invokeRootPreRun(t *testing.T, projectRoot string, cmd *cobra.Command, argv []string) error {
	t.Helper()
	origDir, err := fileutil.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, fileutil.Chdir(origDir))
	})
	require.NoError(t, fileutil.Chdir(projectRoot))

	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })
	os.Args = append([]string{"zqk"}, argv...)

	origCmdCtx := cmd.Context()
	t.Cleanup(func() { cmd.SetContext(origCmdCtx) })
	cmd.SetContext(context.Background())
	return rootPersistentPreRunE(cmd, nil)
}

func executeRootArgsForWarmupTest(t *testing.T, projectRoot string, args []string) error {
	t.Helper()
	origDir, err := fileutil.Getwd()
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, fileutil.Chdir(origDir))
	})
	require.NoError(t, fileutil.Chdir(projectRoot))

	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })
	os.Args = append([]string{"zqk"}, args...)

	root := NewRootCommand()
	var outBuf, errBuf bytes.Buffer
	execCtx := pkgctx.WithCommandOutputWriter(context.Background(), &outBuf)
	restoreChain := resetCommandChainForWarmupTest(t, root, args, execCtx)
	t.Cleanup(restoreChain)

	root.SetOut(&outBuf)
	root.SetErr(&errBuf)
	t.Cleanup(func() {
		root.SetOut(nil)
		root.SetErr(nil)
		root.SetArgs(nil)
	})
	root.SetArgs(args)
	return root.ExecuteContext(execCtx)
}

func resetCommandChainForWarmupTest(t *testing.T, root *cobra.Command, args []string, execCtx context.Context) func() {
	t.Helper()
	resetSet := func(fs *pflag.FlagSet) {
		if fs == nil {
			return
		}
		fs.VisitAll(func(f *pflag.Flag) {
			require.NoError(t, f.Value.Set(f.DefValue))
			f.Changed = false
		})
	}
	type savedCmd struct {
		cmd *cobra.Command
		ctx context.Context
	}
	saved := []savedCmd{{cmd: root, ctx: root.Context()}}
	resetSet(root.PersistentFlags())
	resetSet(root.Flags())
	root.SetContext(execCtx)
	if target, _, err := root.Find(args); err == nil && target != nil {
		for c := target; c != nil && c != root; c = c.Parent() {
			saved = append(saved, savedCmd{cmd: c, ctx: c.Context()})
			resetSet(c.Flags())
			resetSet(c.PersistentFlags())
			c.SetContext(execCtx)
		}
	}
	return func() {
		for _, s := range saved {
			resetSet(s.cmd.Flags())
			resetSet(s.cmd.PersistentFlags())
			s.cmd.SetContext(s.ctx)
		}
	}
}
