package validate

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/scheduler"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"

	_ "github.com/zqk-os/zqk/pkg/specbuilder/bldr_v2"
)

func TestVerifyCompletionIntegration(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind:                     "cmd.validate.verify_completion",
		SeedSchemaPlane:          true,
		ForceRemoveRootOnCleanup: true,
	})
	seedVerifyCompletionFixtures(t, proj)

	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	fs := proj.FileStorage

	bliID, reqID, tcID, goalID := "BLI-1", "REQ-1", "TEST-1", "GOAL-1"
	handler := scheduler.NewAutoTransitionHandler(fs)
	tcRead, err := fs.Read(ctx, secCtx, tcID)
	require.NoError(t, err)

	tcRead[objects.FieldKeyStatus] = "complete"
	if _, ok := tcRead[objects.FieldKeyVerificationHash]; !ok {
		tcRead[objects.FieldKeyVerificationHash] = "dummy-hash"
	}
	require.NoError(t, fs.Update(ctx, secCtx, tcID, tcRead))

	require.NoError(t, handler.Execute(scheduler.WithEventData(ctx, tcRead), &scheduler.ScheduledJob{ID: "job-1"}))

	bliRead, err := fs.Read(ctx, secCtx, bliID)
	require.NoError(t, err)
	bliHash, _ := bliRead[objects.FieldKeyVerificationHash].(string)
	assert.NotEmpty(t, bliHash, "backlog_item should have verification_hash")

	reqRead, err := fs.Read(ctx, secCtx, reqID)
	require.NoError(t, err)
	reqHash, _ := reqRead[objects.FieldKeyVerificationHash].(string)
	assert.NotEmpty(t, reqHash, "requirement should have verification_hash")

	assert.NoError(t, runVerifyCompletionCmd(t, proj, bliID))
	assert.NoError(t, runVerifyCompletionCmd(t, proj, tcID))
	assert.Error(t, runVerifyCompletionCmd(t, proj, "DOES-NOT-EXIST"))
	assert.Error(t, runVerifyCompletionCmd(t, proj, goalID))
}

func seedVerifyCompletionFixtures(t *testing.T, proj testkit.IsolatedTempProject) {
	t.Helper()
	fs := proj.FileStorage
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()

	artifactPath := filepath.Join(proj.Root, "src", "dummy.go")
	require.NoError(t, fileutil.EnsureDir(filepath.Dir(artifactPath)))
	require.NoError(t, fileutil.WriteStandardFile(artifactPath, []byte("package dummy\n")))
	productCommit := testkit.ProductCommitMentioningBacklog(t, proj.Root, "BLI-1", "src/dummy.go")

	goalObj, mileObj, planObj, critObj, bliObj, reqObj, tcObj := verifyCompletionFixtureMaps(productCommit)
	storage.CreateCASVisible(t, fs, ctx, secCtx, goalObj, objects.ObjectStatusActive)
	storage.CreateCASVisible(t, fs, ctx, secCtx, mileObj, objects.ObjectStatusNotStarted)
	storage.CreateCASVisible(t, fs, ctx, secCtx, planObj, objects.ObjectStatusGrooming)
	storage.CreateCASVisible(t, fs, ctx, secCtx, critObj, objects.ObjectStatusInProgress)
	critRead, err := fs.Read(ctx, secCtx, "CRIT-1")
	require.NoError(t, err)
	critRead[objects.FieldKeyStatus] = objects.ObjectStatusInProgress
	require.NoError(t, fs.Update(ctx, secCtx, "CRIT-1", critRead))
	critRead[objects.FieldKeyStatus] = objects.ObjectStatusValidated
	require.NoError(t, fs.Update(ctx, secCtx, "CRIT-1", critRead))
	storage.CreateCASVisible(t, fs, ctx, secCtx, bliObj, objects.ObjectStatusPlanned)
	storage.CreateCASVisible(t, fs, ctx, secCtx, reqObj, objects.ObjectStatusActive)
	storage.CreateCASVisible(t, fs, ctx, secCtx, tcObj, objects.ObjectStatusActive)

	require.NoError(t, testkit.SignTestCaseCompletion(ctx, "TEST-1", []string{"src/dummy.go"}))
}

func verifyCompletionFixtureMaps(productCommit string) (goalObj, mileObj, planObj, critObj, bliObj, reqObj, tcObj map[string]any) {
	goalObj = map[string]any{
		objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyID: "GOAL-1",
		objects.FieldKeyTitle: "Integration goal", objects.FieldKeyTarget: "1",
		objects.FieldKeyMetric: "count", objects.FieldKeyStatus: objects.ObjectStatusProposed,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	mileObj = map[string]any{
		objects.FieldKeyKind: objects.KindMilestone, objects.FieldKeyID: "MIL-1",
		objects.FieldKeyTitle: "Integration milestone", objects.FieldKeyStatus: objects.ObjectStatusNotStarted,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	planObj = map[string]any{
		objects.FieldKeyKind: objects.KindPriorityPlan, objects.FieldKeyID: "PRI-1",
		objects.FieldKeyTitle: "Integration priority plan", objects.FieldKeyStatus: objects.ObjectStatusProposed,
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	critObj = map[string]any{
		objects.FieldKeyKind: objects.KindCriteria, objects.FieldKeyID: "CRIT-1",
		objects.FieldKeyTitle: "Integration criteria", objects.FieldKeyStatus: "awaiting_verification",
		objects.FieldKeyCategory: "acceptance", objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	bliObj = map[string]any{
		objects.FieldKeyKind: objects.KindBacklogItem, objects.FieldKeyID: "BLI-1",
		objects.FieldKeyTitle: "Integration backlog item", objects.FieldKeyStatus: objects.ObjectStatusExploring,
		objects.FieldKeyCategory: "development", objects.FieldKeyGoalRefs: []string{"GOAL-1"},
		objects.FieldKeyCriteriaRefs: []string{"CRIT-1"}, objects.FieldKeyPriorityPlanRef: "PRI-1",
		objects.FieldKeyMilestoneRefs: []string{"MIL-1"}, objects.FieldKeyPriorityTier: "P1",
		objects.FieldKeyEstimatedEffort: "4h", objects.FieldKeyCommitHashes: []any{productCommit},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	reqObj = map[string]any{
		objects.FieldKeyKind: objects.KindRequirement, objects.FieldKeyID: "REQ-1",
		objects.FieldKeyTitle:       "Integration requirement",
		objects.FieldKeyDescription: "Verify completion hashes propagate to linked objects.",
		objects.FieldKeyStatus:      objects.ObjectStatusProposed, objects.FieldKeyPriority: "p1",
		objects.FieldKeyGoalRefs: []string{"GOAL-1"}, objects.FieldKeyCriteriaRefs: []string{"CRIT-1"},
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}
	tcObj = map[string]any{
		objects.FieldKeyKind: objects.KindTestCase, objects.FieldKeyID: "TEST-1",
		objects.FieldKeyTitle: "Integration test case", objects.FieldKeyStatus: objects.ObjectStatusDraft,
		objects.FieldKeyPathOrID: "src/dummy.go", objects.FieldKeyScope: "integration",
		objects.FieldKeyBacklogItemRefs: []string{"BLI-1"}, objects.FieldKeyRequirementRefs: []string{"REQ-1"},
		objects.FieldKeyGoalRefs: []string{"GOAL-1"}, objects.FieldKeyCriteriaRefs: []string{"CRIT-1"},
	}
	return goalObj, mileObj, planObj, critObj, bliObj, reqObj, tcObj
}

func runVerifyCompletionCmd(t *testing.T, proj testkit.IsolatedTempProject, targetID string) error {
	t.Helper()
	cmd := NewVerifyCompletionCmd()
	var buf bytes.Buffer
	cmd.SetOut(&buf)
	cmd.SetErr(&buf)
	secCtx := pkgctx.NewSystemSecurityContext()
	baseCtx := pkgctx.WithCommandOutputWriter(context.Background(), &buf)
	baseCtx = pkgctx.WithSecurityContext(baseCtx, secCtx)
	cmd.SetContext(cli.WithStorageProvider(baseCtx, proj.FileStorage))
	initCtx := pkgctx.NewCliInitializationContext(cli.ResolveProjectRoot, ".")
	cctx, err := cli.GetContextFromCommand(cmd, initCtx)
	require.NoError(t, err)
	cctx.ProjectRoot = proj.Root
	cli.SetContext(cmd, cctx)
	cmd.SetArgs([]string{targetID})
	return cmd.Execute()
}
