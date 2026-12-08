package systemcheck

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/pipeline"
)

func TestHandCASSystemCheck_ErrorAndBoundaryPaths(t *testing.T) {
	// 1. HandCASSystemCheckError.Error formatting
	checkErr := &HandCASSystemCheckError{
		Kind:        "goal",
		KindsDir:    "/tmp/goals",
		Duplicates:  []DuplicateIDEntry{{ObjectID: "G-1", Paths: []string{"a", "b"}}},
		OrphanPaths: []string{"c"},
	}
	assert.Contains(t, checkErr.Error(), `kind "goal"`)
	assert.Contains(t, checkErr.Error(), "1 duplicate IDs")
	assert.Contains(t, checkErr.Error(), "1 orphan paths")

	// 2. Empty kindDir or kind fails closed
	_, err := RunSystemCheckForHandCASAndDupIDs(nil, "", "goal") //nolint:staticcheck // intentionally testing nil context fallback
	require.Error(t, err)
	_, err = RunSystemCheckForHandCASAndDupIDs(nil, t.TempDir(), "") //nolint:staticcheck // intentionally testing nil context fallback
	require.Error(t, err)

	// 3. Nil context succeeds on empty valid dir
	res, err := RunSystemCheckForHandCASAndDupIDs(nil, t.TempDir(), "goal") //nolint:staticcheck // intentionally testing nil context fallback
	require.NoError(t, err)
	assert.Equal(t, 0, res.Violations)

	// 4. Non-existent directory fails in list stage
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	_, err = RunSystemCheckForHandCASAndDupIDs(t.Context(), missingDir, "goal")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to read kind dir")

	// 5. Pipeline stages reject nil / wrong payload types
	pCtx := &pipeline.Context{Ctx: t.Context()}
	_, err = handCASScanStageListCASFiles(pCtx, "wrong-type")
	require.Error(t, err)
	_, err = handCASScanStagePeekObjectIDs(pCtx, (*handCASScanPayload)(nil))
	require.Error(t, err)
	_, err = handCASScanStageCollectViolations(pCtx, 42)
	require.Error(t, err)

	// 6. BatchRunSystemCheckForHandCASAndDupIDs with nil ctx and nil resolver emits error
	resCh, errCh := BatchRunSystemCheckForHandCASAndDupIDs(nil, []string{"goal"}, nil) //nolint:staticcheck // intentionally testing nil context fallback
	var gotRes []*HandCASSystemCheckResult
	var gotErrs []error
	for r := range resCh {
		gotRes = append(gotRes, r)
	}
	for e := range errCh {
		gotErrs = append(gotErrs, e)
	}
	assert.Empty(t, gotRes)
	require.Len(t, gotErrs, 1)
	assert.Contains(t, gotErrs[0].Error(), `check for kind "goal" failed`)
}
