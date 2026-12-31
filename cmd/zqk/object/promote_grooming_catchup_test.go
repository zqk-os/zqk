package object

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/validation"
)

func TestBuildFixHintFromBlockerText_PriorityPlanExecutionFacing(t *testing.T) {
	t.Parallel()
	hints := buildPromoteFixHints("BLI-1", objects.KindBacklogItem, objects.ObjectStatusPlanned,
		[]string{validation.PrecondPriorityPlanRefExecutionFacing}, nil)
	require.NotEmpty(t, hints)
	assert.Contains(t, hints[0], "promote")
}

func TestShouldAttemptGroomingCatchUp(t *testing.T) {
	t.Parallel()
	assert.True(t, shouldAttemptGroomingCatchUp(objects.KindPriorityPlan, objects.ObjectStatusGrooming, ""))
	assert.True(t, shouldAttemptGroomingCatchUp(objects.KindPriorityPlan, objects.ObjectStatusGrooming, objects.ObjectStatusInProgress))
	assert.True(t, shouldAttemptGroomingCatchUp(objects.KindPriorityPlan, objects.ObjectStatusOriginated, ""))
	assert.True(t, shouldAttemptGroomingCatchUp(objects.KindPriorityPlan, objects.ObjectStatusOriginated, objects.ObjectStatusInProgress))
	assert.False(t, shouldAttemptGroomingCatchUp(objects.KindPriorityPlan, objects.ObjectStatusGrooming, objects.ObjectStatusComplete))
	assert.False(t, shouldAttemptGroomingCatchUp(objects.KindPriorityPlan, objects.ObjectStatusOriginated, objects.ObjectStatusComplete))
	assert.False(t, shouldAttemptGroomingCatchUp(objects.KindPriorityPlan, objects.ObjectStatusActive, ""))
	assert.False(t, shouldAttemptGroomingCatchUp(objects.KindBacklogItem, objects.ObjectStatusGrooming, ""))
}

func TestPromoteGroomingCatchUp_DryRunAndApply(t *testing.T) {
	testEnv := SetupTestEnvironment(t)
	root := testEnv.GetTestRoot()
	storage.SetCacheOperationHandler(func(*pkgctx.CacheContext) error { return nil })
	fs, err := storage.NewFileObjectStorage(root)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, root, fs)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	cliCtx := storage.WithCLIOperation(ctx)

	accID := "ACC-CATCHUP-001"
	wsID := "WS-CATCHUP-001"
	perID := "PER-CATCHUP-001"
	planID := "PRI-CATCHUP-001"
	bliID := "BLI-CATCHUP-001"

	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:     accID,
		objects.FieldKeyKind:   objects.KindAccount,
		objects.FieldKeyTitle:  "Catchup Account",
		objects.FieldKeyStatus: objects.ObjectStatusOriginated,
		"username":             "catchup",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:     perID,
		objects.FieldKeyKind:   objects.KindPersona,
		objects.FieldKeyTitle:  "Catchup Persona",
		objects.FieldKeyStatus: objects.ObjectStatusOriginated,
		objects.FieldKeyRole:   "engineer",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:       wsID,
		objects.FieldKeyKind:     objects.KindWorkstream,
		objects.FieldKeyTitle:    "Catchup Workstream",
		objects.FieldKeyStatus:   objects.ObjectStatusOriginated,
		objects.FieldKeyOwnerRef: accID,
		"entry_point":            "cmd/zqk",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:             planID,
		objects.FieldKeyKind:           objects.KindPriorityPlan,
		objects.FieldKeyTitle:          "Drifted Grooming Plan",
		objects.FieldKeyDescription:    "Plan whose item already reached testing while plan stayed grooming.",
		objects.FieldKeyStatus:         objects.ObjectStatusGrooming,
		objects.FieldKeyActiveOrder:    1,
		objects.FieldKeyWorkstreamRefs: []string{wsID},
		objects.FieldKeyPersonaRefs:    []string{perID},
	}, objects.ObjectStatusGrooming)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:              bliID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Testing BLI",
		objects.FieldKeyDescription:     "Already in testing.",
		objects.FieldKeyStatus:          "testing",
		objects.FieldKeyPriority:        "high",
		objects.FieldKeyPriorityPlanRef: planID,
	}, "testing")
	storage.FlushAllOrFail(t, root)
	_ = fs.Shutdown(ctx)

	// 1. Dry-run previews grooming -> in_progress without mutating storage.
	t.Setenv("ZQK_PROJECT_ROOT", root)
	dryCmd := NewPromoteCmd()
	var dryOut, dryErr bytes.Buffer
	dryCtx := pkgctx.WithCommandOutputWriter(context.Background(), &dryOut)
	dryCmd.SetContext(dryCtx)
	dryCmd.SetOut(&dryOut)
	dryCmd.SetErr(&dryErr)
	dryCmd.SetArgs([]string{planID, "--dry-run", "--format", "json"})
	require.NoError(t, dryCmd.Execute())

	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal(dryOut.Bytes(), &report), "raw=%q", dryOut.String())
	require.Len(t, report.Steps, 1)
	assert.Equal(t, promoteDryRunActionPromote, report.Steps[0].Action)
	assert.Equal(t, objects.ObjectStatusInProgress, report.Steps[0].NextStatus)

	fsCheck, err := storage.NewFileObjectStorage(root)
	require.NoError(t, err)
	planBefore, err := fsCheck.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusGrooming, planBefore[objects.FieldKeyStatus])
	_ = fsCheck.Shutdown(ctx)

	// 2. Apply catch-up promote --to in_progress.
	applyCmd := NewPromoteCmd()
	var applyOut, applyErr bytes.Buffer
	applyCtx := pkgctx.WithCommandOutputWriter(context.Background(), &applyOut)
	applyCmd.SetContext(applyCtx)
	applyCmd.SetOut(&applyOut)
	applyCmd.SetErr(&applyErr)
	applyCmd.SetArgs([]string{planID, "--to", objects.ObjectStatusInProgress})
	require.NoError(t, applyCmd.Execute())

	fsAfter, err := storage.NewFileObjectStorage(root)
	require.NoError(t, err)
	defer func() { _ = fsAfter.Shutdown(ctx) }()
	planAfter, err := fsAfter.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusInProgress, planAfter[objects.FieldKeyStatus])
	_, hasActiveOrder := planAfter[objects.FieldKeyActiveOrder]
	assert.False(t, hasActiveOrder, "active_order must be cleared after catch-up to in_progress")
}
