package workflow

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	caspkg "github.com/zqk-os/zqk/pkg/storage/cas"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

func TestCoachCmd_FreshProjectRaisesKernelConditions_Issue3682(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
		Kind:            "coach-3682",
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	seedIssue3682Kernel(t, proj)

	cmd := NewCoachCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	initTestCmdContext(t, cmd, proj.Root, proj.FileStorage)
	require.NoError(t, cmd.Flags().Set("format", "json"))
	require.NoError(t, cmd.Execute())

	out := strings.ToLower(buf.String())
	for _, want := range []string{"ask-3682-nobody", "unwritten", "host export", "goal-3682-parked", "interim", "mil-3682-nodate", "no date"} {
		require.Contains(t, out, want, "coach output: %s", buf.String())
	}
}

func seedIssue3682Kernel(t *testing.T, proj testkit.IsolatedTempProject) {
	t.Helper()
	ctx := pkgctx.NewSystemContext()
	sec := pkgctx.NewSystemSecurityContext()
	objs := []map[string]any{
		{
			objects.FieldKeyID:           "ASK-3682-NOBODY",
			objects.FieldKeyKind:         objects.KindAgentSkill,
			objects.FieldKeyTitle:        "Core Skillset for Nobody Equipped",
			objects.FieldKeyDescription:  "Core operational skill set for Nobody Equipped.",
			objects.FieldKeyStatus:       objects.ObjectStatusApproved,
			objects.FieldKeyProvider:     "zqk",
			objects.FieldKeyInstructions: "TODO: Add instructions here.",
			objects.FieldKeyNamespaceID:  "zqk:kernel",
		},
		{
			objects.FieldKeyID:          "GOAL-3682-PARKED",
			objects.FieldKeyKind:        objects.KindGoal,
			objects.FieldKeyTitle:       "Parked goal",
			objects.FieldKeyDescription: "Parked goal description",
			objects.FieldKeyStatus:      objects.ObjectStatusOriginated,
			objects.FieldKeyNamespaceID: "zqk:project_mgmt",
		},
		{
			objects.FieldKeyID:          "MIL-3682-NODATE",
			objects.FieldKeyKind:        objects.KindMilestone,
			objects.FieldKeyTitle:       "No date",
			objects.FieldKeyDescription: "Milestone without a date",
			objects.FieldKeyStatus:      objects.ObjectStatusOriginated,
			objects.FieldKeyNamespaceID: "zqk:project_mgmt",
		},
	}
	for _, obj := range objs {
		require.NoError(t, proj.FileStorage.Create(ctx, sec, obj))
	}
	indexQueue := caspkg.GetListingIndexWriteQueueForProjectRoot(proj.Root)
	require.NoError(t, indexQueue.FlushKind(objects.KindAgentSkill, 2*time.Second))
	require.NoError(t, indexQueue.FlushKind(objects.KindGoal, 2*time.Second))
	require.NoError(t, indexQueue.FlushKind(objects.KindMilestone, 2*time.Second))
}

func TestCoachCmd_UpdateTipsFallsBackToKernelConditions_Issue3682(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
		Kind:            "coach-3682-update",
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	seedIssue3682Kernel(t, proj)
	seedCoachUpdateSummaryState(t, proj)

	cmd := NewCoachCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	initTestCmdContext(t, cmd, proj.Root, proj.FileStorage)
	require.NoError(t, cmd.Flags().Set("format", "json"))
	require.NoError(t, cmd.Flags().Set("update-tips", "true"))
	require.NoError(t, cmd.Execute())
	require.Contains(t, strings.ToLower(buf.String()), "ask-3682-nobody")
}

func seedCoachUpdateSummaryState(t *testing.T, proj testkit.IsolatedTempProject) {
	t.Helper()
	ctx := pkgctx.NewSystemContext()
	sec := pkgctx.NewSystemSecurityContext()
	require.NoError(t, proj.FileStorage.Create(ctx, sec, map[string]any{
		objects.FieldKeyID:          "PRI-3682-ACTIVE",
		objects.FieldKeyKind:        objects.KindPriorityPlan,
		objects.FieldKeyTitle:       "Active plan",
		objects.FieldKeyDescription: "Active plan with no ready work",
		objects.FieldKeyStatus:      objects.ObjectStatusActive,
		objects.FieldKeyNamespaceID: "zqk:project_mgmt",
	}))
	pidDir := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SchedulerSubdir)
	require.NoError(t, fileutil.EnsureDir(pidDir))
	require.NoError(t, fileutil.WriteFile(filepath.Join(pidDir, "scheduler.pid"), []byte("1\n"), paths.FilePerm644))
	indexQueue := caspkg.GetListingIndexWriteQueueForProjectRoot(proj.Root)
	require.NoError(t, indexQueue.FlushKind(objects.KindPriorityPlan, 2*time.Second))
}
