package object

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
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

	runPromote := func(args ...string) (string, error) {
		cmd := NewPromoteCmd()
		var outBuf, errBuf bytes.Buffer
		cmdCtx := pkgctx.WithCommandOutputWriter(context.Background(), &outBuf)
		cmd.SetContext(cmdCtx)
		cmd.SetOut(&outBuf)
		cmd.SetErr(&errBuf)
		cmd.SetArgs(args)
		execErr := cmd.Execute()
		return outBuf.String(), execErr
	}

	// 1. Dry-run previews grooming -> in_progress without mutating storage.
	t.Setenv("ZQK_PROJECT_ROOT", root)
	dryOut, dryErr := runPromote(planID, "--dry-run", "--format", "json")
	require.NoError(t, dryErr)

	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal([]byte(dryOut), &report), "raw=%q", dryOut)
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
	_, applyErr := runPromote(planID, "--to", objects.ObjectStatusInProgress)
	require.NoError(t, applyErr)

	fsAfter, err := storage.NewFileObjectStorage(root)
	require.NoError(t, err)
	defer func() { _ = fsAfter.Shutdown(ctx) }()
	planAfter, err := fsAfter.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusInProgress, planAfter[objects.FieldKeyStatus])
	_, hasActiveOrder := planAfter[objects.FieldKeyActiveOrder]
	assert.False(t, hasActiveOrder, "active_order must be cleared after catch-up to in_progress")
}

// TestPromoteGroomingCatchUp_BarePromoteWithoutTestRootBypass_GH3804 reproduces GitHub #3804:
// with ZQK_TEST_ROOT cleared (matching production CLI execution), bare `promote <plan>` on a
// grooming priority_plan whose BLIs are in_progress/complete must succeed as an ordinary audited
// transition without hitting DECIDE's "break_glass requires --reason-code" refusal.
func TestPromoteGroomingCatchUp_BarePromoteWithoutTestRootBypass_GH3804(t *testing.T) {
	testEnv := SetupTestEnvironment(t)
	root := testEnv.GetTestRoot()
	storage.SetCacheOperationHandler(func(*pkgctx.CacheContext) error { return nil })
	fs, err := storage.NewFileObjectStorage(root)
	require.NoError(t, err)
	testkit.RegisterStorageTestCleanup(t, root, fs)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()
	cliCtx := storage.WithCLIOperation(ctx)

	accID := "ACC-3804-001"
	planID := "PRI-3804-001"
	wsID := "WS-3804-001"
	perID := "PER-3804-001"
	critID := "CRIT-3804-001"

	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:            critID,
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeyTitle:         "GH3804 Criterion",
		objects.FieldKeyStatus:        objects.ObjectStatusValidated,
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusValidated)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:     accID,
		objects.FieldKeyKind:   objects.KindAccount,
		objects.FieldKeyTitle:  "GH3804 Account",
		objects.FieldKeyStatus: objects.ObjectStatusOriginated,
		"username":             "gh3804",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:     perID,
		objects.FieldKeyKind:   objects.KindPersona,
		objects.FieldKeyTitle:  "GH3804 Persona",
		objects.FieldKeyStatus: objects.ObjectStatusOriginated,
		objects.FieldKeyRole:   "engineer",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:       wsID,
		objects.FieldKeyKind:     objects.KindWorkstream,
		objects.FieldKeyTitle:    "GH3804 Workstream",
		objects.FieldKeyStatus:   objects.ObjectStatusOriginated,
		objects.FieldKeyOwnerRef: accID,
		"entry_point":            "cmd/zqk",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:             planID,
		objects.FieldKeyKind:           objects.KindPriorityPlan,
		objects.FieldKeyTitle:          "Drifted Grooming Plan GH3804",
		objects.FieldKeyDescription:    "Grooming plan with in_progress and complete BLIs.",
		objects.FieldKeyStatus:         objects.ObjectStatusGrooming,
		objects.FieldKeyActiveOrder:    1,
		objects.FieldKeyWorkstreamRefs: []string{wsID},
		objects.FieldKeyPersonaRefs:    []string{perID},
	}, objects.ObjectStatusGrooming)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-3804-IP",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "In Progress BLI",
		objects.FieldKeyDescription:     "Already in progress.",
		objects.FieldKeyStatus:          objects.ObjectStatusInProgress,
		objects.FieldKeyPriority:        "high",
		objects.FieldKeyPriorityPlanRef: planID,
	}, objects.ObjectStatusInProgress)
	storage.CreateCASVisible(t, fs, cliCtx, secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-3804-DONE",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Complete BLI",
		objects.FieldKeyDescription:     "Already complete.",
		objects.FieldKeyStatus:          objects.ObjectStatusComplete,
		objects.FieldKeyPriority:        "high",
		objects.FieldKeyPriorityPlanRef: planID,
		objects.FieldKeyCriteriaRefs:    []string{critID},
	}, objects.ObjectStatusComplete)
	storage.FlushAllOrFail(t, root)
	_ = fs.Shutdown(ctx)

	// Clear ZQK_TEST_ROOT so KMP DECIDE enforces the exact production critical-kind guard.
	t.Setenv("ZQK_PROJECT_ROOT", root)
	t.Setenv("ZQK_TEST_ROOT", "")

	dryOut, dryErr := executeObjectCommand(t, root, nil, "promote", planID, "--dry-run", "--format", "json")
	require.NoError(t, dryErr, "dryOut=%s", dryOut)
	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal([]byte(dryOut), &report), "raw=%q", dryOut)
	require.Len(t, report.Steps, 1)
	assert.Equal(t, promoteDryRunActionPromote, report.Steps[0].Action)
	assert.Equal(t, objects.ObjectStatusInProgress, report.Steps[0].NextStatus)

	applyOut, applyErr := executeObjectCommand(t, root, nil, "promote", planID)
	require.NoError(t, applyErr, "applyOut=%s", applyOut)
	assert.Contains(t, applyOut, "from 'grooming' to 'in_progress' (grooming catch-up)")

	fsAfter, err := storage.NewFileObjectStorage(root)
	require.NoError(t, err)
	defer func() { _ = fsAfter.Shutdown(ctx) }()
	planAfter, err := fsAfter.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusInProgress, planAfter[objects.FieldKeyStatus])
	_, hasActiveOrder := planAfter[objects.FieldKeyActiveOrder]
	assert.False(t, hasActiveOrder, "active_order must be cleared after catch-up to in_progress")
}

// TestPromoteDryRun_OriginatedMixedCompleteAndExploringHint_GH3804 verifies that an originated
// priority_plan with a mix of complete and still-exploring BLIs surfaces a clear actionable hint
// explaining how to resolve the mixed-status plan.
func TestPromoteDryRun_OriginatedMixedCompleteAndExploringHint_GH3804(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	accID := "ACC-3804-MIXED"
	planID := "PRI-3804-MIXED"
	perID := "PER-3804-MIXED"
	wsID := "WS-3804-MIXED"
	critID := "CRIT-3804-MIXED"

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            critID,
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeyTitle:         "Mixed Criterion",
		objects.FieldKeyStatus:        objects.ObjectStatusValidated,
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusValidated)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:     accID,
		objects.FieldKeyKind:   objects.KindAccount,
		objects.FieldKeyTitle:  "Mixed Account",
		objects.FieldKeyStatus: objects.ObjectStatusOriginated,
		"username":             "gh3804mixed",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:     perID,
		objects.FieldKeyKind:   objects.KindPersona,
		objects.FieldKeyTitle:  "Mixed Persona",
		objects.FieldKeyStatus: objects.ObjectStatusOriginated,
		objects.FieldKeyRole:   "engineer",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:       wsID,
		objects.FieldKeyKind:     objects.KindWorkstream,
		objects.FieldKeyTitle:    "Mixed Workstream",
		objects.FieldKeyStatus:   objects.ObjectStatusOriginated,
		objects.FieldKeyOwnerRef: accID,
		"entry_point":            "cmd/zqk",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:             planID,
		objects.FieldKeyKind:           objects.KindPriorityPlan,
		objects.FieldKeyTitle:          "Originated Mixed Plan",
		objects.FieldKeyDescription:    "Originated plan with complete and exploring BLIs.",
		objects.FieldKeyStatus:         objects.ObjectStatusOriginated,
		objects.FieldKeyWorkstreamRefs: []string{wsID},
		objects.FieldKeyPersonaRefs:    []string{perID},
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-3804-MIXED-DONE",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Done BLI",
		objects.FieldKeyDescription:     "Already complete.",
		objects.FieldKeyStatus:          objects.ObjectStatusComplete,
		objects.FieldKeyPriority:        "high",
		objects.FieldKeyPriorityPlanRef: planID,
		objects.FieldKeyCriteriaRefs:    []string{critID},
	}, objects.ObjectStatusComplete)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-3804-MIXED-EXPLORING",
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Exploring BLI",
		objects.FieldKeyDescription:     "Still exploring.",
		objects.FieldKeyStatus:          objects.ObjectStatusExploring,
		objects.FieldKeyPriority:        "high",
		objects.FieldKeyPriorityPlanRef: planID,
	}, objects.ObjectStatusExploring)

	dryOut, dryErr := executeObjectCommand(t, tempDir, provider,
		"promote", planID, "--to", objects.ObjectStatusInProgress, "--dry-run", "--format", "json")
	require.NoError(t, dryErr, "dryOut=%s", dryOut)

	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal([]byte(dryOut), &report), "raw=%q", dryOut)
	require.Len(t, report.Steps, 1)
	step := report.Steps[0]
	assert.Equal(t, promoteDryRunActionBlocked, step.Action)
	joinedHints := strings.Join(step.FixHints, "\n")
	assert.Contains(t, joinedHints, "mixed-status")
	assert.Contains(t, joinedHints, "planned")
	assert.Contains(t, joinedHints, "pplan add")
}
