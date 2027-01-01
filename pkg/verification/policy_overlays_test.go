package verification_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/storage"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/verification"
)

func TestEvaluateAutomatedPolicyOverlays(t *testing.T) {
	ctx := context.Background()
	secCtx := pkgctx.NewSystemSecurityContext()
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{
		Kind: "verification.policy_overlays",
	})
	sp, err := storage.GetGlobalStorageProviderCache().GetOrCreate(ctx, proj.Root)
	require.NoError(t, err)

	createPolicy := func(id, status string, automated bool, objectTypes []any, overlays []any) {
		t.Helper()
		storage.CreateCASVisible(t, sp, storage.WithCLIOperation(ctx), secCtx, map[string]any{
			objects.FieldKeyID:            id,
			objects.FieldKeyKind:          objects.KindPolicy,
			objects.FieldKeyTitle:         "Policy " + id,
			objects.FieldKeyDescription:   "Policy overlay test",
			objects.FieldKeyBody:          "Policy body text for automated overlay verification.",
			objects.FieldKeyStatus:        status,
			objects.FieldKeyPolicyType:    "standard",
			objects.FieldKeyCategory:      "workflow",
			objects.FieldKeySchemaVersion: objects.DefaultSchemaVersion,
			objects.FieldKeyApplicability: map[string]any{
				"object_types": objectTypes,
			},
			objects.FieldKeyEnforcement: map[string]any{
				"automated": automated,
				"severity":  "critical",
			},
			objects.FieldKeyValidationOverlays: overlays,
		}, status)
	}

	// Inactive policy should be ignored even if automated and failing.
	createPolicy("POL-WORKFLOW-DRAFT-FAIL", objects.ObjectStatusOriginated, true, []any{objects.KindGoal}, []any{
		map[string]any{"id": "draft-fail", "type": "command", "command": "false"},
	})

	// Active non-automated policy should be ignored.
	createPolicy("POL-WORKFLOW-MANUAL-FAIL", objects.ObjectStatusActive, false, []any{objects.KindGoal}, []any{
		map[string]any{"id": "manual-fail", "type": "command", "command": "false"},
	})

	// Active automated policy for another kind should be ignored for goal.
	createPolicy("POL-WORKFLOW-BLI-FAIL", objects.ObjectStatusActive, true, []any{objects.KindBacklogItem}, []any{
		map[string]any{"id": "bli-fail", "type": "command", "command": "false"},
	})

	// Active automated passing policy should produce no failures.
	createPolicy("POL-WORKFLOW-GOAL-PASS", objects.ObjectStatusActive, true, []any{objects.KindGoal}, []any{
		map[string]any{"id": "goal-pass", "type": "command", "command": "true"},
	})

	goalObj := map[string]any{
		objects.FieldKeyID:     "GOAL-1",
		objects.FieldKeyKind:   objects.KindGoal,
		objects.FieldKeyStatus: objects.ObjectStatusProposed,
	}

	assert.Empty(t, verification.EvaluateAutomatedPolicyOverlays(ctx, secCtx, sp, goalObj, objects.KindGoal))

	// Active automated failing policy for goal must fail.
	createPolicy("POL-WORKFLOW-GOAL-FAIL", objects.ObjectStatusActive, true, []any{objects.KindGoal}, []any{
		map[string]any{"id": "probe-overlay", "description": "always fails", "type": "command", "command": "false"},
	})

	failures := verification.EvaluateAutomatedPolicyOverlays(ctx, secCtx, sp, goalObj, objects.KindGoal)
	require.Len(t, failures, 1)
	assert.Equal(t, "POL-WORKFLOW-GOAL-FAIL", failures[0].PolicyID)
	assert.Equal(t, "probe-overlay", failures[0].OverlayID)
	assert.Equal(t, "critical", failures[0].Severity)
	assert.True(t, verification.IsBlockingSeverity(failures[0].Severity))
	assert.Contains(t, verification.FormatPolicyOverlayFailures(failures), "POL-WORKFLOW-GOAL-FAIL")
}
