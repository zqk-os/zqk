package batchdag

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/objects"
)

func TestBuild_Issue3836_DependencyRefsAndOverlapWarnings(t *testing.T) {
	items := []map[string]any{
		{
			objects.FieldKeyID:    "BLI-A",
			objects.FieldKeyTitle: "First item",
			"target_files":        []string{"pkg/shared/foo.go"},
		},
		{
			objects.FieldKeyID:    "BLI-B",
			objects.FieldKeyTitle: "Second item touching same file",
			"target_files":        []string{"pkg/shared/foo.go"},
		},
		{
			objects.FieldKeyID:    "BLI-C",
			objects.FieldKeyTitle: "Dependent item via dependency_refs",
			"dependency_refs":     []string{"BLI-A"},
			"target_files":        []string{"pkg/other/bar.go"},
		},
	}

	inputs := make([]TaskInput, 0, len(items))
	for _, it := range items {
		inputs = append(inputs, TaskInputFromObject(it, ""))
	}

	plan := Build("/tmp/proj", "PRI-3836", inputs)
	require.Equal(t, 2, plan.TotalWaves)
	assert.NotEmpty(t, plan.Warnings)
	assert.Contains(t, plan.Warnings[0], "BLI-B")
	assert.Contains(t, plan.Warnings[0], "pkg/shared/foo.go")

	wave2IDs := make([]string, 0, len(plan.Waves[1].Tasks))
	for _, task := range plan.Waves[1].Tasks {
		wave2IDs = append(wave2IDs, task.ID)
	}
	assert.Contains(t, wave2IDs, "BLI-B")
	assert.Contains(t, wave2IDs, "BLI-C")
}
