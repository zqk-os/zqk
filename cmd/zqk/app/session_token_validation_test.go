package app

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
	"github.com/zqk-os/zqk/pkg/zqksession"
)

func flushSessionIndex(projectRoot string) {
	if q := caspkg.GetListingIndexWriteQueueForProjectRoot(projectRoot); q != nil {
		_ = q.FlushAllWithDeadline(time.Now().Add(5 * time.Second))
	}
}

func setupSessionValidationProject(t *testing.T) (string, storage.ObjectStorageProvider) {
	t.Helper()
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.AgentID().Name(), "")
	t.Setenv(zqkenv.SessionID().Name(), "")

	projectRoot := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	if err := storage.EnsurePathAliasCacheReady(projectRoot); err != nil {
		t.Fatalf("EnsurePathAliasCacheReady: %v", err)
	}
	sp, err := storage.NewFileObjectStorageForTest(projectRoot)
	if err != nil {
		t.Fatalf("NewFileObjectStorageForTest: %v", err)
	}
	t.Cleanup(func() {
		_ = storage.RunProjectTestTeardown(storage.TempProjectTeardown(projectRoot, sp))
	})
	return projectRoot, sp
}

func runWhoamiForSessionTest(t *testing.T) (string, error) {
	t.Helper()
	cmd := NewAuthWhoamiCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetContext(context.Background())
	cmd.SetArgs([]string{"-f", "json"})
	err := cmd.Execute()
	return out.String(), err
}

func TestVerifyPresentedCredential_SessionTokens_GH3128(t *testing.T) {
	projectRoot, sp := setupSessionValidationProject(t)
	ctx := pkgctx.NewSystemContext()

	valid := StartZqkSession(ctx, projectRoot, "session-validation", pkgctx.SystemAccountID, sp)
	if valid == "" {
		t.Fatal("StartZqkSession returned empty")
	}
	completed := StartZqkSession(ctx, projectRoot, "session-completed", pkgctx.SystemAccountID, sp)
	if err := EndZqkSession(ctx, projectRoot, completed, "completed", pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("end completed session: %v", err)
	}
	archived := StartZqkSession(ctx, projectRoot, "session-archived", pkgctx.SystemAccountID, sp)
	if err := EndZqkSession(ctx, projectRoot, archived, "archived", pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("end archived session: %v", err)
	}
	flushSessionIndex(projectRoot)

	t.Setenv(zqkenv.APIKey().Name(), valid)
	if err := authcred.VerifyPresentedCredential(projectRoot); err != nil {
		t.Fatalf("valid stored session token rejected: %v", err)
	}
	t.Setenv(zqkenv.APIKey().Name(), valid+"|ROL-AGENT-SEAT|PER-DEFAULT-AGENT")
	if err := authcred.VerifyPresentedCredential(projectRoot); err != nil {
		t.Fatalf("valid stored session token with persona suffix rejected: %v", err)
	}

	for name, token := range map[string]string{
		"unknown ZQK session": "ZQK-999999",
		"unknown ZS session":  "ZS-UNKNOWN-SESSION",
		"completed session":   completed,
		"archived session":    archived,
	} {
		t.Setenv(zqkenv.APIKey().Name(), token)
		err := authcred.VerifyPresentedCredential(projectRoot)
		if err == nil {
			t.Errorf("%s: expected rejection", name)
			continue
		}
		if strings.Contains(err.Error(), token) {
			t.Errorf("%s: error repeats the presented token", name)
		}
	}

	revoked := StartZqkSession(ctx, projectRoot, "session-revoked", pkgctx.SystemAccountID, sp)
	flushSessionIndex(projectRoot)
	if err := sp.Update(ctx, pkgctx.NewSystemSecurityContext(), revoked, map[string]any{
		objects.FieldKeyRevoked: true,
	}); err != nil {
		// The zqk_session schema may reject the revoked field. Revocation of a
		// session is then represented by ending it, which the completed case covers.
		t.Logf("revoked field is not stored on zqk_session; checking ended status instead")
		if err := EndZqkSession(ctx, projectRoot, revoked, "completed", pkgctx.SystemAccountID, sp); err != nil {
			t.Fatalf("end revoked session: %v", err)
		}
	}
	flushSessionIndex(projectRoot)
	t.Setenv(zqkenv.APIKey().Name(), revoked)
	if err := authcred.VerifyPresentedCredential(projectRoot); err == nil {
		t.Error("revoked session: expected rejection")
	}

	// Idle-expired session: a short configured idle timeout elapses after the
	// session was last updated. updated_at itself is system-computed and cannot
	// be rewritten by the test.
	idle := StartZqkSession(ctx, projectRoot, "session-idle", pkgctx.SystemAccountID, sp)
	flushSessionIndex(projectRoot)
	cfgDir := filepath.Join(projectRoot, paths.ConfigDir)
	if err := fileutil.EnsureDir(cfgDir); err != nil {
		t.Fatalf("create config dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(cfgDir, paths.ZqkConfigFileName), []byte("session:\n  idle_timeout: 1ns\n")); err != nil {
		t.Fatalf("write idle timeout: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	t.Setenv(zqkenv.APIKey().Name(), idle)
	if err := authcred.VerifyPresentedCredential(projectRoot); err == nil {
		t.Error("idle-expired session: expected rejection")
	}
}

func TestAuthWhoami_RejectsUnknownSessionToken_GH3128(t *testing.T) {
	projectRoot, sp := setupSessionValidationProject(t)
	valid := StartZqkSession(pkgctx.NewSystemContext(), projectRoot, "whoami-session", pkgctx.SystemAccountID, sp)
	flushSessionIndex(projectRoot)

	t.Setenv(zqkenv.APIKey().Name(), "ZQK-999999")
	if out, err := runWhoamiForSessionTest(t); err == nil {
		t.Fatalf("whoami accepted an unknown session token: %s", out)
	}

	t.Setenv(zqkenv.APIKey().Name(), valid)
	if _, err := runWhoamiForSessionTest(t); err != nil {
		t.Fatalf("whoami rejected a valid stored session token: %v", err)
	}
	// whoami writes its formatted record to process stdout, so check the
	// identity that runAuthWhoami passes to the record builder.
	secCtx := resolveWhoamiSecurityContext(projectRoot, context.Background())
	if secCtx == nil || secCtx.AccountID != pkgctx.SystemAccountID {
		t.Fatalf("whoami identity did not report the session account %s", pkgctx.SystemAccountID)
	}
	record := zqksession.ResolveWhoamiRecord(context.Background(), projectRoot, valid, secCtx, sp)
	if record.AccountID != pkgctx.SystemAccountID {
		t.Fatalf("whoami record account = %q, want %s", record.AccountID, pkgctx.SystemAccountID)
	}
	if acct, ok := authcred.ResolveActiveAccountFromEnv(projectRoot); !ok || acct != pkgctx.SystemAccountID {
		t.Fatalf("session identity = (%q, %v), want %s", acct, ok, pkgctx.SystemAccountID)
	}
}

func TestAuthMiddleware_SessionLookupRejectsUnusableSessions_GH3128(t *testing.T) {
	projectRoot, sp := setupSessionValidationProject(t)
	ctx := pkgctx.NewSystemContext()
	valid := StartZqkSession(ctx, projectRoot, "middleware-session", pkgctx.SystemAccountID, sp)
	completed := StartZqkSession(ctx, projectRoot, "middleware-completed", pkgctx.SystemAccountID, sp)
	if err := EndZqkSession(ctx, projectRoot, completed, "completed", pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("end completed session: %v", err)
	}
	archived := StartZqkSession(ctx, projectRoot, "middleware-archived", pkgctx.SystemAccountID, sp)
	if err := EndZqkSession(ctx, projectRoot, archived, "archived", pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("end archived session: %v", err)
	}
	flushSessionIndex(projectRoot)

	cmd := &cobra.Command{Use: "list"}
	cmd.SetContext(context.Background())
	accountID, err := resolveSessionAccountID(context.Background(), cmd, projectRoot, valid)
	if err != nil || accountID != pkgctx.SystemAccountID {
		t.Fatalf("middleware session lookup = (%q, %v), want %s", accountID, err, pkgctx.SystemAccountID)
	}
	accountID, err = resolveSessionAccountID(context.Background(), cmd, projectRoot, valid+"|PER-DEFAULT-AGENT")
	if err != nil || accountID != pkgctx.SystemAccountID+"|PER-DEFAULT-AGENT" {
		t.Fatalf("middleware session lookup with persona suffix = (%q, %v)", accountID, err)
	}

	// Authenticate through the middleware itself while the session is active,
	// then end that same session. A later middleware call must reject it.
	t.Setenv(zqkenv.APIKey().Name(), valid)
	if err := AuthMiddleware(cmd, projectRoot); err != nil {
		t.Fatalf("middleware rejected a valid stored session token: %v", err)
	}

	for name, token := range map[string]string{
		"unknown ZQK session": "ZQK-999999",
		"unknown ZS session":  "ZS-UNKNOWN-SESSION",
		"completed session":   completed,
		"archived session":    archived,
	} {
		if _, err := resolveSessionAccountID(context.Background(), cmd, projectRoot, token); err == nil {
			t.Errorf("middleware session lookup accepted %s", name)
		}
		t.Setenv(zqkenv.APIKey().Name(), token)
		if err := AuthMiddleware(cmd, projectRoot); err == nil {
			t.Errorf("AuthMiddleware accepted %s", name)
		}
	}

	if err := EndZqkSession(ctx, projectRoot, valid, "completed", pkgctx.SystemAccountID, sp); err != nil {
		t.Fatalf("end session after middleware lookup: %v", err)
	}
	flushSessionIndex(projectRoot)
	t.Setenv(zqkenv.APIKey().Name(), valid)
	if _, err := resolveSessionAccountID(context.Background(), cmd, projectRoot, valid); err == nil {
		t.Error("middleware session lookup accepted a session that completed after an earlier successful lookup")
	}
	if err := AuthMiddleware(cmd, projectRoot); err == nil {
		t.Error("AuthMiddleware accepted a session that completed after an earlier successful authentication")
	}

	idle := StartZqkSession(ctx, projectRoot, "middleware-idle", pkgctx.SystemAccountID, sp)
	flushSessionIndex(projectRoot)
	t.Setenv(zqkenv.APIKey().Name(), idle)
	if err := AuthMiddleware(cmd, projectRoot); err != nil {
		t.Fatalf("middleware rejected an active session before idle expiry: %v", err)
	}
	cfgDir := filepath.Join(projectRoot, paths.ConfigDir)
	if err := fileutil.EnsureDir(cfgDir); err != nil {
		t.Fatalf("create config dir: %v", err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(cfgDir, paths.ZqkConfigFileName), []byte("session:\n  idle_timeout: 1ns\n")); err != nil {
		t.Fatalf("write idle timeout: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := resolveSessionAccountID(context.Background(), cmd, projectRoot, idle); err == nil {
		t.Error("middleware session lookup accepted an idle-expired session")
	}
	if err := AuthMiddleware(cmd, projectRoot); err == nil {
		t.Error("AuthMiddleware accepted an idle-expired session")
	}
}
