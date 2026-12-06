package graph

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestDiscoverNodeToOutput(t *testing.T) {
	var nilNode *discoverNode
	assert.Nil(t, nilNode.toOutput())

	tree := &discoverNode{
		id:    "GOAL-1",
		kind:  "goal",
		title: "Root Goal",
		children: []*discoverNode{
			{
				id:    "REQ-1",
				kind:  "requirement",
				title: "Child Requirement",
				children: []*discoverNode{
					{
						id:    "CRIT-1",
						kind:  "criteria",
						title: "Leaf Criterion",
					},
				},
			},
		},
	}

	out := tree.toOutput()
	require.NotNil(t, out)
	assert.Equal(t, "GOAL-1", out.ID)
	assert.Equal(t, "goal", out.Kind)
	assert.Equal(t, "Root Goal", out.Title)
	require.Len(t, out.Children, 1)
	assert.Equal(t, "REQ-1", out.Children[0].ID)
	require.Len(t, out.Children[0].Children, 1)
	assert.Equal(t, "CRIT-1", out.Children[0].Children[0].ID)
	assert.Empty(t, out.Children[0].Children[0].Children)
}

func TestOutputDiscoverTree_StructuredAndText(t *testing.T) {
	tree := &discoverNode{
		id:    "GOAL-10",
		kind:  "goal",
		title: "Structured Graph Discovery",
		children: []*discoverNode{
			{
				id:    "REQ-10",
				kind:  "requirement",
				title: "Structured Output Parity",
			},
		},
	}

	t.Run("json", func(t *testing.T) {
		mock := &mockElevationStorage{}
		cmd := NewDiscoverCmd()
		cmd.Flags().String("format", "", "")
		require.NoError(t, cmd.Flags().Set("format", "json"))
		_, buf := setupElevationCmdWithMockStorage(t, cmd, mock)

		require.NoError(t, outputDiscoverTree(cmd, tree))

		var decoded discoverOutputNode
		require.NoError(t, json.Unmarshal(buf.Bytes(), &decoded))
		assert.Equal(t, "GOAL-10", decoded.ID)
		assert.Equal(t, "goal", decoded.Kind)
		assert.Equal(t, "Structured Graph Discovery", decoded.Title)
		require.Len(t, decoded.Children, 1)
		assert.Equal(t, "REQ-10", decoded.Children[0].ID)
	})

	t.Run("yaml", func(t *testing.T) {
		mock := &mockElevationStorage{}
		cmd := NewDiscoverCmd()
		cmd.Flags().String("format", "", "")
		require.NoError(t, cmd.Flags().Set("format", "yaml"))
		_, buf := setupElevationCmdWithMockStorage(t, cmd, mock)

		require.NoError(t, outputDiscoverTree(cmd, tree))

		var decoded discoverOutputNode
		require.NoError(t, yaml.Unmarshal(buf.Bytes(), &decoded))
		assert.Equal(t, "GOAL-10", decoded.ID)
		assert.Equal(t, "goal", decoded.Kind)
		assert.Equal(t, "Structured Graph Discovery", decoded.Title)
		require.Len(t, decoded.Children, 1)
		assert.Equal(t, "REQ-10", decoded.Children[0].ID)
	})

	t.Run("text", func(t *testing.T) {
		mock := &mockElevationStorage{}
		cmd := NewDiscoverCmd()
		cmd.Flags().String("format", "", "")
		_, buf := setupElevationCmdWithMockStorage(t, cmd, mock)

		require.NoError(t, outputDiscoverTree(cmd, tree))

		got := buf.String()
		assert.Contains(t, got, "Relationship Discovery for:")
		assert.Contains(t, got, "GOAL-10")
		assert.Contains(t, got, "REQ-10")
	})
}
