package app

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

const (
	seat3128AccountA = "ACC-AGENT-WORKER-A"
	seat3128AccountB = "ACC-AGENT-WORKER-B"
	seat3128KeyA     = "zqk_ak_second_host_fixture_3128_a"
	seat3128KeyB     = "zqk_ak_second_host_fixture_3128_b"
)

func writeIssuedSeatEntry(t *testing.T, projectRoot, keyID, accountID, rawKey string, revoked bool) {
	t.Helper()
	dir := filepath.Join(projectRoot, paths.ProjectDataDir, "process", "keystore_entries")
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	revokedValue := "false"
	if revoked {
		revokedValue = "true"
	}
	body := "id: " + keyID +
		"\nkind: keystore_entry" +
		"\naccount_id: " + accountID +
		"\nkey_type: api_key" +
		"\ncredential_hash: " + authcred.HashAPIKey(rawKey) +
		"\nrevoked: " + revokedValue +
		"\nstatus: active\n"
	if err := fileutil.WriteSecureFile(filepath.Join(dir, keyID+".yaml"), []byte(body)); err != nil {
		t.Fatal(err)
	}
	authcred.InvalidateKeystore(projectRoot)
}

func writeSeatRole(t *testing.T, projectRoot string, permissions []string) {
	t.Helper()
	dir := paths.RolesDirPath(projectRoot)
	if err := fileutil.EnsureDir(dir); err != nil {
		t.Fatal(err)
	}
	body := "id: ROL-AGENT-SEAT\nkind: role\nname: agent_seat\nslug: agent_seat\nstatus: active\npermissions:\n"
	for _, p := range permissions {
		body += "  - \"" + p + "\"\n"
	}
	if err := fileutil.WriteStandardFile(filepath.Join(dir, "rol-agent-seat.yaml"), []byte(body)); err != nil {
		t.Fatal(err)
	}
	index := `{"mappings":{"ROL-AGENT-SEAT":"rol-agent-seat"}}`
	if err := fileutil.WriteStandardFile(filepath.Join(dir, ".role.index"), []byte(index)); err != nil {
		t.Fatal(err)
	}
}

// setupSecondHostSeatProject creates a project whose shared credentials were signed
// by the owner host, two persona-less seat accounts, and issued seat keys stored
// where `zqk keystore issue` writes them. It then switches HOME to a second host
// that has no signing key.
func setupSecondHostSeatProject(t *testing.T, seatPermissions []string) string {
	t.Helper()
	ownerHome := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), ownerHome)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.AgentID().Name(), "")
	t.Setenv(zqkenv.Persona().Name(), "")
	t.Setenv(zqkenv.SessionID().Name(), "")

	projectRoot := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	createSchemas(t, projectRoot)
	if err := authcred.WriteSignedCredential(paths.CredentialsPath(projectRoot), projectRoot, pkgctx.SystemAccountID, 0); err != nil {
		t.Fatal(err)
	}

	accountsDir := filepath.Join(projectRoot, paths.ProcessDir, "accounts")
	if err := fileutil.EnsureDir(accountsDir); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]string{"seat-a": seat3128AccountA, "seat-b": seat3128AccountB} {
		body := "id: " + id + "\nkind: account\nstatus: active\nroles:\n  - ROL-AGENT-SEAT\n"
		if err := fileutil.WriteStandardFile(filepath.Join(accountsDir, name+".yaml"), []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	index := `{"mappings":{"` + seat3128AccountA + `":"seat-a","` + seat3128AccountB + `":"seat-b"}}`
	if err := fileutil.WriteStandardFile(filepath.Join(accountsDir, ".account.index"), []byte(index)); err != nil {
		t.Fatal(err)
	}
	writeSeatRole(t, projectRoot, seatPermissions)
	writeIssuedSeatEntry(t, projectRoot, "KEY-SEAT-A", seat3128AccountA, seat3128KeyA, false)
	writeIssuedSeatEntry(t, projectRoot, "KEY-SEAT-B", seat3128AccountB, seat3128KeyB, false)

	secondHome := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), secondHome)
	if authcred.HasCredentialSigningKey() {
		t.Fatal("second host fixture must not have a signing key")
	}
	return projectRoot
}

func TestAuthMiddleware_SecondHostSeatKeyWithoutSigningKey_GH3128(t *testing.T) {
	projectRoot := setupSecondHostSeatProject(t, []string{"read:*", "write:agent_feed", "write:backlog_item"})

	cmd := &cobra.Command{Use: "pending"}
	cmd.SetContext(context.Background())
	err := AuthMiddleware(cmd, projectRoot)
	if err == nil {
		t.Fatal("second host without a seat key must fail closed")
	}
	for _, want := range []string{"out-of-tree signing key unavailable", "per-seat API key", "can no longer verify it"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error missing %q: %v", want, err)
		}
	}

	t.Setenv(zqkenv.APIKey().Name(), seat3128KeyA)
	cmd = &cobra.Command{Use: "pending"}
	cmd.SetContext(context.Background())
	if err := AuthMiddleware(cmd, projectRoot); err != nil {
		t.Fatalf("seat key on second host: %v", err)
	}
	sec := pkgctx.GetSecurityContext(cmd.Context())
	if sec == nil || sec.AccountID != seat3128AccountA {
		t.Fatalf("security context = %#v, want %s", sec, seat3128AccountA)
	}
	if !slices.Equal(sec.Roles, []string{"ROL-AGENT-SEAT"}) || slices.Contains(sec.Roles, "admin") {
		t.Fatalf("seat roles = %v, want [ROL-AGENT-SEAT]", sec.Roles)
	}
	for _, perm := range sec.Permissions {
		if perm == "*" || perm == "write:*" || perm == "admin" {
			t.Fatalf("seat received administrative permission %q", perm)
		}
	}

	if acct, ok := authcred.ResolveActiveAccountFromEnv(projectRoot); !ok || acct != seat3128AccountA {
		t.Fatalf("whoami/attestation/hook identity = (%q, %v), want %s", acct, ok, seat3128AccountA)
	}
	whoami := resolveWhoamiSecurityContext(projectRoot, context.Background())
	if whoami == nil || whoami.AccountID != seat3128AccountA {
		t.Fatalf("whoami identity = %#v, want %s", whoami, seat3128AccountA)
	}

	t.Setenv(zqkenv.APIKey().Name(), seat3128KeyB)
	cmd = &cobra.Command{Use: "pending"}
	cmd.SetContext(context.Background())
	if err := AuthMiddleware(cmd, projectRoot); err != nil {
		t.Fatalf("second seat key: %v", err)
	}
	if sec := pkgctx.GetSecurityContext(cmd.Context()); sec == nil || sec.AccountID != seat3128AccountB {
		t.Fatalf("second seat context = %#v, want %s", sec, seat3128AccountB)
	}

	writeIssuedSeatEntry(t, projectRoot, "KEY-SEAT-A", seat3128AccountA, seat3128KeyA, true)
	t.Setenv(zqkenv.APIKey().Name(), seat3128KeyA)
	cmd = &cobra.Command{Use: "pending"}
	cmd.SetContext(context.Background())
	if err := AuthMiddleware(cmd, projectRoot); err == nil {
		t.Fatal("revoked seat key must be rejected")
	}
	t.Setenv(zqkenv.APIKey().Name(), seat3128KeyB)
	cmd = &cobra.Command{Use: "pending"}
	cmd.SetContext(context.Background())
	if err := AuthMiddleware(cmd, projectRoot); err != nil {
		t.Fatalf("revoking seat A must leave seat B valid: %v", err)
	}

	t.Setenv(zqkenv.APIKey().Name(), "zqk_ak_second_host_fixture_3128_unknown")
	cmd = &cobra.Command{Use: "pending"}
	cmd.SetContext(context.Background())
	if err := AuthMiddleware(cmd, projectRoot); err == nil {
		t.Fatal("unknown key must fail closed")
	}

	if authcred.HasCredentialSigningKey() {
		t.Fatal("seat authentication must not create a signing key on the second host")
	}
}

func TestResolveSecurityContext_PersonaLessSeatDoesNotGainAdmin_GH3128(t *testing.T) {
	projectRoot := setupSecondHostSeatProject(t, []string{"read:*", "write:*"})
	if _, err := resolveSecurityContext(projectRoot, seat3128AccountA); err == nil {
		t.Fatal("persona-less seat whose role grants write:* must not authenticate through the seat exception")
	}

	if personaLessAgentSeatAllowed([]string{"ROL-AGENT-SEAT", "admin"}, []string{"read:*"}, nil) {
		t.Fatal("seat account with an admin role must not use the persona-less exception")
	}
	if personaLessAgentSeatAllowed([]string{"developer"}, []string{"read:*"}, nil) {
		t.Fatal("persona-less account without the seat role must still require a persona")
	}
	if personaLessAgentSeatAllowed([]string{"ROL-AGENT-SEAT"}, []string{"read:*"}, []string{"*"}) {
		t.Fatal("account-level wildcard permission must not use the persona-less exception")
	}
}
