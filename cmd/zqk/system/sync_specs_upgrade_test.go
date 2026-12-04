package system_test

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/agent"
	"github.com/zqk-os/zqk/cmd/zqk/system"
	"github.com/zqk-os/zqk/pkg/agentonboard"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestSyncSpecsEndToEndUpgrade_OnboardAndCAPStart(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:            "v093_upgrade_e2e",
		SeedSchemaPlane: true,
	})
	root := proj.Root

	// 1. Simulate a v0.9.3 project with stale scheduler_job.yaml lacking cap_heartbeat.
	schedSpecPath := filepath.Join(root, paths.ProcessInternalDir, "objects", "kernel", "scheduler_job.yaml")
	origBytes, err := fileutil.ReadFile(schedSpecPath)
	require.NoError(t, err)
	require.Contains(t, string(origBytes), scheduler.JobTypeCapHeartbeat)

	stale := strings.ReplaceAll(string(origBytes), "        - cap_heartbeat\n", "")
	stale = strings.ReplaceAll(stale, scheduler.JobTypeCapHeartbeat, "")
	require.NotContains(t, stale, scheduler.JobTypeCapHeartbeat)
	require.NoError(t, fileutil.WriteFile(schedSpecPath, []byte(stale), paths.FilePerm600))

	// 2. Run agent-onboard (e.g. `zqk system agent-onboard --vendors claude_code`),
	//    which must automatically refresh project-local .zqk/specs from the embedded archive.
	onboardRes, err := agentonboard.Run(agentonboard.Options{
		ProjectRoot:  root,
		SkipSeat:     true,
		VendorFilter: agentonboard.NormalizeVendorFilter("claude_code"),
	})
	require.NoError(t, err)
	assert.Equal(t, agentonboard.ResultSuccess, onboardRes.Status)
	require.NotNil(t, onboardRes.SpecsSync)
	assert.NotEmpty(t, onboardRes.SpecsSync.Updated)

	refreshed, err := fileutil.ReadFile(schedSpecPath)
	require.NoError(t, err)
	assert.Contains(t, string(refreshed), scheduler.JobTypeCapHeartbeat, "agent-onboard must refresh scheduler_job.yaml")

	// 3. Also verify `zqk system sync-specs --dry-run` now reports all specs up to date.
	syncCmd := system.NewSyncSpecsCmd()
	cli.SetContext(syncCmd, cli.ContextForProjectRoot(root))
	var syncOut bytes.Buffer
	syncCmd.SetOut(&syncOut)
	require.NoError(t, syncCmd.Flags().Set("dry-run", "true"))
	require.NoError(t, syncCmd.RunE(syncCmd, nil))
	assert.Contains(t, syncOut.String(), "up to date")

	// 4. Now `zqk agent cap start` must succeed (exit 0) and create SCH-cap-heartbeat.
	capCmd := agent.NewCAPStartCmd()
	cli.SetContext(capCmd, cli.ContextForProjectRoot(root))
	var out bytes.Buffer
	capCmd.SetOut(&out)
	require.NoError(t, capCmd.Flags().Set("vendor", "claude_code"))
	require.NoError(t, capCmd.Flags().Set("dispatch-mode", "headless"))
	require.NoError(t, capCmd.RunE(capCmd, nil))
	assert.Contains(t, out.String(), "CAP gate started")

	// 5. Verify SCH-cap-heartbeat exists in storage with job_type=cap_heartbeat.
	secCtx := pkgctx.NewSystemSecurityContext()
	obj, err := proj.FileStorage.Read(context.Background(), secCtx, scheduler.CapHeartbeatJobID)
	require.NoError(t, err, "SCH-cap-heartbeat must exist after cap start")
	assert.Equal(t, scheduler.CapHeartbeatJobID, obj[objects.FieldKeyID])
	assert.Equal(t, scheduler.JobTypeCapHeartbeat, obj[objects.FieldKeyJobType])
	assert.Equal(t, true, obj["enabled"])
}
