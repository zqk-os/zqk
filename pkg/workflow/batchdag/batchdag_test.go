package batchdag

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
)

func TestBuild_DisjointTasksLandInSameWave(t *testing.T) {
	t.Parallel()
	proj := t.TempDir()

	plan := Build(proj, "PRI-WAVE-001", []TaskInput{
		{ID: "BLI-003", Title: "Docs update", TargetFiles: []string{"docs/guide.md"}},
		{ID: "BLI-001", Title: "Paths helper", TargetFiles: []string{"pkg/paths/agent_worktree.go"}},
		{ID: "BLI-002", Title: "Workflow helper", TargetPackages: []string{"pkg/workflow/batchdag"}},
	})

	require.Equal(t, "PRI-WAVE-001", plan.PlanID)
	require.Equal(t, "integration/PRI-WAVE-001", plan.PlanBranch)
	require.Equal(t, 3, plan.TotalTasks)
	require.Equal(t, 1, plan.TotalWaves)

	batches := plan.Batches()
	require.Len(t, batches, 1)
	require.Len(t, batches[0], 3)

	assert.Equal(t, "BLI-001", batches[0][0].ID)
	assert.Equal(t, "BLI-002", batches[0][1].ID)
	assert.Equal(t, "BLI-003", batches[0][2].ID)

	for _, task := range batches[0] {
		assert.Equal(t, 1, task.Wave)
		assert.Equal(t, paths.AgentWorktreeDir(proj, task.ID), task.WorktreePath)
		assert.Equal(t, "task/"+task.ID, task.Branch)
	}
}

func TestBuild_OverlappingFilesAndPackagesSequenced(t *testing.T) {
	t.Parallel()
	proj := t.TempDir()

	plan := Build(proj, "PRI-OVERLAP-001", []TaskInput{
		{ID: "BLI-001", Title: "Edit paths package", TargetPackages: []string{"pkg/paths"}},
		{ID: "BLI-002", Title: "Edit specific file in paths", TargetFiles: []string{"./pkg/paths/agent_worktree.go"}},
		{ID: "BLI-003", Title: "Disjoint CLI change", TargetFiles: []string{"cmd/zqk/plan/branch.go"}},
		{ID: "BLI-004", Title: "Second edit to branch.go", TargetFiles: []string{"cmd/zqk/plan/branch.go"}},
	})

	require.Equal(t, 4, plan.TotalTasks)
	require.Equal(t, 2, plan.TotalWaves)

	batches := plan.Batches()
	require.Len(t, batches, 2)

	assert.Equal(t, []string{"BLI-001", "BLI-003"}, waveIDs(batches[0]))
	assert.Equal(t, []string{"BLI-002", "BLI-004"}, waveIDs(batches[1]))
}

func TestBuild_DependsOnEdgesSequenceDisjointTasks(t *testing.T) {
	t.Parallel()
	proj := t.TempDir()

	plan := Build(proj, "PRI-DEP-001", []TaskInput{
		{ID: "BLI-A", Title: "Foundation", TargetFiles: []string{"pkg/a/a.go"}},
		{ID: "BLI-B", Title: "Consumer 1", TargetFiles: []string{"pkg/b/b.go"}, DependsOn: []string{"BLI-A"}},
		{ID: "BLI-C", Title: "Consumer 2", TargetFiles: []string{"pkg/c/c.go"}, DependsOn: []string{"BLI-A"}},
		{ID: "BLI-D", Title: "Finalizer", TargetFiles: []string{"pkg/d/d.go"}, DependsOn: []string{"BLI-B", "BLI-C"}},
	})

	require.Equal(t, 4, plan.TotalTasks)
	require.Equal(t, 3, plan.TotalWaves)

	batches := plan.Batches()
	assert.Equal(t, []string{"BLI-A"}, waveIDs(batches[0]))
	assert.Equal(t, []string{"BLI-B", "BLI-C"}, waveIDs(batches[1]))
	assert.Equal(t, []string{"BLI-D"}, waveIDs(batches[2]))
}

func TestBuild_DeterministicAcrossInputPermutationsAndCycles(t *testing.T) {
	t.Parallel()
	proj := t.TempDir()

	inA := []TaskInput{
		{ID: "BLI-2", Title: "Two", DependsOn: []string{"BLI-1"}, TargetFiles: []string{"pkg/x/x.go"}},
		{ID: "BLI-1", Title: "One", DependsOn: []string{"BLI-2"}, TargetFiles: []string{"pkg/y/y.go"}},
		{ID: "BLI-3", Title: "Three", TargetFiles: []string{"pkg/z/z.go"}},
	}
	inB := slices.Clone(inA)
	slices.Reverse(inB)

	planA := Build(proj, "PRI-CYCLE-001", inA)
	planB := Build(proj, "PRI-CYCLE-001", inB)

	require.Equal(t, planA, planB)
	require.Equal(t, 3, planA.TotalTasks)
	// BLI-3 has no deps so runs in Wave 1; cycle between BLI-1 and BLI-2 breaks deterministically (BLI-1 then BLI-2).
	batches := planA.Batches()
	require.Len(t, batches, 3)
	assert.Equal(t, []string{"BLI-3"}, waveIDs(batches[0]))
	assert.Equal(t, []string{"BLI-1"}, waveIDs(batches[1]))
	assert.Equal(t, []string{"BLI-2"}, waveIDs(batches[2]))
}

func TestTaskInputFromObject_ExtractsDependenciesAndDomains(t *testing.T) {
	t.Parallel()
	obj := map[string]any{
		objects.FieldKeyID:             "BLI-OBJ-001",
		objects.FieldKeyTitle:          "Wire batch DAG",
		objects.FieldKeyPersonaRef:     "PER-ENGINEER",
		objects.FieldKeyModelTier:      "tier_2_simple",
		objects.FieldKeyCapabilityType: "go_ast",
		objects.FieldKeyBlockedByRefs:  []any{"BLI-OBJ-000"},
		"depends_on":                   []any{"BLI-OBJ-000", "BLI-PRE-001"},
		"target_files":                 []any{"cmd/zqk/agent/orchestrate.go"},
		"target_packages":              []any{"pkg/workflow/batchdag"},
	}

	in := TaskInputFromObject(obj, "ATK-999")
	assert.Equal(t, "BLI-OBJ-001", in.ID)
	assert.Equal(t, "ATK-999", in.AgentTaskID)
	assert.Equal(t, "PER-ENGINEER", in.PersonaRef)
	assert.Equal(t, "tier_2_simple", in.ModelTier)
	assert.Equal(t, "go_ast", in.Capability)
	assert.Equal(t, []string{"BLI-OBJ-000", "BLI-PRE-001"}, in.DependsOn)
	assert.Equal(t, []string{"cmd/zqk/agent/orchestrate.go", "pkg/workflow/batchdag"}, in.ConflictDomains)

	proj := t.TempDir()
	plan := Build(proj, "PRI-OBJ-001", []TaskInput{in})
	require.Len(t, plan.Waves, 1)
	require.Len(t, plan.Waves[0].Tasks, 1)
	// When AgentTaskID is set, worktree path is keyed by AgentTaskID.
	assert.Equal(t, paths.AgentWorktreeDir(proj, "ATK-999"), plan.Waves[0].Tasks[0].WorktreePath)
}

func waveIDs(tasks []BatchTask) []string {
	ids := make([]string, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.ID)
	}
	return ids
}
