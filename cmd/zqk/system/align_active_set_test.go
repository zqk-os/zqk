package system

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/testkit"
	"github.com/zqk-os/zqk/pkg/zqkenv"
)

// TestAlign_ActiveStrategicSet_Issue2862 covers the acceptance checks from GH #2862:
// active-only scoring, parked items, --include-inactive, and --vision scoping.
func TestAlign_ActiveStrategicSet_Issue2862(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{})
	t.Setenv(zqkenv.ProjectRoot().Name(), proj.Root)

	store := &mockAlignStorage{
		objects: map[string]map[string]any{
			"VIS-1": {
				objects.FieldKeyID:     "VIS-1",
				"_kind":                objects.KindVision,
				objects.FieldKeyStatus: objects.ObjectStatusActive,
			},
			"VIS-2": {
				objects.FieldKeyID:     "VIS-2",
				"_kind":                objects.KindVision,
				objects.FieldKeyStatus: objects.ObjectStatusDraft,
			},
			"GOAL-1": {
				objects.FieldKeyID:        "GOAL-1",
				"_kind":                   objects.KindGoal,
				objects.FieldKeyStatus:    objects.ObjectStatusActive,
				objects.FieldKeyVisionRef: "VIS-1",
			},
			"GOAL-2": {
				objects.FieldKeyID:        "GOAL-2",
				"_kind":                   objects.KindGoal,
				objects.FieldKeyStatus:    objects.ObjectStatusProposed,
				objects.FieldKeyVisionRef: "VIS-2",
			},
			"BLI-1": {
				objects.FieldKeyID:       "BLI-1",
				"_kind":                  objects.KindBacklogItem,
				objects.FieldKeyStatus:   objects.ObjectStatusPlanned,
				objects.FieldKeyGoalRefs: []string{"GOAL-1"},
			},
			"BLI-2": {
				objects.FieldKeyID:       "BLI-2",
				"_kind":                  objects.KindBacklogItem,
				objects.FieldKeyStatus:   objects.ObjectStatusPlanned,
				objects.FieldKeyGoalRefs: []string{"GOAL-2"},
			},
			"BLI-GAP": {
				objects.FieldKeyID:     "BLI-GAP",
				"_kind":                objects.KindBacklogItem,
				objects.FieldKeyStatus: objects.ObjectStatusPlanned,
			},
		},
	}

	t.Run("ActiveSet_ScoresOnlyActiveGoals_ParksInactive", func(t *testing.T) {
		cmd := NewAlignCmd()
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		initTestAlignContext(t, cmd, proj.Root, store, &outBuf)
		_ = cmd.Flags().Set("format", "json")

		err := runAlign(cmd, false, "", false, false, false, "")
		require.NoError(t, err)

		var res map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &res))
		assert.Equal(t, 50.0, res["alignment_score"])
		assert.Equal(t, "VIS-1", res["active_vision"])
		assert.Equal(t, float64(1), res["goals_count"])

		alignment, _ := res["alignment"].(map[string]any)
		gw, _ := alignment["goal_work"].(map[string]any)
		assert.Equal(t, float64(1), gw["items_with_goals"])
		assert.Equal(t, float64(1), gw["items_without_goals"])
		assert.Equal(t, float64(1), gw["items_parked"])
		assert.Equal(t, float64(2), gw["scorable_items"])

		parked, ok := res["parked"].([]any)
		require.True(t, ok)
		require.Len(t, parked, 1)
		assert.Equal(t, "BLI-2", parked[0].(map[string]any)[objects.FieldKeyID])
	})

	t.Run("SwitchActiveGoal_ChangesScore", func(t *testing.T) {
		// Simulate activating vision 2 / goal 2 and parking vision 1 / goal 1.
		store.objects["VIS-1"][objects.FieldKeyStatus] = objects.ObjectStatusDraft
		store.objects["VIS-2"][objects.FieldKeyStatus] = objects.ObjectStatusActive
		store.objects["GOAL-1"][objects.FieldKeyStatus] = objects.ObjectStatusProposed
		store.objects["GOAL-2"][objects.FieldKeyStatus] = objects.ObjectStatusActive
		t.Cleanup(func() {
			store.objects["VIS-1"][objects.FieldKeyStatus] = objects.ObjectStatusActive
			store.objects["VIS-2"][objects.FieldKeyStatus] = objects.ObjectStatusDraft
			store.objects["GOAL-1"][objects.FieldKeyStatus] = objects.ObjectStatusActive
			store.objects["GOAL-2"][objects.FieldKeyStatus] = objects.ObjectStatusProposed
		})

		cmd := NewAlignCmd()
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		initTestAlignContext(t, cmd, proj.Root, store, &outBuf)
		_ = cmd.Flags().Set("format", "json")

		err := runAlign(cmd, false, "", false, false, false, "")
		require.NoError(t, err)

		var res map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &res))
		assert.Equal(t, 50.0, res["alignment_score"])
		assert.Equal(t, "VIS-2", res["active_vision"])

		parked, ok := res["parked"].([]any)
		require.True(t, ok)
		require.Len(t, parked, 1)
		assert.Equal(t, "BLI-1", parked[0].(map[string]any)[objects.FieldKeyID])
	})

	t.Run("IncludeInactive_ShowsBothSets", func(t *testing.T) {
		cmd := NewAlignCmd()
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		initTestAlignContext(t, cmd, proj.Root, store, &outBuf)
		_ = cmd.Flags().Set("format", "json")

		err := runAlign(cmd, false, "", false, false, true, "")
		require.NoError(t, err)

		var res map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &res))
		assert.Equal(t, true, res["include_inactive"])
		assert.Equal(t, float64(2), res["goals_count"])
		// Both BLIs aligned; only gap remains.
		assert.Equal(t, 66.67, res["alignment_score"])
		_, hasParked := res["parked"]
		assert.False(t, hasParked)
	})

	t.Run("VisionFilter_ScopesToVisionGoals", func(t *testing.T) {
		cmd := NewAlignCmd()
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		initTestAlignContext(t, cmd, proj.Root, store, &outBuf)
		_ = cmd.Flags().Set("format", "json")

		err := runAlign(cmd, false, "", false, false, true, "VIS-2")
		require.NoError(t, err)

		var res map[string]any
		require.NoError(t, json.Unmarshal(outBuf.Bytes(), &res))
		assert.Equal(t, "VIS-2", res["vision_filter"])
		assert.Equal(t, float64(1), res["goals_count"])
		assert.Equal(t, 50.0, res["alignment_score"])
	})

	t.Run("ScoreOnly_UsesActiveSet", func(t *testing.T) {
		cmd := NewAlignCmd()
		var outBuf bytes.Buffer
		cmd.SetOut(&outBuf)
		initTestAlignContext(t, cmd, proj.Root, store, &outBuf)

		err := runAlign(cmd, false, "", true, false, false, "")
		require.NoError(t, err)
		assert.Equal(t, "50.0\n", outBuf.String())
	})
}

func TestNewAlignCmd_HasIncludeInactiveAndVisionFlags(t *testing.T) {
	cmd := NewAlignCmd()
	assert.NotNil(t, cmd.Flags().Lookup("include-inactive"))
	assert.NotNil(t, cmd.Flags().Lookup("vision"))
}
