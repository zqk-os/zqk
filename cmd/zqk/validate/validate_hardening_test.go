package validate

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestComputeTestCaseHash_BlocksPathTraversalAndOutsideAbsolutePaths(t *testing.T) {
	t.Parallel()

	outer := t.TempDir()
	projectRoot := filepath.Join(outer, "project")
	require.NoError(t, fileutil.MkdirAll(projectRoot, 0o755))

	secretFile := filepath.Join(outer, "secret.txt")
	require.NoError(t, fileutil.WriteStandardFile(secretFile, []byte("top-secret")))

	insideFile := filepath.Join(projectRoot, "ok.txt")
	require.NoError(t, fileutil.WriteStandardFile(insideFile, []byte("safe")))

	// Relative traversal must fail closed
	_, err := computeTestCaseHash(projectRoot, []string{"../secret.txt"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes project root")

	// Absolute path outside projectRoot must fail closed
	_, err = computeTestCaseHash(projectRoot, []string{secretFile})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes project root")

	// NUL byte / blank path must fail closed
	_, err = computeTestCaseHash(projectRoot, []string{"ok\x00.txt"})
	require.Error(t, err)
	_, err = computeTestCaseHash(projectRoot, []string{"   "})
	require.Error(t, err)

	// Valid relative and in-root absolute paths succeed
	h1, err := computeTestCaseHash(projectRoot, []string{"ok.txt"})
	require.NoError(t, err)
	assert.Len(t, h1, 64)

	h2, err := computeTestCaseHash(projectRoot, []string{insideFile})
	require.NoError(t, err)
	assert.Len(t, h2, 64)
}

func TestExtractArtifactRefs_SupportsStringAndAnySlices(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{"a.go", "b.go"}, extractArtifactRefs([]string{"a.go", "  ", "b.go"}))
	assert.Equal(t, []string{"a.go"}, extractArtifactRefs([]any{"a.go", 42, "", "   "}))
	assert.Nil(t, extractArtifactRefs(nil))
	assert.Nil(t, extractArtifactRefs(123))
}

func TestAssembleTree_DeterministicGoalOrder(t *testing.T) {
	t.Parallel()

	planObj := map[string]any{
		objects.FieldKeyID:     "PRI-1",
		objects.FieldKeyTitle:  "Plan",
		objects.FieldKeyStatus: objects.ObjectStatusActive,
	}
	entities := &treeEntities{
		goals: []map[string]any{
			{objects.FieldKeyID: "GOAL-Z", objects.FieldKeyTitle: "Z", objects.FieldKeyPriorityPlanRef: "PRI-1"},
			{objects.FieldKeyID: "GOAL-A", objects.FieldKeyTitle: "A", objects.FieldKeyPriorityPlanRef: "PRI-1"},
			{objects.FieldKeyID: "GOAL-M", objects.FieldKeyTitle: "M", objects.FieldKeyPriorityPlanRef: "PRI-1"},
		},
	}

	for i := 0; i < 20; i++ {
		root := assembleTree("PRI-1", planObj, entities)
		require.Len(t, root.Children, 3)
		assert.Equal(t, "GOAL-A", root.Children[0].ID)
		assert.Equal(t, "GOAL-M", root.Children[1].ID)
		assert.Equal(t, "GOAL-Z", root.Children[2].ID)
	}
}
