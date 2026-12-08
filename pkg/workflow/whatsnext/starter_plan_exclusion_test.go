package whatsnext

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestResolvePriorityPlanForWhatsNext_ExcludesStarterWhenRealPlanExists(t *testing.T) {
	ctx := context.Background()

	t.Run("real_active_plan_beats_starter_plan", func(t *testing.T) {
		sp := &mockStorageProvider{
			objects: map[string][]map[string]any{
				objects.KindPriorityPlan: {
					{
						objects.FieldKeyID:     defaultAlphaPriorityPlanID,
						objects.FieldKeyKind:   objects.KindPriorityPlan,
						objects.FieldKeyTitle:  "Starter Community Plan",
						objects.FieldKeyStatus: objects.ObjectStatusActive,
					},
					{
						objects.FieldKeyID:     "PRI-REAL-001",
						objects.FieldKeyKind:   objects.KindPriorityPlan,
						objects.FieldKeyTitle:  "Real Feature Plan",
						objects.FieldKeyStatus: objects.ObjectStatusActive,
					},
				},
				objects.KindBacklogItem: {
					{
						objects.FieldKeyID:              "BLI-STARTER-001",
						objects.FieldKeyKind:            objects.KindBacklogItem,
						objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
						objects.FieldKeyPriorityPlanRef: defaultAlphaPriorityPlanID,
					},
					{
						objects.FieldKeyID:              "BLI-REAL-001",
						objects.FieldKeyKind:            objects.KindBacklogItem,
						objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
						objects.FieldKeyPriorityPlanRef: "PRI-REAL-001",
					},
				},
			},
		}

		planID, summ, activePlans := resolvePriorityPlanForWhatsNext(ctx, sp, "", nil)
		assert.Equal(t, "PRI-REAL-001", planID)
		require.NotNil(t, summ)
		assert.Equal(t, "PRI-REAL-001", summ.ID)
		for _, ap := range activePlans {
			assert.NotEqual(t, defaultAlphaPriorityPlanID, ap.ID, "starter plan should be excluded from activePlans once real plans exist")
		}
	})

	t.Run("starter_plan_still_resolves_when_sole_plan", func(t *testing.T) {
		sp := &mockStorageProvider{
			objects: map[string][]map[string]any{
				objects.KindPriorityPlan: {
					{
						objects.FieldKeyID:     defaultAlphaPriorityPlanID,
						objects.FieldKeyKind:   objects.KindPriorityPlan,
						objects.FieldKeyTitle:  "Starter Community Plan",
						objects.FieldKeyStatus: objects.ObjectStatusPaused,
					},
				},
				objects.KindBacklogItem: {
					{
						objects.FieldKeyID:              "BLI-STARTER-001",
						objects.FieldKeyKind:            objects.KindBacklogItem,
						objects.FieldKeyStatus:          objects.ObjectStatusPlanned,
						objects.FieldKeyPriorityPlanRef: defaultAlphaPriorityPlanID,
					},
				},
			},
		}

		planID, summ, _ := resolvePriorityPlanForWhatsNext(ctx, sp, "", nil)
		assert.Equal(t, defaultAlphaPriorityPlanID, planID)
		require.NotNil(t, summ)
		assert.Equal(t, defaultAlphaPriorityPlanID, summ.ID)
	})

	t.Run("explicit_starter_plan_request_still_wins", func(t *testing.T) {
		sp := &mockStorageProvider{
			objects: map[string][]map[string]any{
				objects.KindPriorityPlan: {
					{
						objects.FieldKeyID:     defaultAlphaPriorityPlanID,
						objects.FieldKeyKind:   objects.KindPriorityPlan,
						objects.FieldKeyTitle:  "Starter Community Plan",
						objects.FieldKeyStatus: objects.ObjectStatusActive,
					},
					{
						objects.FieldKeyID:     "PRI-REAL-001",
						objects.FieldKeyKind:   objects.KindPriorityPlan,
						objects.FieldKeyTitle:  "Real Feature Plan",
						objects.FieldKeyStatus: objects.ObjectStatusActive,
					},
				},
			},
		}

		planID, summ, _ := resolvePriorityPlanForWhatsNext(ctx, sp, defaultAlphaPriorityPlanID, nil)
		assert.Equal(t, defaultAlphaPriorityPlanID, planID)
		require.NotNil(t, summ)
	})
}
