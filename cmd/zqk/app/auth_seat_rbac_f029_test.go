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
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestAuthMiddleware_AgentIDSeatEnforcesRoleAndAttribution_F029(t *testing.T) {
	home := t.TempDir()
	t.Setenv(zqkenv.OSHome().Name(), home)
	t.Setenv(zqkenv.TestBypassAuth().Name(), "0")
	t.Setenv(zqkenv.TestRoot().Name(), "")
	t.Setenv(zqkenv.APIKey().Name(), "")
	t.Setenv(zqkenv.AccountID().Name(), "")
	t.Setenv(zqkenv.Persona().Name(), "")
	t.Setenv(zqkenv.SessionID().Name(), "")

	projectRoot := t.TempDir()
	t.Setenv(zqkenv.ProjectRoot().Name(), projectRoot)
	createSchemas(t, projectRoot)

	// Host credentials are signed for ACC-SYSTEM.
	require.NoError(t, authcred.WriteSignedCredential(paths.CredentialsPath(projectRoot), projectRoot, pkgctx.SystemAccountID, 0))

	// Register ACC-AGENT-ZEN-MASTER with ROL-AGENT-SEAT (read:*, write:backlog_item, NO write:goal).
	accountsDir := filepath.Join(projectRoot, paths.ProcessDir, "accounts")
	require.NoError(t, fileutil.EnsureDir(accountsDir))
	seatID := "ACC-AGENT-ZEN-MASTER"
	seatBody := "id: " + seatID + "\nkind: account\nstatus: active\nroles:\n  - ROL-AGENT-SEAT\n"
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(accountsDir, "zen-master.yaml"), []byte(seatBody)))
	index := `{"mappings":{"` + seatID + `":"zen-master"}}`
	require.NoError(t, fileutil.WriteStandardFile(filepath.Join(accountsDir, ".account.index"), []byte(index)))

	writeSeatRole(t, projectRoot, []string{"read:*", "write:backlog_item"})

	// Set ZQK_AGENT_ID=zen-master without ZQK_API_KEY.
	t.Setenv(zqkenv.AgentID().Name(), "zen-master")

	cmd := &cobra.Command{Use: "new"}
	cmd.SetContext(context.Background())
	require.NoError(t, AuthMiddleware(cmd, projectRoot))

	secCtx := pkgctx.GetSecurityContext(cmd.Context())
	require.NotNil(t, secCtx)
	assert.Equal(t, seatID, secCtx.AccountID)
	assert.Equal(t, []string{"ROL-AGENT-SEAT"}, secCtx.Roles)

	// write:goal must be denied fail-closed.
	assert.ErrorIs(t, storage.CheckPermission(secCtx, "write", objects.KindGoal), storage.ErrPermissionDenied)
	// write:backlog_item must be allowed, and metadata attribution must record ACC-AGENT-ZEN-MASTER.
	assert.NoError(t, storage.CheckPermission(secCtx, "write", objects.KindBacklogItem))

	obj := map[string]any{
		objects.FieldKeyID:    "BLI-F029-ATTR",
		objects.FieldKeyKind:  objects.KindBacklogItem,
		objects.FieldKeyTitle: "Attribution check",
	}
	storage.EnsureObjectMetadata(context.Background(), obj, secCtx, true, nil)
	assert.Equal(t, seatID, obj[objects.FieldKeyCreatedBy])
	assert.Equal(t, seatID, obj[objects.FieldKeyUpdatedBy])
}
