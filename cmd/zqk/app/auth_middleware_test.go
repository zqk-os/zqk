package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/cliapp"

	"github.com/zqk-os/zqk/pkg/authcred"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"

	"github.com/spf13/cobra"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
)

func TestAuthMiddleware_Unauthorized(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	projectRoot := t.TempDir()

	err := AuthMiddleware(cmd, projectRoot)
	if err == nil {
		t.Fatalf("expected unauthorized error, got nil")
	}
}

func TestAuthMiddleware_UninitializedKernelHint(t *testing.T) {
	cmd := &cobra.Command{Use: "object"}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	const accID = "ACC-test-token"
	t.Setenv(zqkenv.APIKey().Name(), accID)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	// Empty dir with no .zqk directory
	emptyProjectRoot := t.TempDir()

	err := AuthMiddleware(cmd, emptyProjectRoot)
	if err == nil {
		t.Fatalf("expected error for uninitialized kernel, got nil")
	}
	if !strings.Contains(err.Error(), "kernel not initialized: run") || !strings.Contains(err.Error(), "system init") {
		t.Fatalf("expected fail-closed uninitialized kernel hint, got: %v", err)
	}
}

func TestAuthMiddleware_RejectsUnboundAPIKey(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.APIKey().Name(), "ACC-TEST-AUTH-001")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)

	err := AuthMiddleware(cmd, projectRoot)
	if err == nil {
		t.Fatal("expected reject for unbound ACC without index/role/persona")
	}
}

func TestAuthMiddleware_RejectsNonACCForm(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)

	for _, cred := range []string{"test-api-key", "account:system"} {
		t.Run(cred, func(t *testing.T) {
			cmd := &cobra.Command{Use: "test"}
			t.Setenv(zqkenv.APIKey().Name(), cred)
			err := AuthMiddleware(cmd, projectRoot)
			if err == nil {
				t.Fatal("expected reject for non-ACC id")
			}
			if !strings.Contains(err.Error(), "invalid API key") && !strings.Contains(err.Error(), "ACC-*") && !strings.Contains(err.Error(), "account index missing") {
				t.Fatalf("unexpected err: %v", err)
			}
		})
	}
}

func TestAuthMiddleware_AcceptsIssuedAPIKey(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	const accID = "ACC-TEST-KEY-001"
	testKey := "zqk_test_middleware_probe_key"
	t.Setenv(zqkenv.APIKey().Name(), testKey)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)
	writeBoundAccountFixture(t, projectRoot, accID, []string{"coder_agent"}, "PER-TEST-001")

	dir := filepath.Join(projectRoot, paths.ProcessKeystoreDir)
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	hash := authcred.HashAPIKey(testKey)
	entry := "account_id: " + accID + "\ncredential_hash: " + hash + "\nid: KEY-MW-001\nkey_type: api_key\nrevoked: false\nstatus: active\n"
	if err := fileutil.WriteSecureFile(filepath.Join(dir, "aabbcc.yaml"), []byte(entry)); err != nil {
		t.Fatal(err)
	}

	err := AuthMiddleware(cmd, projectRoot)
	if err != nil {
		t.Fatalf("expected issued key to auth: %v", err)
	}
	sec := pkgctx.GetSecurityContext(cmd.Context())
	if sec == nil || sec.AccountID != accID {
		t.Fatalf("expected account %s, got %#v", accID, sec)
	}
}

func TestAuthMiddleware_IssuedSystemKeyGetsSystemSecurityContext(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	t.Setenv(zqkenv.OSHome().Name(), t.TempDir())
	const testKey = "zqk_test_system_middleware_probe"
	t.Setenv(zqkenv.APIKey().Name(), testKey)
	t.Setenv(zqkenv.Persona().Name(), "PER-SYSTEM-PROBE")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)

	dir := filepath.Join(projectRoot, paths.ProcessKeystoreDir)
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	entry := "account_id: " + pkgctx.SystemAccountID +
		"\ncredential_hash: " + authcred.HashAPIKey(testKey) +
		"\nid: KEY-MW-SYSTEM\nkey_type: api_key\nrevoked: false\nstatus: active\n"
	if err := fileutil.WriteSecureFile(filepath.Join(dir, "system-key.yaml"), []byte(entry)); err != nil {
		t.Fatal(err)
	}

	if err := AuthMiddleware(cmd, projectRoot); err != nil {
		t.Fatalf("expected issued system key to authenticate: %v", err)
	}
	sec := pkgctx.GetSecurityContext(cmd.Context())
	if sec == nil || sec.AccountID != pkgctx.SystemAccountID {
		t.Fatalf("expected system account security context, got %#v", sec)
	}
	if sec.PersonaID != "PER-SYSTEM-PROBE" {
		t.Fatalf("expected persona environment binding, got %#v", sec)
	}
	if len(sec.Roles) != 1 || sec.Roles[0] != "admin" {
		t.Fatalf("expected admin role, got %#v", sec.Roles)
	}
	if !authcred.HasExactPermission(sec, "write:*") || !authcred.HasExactPermission(sec, "delete:*") {
		t.Fatalf("expected system write/delete permissions, got %#v", sec.Permissions)
	}
}

func TestAuthMiddleware_RequiresRoleAndPersona(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	const accID = "ACC-TEST-BOUND-001"
	const testKey = "zqk_ak_bound_role_persona_001"
	t.Setenv(zqkenv.APIKey().Name(), testKey)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)
	writeBoundAccountFixture(t, projectRoot, accID, []string{"coder_agent"}, "PER-TEST-001")
	writeIssuedAPIKeyFixture(t, projectRoot, accID, "KEY-BOUND-001", testKey)

	err := AuthMiddleware(cmd, projectRoot)
	if err != nil {
		t.Fatalf("expected bound account to auth: %v", err)
	}
	sec := pkgctx.GetSecurityContext(cmd.Context())
	if sec == nil || sec.PersonaID != "PER-TEST-001" {
		t.Fatalf("expected persona bound on security context, got %#v", sec)
	}
}

func TestAuthMiddleware_RejectsMissingPersona(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	const accID = "ACC-TEST-UNBOUND-001"
	const testKey = "zqk_ak_unbound_persona_001"
	t.Setenv(zqkenv.APIKey().Name(), testKey)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)
	writeBoundAccountFixture(t, projectRoot, accID, []string{"coder_agent"}, "")
	writeIssuedAPIKeyFixture(t, projectRoot, accID, "KEY-UNBOUND-001", testKey)

	err := AuthMiddleware(cmd, projectRoot)
	if err == nil {
		t.Fatal("expected reject for missing persona")
	}
	if !strings.Contains(err.Error(), "RBAC-ready") {
		t.Fatalf("unexpected err: %v", err)
	}
}

func TestAuthMiddleware_LiveTestRootFallsBackToHomeCredentials(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	credDir := filepath.Join(home, paths.ProjectDataDir)
	if err := fileutil.EnsureDir(credDir); err != nil {
		t.Fatal(err)
	}
	const accID = "ACC-TEST-LIVE-ROOT-001"
	if err := fileutil.WriteSecureFile(filepath.Join(credDir, "credentials"), []byte(accID)); err != nil {
		t.Fatal(err)
	}

	projectRoot := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), projectRoot)
	createSchemas(t, projectRoot)
	writeBoundAccountFixture(t, projectRoot, accID, []string{"coder_agent"}, "PER-TEST-001")

	if err := AuthMiddleware(cmd, projectRoot); err != nil {
		t.Fatalf("expected home credentials when TEST_ROOT is the live project: %v", err)
	}
}

func TestAuthMiddleware_IsolatedTestRootDoesNotUseHome(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	credDir := filepath.Join(home, paths.ProjectDataDir)
	if err := fileutil.EnsureDir(credDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(credDir, "credentials"), []byte("ACC-TEST-ISOLATE-HOME")); err != nil {
		t.Fatal(err)
	}

	projectRoot := t.TempDir()
	isolate := t.TempDir()
	t.Setenv(zqkenv.TestRoot().Name(), isolate)
	createSchemas(t, projectRoot)

	err := AuthMiddleware(cmd, projectRoot)
	if err == nil {
		t.Fatal("expected unauthorized when isolated TEST_ROOT has no credentials")
	}
	if !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("unexpected err: %v", err)
	}
}

func TestAuthMiddleware_Authorized_Credentials(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	credDir := filepath.Join(home, paths.ProjectDataDir)
	if err := fileutil.EnsureDir(credDir); err != nil {
		t.Fatal(err)
	}
	const accID = "ACC-TEST-CRED-001"
	credPath := filepath.Join(credDir, "credentials")
	if err := fileutil.WriteSecureFile(credPath, []byte(accID)); err != nil {
		t.Fatal(err)
	}

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)
	writeBoundAccountFixture(t, projectRoot, accID, []string{"coder_agent"}, "PER-TEST-001")

	err := AuthMiddleware(cmd, projectRoot)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
}

func TestAuthMiddleware_BypassInit(t *testing.T) {
	systemCmd := &cobra.Command{Use: "system"}
	cmd := &cobra.Command{Use: "init"}
	cli.RequireSession(cmd, false)
	systemCmd.AddCommand(cmd)
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	projectRoot := t.TempDir()

	err := AuthMiddleware(cmd, projectRoot)
	if err != nil {
		t.Fatalf("expected no error for bypassed command, got %v", err)
	}
}

func createSchemas(t *testing.T, projectRoot string) {
	t.Helper()
	specsDir := filepath.Join(projectRoot, paths.ProcessInternalObjectSpecsDir, "kernel")
	if err := fileutil.EnsureDir(specsDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(specsDir, "account.yaml"), []byte("schema: account")); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteStandardFile(filepath.Join(specsDir, "role.yaml"), []byte("schema: role")); err != nil {
		t.Fatal(err)
	}
}

func writeIssuedAPIKeyFixture(t *testing.T, projectRoot, accID, keyID, rawKey string) {
	t.Helper()
	dir := filepath.Join(projectRoot, paths.ProcessKeystoreDir)
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	entry := "account_id: " + accID +
		"\ncredential_hash: " + authcred.HashAPIKey(rawKey) +
		"\nid: " + keyID + "\nkey_type: api_key\nrevoked: false\nstatus: active\n"
	if err := fileutil.WriteSecureFile(filepath.Join(dir, keyID+".yaml"), []byte(entry)); err != nil {
		t.Fatal(err)
	}
	authcred.InvalidateKeystore(projectRoot)
}

func writeBoundAccountFixture(t *testing.T, projectRoot, accID string, roles []string, personaRef string) {
	t.Helper()
	accountsDir := filepath.Join(projectRoot, paths.ProcessDir, "accounts")
	if err := fileutil.EnsureDir(accountsDir); err != nil {
		t.Fatal(err)
	}
	hashName := "fixturehash001"
	rolesYAML := ""
	if len(roles) > 0 {
		rolesYAML = "roles:\n"
		for _, r := range roles {
			rolesYAML += "  - " + r + "\n"
		}
	}
	personaYAML := ""
	if personaRef != "" {
		personaYAML = "persona_ref: " + personaRef + "\n"
	}
	body := "id: " + accID + "\nkind: account\n" + rolesYAML + personaYAML
	if err := fileutil.WriteStandardFile(filepath.Join(accountsDir, hashName+".yaml"), []byte(body)); err != nil {
		t.Fatal(err)
	}
	index := `{"mappings":{"` + accID + `":"` + hashName + `"}}`
	if err := fileutil.WriteStandardFile(filepath.Join(accountsDir, ".account.index"), []byte(index)); err != nil {
		t.Fatal(err)
	}
}

// TestAuthMiddleware_NoHardcodedSystemFallback tests REQ-CEF-R2-SEC-HARDCODED-ACC / CRIT-CEF-R2-SEC-HARDCODED-ACC-A.
// Asserts that missing credentials never fallback to system account, and unauthenticated requests fail closed.
func TestAuthMiddleware_NoHardcodedSystemFallback(t *testing.T) {
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(context.Background())
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)

	err := AuthMiddleware(cmd, projectRoot)
	if err == nil {
		t.Fatal("expected unauthorized error when credentials are missing, got nil (fail-closed)")
	}
	if !strings.Contains(err.Error(), "unauthorized") {
		t.Fatalf("expected unauthorized error, got: %v", err)
	}

	// Ensure no SecurityContext was injected with the system account
	sec := pkgctx.GetSecurityContext(cmd.Context())
	if sec != nil && sec.AccountID == pkgctx.SystemAccountID {
		t.Fatalf("security context was unexpectedly set to system account: %#v", sec)
	}
}

func TestAuthMiddleware_ForeignHomeCredentialsFallsBackToLocalSystemAccount(t *testing.T) {
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(context.Background())
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	// Write foreign account to ~/.zqk/credentials
	credDir := filepath.Join(home, paths.ProjectDataDir)
	if err := fileutil.EnsureDir(credDir); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(filepath.Join(credDir, paths.CredentialsFile), []byte("ACC-FOREIGN-STUDIO-ID\n")); err != nil {
		t.Fatal(err)
	}

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)

	// In project, write ACC-SYSTEM into account index
	accountsDir := filepath.Join(projectRoot, paths.ProcessDir, "accounts")
	if err := fileutil.EnsureDir(accountsDir); err != nil {
		t.Fatal(err)
	}
	hashName := "systemhash001"
	body := "id: ACC-SYSTEM\nkind: account\nusername: system\nstatus: active\n"
	if err := fileutil.WriteStandardFile(filepath.Join(accountsDir, hashName+".yaml"), []byte(body)); err != nil {
		t.Fatal(err)
	}
	index := `{"mappings":{"ACC-SYSTEM":"` + hashName + `"}}`
	if err := fileutil.WriteStandardFile(filepath.Join(accountsDir, ".account.index"), []byte(index)); err != nil {
		t.Fatal(err)
	}

	err := AuthMiddleware(cmd, projectRoot)
	if err != nil {
		t.Fatalf("expected foreign home credentials to fall back to local system account, got: %v", err)
	}

	sec := pkgctx.GetSecurityContext(cmd.Context())
	if sec == nil || sec.AccountID != pkgctx.SystemAccountID {
		t.Fatalf("expected system account security context, got %#v", sec)
	}

	// Verify self-healed project-local credentials file was written as a signed envelope
	localCred := paths.CredentialsPath(projectRoot)
	if !fileutil.Exists(localCred) {
		t.Fatalf("expected project-local credentials file to be written at %s", localCred)
	}
	rawToken := authcred.ReadCredentialToken(localCred)
	if !authcred.IsSignedCredentialEnvelope(rawToken) {
		t.Fatalf("expected local credentials to be a signed envelope, got %q", rawToken)
	}
	token, verified, resolveErr := authcred.ResolveFileCredential(localCred, projectRoot)
	if resolveErr != nil || !verified || token != pkgctx.SystemAccountID {
		t.Fatalf("expected verified local credentials for %s, got (%q, verified=%v, err=%v)", pkgctx.SystemAccountID, token, verified, resolveErr)
	}
}

func TestAuthMiddleware_RejectsTamperedLocalCredentials(t *testing.T) {
	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(context.Background())
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)

	// Provision signed credentials first (creates out-of-tree signing key)
	localCred := paths.CredentialsPath(projectRoot)
	if err := authcred.WriteSignedCredential(localCred, projectRoot, pkgctx.SystemAccountID, 0); err != nil {
		t.Fatalf("WriteSignedCredential failed: %v", err)
	}

	// Valid signed credentials succeed
	if err := AuthMiddleware(cmd, projectRoot); err != nil {
		t.Fatalf("expected valid signed credentials to pass AuthMiddleware, got: %v", err)
	}

	// Out-of-band rewrite `echo ACC-SYSTEM > .zqk/credentials` must fail closed
	if err := fileutil.WriteSecureFile(localCred, []byte(pkgctx.SystemAccountID+"\n")); err != nil {
		t.Fatalf("overwrite credentials failed: %v", err)
	}
	if err := AuthMiddleware(cmd, projectRoot); err == nil {
		t.Fatalf("expected AuthMiddleware to reject unsigned local credentials when signing key is active")
	}
}

func TestAuthMiddleware_NoTestArgBypassInNonTestMode(t *testing.T) {
	cmd := &cobra.Command{Use: "test"}
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	origArgs := os.Args
	t.Cleanup(func() { os.Args = origArgs })
	os.Args = append([]string{"bin/zqk"}, "-test.dummy")

	projectRoot := t.TempDir()
	err := AuthMiddleware(cmd, projectRoot)
	if err == nil {
		t.Fatalf("expected unauthorized error when passing -test.dummy without credentials, got nil (auth bypass detected!)")
	}
}

func TestAuthMiddleware_RejectsBareAccountIDInAPIKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)
	const boundAcc = "ACC-TEST-BOUND-BARE-001"
	writeBoundAccountFixture(t, projectRoot, boundAcc, []string{"coder_agent"}, "PER-TEST-001")

	for _, bare := range []string{pkgctx.SystemAccountID, boundAcc, pkgctx.SystemAccountID + "|PER-CUSTOM"} {
		t.Run(bare, func(t *testing.T) {
			cmd := &cobra.Command{Use: "status"}
			cmd.SetContext(context.Background())
			t.Setenv(zqkenv.APIKey().Name(), bare)

			err := AuthMiddleware(cmd, projectRoot)
			if err == nil {
				t.Fatalf("F-SEC-003: bare account ID %q in ZQK_API_KEY must be rejected fail-closed", bare)
			}
			if sec := pkgctx.GetSecurityContext(cmd.Context()); sec != nil {
				t.Fatalf("security context must not be set on rejected bare account ID: %+v", sec)
			}
		})
	}
}

func TestAuthMiddleware_UnrecognizedSessionTokenDoesNotFallbackToPersistedSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)

	// Write a persisted session file pointing to a valid session ID in storage or state.
	sessionStatePath := paths.SessionStatePath(projectRoot)
	if err := fileutil.EnsureDir(filepath.Dir(sessionStatePath)); err != nil {
		t.Fatal(err)
	}
	if err := fileutil.WriteSecureFile(sessionStatePath, []byte("ZS-persisted-valid-session\n")); err != nil {
		t.Fatal(err)
	}
	// Also write a session YAML so if fallback reads it, it would resolve ACC-SYSTEM!
	sessionsDir := filepath.Join(projectRoot, paths.ProcessDir, "zqk_sessions")
	if err := fileutil.EnsureDir(sessionsDir); err != nil {
		t.Fatal(err)
	}
	sessYAML := "id: ZS-persisted-valid-session\nkind: zqk_session\naccount_id: ACC-SYSTEM\nstatus: active\n"
	if err := fileutil.WriteStandardFile(filepath.Join(sessionsDir, "ZS-persisted-valid-session.yaml"), []byte(sessYAML)); err != nil {
		t.Fatal(err)
	}

	cmd := &cobra.Command{Use: "status"}
	cmd.SetContext(context.Background())
	t.Setenv(zqkenv.APIKey().Name(), "ZS-unrecognized-forged-token")

	err := AuthMiddleware(cmd, projectRoot)
	if err == nil {
		t.Fatal("F-SEC-003: unrecognized session token must fail closed and never fall back to ReadPersistedSessionID")
	}
}

func TestAuthMiddleware_RejectsBypassEnvVarsOutsideTestingMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.TestRoot().Name(), "")

	projectRoot := t.TempDir()
	createSchemas(t, projectRoot)

	cases := []struct {
		name string
		envK string
		envV string
		arg0 string
	}{
		{name: "ZQK_TEST_BYPASS_AUTH", envK: zqkenv.TestBypassAuth().Name(), envV: "1"},
		{name: "ZQK_DEV_CODEGEN", envK: zqkenv.DevCodegen().Name(), envV: "1"},
		{name: "ZQK_CODEGEN", envK: zqkenv.Codegen().Name(), envV: "1"},
		{name: "dot_test_argv0", envK: zqkenv.TestBypassAuth().Name(), envV: "", arg0: "/tmp/evil.test"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
			t.Setenv(zqkenv.DevCodegen().Name(), "0")
			t.Setenv(zqkenv.Codegen().Name(), "0")
			if tc.envK != "" {
				t.Setenv(tc.envK, tc.envV)
			}
			if tc.arg0 != "" {
				origArgs := os.Args
				t.Cleanup(func() { os.Args = origArgs })
				os.Args = []string{tc.arg0, "status"}
			}

			cmd := &cobra.Command{Use: "status"}
			cmd.SetContext(context.Background())
			if err := authMiddleware(cmd, projectRoot, false); err == nil {
				t.Fatalf("F-SEC-003: %s must not bypass auth outside testing.Testing()", tc.name)
			}
			if sec := pkgctx.GetSecurityContext(cmd.Context()); sec != nil {
				t.Fatalf("F-SEC-003: security context must remain nil on denied bypass: %+v", sec)
			}
		})
	}

	// Codegen env vars remain allowed strictly on explicit codegen commands (so `make codegen` works).
	t.Run("ZQK_DEV_CODEGEN_allows_codegen_command", func(t *testing.T) {
		t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
		t.Setenv(zqkenv.DevCodegen().Name(), "1")
		systemCmd := &cobra.Command{Use: "system"}
		codegenCmd := &cobra.Command{Use: "generate-command-builders"}
		systemCmd.AddCommand(codegenCmd)
		codegenCmd.SetContext(context.Background())
		if err := authMiddleware(codegenCmd, projectRoot, false); err != nil {
			t.Fatalf("expected ZQK_DEV_CODEGEN=1 to allow system generate-command-builders: %v", err)
		}
	})
}
