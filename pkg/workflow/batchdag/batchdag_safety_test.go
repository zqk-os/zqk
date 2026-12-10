package batchdag

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuild_GoWildcardPackageConflictsWithFileInPackage(t *testing.T) {
	t.Parallel()
	proj := t.TempDir()

	plan := Build(proj, "PRI-WILDCARD-001", []TaskInput{
		{ID: "BLI-001", Title: "Package wildcard", TargetPackages: []string{"./pkg/paths/..."}},
		{ID: "BLI-002", Title: "Single file inside package", TargetFiles: []string{"pkg/paths/agent_worktree.go"}},
	})

	require.Equal(t, 2, plan.TotalTasks)
	require.Equal(t, 2, plan.TotalWaves, "wildcard ./pkg/paths/... must conflict with pkg/paths/agent_worktree.go")
	batches := plan.Batches()
	assert.Equal(t, []string{"BLI-001"}, waveIDs(batches[0]))
	assert.Equal(t, []string{"BLI-002"}, waveIDs(batches[1]))
}

func TestBranchNames_AvoidGitDotLockSuffix(t *testing.T) {
	t.Parallel()

	planBranch := PlanBranchName("PRI-foo.lock")
	assert.False(t, strings.HasSuffix(strings.ToLower(planBranch), ".lock"), "branch must not end in .lock: %q", planBranch)
	assert.Equal(t, "integration/PRI-foo-lock", planBranch)

	taskBranch := TaskBranchName("BLI-bar.LOCK")
	assert.False(t, strings.HasSuffix(strings.ToLower(taskBranch), ".lock"), "branch must not end in .lock: %q", taskBranch)
	assert.Equal(t, "task/BLI-bar-lock", taskBranch)
}

func TestTaskInputFromObject_StringSliceFiltersNone(t *testing.T) {
	t.Parallel()

	in := TaskInputFromObject(map[string]any{
		"id":              "BLI-NONE-1",
		"title":           "Filter none sentinel",
		"depends_on":      []string{"none", "NONE", "BLI-REAL-1"},
		"target_packages": []string{" none ", "./pkg/foo/..."},
	}, "")

	assert.Equal(t, []string{"BLI-REAL-1"}, in.DependsOn)
	assert.Equal(t, []string{"./pkg/foo/..."}, in.TargetPackages)
}
