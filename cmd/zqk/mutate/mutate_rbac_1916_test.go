package mutate

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	clictx "github.com/zqk-os/zqk/pkg/cliapp/context"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestMutateCmd_Issue1916_RequiresStorageAndSession(t *testing.T) {
	cmd := NewMutateCmd()
	assert.Equal(t, "true", cmd.Annotations[cli.AnnRequiresStorage], "zqk mutate must require storage")
	assert.Equal(t, "true", cmd.Annotations[cli.AnnRequiresSession], "zqk mutate must require session so root auth middleware loads .zqk/credentials RBAC")
	assert.False(t, cli.SessionOptional(cmd), "zqk mutate must not opt out of session auth")
}

func TestMutateCmd_Issue1916_ViewerAccountDeniedUpsert(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, nil)

	viewerSec := &pkgctx.SecurityContext{
		AccountID:   "ACC-VIEWER-001",
		Roles:       []string{"viewer"},
		Permissions: []string{"read:*"},
	}

	cmd := NewMutateCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	cmd.SetContext(pkgctx.WithSecurityContext(context.Background(), viewerSec))

	cliCtx := &cli.Context{
		Context: &clictx.Context{
			ProjectRoot: proj.Root,
		},
	}
	cli.SetContext(cmd, cliCtx)

	script := "BEGIN; UPSERT backlog_item { id:'BLI-VIEWER-WRITE-001', title:'viewer wrote this', goal_refs: ['GOAL-VIEWER-001'] }; COMMIT;"
	cmd.SetArgs([]string{script})

	err := cmd.Execute()
	require.Error(t, err, "viewer account must be denied from committing UPSERT via zqk mutate")
	assert.Contains(t, err.Error(), "permission denied")

	// Verify zero object was persisted in storage.
	sysSec := pkgctx.NewSystemSecurityContext()
	obj, readErr := proj.FileStorage.Read(context.Background(), sysSec, "BLI-VIEWER-WRITE-001")
	assert.Error(t, readErr, "unauthorized object must not exist in storage")
	assert.Nil(t, obj)
}

func TestNormalizeTimestampFieldsForPersistence_Issue1916(t *testing.T) {
	ts := time.Date(2026, 12, 6, 5, 47, 12, 0, time.UTC)
	ptrTs := ts.Add(time.Minute)
	data := map[string]any{
		"created_at": ts,
		"updated_at": &ptrTs,
		"title":      "unchanged",
	}
	normalizeTimestampFieldsForPersistence(data)
	assert.Equal(t, "2026-12-06T05:47:12Z", data["created_at"])
	assert.Equal(t, "2026-12-06T05:48:12Z", data["updated_at"])
	assert.Equal(t, "unchanged", data["title"])
}
