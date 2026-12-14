package object

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
)

func TestNewActivateCmd_HasSwitchFlag(t *testing.T) {
	cmd := NewActivateCmd()
	require.NotNil(t, cmd.Flags().Lookup("switch"))
	assert.Equal(t, "activate", cmd.Name())
}

func TestNewDeactivateCmd_Registered(t *testing.T) {
	cmd := NewDeactivateCmd()
	assert.Equal(t, "deactivate", cmd.Name())
}

func TestLinkedStrategicChildren_AndActiveVisions(t *testing.T) {
	vision := map[string]any{
		objects.FieldKeyID:          "VIS-1",
		objects.FieldKeyMissionRefs: []string{"MIS-1"},
		objects.FieldKeyGoalRefs:    []any{"GOAL-1"},
	}
	missions := []map[string]any{
		{objects.FieldKeyID: "MIS-1", objects.FieldKeyKind: objects.KindMission, objects.FieldKeyStatus: objects.ObjectStatusActive},
		{objects.FieldKeyID: "MIS-2", objects.FieldKeyKind: objects.KindMission, objects.FieldKeyStatus: objects.ObjectStatusDraft},
	}
	goals := []map[string]any{
		{objects.FieldKeyID: "GOAL-1", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: objects.ObjectStatusActive},
		{objects.FieldKeyID: "GOAL-2", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: objects.ObjectStatusProposed, objects.FieldKeyVisionRef: "VIS-1"},
		{objects.FieldKeyID: "GOAL-3", objects.FieldKeyKind: objects.KindGoal, objects.FieldKeyStatus: objects.ObjectStatusActive, objects.FieldKeyVisionRef: "VIS-2"},
	}

	children := linkedStrategicChildren(vision, missions, goals)
	ids := map[string]bool{}
	for _, c := range children {
		id, _ := c[objects.FieldKeyID].(string)
		ids[id] = true
	}
	assert.True(t, ids["MIS-1"])
	assert.True(t, ids["GOAL-1"])
	assert.True(t, ids["GOAL-2"])
	assert.False(t, ids["MIS-2"])
	assert.False(t, ids["GOAL-3"])

	visions := []map[string]any{
		{objects.FieldKeyID: "VIS-1", objects.FieldKeyStatus: objects.ObjectStatusActive},
		{objects.FieldKeyID: "VIS-2", objects.FieldKeyStatus: objects.ObjectStatusDraft},
	}
	active := findActiveVisions(visions)
	require.Len(t, active, 1)
	assert.Equal(t, "VIS-1", active[0][objects.FieldKeyID])
}

func TestObjectCmd_IncludesActivateDeactivate(t *testing.T) {
	root := NewObjectCmd()
	names := map[string]bool{}
	for _, c := range root.Commands() {
		names[c.Name()] = true
	}
	assert.True(t, names["activate"])
	assert.True(t, names["deactivate"])
}

func TestRefuseVisionActivationWithoutSwitch(t *testing.T) {
	visions := []map[string]any{
		{objects.FieldKeyID: "VIS-1", objects.FieldKeyStatus: objects.ObjectStatusActive},
		{objects.FieldKeyID: "VIS-2", objects.FieldKeyStatus: objects.ObjectStatusDraft},
	}
	others := otherActiveVisions(visions, "VIS-2")
	require.Len(t, others, 1)
	err := refuseVisionActivationWithoutSwitch("VIS-2", others)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--switch")
	assert.Contains(t, err.Error(), "VIS-1")
	assert.NoError(t, refuseVisionActivationWithoutSwitch("VIS-1", otherActiveVisions(visions, "VIS-1")))
}
