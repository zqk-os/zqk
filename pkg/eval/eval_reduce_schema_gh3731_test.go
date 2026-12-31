package eval

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestLoadScenarioSet_StrictYAMLAndSingleScenario_GH3731(t *testing.T) {
	root := t.TempDir()

	singlePath := filepath.Join(root, "single.yaml")
	singleYAML := `id: SCN-SINGLE
title: Single Scenario
task: Write review.md
rubric_id: review
`
	require.NoError(t, fileutil.WriteFile(singlePath, []byte(singleYAML), paths.FilePerm644))
	set, err := LoadScenarioSet(singlePath)
	require.NoError(t, err)
	require.Len(t, set.Scenarios, 1)
	assert.Equal(t, "SCN-SINGLE", set.Scenarios[0].ID)
	require.NoError(t, ValidateScenarioSet(set, ""))

	badSinglePath := filepath.Join(root, "bad-single.yaml")
	badSingleYAML := `id: SCN-BAD
task: Write review.md
rubric_ref: review
`
	require.NoError(t, fileutil.WriteFile(badSinglePath, []byte(badSingleYAML), paths.FilePerm644))
	_, err = LoadScenarioSet(badSinglePath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "rubric_ref")
}
