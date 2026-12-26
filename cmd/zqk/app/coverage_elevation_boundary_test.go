package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/rootruntime"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/policyinterrupt"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/storage/filecas"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type appFailingWriter struct{}

func (appFailingWriter) Write([]byte) (int, error) {
	return 0, errors.New("simulated app writer error")
}

type appFailingReader struct{}

func (appFailingReader) Read([]byte) (int, error) {
	return 0, errors.New("simulated app reader error")
}

type appStubStorage struct {
	storage.ObjectStorageProvider
	createErr error
	updateErr error
}

func (s *appStubStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, _ string) (map[string]any, error) {
	return nil, storage.ErrObjectNotFound
}

func (s *appStubStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	return s.createErr
}

func (s *appStubStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
	return s.updateErr
}

func (s *appStubStorage) Shutdown(_ context.Context) error {
	return nil
}

type nonFileAppStorage struct {
	storage.ObjectStorageProvider
}

func prepareIsolatedAppProject(t *testing.T, seedSchema, bindEnv bool) testkit.IsolatedTempProject {
	t.Helper()
	isolateAppInternalTestHostEnv(t)
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		ForceRemoveRootOnCleanup: true,
		SeedSchemaPlane:          seedSchema,
	})
	t.Cleanup(func() {
		if proj.FileStorage != nil {
			err := proj.FileStorage.Shutdown(context.Background())
			assert.NoError(t, err)
		}
	})
	if bindEnv {
		t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
		t.Setenv(zqkenv.TestRoot().Name(), proj.Root)
	}
	return proj
}

func withPipedStdin(t *testing.T, input string, fn func()) {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	_, writeErr := io.WriteString(w, input)
	require.NoError(t, writeErr)
	require.NoError(t, w.Close())

	origStdin := os.Stdin
	os.Stdin = r
	defer func() {
		os.Stdin = origStdin
		if closeErr := r.Close(); closeErr != nil {
			assert.NoError(t, closeErr)
		}
	}()
	fn()
}

func enterUnrootedTempDir(t *testing.T) {
	t.Helper()
	unrootedWorktree := filepath.Join(t.TempDir(), paths.ProjectDataDir, "worktrees", "isolated-no-root")
	t.Setenv(zqkenv.ProjectRoot().Name(), unrootedWorktree)
	t.Setenv(zqkenv.TestRoot().Name(), "")
}

func TestIncludeAdminCommands_Boundaries(t *testing.T) {
	t.Parallel()

	assert.True(t, includeAdminCommands(nil, true))
	assert.False(t, includeAdminCommands(nil, false))
	assert.False(t, includeAdminCommands([]string{}, false))
	assert.True(t, includeAdminCommands([]string{"/usr/local/bin/zqk-admin"}, false))
	assert.True(t, includeAdminCommands([]string{"/tmp/app.test"}, false))
	assert.False(t, includeAdminCommands([]string{"/usr/local/bin/zqk"}, false))
}

func TestShouldPrewarmGlobals_AndExtractTokens(t *testing.T) {
	t.Parallel()

	envWith := func(val string) func(string) string {
		return func(key string) string {
			if key == eagerPrewarmEnvKey {
				return val
			}
			return ""
		}
	}

	assert.True(t, ShouldPrewarmGlobals([]string{"object", "list"}, envWith("1")))
	assert.True(t, ShouldPrewarmGlobals([]string{"object", "list"}, envWith("true")))
	assert.False(t, ShouldPrewarmGlobals([]string{"ui"}, envWith("0")))
	assert.False(t, ShouldPrewarmGlobals([]string{"ui"}, envWith("false")))
	assert.False(t, ShouldPrewarmGlobals(nil, nil))
	assert.False(t, ShouldPrewarmGlobals([]string{"--help"}, nil))
	assert.False(t, ShouldPrewarmGlobals([]string{"", "-h"}, nil))
	assert.False(t, ShouldPrewarmGlobals([]string{"--", "ui"}, nil))

	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"--context", "human", "-f", "json", "ui"}, true},
		{[]string{"--format=json", "--verbose", "tui"}, true},
		{[]string{"daemon", "start"}, true},
		{[]string{"daemon", "overseer"}, true},
		{[]string{"daemon", "status"}, false},
		{[]string{"mcp", "serve"}, true},
		{[]string{"mcp", "ensure"}, false},
		{[]string{"scheduler", "start"}, true},
		{[]string{"scheduler", "status"}, false},
		{[]string{"observer", "watch"}, true},
		{[]string{"observer", "status"}, false},
		{[]string{"agent", "cap", "wait"}, true},
		{[]string{"agent", "list"}, false},
		{[]string{"object", "list"}, false},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, ShouldPrewarmGlobals(tc.args, nil), "args=%v", tc.args)
	}
}

func TestLoadBrandConfigFromProjectRoot_Boundaries(t *testing.T) {
	t.Parallel()

	execName, prodName, ns := loadBrandConfigFromProjectRoot("", "   ")
	assert.Equal(t, defaultExecutableName, execName)
	assert.Empty(t, prodName)
	assert.Equal(t, defaultExecutableName, ns)

	// Invalid YAML is skipped cleanly.
	badRoot := t.TempDir()
	cfgPath := filepath.Join(badRoot, "config", paths.ZqkConfigFileName)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(cfgPath), paths.DirPerm755))
	require.NoError(t, fileutil.WriteStandardFile(cfgPath, []byte(":::invalid: [yaml")))
	execBad, prodBad, nsBad := loadBrandConfigFromProjectRoot(badRoot, "mycli")
	assert.Equal(t, "mycli", execBad)
	assert.Empty(t, prodBad)
	assert.Equal(t, "mycli", nsBad)

	// Nested brand section and top-level backward-compat keys both apply.
	goodRoot := t.TempDir()
	goodCfgPath := filepath.Join(goodRoot, "config", paths.ZqkConfigFileName)
	require.NoError(t, fileutil.MkdirAll(filepath.Dir(goodCfgPath), paths.DirPerm755))
	yamlBody := "brand:\n  executable_name: nestedcli\n  product_name: NestedProd\n  namespace_prefix: nestedns\n"
	require.NoError(t, fileutil.WriteStandardFile(goodCfgPath, []byte(yamlBody)))
	exec1, prod1, ns1 := loadBrandConfigFromProjectRoot(goodRoot, "zqk")
	assert.Equal(t, "nestedcli", exec1)
	assert.Equal(t, "NestedProd", prod1)
	assert.Equal(t, "nestedns", ns1)

	topYAML := "executable_name: topcli\nproduct_name: TopProd\nnamespace_prefix: topns\n"
	require.NoError(t, fileutil.WriteStandardFile(goodCfgPath, []byte(topYAML)))
	exec2, prod2, ns2 := loadBrandConfigFromProjectRoot(goodRoot, "zqk")
	assert.Equal(t, "topcli", exec2)
	assert.Equal(t, "TopProd", prod2)
	assert.Equal(t, "topns", ns2)
}

func TestRootRuntimeHelpers_FlushAndWarmupBoundaries(t *testing.T) {
	// flushProfilesOnExit with already-closed file and invalid goroutine profile path.
	tmpCPU := filepath.Join(t.TempDir(), "closed.cpu")
	f, err := fileutil.Create(tmpCPU)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	cpuProfileFile = f
	goroutineProfilePath = filepath.Join(t.TempDir(), "missing", "nested", "gr.prof")
	flushProfilesOnExit()
	assert.Nil(t, cpuProfileFile)
	assert.Empty(t, goroutineProfilePath)

	// attachWarmupStorageProvider with error and success paths.
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(context.Background())
	noop := &appStubStorage{}
	attachWarmupStorageProvider(cmd, t.TempDir(), time.Now(), rootruntime.StorageWarmupResult{Err: errors.New("boom")})
	assert.Nil(t, cli.GetStorageProvider(cmd.Context()))

	origOnCreated := cli.OnStorageCreated
	called := false
	cli.OnStorageCreated = func(storage.ObjectStorageProvider) { called = true }
	t.Cleanup(func() { cli.OnStorageCreated = origOnCreated })

	warmRoot := t.TempDir()
	attachWarmupStorageProvider(cmd, warmRoot, time.Now(), rootruntime.StorageWarmupResult{Provider: noop})
	assert.True(t, called)
	assert.NotNil(t, cli.GetStorageProvider(cmd.Context()))

	// appSessionOps and error classifiers.
	ops := appSessionOps()
	assert.NotNil(t, ops.TryReuseSession)
	assert.NotNil(t, ops.StartSession)
	assert.NotNil(t, ops.WritePersistedSessionID)
	assert.NotNil(t, ops.WithSessionID)
	assert.False(t, isTimeoutHookSyntheticError(nil))
	assert.False(t, isTimeoutHookSyntheticError(errors.New("plain error")))
}

func TestRunPreRunGuards_AndPreRunAuthFailure(t *testing.T) {
	// Empty projectRoot skips reminder and interrupt gate.
	cmd := &cobra.Command{Use: "status"}
	require.NoError(t, runPreRunGuards(cmd, "", nil, false))

	// Unacked critical policy interrupt triggers guard failure when ZQK_TEST_ROOT is unset.
	guardRoot := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.AccountID().Name(), "ACC-HUMAN-GUARD")
	t.Setenv(zqkenv.MCPAccountID().Name(), "")
	require.NoError(t, policyinterrupt.AppendInterrupt(guardRoot, policyinterrupt.InterruptRecord{
		DedupeKey:   "guard-crit-1",
		PolicyID:    "POL-GUARD-001",
		Severity:    policyinterrupt.SeverityCritical,
		AckRequired: true,
		Message:     "halt for ack",
	}))
	errGuard := runPreRunGuards(cmd, guardRoot, nil, true)
	require.Error(t, errGuard)
	assert.Contains(t, errGuard.Error(), "guard-crit-1")

	// rootPersistentPreRunE returns AuthMiddleware error when bypass disabled & uninitialized.
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.ProjectRoot().Name(), t.TempDir())
	authCmd := &cobra.Command{Use: "protected-cmd"}
	authCmd.SetContext(context.Background())
	errPre := rootPersistentPreRunE(authCmd, nil)
	require.Error(t, errPre)
	assert.Contains(t, errPre.Error(), "kernel not initialized")
}

func TestStartupLifecycleAndStorageHooks_Boundaries(t *testing.T) {
	// propagateLifecycleCompletionEvents branches using isolated temp project storage.
	proj := prepareIsolatedAppProject(t, false, false)

	// handleStorageCreated nil and non-FileObjectStorage wrapper path.
	handleStorageCreated(nil)
	handleStorageCreated(&nonFileAppStorage{ObjectStorageProvider: proj.FileStorage})

	// handleChangeNotification early returns (skip wait + empty root).
	prevSkip := filecas.GetSkipIndexUpdateWait()
	filecas.SetSkipIndexUpdateWait(true)
	require.NoError(t, handleChangeNotification(context.Background(), storage.OpCreate, objects.KindGoal, "GOL-1", nil))
	filecas.SetSkipIndexUpdateWait(prevSkip)

	enterUnrootedTempDir(t)
	require.NoError(t, handleChangeNotification(context.Background(), storage.OpCreate, objects.KindGoal, "GOL-2", nil))

	ctx := context.Background()
	propagateLifecycleCompletionEvents(ctx, "", objects.KindBacklogItem, "complete", nil)

	root := proj.Root
	cli.RegisterStorageForProjectRoot(root, proj.FileStorage)

	propagateLifecycleCompletionEvents(ctx, root, objects.KindBacklogItem, "complete", map[string]any{
		objects.FieldKeyID:              "BLI-1",
		objects.FieldKeyPriorityPlanRef: "PRI-1",
		objects.FieldKeyMilestoneRef:    "MIL-1",
		objects.FieldKeyMilestoneRefs:   []any{"MIL-1", "MIL-2"},
	})
	propagateLifecycleCompletionEvents(ctx, root, objects.KindCriteria, "complete", map[string]any{
		objects.FieldKeyID: "CRIT-1",
	})
	propagateLifecycleCompletionEvents(ctx, root, objects.KindTestCase, "complete", map[string]any{
		objects.FieldKeyID:              "TST-1",
		objects.FieldKeyRequirementRefs: []any{"REQ-1"},
	})
	propagateLifecycleCompletionEvents(ctx, root, objects.KindPriorityPlan, objects.ObjectStatusActive, map[string]any{
		objects.FieldKeyID: "PRI-1",
	})
	propagateLifecycleCompletionEvents(ctx, root, objects.KindPriorityPlan, "complete", map[string]any{
		objects.FieldKeyID: "PRI-1",
	})

	// scheduleTerminalWorktreeCleanup non-matching / non-terminal / empty ID branches.
	scheduleTerminalWorktreeCleanup(ctx, "", objects.KindBacklogItem, "complete", map[string]any{objects.FieldKeyID: "BLI-1"})
	scheduleTerminalWorktreeCleanup(ctx, root, objects.KindGoal, "complete", map[string]any{objects.FieldKeyID: "GOL-1"})
	scheduleTerminalWorktreeCleanup(ctx, root, objects.KindBacklogItem, "in_progress", map[string]any{objects.FieldKeyID: "BLI-1"})
	scheduleTerminalWorktreeCleanup(ctx, root, objects.KindBacklogItem, "complete", map[string]any{})

	// handleLifecycleHook & handleCurrentRootSet smoke coverage.
	lcCtx := pkgctx.WithLifecycleProjectRoot(ctx, root)
	require.NoError(t, handleLifecycleHook(lcCtx, objects.KindGoal, "draft", "active", map[string]any{objects.FieldKeyID: "GOL-9"}))
	handleCurrentRootSet(root, root, "")
}

func TestAuthMiddleware_CodegenAndDelegationBoundaries(t *testing.T) {
	assert.False(t, isCodegenCommand(nil))
	assert.False(t, isCodegenCommand(&cobra.Command{Use: "status"}))

	genCmd := &cobra.Command{Use: "generate-field-keys"}
	assert.True(t, isCodegenCommand(genCmd))

	sysParent := &cobra.Command{Use: "system"}
	sysGen := &cobra.Command{Use: "sync-glossary-from-specs"}
	sysParent.AddCommand(sysGen)
	assert.True(t, isCodegenCommand(sysGen))

	otherParent := &cobra.Command{Use: "other"}
	otherGen := &cobra.Command{Use: "generate-field-keys"}
	otherParent.AddCommand(otherGen)
	assert.False(t, isCodegenCommand(otherGen))

	t.Setenv(zqkenv.DevCodegen().Name(), "1")
	t.Setenv(zqkenv.Codegen().Name(), "")
	assert.True(t, shouldBypassAuthForTest(genCmd, false))
	assert.False(t, shouldBypassAuthForTest(&cobra.Command{Use: "status"}, false))

	t.Setenv(zqkenv.TestBypassAuth().Name(), "1")
	assert.True(t, shouldBypassAuthForTest(&cobra.Command{Use: "status"}, true))
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.DevCodegen().Name(), "")
	assert.False(t, shouldBypassAuthForTest(&cobra.Command{Use: "status"}, true))

	// ensureKernelInitializedForAuth branches.
	assert.Error(t, ensureKernelInitializedForAuth(""))
	assert.Error(t, ensureKernelInitializedForAuth(t.TempDir()))

	// resolveMCPDelegatedSecurityContext error branches.
	t.Setenv(zqkenv.MCPDelegationToken().Name(), "")
	t.Setenv(zqkenv.MCPAccountID().Name(), "")
	sec, handled, err := resolveMCPDelegatedSecurityContext(t.TempDir())
	assert.Nil(t, sec)
	assert.False(t, handled)
	assert.NoError(t, err)

	t.Setenv(zqkenv.MCPAccountID().Name(), "ACC-AGENT-1")
	_, handled, err = resolveMCPDelegatedSecurityContext(t.TempDir())
	assert.True(t, handled)
	require.Error(t, err)

	t.Setenv(zqkenv.MCPDelegationToken().Name(), "not-a-valid-token")
	_, handled, err = resolveMCPDelegatedSecurityContext(t.TempDir())
	assert.True(t, handled)
	require.Error(t, err)
}

func TestResolveSecurityContext_TripartiteAndBuiltins(t *testing.T) {
	root := t.TempDir()
	t.Setenv(zqkenv.Persona().Name(), "PER-ENV-DEFAULT")

	sysSec, err := resolveSecurityContext(root, pkgctx.SystemAccountID+"|admin|PER-EXPLICIT")
	require.NoError(t, err)
	assert.Equal(t, "PER-EXPLICIT", sysSec.PersonaID)

	testSec, err := resolveSecurityContext(root, "ACC-TEST-HARNESS|PER-TWO-PART")
	require.NoError(t, err)
	assert.Equal(t, "PER-TWO-PART", testSec.PersonaID)

	swarmSec, err := resolveSecurityContext(root, authcred.DefaultSwarmWorkerAccount)
	require.NoError(t, err)
	assert.Equal(t, "PER-ENV-DEFAULT", swarmSec.PersonaID)

	_, errBadPrefix := resolveSecurityContext(root, "USER-INVALID")
	require.Error(t, errBadPrefix)
	assert.Contains(t, errBadPrefix.Error(), "ACC-*")

	// securityContextForWhoamiAccount branches.
	guest := securityContextForWhoamiAccount(root, "")
	assert.Equal(t, pkgctx.GuestAccountID, guest.AccountID)

	sysWhoami := securityContextForWhoamiAccount(root, pkgctx.SystemAccountID)
	assert.Equal(t, pkgctx.SystemAccountID, sysWhoami.AccountID)
	assert.Equal(t, "PER-ENV-DEFAULT", sysWhoami.PersonaID)

	missingAcc := securityContextForWhoamiAccount(root, "ACC-UNKNOWN-WHOAMI")
	assert.Equal(t, "ACC-UNKNOWN-WHOAMI", missingAcc.AccountID)
}

func TestAuthPersonaAndWhoami_Boundaries(t *testing.T) {
	proj := prepareIsolatedAppProject(t, false, true)

	// Empty persona ID rejected.
	pCmdEmpty := NewAuthPersonaCmd()
	require.Error(t, runAuthPersona(pCmdEmpty, []string{"   "}))

	// No active session rejected.
	pCmdNoSess := NewAuthPersonaCmd()
	pCmdNoSess.SetContext(cli.WithStorageProvider(context.Background(), proj.FileStorage))
	ClearPersistedSession(proj.Root)
	t.Setenv(zqkenv.SessionID().Name(), "")
	require.Error(t, runAuthPersona(pCmdNoSess, []string{"PER-MISSING"}))

	// Start a session, test missing persona & wrong-kind object.
	ctx := context.Background()
	sid := StartZqkSession(ctx, proj.Root, "persona-test", pkgctx.SystemAccountID, proj.FileStorage)
	require.NotEmpty(t, sid)
	sessCtx := WithZqkSessionID(cli.WithStorageProvider(ctx, proj.FileStorage), sid)

	pCmdMissing := NewAuthPersonaCmd()
	pCmdMissing.SetContext(sessCtx)
	errMiss := runAuthPersona(pCmdMissing, []string{"PER-DOES-NOT-EXIST"})
	require.Error(t, errMiss)
	assert.Contains(t, errMiss.Error(), "not found")

	secCtx := pkgctx.NewSystemSecurityContext()
	require.NoError(t, proj.FileStorage.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:     "GOAL-WRONG-KIND",
		objects.FieldKeyKind:   objects.KindGoal,
		objects.FieldKeyTitle:  "Not a persona",
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}))
	pCmdWrong := NewAuthPersonaCmd()
	pCmdWrong.SetContext(sessCtx)
	errWrong := runAuthPersona(pCmdWrong, []string{"GOAL-WRONG-KIND"})
	require.Error(t, errWrong)
	assert.Contains(t, errWrong.Error(), "expected")

	// Create valid persona and execute text + JSON switches.
	require.NoError(t, proj.FileStorage.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:     "PER-BOUNDARY-ONE",
		objects.FieldKeyKind:   objects.KindPersona,
		objects.FieldKeyTitle:  "Boundary Persona One",
		objects.FieldKeyStatus: objects.ObjectStatusApproved,
	}))
	personaTextOut := filepath.Join(proj.Root, "persona_text.txt")
	pCmdOk := NewAuthPersonaCmd()
	require.NoError(t, pCmdOk.Flags().Set("output", personaTextOut))
	pCmdOk.SetContext(sessCtx)
	require.NoError(t, runAuthPersona(pCmdOk, []string{"PER-BOUNDARY-ONE"}))
	rawPersonaText, readPTextErr := fileutil.ReadFile(personaTextOut)
	require.NoError(t, readPTextErr)
	assert.Contains(t, string(rawPersonaText), "new_persona_id: PER-BOUNDARY-ONE")

	personaJSONOut := filepath.Join(proj.Root, "persona_json.json")
	pCmdJSON := NewAuthPersonaCmd()
	require.NoError(t, pCmdJSON.Flags().Set("format", "json"))
	require.NoError(t, pCmdJSON.Flags().Set("output", personaJSONOut))
	pCmdJSON.SetContext(sessCtx)
	require.NoError(t, runAuthPersona(pCmdJSON, []string{"PER-BOUNDARY-ONE"}))
	rawPersonaJSON, readPJSONErr := fileutil.ReadFile(personaJSONOut)
	require.NoError(t, readPJSONErr)
	assert.Contains(t, string(rawPersonaJSON), "PER-BOUNDARY-ONE")
}

func TestAuthLoginLogoutWhoami_ErrorPaths(t *testing.T) {
	enterUnrootedTempDir(t)

	require.Error(t, runLogin(NewLoginCmd(), nil))
	require.Error(t, runLogout(NewLogoutCmd(), nil))
	require.Error(t, runAuthWhoami(NewAuthWhoamiCmd(), nil))
}

func TestAuthRebind_InspectAndHelpers(t *testing.T) {
	_, root := setupMinimalInitializedAuthWorkspace(t)
	credPath := paths.CredentialsPath(root)

	// 1. Missing and empty credentials file.
	assert.Equal(t, rebindStateMissing, inspectProjectCredential(credPath, root).state)
	require.NoError(t, fileutil.WriteSecureFile(credPath, []byte("   \n")))
	assert.Equal(t, rebindStateMissing, inspectProjectCredential(credPath, root).state)

	// 2. Unsigned bare tokens (ACC-* and non-ACC).
	require.NoError(t, fileutil.WriteSecureFile(credPath, []byte("ACC-SYSTEM\n")))
	bareAcc := inspectProjectCredential(credPath, root)
	assert.Equal(t, rebindStateUnsignedBareToken, bareAcc.state)
	assert.Equal(t, "ACC-SYSTEM", bareAcc.existingAccountID)

	require.NoError(t, fileutil.WriteSecureFile(credPath, []byte("opaque-token\n")))
	bareOther := inspectProjectCredential(credPath, root)
	assert.Equal(t, rebindStateUnsignedBareToken, bareOther.state)
	assert.Empty(t, bareOther.existingAccountID)

	// 3. Valid legacy path-bound envelope + tampered signature + malformed envelope.
	legacyValid := makeLegacyPathBoundEnvelope(t, root, "ACC-SYSTEM")
	require.NoError(t, fileutil.WriteSecureFile(credPath, []byte(legacyValid+"\n")))
	assert.Equal(t, rebindStateLegacyValid, inspectProjectCredential(credPath, root).state)

	tampered := legacyValid[:len(legacyValid)-2] + "AA"
	require.NoError(t, fileutil.WriteSecureFile(credPath, []byte(tampered+"\n")))
	assert.Equal(t, rebindStateSignatureInvalid, inspectProjectCredential(credPath, root).state)

	require.NoError(t, fileutil.WriteSecureFile(credPath, []byte(authcred.CredentialEnvelopePrefix+"bad-envelope\n")))
	assert.Equal(t, rebindStateOtherInvalid, inspectProjectCredential(credPath, root).state)

	// 4. Text report formatting, digest truncation, nonEmptyOrNone, and dry-run reissue preview.
	outPath := filepath.Join(root, "rebind_report.txt")
	reportCmd := NewAuthRebindCmd()
	require.NoError(t, reportCmd.Flags().Set("output", outPath))
	dryRep := buildDryRunRebindReport(authRebindReport{
		CurrentState:      rebindStateLegacyMismatch,
		AccountID:         "ACC-SYSTEM",
		OldProjectID:      "zqkproj-old",
		OldRootHashPrefix: shortDigestPrefix("abcdef0123456789"),
		NewRootHashPrefix: shortDigestPrefix("short"),
		KeystoreAction:    rebindKeystoreReissue,
	}, root, "", true)
	require.NoError(t, writeAuthRebindReport(reportCmd, dryRep))
	rawReport, readReportErr := fileutil.ReadFile(outPath)
	require.NoError(t, readReportErr)
	assert.Contains(t, string(rawReport), "old_project_id: zqkproj-old")
	assert.Contains(t, string(rawReport), "--reissue-keystore --confirm")
	assert.Equal(t, "(none)", nonEmptyOrNone("  "))
	assert.Equal(t, "val", nonEmptyOrNone(" val "))
}

func TestAuthRebind_OptionAndConfirmationErrorBoundaries(t *testing.T) {
	// parseAuthRebindOptions fails when flags are missing.
	cmdNoFlags := NewAuthRebindCmd()
	cmdNoFlags.ResetFlags()
	_, errParse := parseAuthRebindOptions(cmdNoFlags)
	require.Error(t, errParse)

	// resolveRebindProjectRoot errors when missing root, .zqk, or RBAC specs.
	enterUnrootedTempDir(t)
	_, errRoot := resolveRebindProjectRoot()
	require.Error(t, errRoot)

	uninitRoot := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), uninitRoot)
	_, errNoData := resolveRebindProjectRoot()
	require.Error(t, errNoData)

	require.NoError(t, fileutil.MkdirAll(paths.ProjectDataDirPath(uninitRoot), paths.DirPerm755))
	_, errNoSpec := resolveRebindProjectRoot()
	require.Error(t, errNoSpec)

	// promptRebindConfirmation writer and reader error paths + isInteractiveReader non-TTY checks.
	require.Error(t, promptRebindConfirmation(strings.NewReader("rebind\n"), appFailingWriter{}, uninitRoot))
	require.Error(t, promptRebindConfirmation(appFailingReader{}, new(bytes.Buffer), uninitRoot))
	assert.False(t, isInteractiveReader(strings.NewReader("x")))
	assert.False(t, isInteractiveReader((*os.File)(nil)))

	regFile, err := os.CreateTemp(t.TempDir(), "rebind-reg-*")
	require.NoError(t, err)
	t.Cleanup(func() {
		if closeErr := regFile.Close(); closeErr != nil {
			assert.NoError(t, closeErr)
		}
	})
	assert.False(t, isInteractiveReader(regFile))

	// appendAuthRebindAuditRecord error when .zqk/logs is a regular file.
	blockedAuditRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(paths.ProjectDataDirPath(blockedAuditRoot), paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(filepath.Join(blockedAuditRoot, paths.ProjectDataDir, paths.LogsDir), []byte("file"), paths.FilePerm600))
	_, errAudit := appendAuthRebindAuditRecord(blockedAuditRoot, authRebindAuditRecord{EventType: authRebindAuditEventType})
	require.Error(t, errAudit)

	// recordAuthRebindChangeJournal false when process dir missing.
	assert.False(t, recordAuthRebindChangeJournal(&cobra.Command{}, blockedAuditRoot, authRebindAuditRecord{}))
}

func TestHelpSurface_EdgeAndValidationBoundaries(t *testing.T) {
	t.Parallel()

	configureCuratedHelpSurface(nil)
	assert.Error(t, renderRootHelp(nil, false))
	assert.Error(t, renderRootUsage(nil, false))

	emptyComps, dir := completeHelpTopics(nil, nil, "")
	assert.Nil(t, emptyComps)
	assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dir)

	valNil, errNil := readAndResetBoolFlag(nil, "all")
	assert.False(t, valNil)
	assert.NoError(t, errNil)

	root := &cobra.Command{Use: "zqk", Short: "short fallback only"}
	root.AddGroup(&cobra.Group{ID: "getting_started", Title: "Getting Started:"})
	sub := &cobra.Command{Use: "init", Short: "init repo", GroupID: "getting_started", Run: func(*cobra.Command, []string) {}}
	unlisted := &cobra.Command{Use: "extra", Short: "extra cmd", Run: func(*cobra.Command, []string) {}}
	root.AddCommand(sub, unlisted)
	configureCuratedHelpSurface(root)

	var out bytes.Buffer
	root.SetOut(&out)
	require.NoError(t, renderRootHelp(root, false))
	assert.Contains(t, out.String(), "short fallback only")

	comps, compDir := completeHelpTopics(root, nil, "")
	assert.NotEmpty(t, comps)
	assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, compDir)

	helpCmd := newCuratedHelpCmd(root)
	require.Error(t, runCuratedHelpCmd(root, helpCmd, []string{"does-not-exist"}))
	require.NoError(t, runCuratedHelpCmd(root, helpCmd, []string{}))
	require.NoError(t, runCuratedHelpCmd(root, helpCmd, []string{"init"}))

	// validateCuratedHelpSurface error cases.
	_, errValNil := validateCuratedHelpSurface(nil, nil, nil)
	require.Error(t, errValNil)
	_, errDup := validateCuratedHelpSurface(root, []string{"init", "init"}, []string{"init", "extra"})
	require.Error(t, errDup)
	_, errUnreg := validateCuratedHelpSurface(root, []string{"missing"}, []string{"init", "extra"})
	require.Error(t, errUnreg)
	_, errZeroGroup := validateCuratedHelpSurface(root, []string{"extra"}, []string{"init", "extra"})
	require.Error(t, errZeroGroup)
	_, errOmitted := validateCuratedHelpSurface(root, []string{"init"}, []string{"init"})
	require.Error(t, errOmitted)
}

func TestJoin_HelpersAndErrorBoundaries(t *testing.T) {
	assert.Equal(t, "custom", resolveJoinAlias("custom", "REM-foo-bar"))
	assert.Equal(t, "bar", resolveJoinAlias("", "REM-foo-bar"))
	assert.Equal(t, "solo", resolveJoinAlias("", "KER-solo"))

	// confirmJoinInteractive with piped os.Stdin for yes, abort, and empty EOF.
	runConfirm := func(input string) (bool, string, error) {
		var buf bytes.Buffer
		var ok bool
		var confirmErr error
		withPipedStdin(t, input, func() {
			cmd := &cobra.Command{}
			cmd.SetOut(&buf)
			ok, confirmErr = confirmJoinInteractive(cmd, "alpha", func(a ...any) string { return "alpha" })
		})
		return ok, buf.String(), confirmErr
	}

	okYes, _, errYes := runConfirm("y\n")
	require.NoError(t, errYes)
	assert.True(t, okYes)

	okNo, outNo, errNo := runConfirm("n\n")
	require.NoError(t, errNo)
	assert.False(t, okNo)
	assert.Contains(t, outNo, "Aborted.")

	okEOF, _, errEOF := runConfirm("")
	require.NoError(t, errEOF)
	assert.True(t, okEOF)

	// registerJoinedPeer error when both Create and Update fail.
	failStore := &appStubStorage{
		createErr: errors.New("create failed"),
		updateErr: errors.New("update failed"),
	}
	cmd := &cobra.Command{Use: "join"}
	cmd.SetContext(cli.WithStorageProvider(context.Background(), failStore))
	proc, errProc := cli.NewProcessor(cmd)
	require.NoError(t, errProc)
	errReg := registerJoinedPeer(proc, "http://peer.local", "p1", &federation.HandshakeResponse{KernelID: "KER-1"})
	require.Error(t, errReg)
	assert.Contains(t, errReg.Error(), "failed to update registered peer")

	// handshakeJoinPeer cancelled context aborts before 500ms timer.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelCmd := &cobra.Command{Use: "join"}
	cancelCmd.SetContext(cli.WithStorageProvider(cancelCtx, &appStubStorage{}))
	cancelProc, errCancelProc := cli.NewProcessor(cancelCmd)
	require.NoError(t, errCancelProc)
	_, errCancel := handshakeJoinPeer(cancelCmd, cancelProc, "http://peer.local", func(a ...any) string { return ">" })
	require.ErrorIs(t, errCancel, context.Canceled)
}

func TestCompletionBuilder_ErrorAndFallbackRoot(t *testing.T) {
	t.Parallel()

	// Fallback to cmd.Root() when b.Root == nil, plus error propagation and unknown shell no-op.
	cmd := NewCompletionBuilder("zqk", nil).WithShells([]ShellConfig{
		{
			Name:        "boom",
			InstallLine: "  Boom: %s %s",
			GenCompletion: func(_ *cobra.Command, _ io.Writer) error {
				return errors.New("generator failure")
			},
		},
	}).Build()

	errBoom := cmd.RunE(cmd, []string{"boom"})
	require.Error(t, errBoom)
	assert.Contains(t, errBoom.Error(), "GenCompletion failed")

	require.NoError(t, cmd.RunE(cmd, []string{"unknown-shell"}))
}

func TestAuditHelpers_SeverityAndEarlyReturns(t *testing.T) {
	t.Parallel()

	assert.Equal(t, auditSeverityHigh, determineSeverity(&clitool.CommandMetric{Success: false}))
	assert.Equal(t, auditSeverityHigh, determineSeverity(&clitool.CommandMetric{Success: true, ObjectsDeleted: []string{"BLI-1"}}))
	assert.Equal(t, auditSeverityMedium, determineSeverity(&clitool.CommandMetric{Success: true, ObjectsCreated: []string{"BLI-1"}}))
	assert.Equal(t, auditSeverityLow, determineSeverity(&clitool.CommandMetric{Success: true}))

	desc := buildOperationDescription(&clitool.CommandMetric{Command: "object", Args: []string{"get", "BLI-1"}})
	assert.Equal(t, "Command execution: object get BLI-1", desc)

	meta := buildAuditMetadata("/tmp/root", &clitool.CommandMetric{
		Command:      "create",
		PriorityPlan: "PRI-1",
		Workstream:   "WS-1",
		Milestone:    "MIL-1",
		ActorID:      "ACC-1",
		ActorRoles:   []string{"admin"},
		Error:        "err",
	})
	assert.Equal(t, "PRI-1", meta[auditMetaPriorityPlan])
	assert.Equal(t, "WS-1", meta[auditMetaWorkstream])
	assert.Equal(t, "MIL-1", meta[auditMetaMilestone])
	assert.Equal(t, "ACC-1", meta[auditMetaActorID])
	assert.Equal(t, "err", meta[auditMetaError])

	// Early return for empty or "." projectRoot.
	emitCommandExecutionEventViaCoordinator(context.Background(), "", nil, "op", auditSeverityLow, nil, &clitool.CommandMetric{}, profileHuman)
	emitCommandExecutionEventViaCoordinator(context.Background(), ".", nil, "op", auditSeverityLow, nil, &clitool.CommandMetric{}, profileHuman)
}

func TestAuthRebind_ChangeJournalSuccessAndKeystoreCreate(t *testing.T) {
	proj := prepareIsolatedAppProject(t, true, false)

	cmd := NewAuthRebindCmd()
	cmd.SetContext(cli.WithStorageProvider(context.Background(), proj.FileStorage))
	rec := authRebindAuditRecord{
		PreviousState:     rebindStateMissing,
		AccountID:         pkgctx.SystemAccountID,
		OldProjectID:      "",
		NewProjectID:      "zqkproj-new-123",
		OldRootHashPrefix: "",
		NewRootHashPrefix: "abcdef123456",
		KeystoreAction:    rebindKeystoreCreate,
		Reason:            "boundary test",
	}
	assert.True(t, recordAuthRebindChangeJournal(cmd, proj.Root, rec))

	// resolveKeystoreAction returns create when no signing key exists in isolated HOME.
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	assert.Equal(t, rebindKeystoreCreate, resolveKeystoreAction(false))
	assert.Equal(t, rebindKeystoreReissue, resolveKeystoreAction(true))
}

func TestHelpSurface_UsageAndHelpErrorPaths(t *testing.T) {
	t.Parallel()

	root := &cobra.Command{Use: "zqk", Short: "usage test"}
	root.AddGroup(&cobra.Group{ID: "getting_started", Title: "Getting Started:"})
	sub := &cobra.Command{Use: "init", Short: "init repo", GroupID: "getting_started", Run: func(*cobra.Command, []string) {}}
	root.AddCommand(sub)
	configureCuratedHelpSurface(root)

	var outBuf bytes.Buffer
	root.SetOut(&outBuf)
	require.NoError(t, renderRootUsage(root, false))
	assert.Contains(t, outBuf.String(), "Usage:")

	// Trigger UsageFunc on root and subcommand.
	var subErr bytes.Buffer
	sub.SetErr(&subErr)
	require.NoError(t, root.Usage())
	require.NoError(t, sub.Usage())

	// Trigger HelpFunc error path when stdout fails.
	var helpErrBuf bytes.Buffer
	root.SetOut(appFailingWriter{})
	root.SetErr(&helpErrBuf)
	require.NoError(t, root.Help())
	assert.Contains(t, helpErrBuf.String(), "Error rendering help:")

	// Exceeding maxDefaultVisibleTopLevelCommands triggers validation error.
	bigRoot := &cobra.Command{Use: "zqk"}
	var allow []string
	for i := 0; i < maxDefaultVisibleTopLevelCommands+1; i++ {
		name := "cmd" + string(rune('a'+(i%26))) + string(rune('0'+(i/26)))
		bigRoot.AddCommand(&cobra.Command{Use: name, Run: func(*cobra.Command, []string) {}})
		allow = append(allow, name)
	}
	_, errTooMany := validateCuratedHelpSurface(bigRoot, allow, allow)
	require.Error(t, errTooMany)
}

func TestJoinCommand_InteractiveAbortAndConfirm(t *testing.T) {
	env := prepareIsolatedAppProject(t, true, false)
	t.Chdir(env.Root)

	mock := &mockJoinTransport{
		response: &federation.HandshakeResponse{
			Accepted:  true,
			KernelID:  "KER-INTERACT-1",
			PublicKey: "PUB-INTERACT",
		},
	}
	federation.SetDefaultTransport(mock)
	t.Cleanup(func() { federation.SetDefaultTransport(nil) })

	runWithStdin := func(input string) (string, error) {
		var out bytes.Buffer
		var execErr error
		withPipedStdin(t, input, func() {
			cmd := NewJoinCmd()
			cmd.SetContext(cli.WithStorageProvider(context.Background(), env.FileStorage))
			cmd.SetOut(&out)
			cmd.SetErr(&out)
			cmd.SetArgs([]string{"http://mock-peer.mesh/mcp", "--interactive"})
			execErr = cmd.Execute()
		})
		return out.String(), execErr
	}

	outAbort, errAbort := runWithStdin("n\n")
	require.NoError(t, errAbort)
	assert.Contains(t, outAbort, "Aborted.")

	outOk, errOk := runWithStdin("y\n")
	require.NoError(t, errOk)
	assert.Contains(t, outOk, "Welcome to the Sovereign Mesh")
}

func TestValidationTriggerBatch_MaxSizeFlushAndError(t *testing.T) {
	var flushedCount int
	restore := SetValidationTriggerFuncForTest(func(_ context.Context, _, _ string, data map[string]any) error {
		if items, ok := data[validationEventKeyItems].([]any); ok {
			flushedCount += len(items)
		}
		return errors.New("simulated trigger failure")
	})
	t.Cleanup(restore)

	root := t.TempDir()
	for i := 0; i < validationBatchMaxSize; i++ {
		AddValidationTrigger(root, "backlog_item", "BLI-BATCH", "update")
	}
	assert.Equal(t, validationBatchMaxSize, flushedCount)
}

func TestAuthWhoami_TextFieldsAndReusedLoginTouch(t *testing.T) {
	proj := prepareIsolatedAppProject(t, false, true)
	t.Setenv("GIT_AUTHOR_NAME", "Test Author")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")

	// Login 1 creates and persists the session file (non-agent process).
	login1Out := filepath.Join(proj.Root, "login1.txt")
	login1 := NewLoginCmd()
	require.NoError(t, login1.Flags().Set("output", login1Out))
	login1.SetContext(cli.WithStorageProvider(context.Background(), proj.FileStorage))
	require.NoError(t, runLogin(login1, nil))
	rawLogin1, readLogin1Err := fileutil.ReadFile(login1Out)
	require.NoError(t, readLogin1Err)
	sid := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(rawLogin1)), "session_id:"))
	require.NotEmpty(t, sid)

	// Login 2 reuses the session via ZQK_SESSION_ID with agent/persona env set, exercising TouchSession.
	t.Setenv(zqkenv.SessionID().Name(), sid)
	t.Setenv(zqkenv.AgentID().Name(), "agent-whoami-test")
	t.Setenv(zqkenv.Persona().Name(), "PER-WHOAMI-TEST")
	login2 := NewLoginCmd()
	require.NoError(t, login2.Flags().Set("output", filepath.Join(proj.Root, "login2.txt")))
	login2.SetContext(cli.WithStorageProvider(context.Background(), proj.FileStorage))
	require.NoError(t, runLogin(login2, nil))

	// Write signed credential so VerifyPresentedCredential passes, then run whoami in text mode.
	require.NoError(t, authcred.WriteSignedCredential(paths.CredentialsPath(proj.Root), proj.Root, pkgctx.SystemAccountID, 0))
	whoamiOut := filepath.Join(proj.Root, "whoami.txt")
	whoamiCmd := NewAuthWhoamiCmd()
	require.NoError(t, whoamiCmd.Flags().Set("output", whoamiOut))
	whoamiCmd.SetContext(cli.WithStorageProvider(context.Background(), proj.FileStorage))
	require.NoError(t, runAuthWhoami(whoamiCmd, nil))
	rawWhoami, readWhoamiErr := fileutil.ReadFile(whoamiOut)
	require.NoError(t, readWhoamiErr)
	out := string(rawWhoami)
	assert.Contains(t, out, "account_id:")
	assert.Contains(t, out, "persona_id:")
	assert.Contains(t, out, "agent_id:")
	assert.Contains(t, out, "session_id:")
	assert.Contains(t, out, "is_agent_session:")
}
