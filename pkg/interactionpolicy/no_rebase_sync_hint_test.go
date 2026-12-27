package interactionpolicy

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// assertNoRebaseRecommendation fails when text suggests rebasing; the only
// permitted mention is the POL-WORKFLOW-003 prohibition "never rebase".
func assertNoRebaseRecommendation(t *testing.T, label, text string) {
	t.Helper()
	lower := strings.ToLower(text)
	assert.NotContains(t, lower, "git rebase", "%s recommends git rebase: %q", label, text)
	assert.NotContains(t, strings.ReplaceAll(lower, "never rebase", ""), "rebase", "%s mentions rebase outside the prohibition: %q", label, text)
}

func TestStaleBaseGuidingStep_RecommendsMergeNeverRebase(t *testing.T) {
	t.Parallel()
	res := Evaluate(nil, EventStaleBaseBlocked)
	require.True(t, res.Matched)
	require.NotNil(t, res.Step)
	assert.Equal(t, "POL-WORKFLOW-003", res.Step.PolicyID)

	assertNoRebaseRecommendation(t, "GuidingStep", res.Step.GuidingStep)
	assertNoRebaseRecommendation(t, "CommandHint", res.Step.CommandHint)
	assert.Contains(t, res.Step.GuidingStep, "git fetch origin && git merge --no-edit origin/main")
	assert.Contains(t, res.Step.GuidingStep, "git fetch origin && git merge --ff-only origin/main")
	assert.Contains(t, res.Step.GuidingStep, "Never rebase or force-push")
	assert.Equal(t, "git fetch origin && git merge --no-edit origin/main", res.Step.CommandHint)
}

func TestCatalog_NoStepRecommendsRebase(t *testing.T) {
	t.Parallel()
	require.NotEmpty(t, catalog)
	for _, entry := range catalog {
		label := strings.Join(entry.events, ",")
		assertNoRebaseRecommendation(t, label+" GuidingStep", entry.step.GuidingStep)
		assertNoRebaseRecommendation(t, label+" CommandHint", entry.step.CommandHint)
	}
}
