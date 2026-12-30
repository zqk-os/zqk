package swarminit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestParseRecipe_DependsOnOrderingAndCycleRejection(t *testing.T) {
	t.Parallel()

	recipe, err := ParseRecipe(map[string]any{
		objects.FieldKeyID: "PIP-TOPO",
		objects.FieldKeyStages: []any{
			map[string]any{
				objects.FieldKeyID: "stage_b",
				stageKeyExecutor:   ExecutorSeatWorkers,
				stageKeyDependsOn:  []any{"stage_a"},
			},
			map[string]any{
				objects.FieldKeyID: "stage_a",
				stageKeyExecutor:   ExecutorBindSeats,
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, recipe.Stages, 2)
	assert.Equal(t, "stage_a", recipe.Stages[0].ID)
	assert.Equal(t, "stage_b", recipe.Stages[1].ID)

	_, err = ParseRecipe(map[string]any{
		objects.FieldKeyID: "PIP-CYCLE",
		objects.FieldKeyStages: []any{
			map[string]any{
				objects.FieldKeyID: "a",
				stageKeyExecutor:   ExecutorBindSeats,
				stageKeyDependsOn:  []any{"b"},
			},
			map[string]any{
				objects.FieldKeyID: "b",
				stageKeyExecutor:   ExecutorSeatWorkers,
				stageKeyDependsOn:  []any{"a"},
			},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cycle")

	_, err = ParseRecipe(map[string]any{
		objects.FieldKeyID: "PIP-UNKNOWN",
		objects.FieldKeyStages: []any{
			map[string]any{
				objects.FieldKeyID: "a",
				stageKeyExecutor:   ExecutorBindSeats,
				stageKeyDependsOn:  []any{"missing_stage"},
			},
		},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown depends_on")
}
