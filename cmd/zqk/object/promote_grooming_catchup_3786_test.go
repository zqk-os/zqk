package object

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
)

func seedOriginatedCatchUpFixtureGH3786(t *testing.T, provider storage.ObjectStorageProvider, planID string) {
	t.Helper()
	ctx := storage.WithCLIOperation(pkgctx.NewSystemContext())
	secCtx := pkgctx.NewSystemSecurityContext()

	accID := "ACC-3786-" + planID
	wsID := "WS-3786-" + planID
	perID := "PER-3786-" + planID
	critID := "CRIT-3786-" + planID

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:            critID,
		objects.FieldKeyKind:          objects.KindCriteria,
		objects.FieldKeyTitle:         "GH3786 Criterion",
		objects.FieldKeyStatus:        objects.ObjectStatusValidated,
		objects.FieldKeyCategory:      "functional",
		objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
	}, objects.ObjectStatusValidated)

	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:     accID,
		objects.FieldKeyKind:   objects.KindAccount,
		objects.FieldKeyTitle:  "GH3786 Account",
		objects.FieldKeyStatus: objects.ObjectStatusOriginated,
		"username":             "gh3786",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:     perID,
		objects.FieldKeyKind:   objects.KindPersona,
		objects.FieldKeyTitle:  "GH3786 Persona",
		objects.FieldKeyStatus: objects.ObjectStatusOriginated,
		objects.FieldKeyRole:   "engineer",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:       wsID,
		objects.FieldKeyKind:     objects.KindWorkstream,
		objects.FieldKeyTitle:    "GH3786 Workstream",
		objects.FieldKeyStatus:   objects.ObjectStatusOriginated,
		objects.FieldKeyOwnerRef: accID,
		"entry_point":            "cmd/zqk",
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:             planID,
		objects.FieldKeyKind:           objects.KindPriorityPlan,
		objects.FieldKeyTitle:          "Originated Drifted Plan",
		objects.FieldKeyDescription:    "Plan stored as originated with completed and planned child BLIs.",
		objects.FieldKeyStatus:         objects.ObjectStatusOriginated,
		objects.FieldKeyActiveOrder:    1,
		objects.FieldKeyWorkstreamRefs: []string{wsID},
		objects.FieldKeyPersonaRefs:    []string{perID},
	}, objects.ObjectStatusOriginated)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-3786-DONE-" + planID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Completed BLI",
		objects.FieldKeyDescription:     "Already complete.",
		objects.FieldKeyStatus:          objects.ObjectStatusComplete,
		objects.FieldKeyPriority:        "high",
		objects.FieldKeyPriorityPlanRef: planID,
		objects.FieldKeyCriteriaRefs:    []string{critID},
	}, objects.ObjectStatusComplete)
	storage.CreateCASVisible(t, provider, ctx, secCtx, map[string]any{
		objects.FieldKeyID:              "BLI-3786-PLANNED-" + planID,
		objects.FieldKeyKind:            objects.KindBacklogItem,
		objects.FieldKeyTitle:           "Planned BLI",
		objects.FieldKeyDescription:     "Still planned.",
		objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
		objects.FieldKeyPriority:        "high",
		objects.FieldKeyPriorityPlanRef: planID,
	}, objects.ObjectStatusPlanned)
}

func TestPromoteGroomingCatchUp_FromOriginatedWithCompleteAndPlannedBLIs_GH3786(t *testing.T) {
	tempDir, provider := setupRequirementsTestStorage(t)
	planID := "PRI-3786-001"
	seedOriginatedCatchUpFixtureGH3786(t, provider, planID)

	ctx := pkgctx.NewSystemContext()
	secCtx := pkgctx.NewSystemSecurityContext()

	// 1. Dry-run previews originated -> grooming -> in_progress without mutating storage.
	dryOut, dryErr := executeObjectCommand(t, tempDir, provider,
		"promote", planID, "--to", objects.ObjectStatusInProgress, "--dry-run", "--format", "json")
	require.NoError(t, dryErr, "dryOut=%s", dryOut)

	var report PromoteDryRunReport
	require.NoError(t, json.Unmarshal([]byte(dryOut), &report), "raw=%q", dryOut)
	require.Len(t, report.Steps, 1)
	assert.Equal(t, promoteDryRunActionPromote, report.Steps[0].Action)
	assert.Equal(t, objects.ObjectStatusOriginated, report.Steps[0].CurrentStatus)
	assert.Equal(t, []string{objects.ObjectStatusGrooming, objects.ObjectStatusInProgress}, report.Steps[0].PlannedHops)
	assert.Equal(t, objects.ObjectStatusInProgress, report.Steps[0].NextStatus)

	planBefore, err := provider.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusOriginated, planBefore[objects.FieldKeyStatus])

	// 2. Real promote --to in_progress succeeds via grooming catch-up from originated.
	applyOut, applyErr := executeObjectCommand(t, tempDir, provider,
		"promote", planID, "--to", objects.ObjectStatusInProgress)
	require.NoError(t, applyErr, "applyOut=%s", applyOut)
	assert.Contains(t, applyOut, "from 'originated' to 'in_progress' (grooming catch-up)")

	planAfter, err := provider.Read(ctx, secCtx, planID)
	require.NoError(t, err)
	assert.Equal(t, objects.ObjectStatusInProgress, planAfter[objects.FieldKeyStatus])
	_, hasActiveOrder := planAfter[objects.FieldKeyActiveOrder]
	assert.False(t, hasActiveOrder, "active_order must be cleared after catch-up to in_progress")
}
