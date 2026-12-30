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
	rawOut := runCoachCmdIssue3682(t, "coach-3682", false, nil)
	out := strings.ToLower(rawOut)
	for _, want := range []string{"ask-3682-nobody", "unwritten", "host export", "goal-3682-parked", "interim", "mil-3682-nodate", "no date"} {
		require.Contains(t, out, want, "coach output: %s", rawOut)
	}
}

func runCoachCmdIssue3682(t *testing.T, kind string, updateTips bool, extraSeed func(*testing.T, testkit.IsolatedTempProject)) string {
	t.Helper()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		SeedSchemaPlane: true,
		Kind:            kind,
	})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)
	seedIssue3682Kernel(t, proj)
	if extraSeed != nil {
		extraSeed(t, proj)
	}

	cmd := NewCoachCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &buf))
	initTestCmdContext(t, cmd, proj.Root, proj.FileStorage)
	require.NoError(t, cmd.Flags().Set("format", "json"))
	if updateTips {
		require.NoError(t, cmd.Flags().Set("update-tips", "true"))
	}
	require.NoError(t, cmd.Execute())
	return buf.String()
}

func seedIssue3682Objects(t *testing.T, proj testkit.IsolatedTempProject, objs []map[string]any, flushKinds ...string) {
	t.Helper()
	ctx := pkgctx.NewSystemContext()
	sec := pkgctx.NewSystemSecurityContext()
	for _, obj := range objs {
		require.NoError(t, proj.FileStorage.Create(ctx, sec, obj))
	}
	indexQueue := caspkg.GetListingIndexWriteQueueForProjectRoot(proj.Root)
	for _, kind := range flushKinds {
		require.NoError(t, indexQueue.FlushKind(kind, 2*time.Second))
	}
}

func seedIssue3682Kernel(t *testing.T, proj testkit.IsolatedTempProject) {
	t.Helper()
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
	seedIssue3682Objects(t, proj, objs, objects.KindAgentSkill, objects.KindGoal, objects.KindMilestone)
}

func TestCoachCmd_UpdateTipsFallsBackToKernelConditions_Issue3682(t *testing.T) {
	out := runCoachCmdIssue3682(t, "coach-3682-update", true, seedCoachUpdateSummaryState)
	require.Contains(t, strings.ToLower(out), "ask-3682-nobody")
}

func seedCoachUpdateSummaryState(t *testing.T, proj testkit.IsolatedTempProject) {
	t.Helper()
	seedIssue3682Objects(t, proj, []map[string]any{
		{
			objects.FieldKeyID:          "PRI-3682-ACTIVE",
			objects.FieldKeyKind:        objects.KindPriorityPlan,
			objects.FieldKeyTitle:       "Active plan",
			objects.FieldKeyDescription: "Active plan with no ready work",
			objects.FieldKeyStatus:      objects.ObjectStatusActive,
			objects.FieldKeyNamespaceID: "zqk:project_mgmt",
		},
	}, objects.KindPriorityPlan)
	pidDir := filepath.Join(proj.Root, paths.ProjectDataDir, paths.SchedulerSubdir)
	require.NoError(t, fileutil.EnsureDir(pidDir))
	require.NoError(t, fileutil.WriteFile(filepath.Join(pidDir, "scheduler.pid"), []byte("1\n"), paths.FilePerm644))
}
