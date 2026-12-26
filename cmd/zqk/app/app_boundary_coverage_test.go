package app

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	clitool "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/federation"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/policyinterrupt"
	"github.com/zqk-os/zqk/pkg/storage"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

type appErrStorage struct {
	storage.ObjectStorageProvider
	readByID  map[string]map[string]any
	readObj   map[string]any
	readErr   error
	createErr error
	updateErr error
}

func (s *appErrStorage) Read(_ context.Context, _ *pkgctx.SecurityContext, id string) (map[string]any, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	if s.readByID != nil {
		if obj, ok := s.readByID[id]; ok {
			return obj, nil
		}
		return nil, storage.ErrObjectNotFound
	}
	if s.readObj != nil {
		return s.readObj, nil
	}
	return nil, storage.ErrObjectNotFound
}

func (s *appErrStorage) Create(_ context.Context, _ *pkgctx.SecurityContext, _ map[string]any) error {
	return s.createErr
}

func (s *appErrStorage) Update(_ context.Context, _ *pkgctx.SecurityContext, _ string, _ map[string]any) error {
	return s.updateErr
}

func (s *appErrStorage) List(_ context.Context, _ *pkgctx.SecurityContext, _ *storage.StorageContext, _ storage.ListFilter) (*storage.QueryResult, error) {
	return nil, errors.New("simulated list error")
}

func (s *appErrStorage) Shutdown(_ context.Context) error {
	return nil
}

func TestAuthRebind_ParseOptionsMissingEachFlag(t *testing.T) {
	_, projectRoot := setupMinimalInitializedAuthWorkspace(t)
	require.NotEmpty(t, projectRoot)

	// Missing flags progressively cover all 6 GetBool/GetString error branches.
	for step := range 6 {
		cmd := &cobra.Command{Use: "rebind"}
		if step > 0 {
			cmd.Flags().Bool(authRebindFlagDryRun, false, "")
		}
		if step > 1 {
			cmd.Flags().Bool(authRebindFlagConfirm, false, "")
		}
		if step > 2 {
			cmd.Flags().Bool(authRebindFlagYes, false, "")
		}
		if step > 3 {
			cmd.Flags().String(authRebindFlagAccount, "", "")
		}
		if step > 4 {
			cmd.Flags().Bool(authRebindFlagReissueKeystore, false, "")
		}
		_, err := parseAuthRebindOptions(cmd)
		require.Error(t, err, "step %d must error on missing flag", step)
	}

	// runAuthRebind returns parse error when command flags are stripped.
	stripped := NewAuthRebindCmd()
	stripped.ResetFlags()
	require.Error(t, runAuthRebind(stripped, nil))
}

func TestAuthRebind_ApplyErrorsAndAuditOpenDirFailure(t *testing.T) {
	_, root := setupMinimalInitializedAuthWorkspace(t)
	credPath := paths.CredentialsPath(root)
	base := authRebindReport{CurrentState: rebindStateMissing}
	cmd := NewAuthRebindCmd()

	// 1. Keystore rotate and ensure errors when HOME points to a regular file.
	homeFile := filepath.Join(t.TempDir(), "home-file")
	require.NoError(t, fileutil.WriteFile(homeFile, []byte("x"), paths.FilePerm600))
	t.Setenv(zqkenv.OSHome().Name(), homeFile)
	_, errRotate := applyAuthRebind(cmd, base, root, credPath, pkgctx.SystemAccountID, rebindKeystoreReissue)
	require.Error(t, errRotate)
	_, errEnsureKey := applyAuthRebind(cmd, base, root, credPath, pkgctx.SystemAccountID, rebindKeystoreKeep)
	require.Error(t, errEnsureKey)

	// Restore writable HOME for subsequent project-side failure checks.
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())

	// 2. EnsureProjectID fails when .zqk/project_id is a directory.
	badPIDRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(paths.ProjectIDPath(badPIDRoot), paths.DirPerm755))
	_, errPID := applyAuthRebind(cmd, base, badPIDRoot, paths.CredentialsPath(badPIDRoot), pkgctx.SystemAccountID, rebindKeystoreKeep)
	require.Error(t, errPID)

	// 3. WriteSignedCredential fails when .zqk/credentials is a directory.
	badCredRoot := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(paths.CredentialsPath(badCredRoot), paths.DirPerm755))
	_, errWrite := applyAuthRebind(cmd, base, badCredRoot, paths.CredentialsPath(badCredRoot), pkgctx.SystemAccountID, rebindKeystoreKeep)
	require.Error(t, errWrite)

	// 4. appendAuthRebindAuditRecord OpenFile error when audit file path is a directory,
	//    and runAuthRebind surfaces applyAuthRebind error.
	auditDir := paths.AuthRebindAuditLogPath(root)
	require.NoError(t, fileutil.MkdirAll(auditDir, paths.DirPerm755))
	_, errAuditOpen := appendAuthRebindAuditRecord(root, authRebindAuditRecord{EventType: authRebindAuditEventType})
	require.Error(t, errAuditOpen)

	runCmd := NewAuthRebindCmd()
	require.NoError(t, runCmd.Flags().Set(authRebindFlagConfirm, "true"))
	require.Error(t, runAuthRebind(runCmd, nil))
}

func TestAuthRebind_InspectProjectIDMismatchAndInteractiveReader(t *testing.T) {
	_, rootA := setupMinimalInitializedAuthWorkspace(t)
	rootB := t.TempDir()

	// Create distinct stable project IDs in rootA and rootB, then copy rootB's envelope into rootA.
	_, errA := authcred.EnsureProjectID(rootA)
	require.NoError(t, errA)
	_, errB := authcred.EnsureProjectID(rootB)
	require.NoError(t, errB)
	require.NoError(t, authcred.WriteSignedCredential(paths.CredentialsPath(rootB), rootB, pkgctx.SystemAccountID, 0))
	rawB, errRead := fileutil.ReadFile(paths.CredentialsPath(rootB))
	require.NoError(t, errRead)
	credA := paths.CredentialsPath(rootA)
	require.NoError(t, fileutil.WriteSecureFile(credA, rawB))

	insp := inspectProjectCredential(credA, rootA)
	assert.Equal(t, rebindStateProjectIDMismatch, insp.state)

	// resolveRebindAccountID falls back to ACC-SYSTEM when both explicit and existing are empty.
	acc, errAcc := resolveRebindAccountID(rootA, "", "")
	require.NoError(t, errAcc)
	assert.Equal(t, pkgctx.SystemAccountID, acc)

	// Closed file causes f.Stat() error in isInteractiveReader -> returns false.
	closedFile, errTmp := fileutil.CreateTemp(t.TempDir(), "closed-reader-*")
	require.NoError(t, errTmp)
	require.NoError(t, closedFile.Close())
	assert.False(t, isInteractiveReader(closedFile))

	// /dev/null is a character device on POSIX -> requireInteractiveRebindConfirmation invokes promptRebindConfirmation.
	devNull, errNull := fileutil.Open("/dev/null")
	require.NoError(t, errNull)
	t.Cleanup(func() {
		assert.NoError(t, devNull.Close())
	})
	var promptOut bytes.Buffer
	errPrompt := requireInteractiveRebindConfirmation(devNull, &promptOut, rootA)
	require.Error(t, errPrompt)
	assert.Contains(t, errPrompt.Error(), "cancelled")
}

func TestAuthCommands_LoginLogoutPersonaErrorBoundaries(t *testing.T) {
	projRoot := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), projRoot)
	t.Setenv(zqkenv.TestRoot().Name(), "")

	// 1. runLogin fails when StartZqkSession cannot create a session object.
	failCreate := &appErrStorage{createErr: errors.New("create blocked")}
	loginFail := NewLoginCmd()
	loginFail.SetContext(cli.WithStorageProvider(context.Background(), failCreate))
	require.Error(t, runLogin(loginFail, nil))

	// Reuse a stub active session so home-credential error paths execute with zero disk storage teardown.
	activeSessStore := &appErrStorage{
		readByID: map[string]map[string]any{
			"ZS-REUSE-ERR": {
				objects.FieldKeyID:        "ZS-REUSE-ERR",
				objects.FieldKeyKind:      objects.KindZqkSession,
				objects.FieldKeyStatus:    zqkStatusActive,
				objects.FieldKeyAccountID: pkgctx.SystemAccountID,
				objects.FieldKeyUpdatedAt: time.Now().UTC().Format(time.RFC3339),
			},
			"PER-ERR-CHECK": {
				objects.FieldKeyID:     "PER-ERR-CHECK",
				objects.FieldKeyKind:   objects.KindPersona,
				objects.FieldKeyTitle:  "Err Check Persona",
				objects.FieldKeyStatus: objects.ObjectStatusApproved,
			},
		},
	}
	t.Setenv(zqkenv.SessionID().Name(), "ZS-REUSE-ERR")

	// 2. runLogin tolerates home credentials MkdirAll failure (HOME is a regular file).
	homeBlocker := filepath.Join(t.TempDir(), "home-blocker")
	require.NoError(t, fileutil.WriteFile(homeBlocker, []byte("x"), paths.FilePerm600))
	t.Setenv(zqkenv.OSHome().Name(), homeBlocker)
	loginHomeErr := NewLoginCmd()
	require.NoError(t, loginHomeErr.Flags().Set("output", filepath.Join(projRoot, "login_home_err.txt")))
	loginHomeErr.SetContext(cli.WithStorageProvider(context.Background(), activeSessStore))
	require.NoError(t, runLogin(loginHomeErr, nil))

	// 3. runLogin tolerates WriteSignedCredential failure when ~/.zqk/credentials is a directory.
	homeCredDir := t.TempDir()
	require.NoError(t, fileutil.MkdirAll(filepath.Join(homeCredDir, paths.ProjectDataDir, paths.CredentialsFile), paths.DirPerm755))
	t.Setenv(zqkenv.OSHome().Name(), homeCredDir)
	loginCredErr := NewLoginCmd()
	require.NoError(t, loginCredErr.Flags().Set("output", filepath.Join(projRoot, "login_cred_err.txt")))
	loginCredErr.SetContext(cli.WithStorageProvider(context.Background(), activeSessStore))
	require.NoError(t, runLogin(loginCredErr, nil))

	// 4. runAuthPersona fails when UpdatePersona cannot find the active session.
	pCmd := NewAuthPersonaCmd()
	pCtx := WithZqkSessionID(cli.WithStorageProvider(context.Background(), activeSessStore), "ZS-NONEXISTENT-999")
	pCmd.SetContext(pCtx)
	require.Error(t, runAuthPersona(pCmd, []string{"PER-ERR-CHECK"}))

	// 5. openAuthCommandStorage & runLogout fail when storage cannot be opened (blocker at .zqk).
	badRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(paths.ProjectDataDirPath(badRoot), []byte("file"), paths.FilePerm600))
	t.Setenv(zqkenv.ProjectRoot().Name(), badRoot)
	t.Setenv(zqkenv.SessionID().Name(), "ZS-ACTIVE-ERR")
	_, _, errOpen := openAuthCommandStorage(NewLoginCmd())
	require.Error(t, errOpen)
	require.Error(t, runLogout(NewLogoutCmd(), nil))
}

func TestAuthWhoami_ErrorFormatAndBoundAccountBoundaries(t *testing.T) {
	projectRoot, viewerAcc := setupDelegationAuthFixture(t)
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	t.Setenv(zqkenv.TestRoot().Name(), "")

	// 1. securityContextForWhoamiAccount resolves bound account roles & persona.
	bound := securityContextForWhoamiAccount(projectRoot, viewerAcc)
	assert.Equal(t, viewerAcc, bound.AccountID)
	assert.Equal(t, "PER-VIEWER", bound.PersonaID)
	assert.Equal(t, []string{"ROL-VIEWER"}, bound.Roles)

	// 2. resolveWhoamiSecurityContext falls back to context secCtx and then guest.
	customSec := &pkgctx.SecurityContext{AccountID: "ACC-CTX-ONLY"}
	gotCtx := resolveWhoamiSecurityContext(projectRoot, pkgctx.WithSecurityContext(context.Background(), customSec))
	assert.Equal(t, "ACC-CTX-ONLY", gotCtx.AccountID)
	gotGuest := resolveWhoamiSecurityContext(projectRoot, context.Background())
	assert.Equal(t, pkgctx.GuestAccountID, gotGuest.AccountID)

	// 3. runAuthWhoami JSON/text format + host/parent session env + unavailable storage fallback.
	noStoreRoot := t.TempDir()
	require.NoError(t, authcred.WriteSignedCredential(paths.CredentialsPath(noStoreRoot), noStoreRoot, pkgctx.SystemAccountID, 0))
	require.NoError(t, fileutil.WriteFile(filepath.Join(noStoreRoot, paths.ProjectDataDir, "wal"), []byte("blocker"), paths.FilePerm600))
	t.Setenv(zqkenv.ProjectRoot().Name(), noStoreRoot)
	t.Setenv(zqkenv.ParentSessionID().Name(), "ZS-PARENT-1")
	t.Setenv("CLAUDE_SESSION_ID", "host-sess-1")
	jsonOut := filepath.Join(noStoreRoot, "whoami.json")
	wJSON := NewAuthWhoamiCmd()
	require.NoError(t, wJSON.Flags().Set("format", "json"))
	require.NoError(t, wJSON.Flags().Set("output", jsonOut))
	require.NoError(t, runAuthWhoami(wJSON, nil))
	rawJSON, errRead := fileutil.ReadFile(jsonOut)
	require.NoError(t, errRead)
	assert.Contains(t, string(rawJSON), "account_id")

	txtOut := filepath.Join(noStoreRoot, "whoami.txt")
	wTxt := NewAuthWhoamiCmd()
	require.NoError(t, wTxt.Flags().Set("output", txtOut))
	require.NoError(t, runAuthWhoami(wTxt, nil))
	rawTxt, errTxt := fileutil.ReadFile(txtOut)
	require.NoError(t, errTxt)
	assert.Contains(t, string(rawTxt), "parent_session_id: ZS-PARENT-1")

	// 4. VerifyPresentedCredential error rejects tampered project credentials.
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	require.NoError(t, fileutil.WriteSecureFile(paths.CredentialsPath(projectRoot), []byte(authcred.CredentialEnvelopePrefix+"tampered\n")))
	require.Error(t, runAuthWhoami(NewAuthWhoamiCmd(), nil))
}

func TestAuthMiddleware_ReadSessionIOErrorAndDelegatedUnknownAccount(t *testing.T) {
	projectRoot, _ := setupDelegationAuthFixture(t)

	// 1. readSessionAccountID wraps non-ErrObjectNotFound storage errors.
	ioErrStore := &appErrStorage{readErr: errors.New("simulated disk io error")}
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(cli.WithStorageProvider(context.Background(), ioErrStore))
	_, errRead := readSessionAccountID(cmd.Context(), cmd, projectRoot, "ZS-IO-FAIL")
	require.Error(t, errRead)
	assert.Contains(t, errRead.Error(), "simulated disk io error")

	// 2. resolveMCPDelegatedSecurityContext propagates resolveSecurityContext failure
	//    when a validly signed token names an account absent from the workspace index.
	tok, errTok := authcred.SignMCPDelegationToken(projectRoot, &pkgctx.SecurityContext{
		AccountID: "ACC-ABSENT-DELEG",
		Roles:     []string{"ROL-VIEWER"},
		PersonaID: "PER-VIEWER",
	}, 100, authcred.DefaultMCPDelegationTTL)
	require.NoError(t, errTok)
	t.Setenv(zqkenv.MCPAccountID().Name(), "ACC-ABSENT-DELEG")
	t.Setenv(zqkenv.MCPDelegationToken().Name(), tok)

	sec, handled, errDeleg := resolveMCPDelegatedSecurityContext(projectRoot)
	assert.Nil(t, sec)
	assert.True(t, handled)
	require.Error(t, errDeleg)
}

func TestHelpSurface_FlagErrorsAndCommandFiltering(t *testing.T) {
	t.Parallel()

	root := &cobra.Command{Use: "zqk", Short: "root"}
	root.AddGroup(&cobra.Group{ID: "everyday", Title: "Everyday:"})
	root.AddCommand(
		&cobra.Command{Use: "init", Short: "init", GroupID: "everyday", Run: func(*cobra.Command, []string) {}},
		&cobra.Command{Use: "very-long-subcommand-name", Short: "long", GroupID: "everyday", Run: func(*cobra.Command, []string) {}},
		&cobra.Command{Use: "hidden-cmd", Short: "hidden", Hidden: true, Run: func(*cobra.Command, []string) {}},
		&cobra.Command{Use: "depr-cmd", Short: "depr", Deprecated: "use init", Run: func(*cobra.Command, []string) {}},
		&cobra.Command{Use: "unavail-cmd", Short: "no run"},
	)
	configureCuratedHelpSurface(root)

	// Grouped help command + long command name + hidden/deprecated/unavailable filtering.
	helpCmd := newCuratedHelpCmd(root)
	helpCmd.GroupID = "everyday"
	root.SetHelpCommand(helpCmd)
	var out bytes.Buffer
	root.SetOut(&out)
	require.NoError(t, renderRootHelp(root, true))
	assert.Contains(t, out.String(), "very-long-subcommand-name")
	assert.NotContains(t, out.String(), "hidden-cmd")

	// ValidArgsFunction and completeHelpTopics unknown-topic error branch.
	comps, dir := helpCmd.ValidArgsFunction(helpCmd, nil, "")
	assert.NotEmpty(t, comps)
	assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, dir)
	nilComps, nilDir := completeHelpTopics(root, []string{"no-such-topic"}, "")
	assert.Nil(t, nilComps)
	assert.Equal(t, cobra.ShellCompDirectiveNoFileComp, nilDir)

	// target == root branch in runCuratedHelpCmd via "--".
	require.NoError(t, runCuratedHelpCmd(root, helpCmd, []string{"--"}))

	// readAndResetBoolFlag: missing flag -> (false, nil); non-bool flag -> error.
	missingVal, missingErr := readAndResetBoolFlag(&cobra.Command{Use: "plain"}, helpSurfaceAllFlag)
	assert.False(t, missingErr != nil || missingVal)

	badFlagCmd := &cobra.Command{Use: "bad"}
	badFlagCmd.Flags().String(helpSurfaceAllFlag, "yes", "")
	_, badErr := readAndResetBoolFlag(badFlagCmd, helpSurfaceAllFlag)
	require.Error(t, badErr)
	require.Error(t, runCuratedHelpCmd(root, badFlagCmd, nil))

	// Trigger configureCuratedHelpSurface HelpFunc readAndResetBoolFlag error path.
	badRoot := &cobra.Command{Use: "zqk"}
	badRoot.Flags().String(helpSurfaceAllFlag, "not-bool", "")
	configureCuratedHelpSurface(badRoot)
	var errBuf bytes.Buffer
	badRoot.SetErr(&errBuf)
	require.NoError(t, badRoot.Help())
	assert.Contains(t, errBuf.String(), "Error reading help flag:")
}

func TestRootHooksAndAuditCoordination_ErrorBoundaries(t *testing.T) {
	// 1. rootPersistentPostRunE with already-closed cpuProfileFile + bad goroutineProfilePath + TouchSession error.
	tmpCPU, errCPU := fileutil.CreateTemp(t.TempDir(), "postrun-cpu-*")
	require.NoError(t, errCPU)
	require.NoError(t, tmpCPU.Close())
	cpuProfileFile = tmpCPU
	goroutineProfilePath = filepath.Join(t.TempDir(), "missing", "nested", "gr.prof")
	t.Cleanup(func() {
		cpuProfileFile = nil
		goroutineProfilePath = ""
	})

	projRoot := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), projRoot)
	touchFailStore := &appErrStorage{
		readObj:   map[string]any{objects.FieldKeyID: "ZS-TOUCH-ERR", objects.FieldKeyStatus: zqkStatusActive},
		updateErr: errors.New("touch update failed"),
	}
	postCmd := &cobra.Command{Use: "status"}
	postCtx := WithZqkSessionID(clitool.WithTracker(cli.WithStorageProvider(context.Background(), touchFailStore), clitool.NewCommandExecutionTracker()), "ZS-TOUCH-ERR")
	postCmd.SetContext(postCtx)
	require.NoError(t, rootPersistentPostRunE(postCmd, nil))
	assert.Nil(t, cpuProfileFile)
	assert.Empty(t, goroutineProfilePath)

	// 2. checkPolicyInterruptGateInRoot: MCPAccountID fallback + default empty message.
	piRoot := t.TempDir()
	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.MCPAccountID().Name(), "ACC-MCP-GATE")
	require.NoError(t, policyinterrupt.AppendInterrupt(piRoot, policyinterrupt.InterruptRecord{
		DedupeKey:   "gate-empty-msg",
		PolicyID:    "POL-GATE-EMPTY",
		Severity:    policyinterrupt.SeverityCritical,
		AckRequired: true,
		Message:     "",
	}))
	require.Error(t, checkPolicyInterruptGateInRoot(piRoot))

	// 3. checkSchedulerDaemonStatus with nil secCtx and non-bool allow-degraded flag.
	t.Setenv(zqkenv.TestRoot().Name(), "")
	nilSecCmd := &cobra.Command{Use: "create"}
	nilSecCmd.SetContext(context.Background())
	require.NoError(t, checkSchedulerDaemonStatus(t.TempDir(), nilSecCmd, nil))

	badFlagSchedCmd := &cobra.Command{Use: "create"}
	badFlagSchedCmd.Flags().String("allow-degraded", "not-bool", "")
	badFlagSchedCmd.SetContext(pkgctx.WithSecurityContext(context.Background(), &pkgctx.SecurityContext{Roles: []string{"admin"}}))
	require.NoError(t, checkSchedulerDaemonStatus(t.TempDir(), badFlagSchedCmd, nil))

	// 4. createCommandAuditEvent early return + validateAndWriteAuditEvent nil/non-storage + error metric emission.
	createCommandAuditEvent(nil, "", &clitool.CommandMetric{}, profileHuman)
	noStoreCmd := &cobra.Command{Use: "status"}
	noStoreCmd.SetContext(context.Background())
	require.NoError(t, validateAndWriteAuditEvent(noStoreCmd, projRoot, "op", auditSeverityLow, map[string]any{}, &clitool.CommandMetric{}, profileHuman))
	badTypeCmd := &cobra.Command{Use: "status"}
	badTypeCmd.SetContext(cli.WithStorageProvider(context.Background(), "not-a-storage-provider"))
	require.NoError(t, validateAndWriteAuditEvent(badTypeCmd, projRoot, "op", auditSeverityLow, map[string]any{}, &clitool.CommandMetric{}, profileHuman))

	errMetric := &clitool.CommandMetric{
		Command:       "update",
		NormalizedCmd: "update",
		Success:       false,
		Error:         "simulated command failure",
		Duration:      25 * time.Millisecond,
		StartTime:     time.Now(),
	}
	emitCommandExecutionEventViaCoordinator(context.Background(), projRoot, &appErrStorage{}, "op", auditSeverityHigh, map[string]any{}, errMetric, profileHuman)
}

func TestStartupBootstrapAndBatchAndMaxThreads_Boundaries(t *testing.T) {
	// 1. maxOSThreads clamps negative ZQK_MAX_OS_THREADS to defaultMaxOSThreads.
	t.Setenv(zqkenv.MaxOSThreads().Name(), "-5")
	assert.Equal(t, defaultMaxOSThreads, maxOSThreads())

	// 2. AddValidationTrigger early returns + flushValidationBatch unknown root and empty double flush.
	AddValidationTrigger("", "goal", "OBJ-1", "update")
	AddValidationTrigger(t.TempDir(), "audit_event", "AUD-1", "create")
	restoreNil := SetValidationTriggerFuncForTest(nil)
	t.Cleanup(restoreNil)
	AddValidationTrigger(t.TempDir(), "goal", "OBJ-2", "update")
	flushValidationBatch(filepath.Join(t.TempDir(), "unregistered-root"))

	var calls int
	restoreCount := SetValidationTriggerFuncForTest(func(_ context.Context, _, _ string, _ map[string]any) error {
		calls++
		return nil
	})
	t.Cleanup(restoreCount)
	batchRoot := t.TempDir()
	AddValidationTrigger(batchRoot, "goal", "OBJ-3", "update")
	flushValidationBatch(batchRoot)
	flushValidationBatch(batchRoot) // second flush sees empty items -> early return
	assert.Equal(t, 1, calls)

	// 3. dispatchSchedulerLifecycleTrigger & handleCurrentRootSet error paths when .zqk is a regular file.
	blockedRoot := t.TempDir()
	require.NoError(t, fileutil.WriteFile(paths.ProjectDataDirPath(blockedRoot), []byte("file"), paths.FilePerm600))
	dispatchSchedulerLifecycleTrigger(context.Background(), blockedRoot, objects.KindGoal, "draft", "active", map[string]any{objects.FieldKeyID: "OBJ-4"})
	handleCurrentRootSet(blockedRoot, blockedRoot, "")

	// 4. handleStorageCreated with failing storage List (synonym loader error) and eager prewarm enabled.
	handleStorageCreated(&appErrStorage{})
	proj := prepareIsolatedAppProject(t, false, false)
	t.Setenv(eagerPrewarmEnvKey, "1")
	handleStorageCreated(proj.FileStorage)
}

func TestJoin_FlagAndIdentityErrorBoundaries(t *testing.T) {
	// 1. runJoin surfaces flag read error when flags are stripped.
	root := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), root)
	t.Setenv(zqkenv.TestRoot().Name(), root)
	strippedJoin := NewJoinCmd()
	strippedJoin.ResetFlags()
	strippedJoin.SetContext(cli.WithStorageProvider(context.Background(), &appErrStorage{}))
	require.Error(t, runJoin(strippedJoin, []string{"http://peer.local"}))

	// 2. handshakeJoinPeer surfaces transport error cleanly.
	federation.SetDefaultTransport(&mockJoinTransport{err: errors.New("simulated transport down")})
	t.Cleanup(func() { federation.SetDefaultTransport(nil) })
	cmd := NewJoinCmd()
	cmd.SetContext(cli.WithStorageProvider(context.Background(), &appErrStorage{}))
	cmd.SetOut(new(bytes.Buffer))
	proc, errProc := cli.NewProcessor(cmd)
	require.NoError(t, errProc)
	_, errHS := handshakeJoinPeer(cmd, proc, "http://peer.local", func(a ...any) string { return ">" })
	require.Error(t, errHS)
	assert.Contains(t, errHS.Error(), "failed to join peer")

	// 3. runJoin surfaces registerJoinedPeer error after successful handshake.
	mock := &mockJoinTransport{
		response: &federation.HandshakeResponse{
			Accepted:  true,
			KernelID:  "KER-FAIL-REG",
			PublicKey: "PUB-FAIL-REG",
		},
	}
	federation.SetDefaultTransport(mock)
	t.Cleanup(func() { federation.SetDefaultTransport(nil) })

	failRegStore := &appErrStorage{
		createErr: errors.New("create fail"),
		updateErr: errors.New("update fail"),
	}
	regCmd := NewJoinCmd()
	regCmd.SetContext(cli.WithStorageProvider(context.Background(), failRegStore))
	regCmd.SetOut(new(bytes.Buffer))
	regCmd.SetErr(new(bytes.Buffer))
	errReg := runJoin(regCmd, []string{"http://peer.local"})
	require.Error(t, errReg)
	assert.Contains(t, errReg.Error(), "failed to update registered peer")
}
