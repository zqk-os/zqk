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

	t.Run("planned_user_plan_excludes_active_starter_plan", func(t *testing.T) {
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
						objects.FieldKeyID:     "PRI-USER-PLANNED-001",
						objects.FieldKeyKind:   objects.KindPriorityPlan,
						objects.FieldKeyTitle:  "User Planned Roadmap",
						objects.FieldKeyStatus: objects.ObjectStatusPlanned,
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

		planID, summ, activePlans := resolvePriorityPlanForWhatsNext(ctx, sp, "", nil)
		assert.Equal(t, "PRI-USER-PLANNED-001", planID)
		require.NotNil(t, summ)
		assert.Equal(t, "PRI-USER-PLANNED-001", summ.ID)
		for _, ap := range activePlans {
			assert.NotEqual(t, defaultAlphaPriorityPlanID, ap.ID)
		}
	})

	t.Run("user_vision_suppresses_starter_fallback_when_no_user_plan_yet", func(t *testing.T) {
		sp := &mockStorageProvider{
			objects: map[string][]map[string]any{
				objects.KindVision: {
					{
						objects.FieldKeyID:     "VIS-USER-001",
						objects.FieldKeyKind:   objects.KindVision,
						objects.FieldKeyTitle:  "User Product Vision",
						objects.FieldKeyStatus: objects.ObjectStatusActive,
					},
				},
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
		assert.Empty(t, planID)
		assert.Nil(t, summ)
	})

	t.Run("user_goal_suppresses_starter_fallback_when_no_user_plan_yet", func(t *testing.T) {
		sp := &mockStorageProvider{
			objects: map[string][]map[string]any{
				objects.KindGoal: {
					{
						objects.FieldKeyID:     "GOAL-USER-001",
						objects.FieldKeyKind:   objects.KindGoal,
						objects.FieldKeyTitle:  "User Goal",
						objects.FieldKeyStatus: objects.ObjectStatusActive,
					},
				},
				objects.KindPriorityPlan: {
					{
						objects.FieldKeyID:     defaultAlphaPriorityPlanID,
						objects.FieldKeyKind:   objects.KindPriorityPlan,
						objects.FieldKeyTitle:  "Starter Community Plan",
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
				},
			},
		}

		planID, summ, _ := resolvePriorityPlanForWhatsNext(ctx, sp, "", nil)
		assert.Empty(t, planID)
		assert.Nil(t, summ)
	})
}

func TestEvaluatePhiLead_ExcludesActiveStarterWhenPlannedUserPlanExists(t *testing.T) {
	plans := []*PlanNode{
		{
			ID:     defaultAlphaPriorityPlanID,
			Title:  "Starter Community Plan",
			Status: objects.ObjectStatusActive,
		},
		{
			ID:     "PRI-USER-001",
			Title:  "User Planned Roadmap",
			Status: objects.ObjectStatusPlanned,
		},
	}

	lead, ranked := EvaluatePhiLead(plans, nil)
	require.NotNil(t, lead)
	assert.Equal(t, "PRI-USER-001", lead.ID)
	for _, p := range ranked {
		assert.NotEqual(t, defaultAlphaPriorityPlanID, p.ID)
	}
}

func TestIsCachedPlanStale_StarterPlanStaleWhenUserStrategyExists(t *testing.T) {
	ctx := context.Background()
	cachedStarter := &WhatsNextPriorityPlan{
		ID:     defaultAlphaPriorityPlanID,
		Title:  "Starter Community Plan",
		Status: objects.ObjectStatusInProgress,
	}

	spOnlyStarter := &mockStorageProvider{
		objects: map[string][]map[string]any{
			objects.KindVision: {
				{
					objects.FieldKeyID:     starterVisionID,
					objects.FieldKeyKind:   objects.KindVision,
					objects.FieldKeyTitle:  "Starter Vision",
					objects.FieldKeyStatus: objects.ObjectStatusActive,
				},
			},
			objects.KindGoal: {
				{
					objects.FieldKeyID:     starterGoalID,
					objects.FieldKeyKind:   objects.KindGoal,
					objects.FieldKeyTitle:  "Starter Goal",
					objects.FieldKeyStatus: objects.ObjectStatusActive,
				},
			},
			objects.KindPriorityPlan: {
				{
					objects.FieldKeyID:     defaultAlphaPriorityPlanID,
					objects.FieldKeyKind:   objects.KindPriorityPlan,
					objects.FieldKeyTitle:  "Starter Community Plan",
					objects.FieldKeyStatus: objects.ObjectStatusInProgress,
				},
			},
		},
	}
	assert.False(t, IsCachedPlanStale(ctx, spOnlyStarter, cachedStarter))

	spWithUserVision := &mockStorageProvider{
		objects: map[string][]map[string]any{
			objects.KindVision: {
				{
					objects.FieldKeyID:     "VIS-USER-001",
					objects.FieldKeyKind:   objects.KindVision,
					objects.FieldKeyTitle:  "User Vision",
					objects.FieldKeyStatus: objects.ObjectStatusActive,
				},
			},
			objects.KindPriorityPlan: spOnlyStarter.objects[objects.KindPriorityPlan],
		},
	}
	assert.True(t, IsCachedPlanStale(ctx, spWithUserVision, cachedStarter))
}
