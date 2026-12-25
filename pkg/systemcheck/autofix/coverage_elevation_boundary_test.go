package autofix

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/systemcheck"
)

func TestGetFixDependencyPriority_SingleEqualsAndWorkstream(t *testing.T) {
	tests := []struct {
		name     string
		issue    systemcheck.Issue
		expected int
	}{
		{
			name: "fix command uses single equals for priority_plan_ref",
			issue: systemcheck.Issue{
				Message:    "precondition failed without field prefix",
				FixCommand: "zqk object update BLI-1 --field priority_plan_ref=PRI-100",
			},
			expected: 3,
		},
		{
			name: "fix command uses single equals for workstream_refs",
			issue: systemcheck.Issue{
				Message:    "lifecycle violation",
				FixCommand: "zqk object update BLI-2 --field workstream_refs=WS-1",
			},
			expected: 2,
		},
		{
			name: "fix command uses single equals for unknown field",
			issue: systemcheck.Issue{
				Message:    "lifecycle violation",
				FixCommand: "zqk object update BLI-3 --field title=hello",
			},
			expected: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, GetFixDependencyPriority(tt.issue))
		})
	}
}

func TestSortIssuesByDependency_StableSamePriorityAndTier(t *testing.T) {
	issues := []systemcheck.Issue{
		{Tier: 1, Message: "goal_refs: first"},
		{Tier: 1, Message: "goal_refs: second"},
		{Tier: 1, Message: "goal_refs: third"},
	}

	sorted := SortIssuesByDependency(issues)
	require.Len(t, sorted, 3)
	assert.Equal(t, "goal_refs: first", sorted[0].Message)
	assert.Equal(t, "goal_refs: second", sorted[1].Message)
	assert.Equal(t, "goal_refs: third", sorted[2].Message)
}

func TestAutoFixRuleLoader_ZeroValueEmptyCacheAndTypeCoercion(t *testing.T) {
	// Zero-value loader exercises lazy cache and default config initialization.
	var emptyLoader AutoFixRuleLoader
	emptyStore := &mockRuleStorage{}

	rules, err := emptyLoader.GetRules("/empty-project", emptyStore)
	require.NoError(t, err)
	assert.Nil(t, rules)

	// Second call hits cache with nil slice -> exercises cloneRuleEntries(nil).
	rulesAgain, err := emptyLoader.GetRules("/empty-project", emptyStore)
	require.NoError(t, err)
	assert.Nil(t, rulesAgain)

	// Mixed numeric types (int64, float64) and incomplete rule objects skipped.
	var typedLoader AutoFixRuleLoader
	typedStore := &mockRuleStorage{
		rules: []map[string]any{
			{
				"applies_to_kind":      "",
				"fix_command_template": "zqk object update {object_id}",
			},
			{
				"applies_to_kind":      objects.KindGoal,
				"fix_command_template": "",
			},
			{
				"applies_to_kind":      objects.KindGoal,
				"condition_category":   "integrity",
				"condition_tier":       int64(2),
				"priority":             float64(15),
				"fix_command_template": "zqk object update {object_id} --ids {object_id}",
				"enabled":              true,
			},
		},
	}

	got, err := typedLoader.GetRules("/typed-project", typedStore)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, 2, got[0].ConditionTier)
	assert.Equal(t, 15, got[0].Priority)

	// Category mismatch exercises ConditionCategory filter branch.
	cmd, ok := typedLoader.GetFixCommand("/typed-project", typedStore, objects.KindGoal, "other_category", 2, "", "", "GOAL-1", "", nil)
	assert.False(t, ok)
	assert.Empty(t, cmd)

	// Matching query executes placeholder substitution and --ids stripping.
	cmd, ok = typedLoader.GetFixCommand("/typed-project", typedStore, objects.KindGoal, "integrity", 2, "", "", "GOAL-1", "", nil)
	require.True(t, ok)
	assert.Equal(t, "zqk object update GOAL-1 GOAL-1", cmd)
}

func TestSubstituteFixCommandPlaceholders_StripsDeprecatedIDsFlags(t *testing.T) {
	tests := []struct {
		name     string
		template string
		want     string
	}{
		{
			name:     "system check with --ids space",
			template: "zqk system check --ids {object_id} --auto-fix",
			want:     "zqk system check GOAL-7 --auto-fix",
		},
		{
			name:     "object delete with --ids equals",
			template: "zqk object delete --ids={object_id}",
			want:     "zqk object delete GOAL-7",
		},
		{
			name:     "object update with both --ids forms",
			template: "zqk object update --ids {object_id} --ids={object_id}",
			want:     "zqk object update GOAL-7 GOAL-7",
		},
		{
			name:     "unrelated command preserves --ids flag",
			template: "zqk custom tool --ids {object_id}",
			want:     "zqk custom tool --ids GOAL-7",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SubstituteFixCommandPlaceholders(tt.template, "goal", "validation", 1, "R1", "msg", "GOAL-7", "title")
			assert.Equal(t, tt.want, got)
		})
	}
}
