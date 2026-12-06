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

	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/community"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestCAPStatus_Issue1861_SurfacesStageHoldReason(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "cap_status_1861",
		SeedSchemaPlane: true,
	})
	root := proj.Root

	stateDir := filepath.Join(root, paths.ProjectDataDir, "state")
	require.NoError(t, fileutil.MkdirAll(stateDir, paths.DirPerm755))
	hbPath := filepath.Join(stateDir, community.CAPHeartbeatLastFileName)
	hbPayload := `{"outcome":"dispatched","stage":"cap_stage_review","stage_hold_reason":"review result missing (write .zqk/state/cap_review_result.json)"}` + "\n"
	require.NoError(t, fileutil.WriteFile(hbPath, []byte(hbPayload), paths.FilePerm644))

	seedCmd := &cobra.Command{}
	cli.SetContext(seedCmd, cli.ContextForProjectRoot(root))
	proc, err := cli.NewProcessor(seedCmd)
	require.NoError(t, err)

	// JSON output must surface stage_hold_reason at top level.
	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatJSON))
		require.NoError(t, runCAPStatus(cmd, nil, proc))

		var st capStatusPayload
		require.NoError(t, json.Unmarshal(out.Bytes(), &st))
		assert.Contains(t, st.StageHoldReason, "cap_review_result.json")
	}

	// Text output must surface stage_hold_reason clearly.
	{
		cmd := NewCAPStatusCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		require.NoError(t, cmd.Flags().Set(capFlagFormat, capFormatText))
		require.NoError(t, runCAPStatus(cmd, nil, proc))

		assert.Contains(t, out.String(), "stage_hold_reason: review result missing")
	}

	_ = context.Background()
}
