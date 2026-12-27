package whatsnext

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKernelHealthFocusParts_StaleBaseRecommendsMergeNeverRebase(t *testing.T) {
	t.Parallel()
	parts := appendKernelHealthFocusParts(nil, KernelAmbience{Available: true, BranchBehind: 2}, "")

	var stale string
	for _, p := range parts {
		if strings.Contains(p, "STALE BRANCH BASE") {
			stale = p
		}
	}
	require.NotEmpty(t, stale, "stale-base focus part missing from %q", parts)
	assert.Contains(t, stale, "behind origin/main by 2 commit(s)")
	assert.Contains(t, stale, "git fetch origin && git merge --no-edit origin/main")
	assert.Contains(t, stale, "git merge --ff-only origin/main")
	assert.NotContains(t, stale, "git rebase")
	assert.NotContains(t, strings.ReplaceAll(strings.ToLower(stale), "never rebase", ""), "rebase")
}
