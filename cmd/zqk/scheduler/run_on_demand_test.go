package scheduler

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestSchedulerRunCmd_ExecutesOnDemandWithoutDaemon(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	t.Setenv(zqkenv.TestRoot().Name(), proj.Root)
	cli.RegisterStorageForProjectRoot(proj.Root, proj.FileStorage)
	t.Cleanup(func() { cli.UnregisterStorageForProjectRoot(proj.Root) })

	marker := filepath.Join(proj.Root, "ran_on_demand.txt")
	ctx := pkgctx.WithPromoteOnCreate(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	jobID := "SCH-ONDEMAND-1"
	require.NoError(t, proj.FileStorage.Create(ctx, secCtx, map[string]any{
		objects.FieldKeyID:            jobID,
		objects.FieldKeyKind:          objects.KindSchedulerJob,
		objects.FieldKeyTitle:         "On-demand job",
		objects.FieldKeyStatus:        "active",
		objects.FieldKeyJobType:       "run_wrapper",
		objects.FieldKeyTriggerType:   "manual",
		objects.FieldKeyCategory:      "manual",
		objects.FieldKeyEnabled:       true,
		objects.FieldKeyCommand:       "sh",
		objects.FieldKeyCommandArgs:   []string{"-c", "echo ok > " + marker},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}))

	cmd := NewTriggerCmd()
	var stdout, stderr bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	cmd.SetArgs([]string{jobID, "--run-now"})
	cmdCtx := pkgctx.WithCommandOutputWriter(pkgctx.NewSystemContext(), &stdout)
	cmd.SetContext(cmdCtx)

	require.NoError(t, cmd.ExecuteContext(cmdCtx))
	require.Contains(t, stdout.String(), "executed on demand")

	data, err := fileutil.ReadFile(marker)
	require.NoError(t, err)
	require.Equal(t, "ok\n", string(data))
}
