package app

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/authcred"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func setupDelegationAuthFixture(t *testing.T) (projectRoot, viewerAcc string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.MCPAccountID().Name(), "")
	t.Setenv(zqkenv.MCPDelegationToken().Name(), "")
	t.Setenv(zqkenv.Persona().Name(), "")

	projectRoot = t.TempDir()
	createSchemas(t, projectRoot)
	require.NoError(t, authcred.WriteSignedCredential(paths.CredentialsPath(projectRoot), projectRoot, pkgctx.SystemAccountID, 0))

	rolesDir := paths.RolesDirPath(projectRoot)
	require.NoError(t, fileutil.EnsureDir(rolesDir))
	roleYAML := "id: ROL-VIEWER\nkind: role\nname: viewer\nslug: viewer\nstatus: active\npermissions:\n  - \"read:*\"\n"
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(rolesDir, "rol-viewer.yaml"), []byte(roleYAML)))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(rolesDir, ".role.index"), []byte(`{"mappings":{"ROL-VIEWER":"rol-viewer"}}`)))

	viewerAcc = "ACC-DELEG-VIEWER"
	accountsDir := paths.AccountsDirPath(projectRoot)
	require.NoError(t, fileutil.EnsureDir(accountsDir))
	accYAML := "id: " + viewerAcc + "\nkind: account\nstatus: active\nrevoked: false\npersona_ref: PER-VIEWER\nroles:\n  - ROL-VIEWER\n"
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(accountsDir, "viewer.yaml"), []byte(accYAML)))
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(accountsDir, ".account.index"), []byte(`{"mappings":{"`+viewerAcc+`":"viewer"}}`)))
	return projectRoot, viewerAcc
}

func TestAuthMiddleware_MCPDelegationBinding(t *testing.T) {
	projectRoot, viewerAcc := setupDelegationAuthFixture(t)

	t.Run("honors_in_process_security_context_without_host_elevation", func(t *testing.T) {
		cmd := &cobra.Command{Use: "status"}
		bound := &pkgctx.SecurityContext{
			AccountID:   viewerAcc,
			Roles:       []string{"ROL-VIEWER"},
			Permissions: []string{"read:*"},
			PersonaID:   "PER-VIEWER",
		}
		cmd.SetContext(pkgctx.WithDelegatedSecurityContext(context.Background(), bound))
		require.NoError(t, AuthMiddleware(cmd, projectRoot))
		got := pkgctx.GetSecurityContext(cmd.Context())
		require.NotNil(t, got)
		assert.Equal(t, viewerAcc, got.AccountID)
		assert.Equal(t, []string{"ROL-VIEWER"}, got.Roles)
	})

	t.Run("ambient_system_context_without_delegation_marker_does_not_bypass_auth", func(t *testing.T) {
		t.Setenv(zqkenv.MCPAccountID().Name(), pkgctx.SystemAccountID)
		t.Setenv(zqkenv.MCPDelegationToken().Name(), "")
		cmd := &cobra.Command{Use: "status"}
		cmd.SetContext(pkgctx.NewSystemContext())
		err := AuthMiddleware(cmd, projectRoot)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unauthorized")
	})

	t.Run("verifies_signed_delegation_token_and_loads_authoritative_cas_rbac", func(t *testing.T) {
		tok, err := authcred.SignMCPDelegationToken(projectRoot, &pkgctx.SecurityContext{
			AccountID:   viewerAcc,
			Roles:       []string{"admin"}, // middleware must still derive authoritative CAS roles
			Permissions: []string{"write:*"},
			PersonaID:   "PER-VIEWER",
		}, 100, authcred.DefaultMCPDelegationTTL)
		require.NoError(t, err)

		t.Setenv(zqkenv.MCPAccountID().Name(), viewerAcc)
		t.Setenv(zqkenv.MCPDelegationToken().Name(), tok)
		cmd := &cobra.Command{Use: "status"}
		cmd.SetContext(context.Background())
		require.NoError(t, AuthMiddleware(cmd, projectRoot))

		got := pkgctx.GetSecurityContext(cmd.Context())
		require.NotNil(t, got)
		assert.Equal(t, viewerAcc, got.AccountID)
		assert.Equal(t, []string{"ROL-VIEWER"}, got.Roles)
		assert.Equal(t, []string{"read:*"}, got.Permissions)
	})

	t.Run("rejects_bare_mcp_account_id_without_delegation_token", func(t *testing.T) {
		t.Setenv(zqkenv.MCPAccountID().Name(), pkgctx.SystemAccountID)
		t.Setenv(zqkenv.MCPDelegationToken().Name(), "")
		cmd := &cobra.Command{Use: "status"}
		cmd.SetContext(context.Background())
		err := AuthMiddleware(cmd, projectRoot)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unauthorized")
		assert.Nil(t, pkgctx.GetSecurityContext(cmd.Context()))
	})

	t.Run("rejects_mismatched_and_tampered_delegation_token", func(t *testing.T) {
		tok, err := authcred.SignMCPDelegationToken(projectRoot, &pkgctx.SecurityContext{
			AccountID: viewerAcc,
			Roles:     []string{"ROL-VIEWER"},
			PersonaID: "PER-VIEWER",
		}, 100, authcred.DefaultMCPDelegationTTL)
		require.NoError(t, err)

		t.Setenv(zqkenv.MCPAccountID().Name(), pkgctx.SystemAccountID)
		t.Setenv(zqkenv.MCPDelegationToken().Name(), tok)
		cmd := &cobra.Command{Use: "status"}
		cmd.SetContext(context.Background())
		require.Error(t, AuthMiddleware(cmd, projectRoot))

		t.Setenv(zqkenv.MCPAccountID().Name(), viewerAcc)
		t.Setenv(zqkenv.MCPDelegationToken().Name(), tok+"x")
		cmd2 := &cobra.Command{Use: "status"}
		cmd2.SetContext(context.Background())
		require.Error(t, AuthMiddleware(cmd2, projectRoot))
	})
}
