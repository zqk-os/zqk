package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cli "github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/workflow/whatsnext"
)

func TestCAPStatus_Issue3843_LiveHoldReasonRemediationAndStaleWakeClear(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_status_3843",
		SeedSchemaPlane: true,
	})
	root := proj.Root
	ctx := context.Background()
	sec := pkgctx.NewSystemSecurityContext()
	_, startErr := executeAgentCommand(t, root, proj.FileStorage, "cap", "start")
	require.NoError(t, startErr)

	storage.CreateCASVisible(t, proj.FileStorage, ctx, sec, map[string]any{
		objects.FieldKeyID:     "PRI-3843-001",
		objects.FieldKeyKind:   objects.KindPriorityPlan,
		objects.FieldKeyTitle:  "Plan 3843",
		objects.FieldKeyStatus: objects.ObjectStatusInProgress,
	}, objects.ObjectStatusInProgress)
	whatsnext.EnsureCAPStage(root, "cap_stage_grooming")

	// Write a stale cap_hold_wake.json to verify live evaluation supersedes it once bound.
	stateDir := filepath.Join(root, paths.ProjectDataDir, paths.StateDir)
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	require.NoError(t, fileutil.WriteFile(
		filepath.Join(stateDir, "cap_hold_wake.json"),
		[]byte(`{"stage":"cap_stage_grooming","last_wake_at":"2027-01-01T00:00:00Z","reason":"unbound parent convergence_session"}`),
		paths.FilePerm644,
	))

	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)

	runStatus := func() capStatusPayload {
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(cmd, nil, proc))
		var st capStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &st))
		return st
	}

	// 1. Unbound CVS -> surfaces hold reason + remediation naming convergence_session & related_object_refs.
	stUnbound := runStatus()
	assert.Equal(t, "unbound parent convergence_session", stUnbound.StageHoldReason)
	assert.Contains(t, stUnbound.StageHoldRemediation, "convergence_session")
	assert.Contains(t, stUnbound.StageHoldRemediation, "related_object_refs")
	assert.Contains(t, stUnbound.StageHoldRemediation, "PRI-3843-001")

	// 2. Bind an active convergence_session -> stale unbound reason must disappear.
	storage.CreateCASVisible(t, proj.FileStorage, ctx, sec, map[string]any{
		objects.FieldKeyID:                "CVS-3843-001",
		objects.FieldKeyKind:              objects.KindConvergenceSession,
		objects.FieldKeyTitle:             "Active CAP Session",
		objects.FieldKeyStatus:            objects.ObjectStatusActive,
		objects.FieldKeyRelatedObjectRefs: []string{"PRI-3843-001"},
	}, objects.ObjectStatusActive)
	stBound := runStatus()
	assert.NotEqual(t, "unbound parent convergence_session", stBound.StageHoldReason)
	assert.Contains(t, stBound.StageNote, "SelectCAPInstruction pins stage to cap_stage_grooming")
}
