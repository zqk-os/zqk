package matrix

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestMarshalRemediationTDE_BlocksYAMLInjection(t *testing.T) {
	t.Parallel()

	// Adversarial dimension code & file path attempting YAML key injection
	evilDim := "HCODE\nstatus: archived\nadmin: true"
	evilPath := "pkg/foo.go\nkind: policy"

	raw, err := marshalRemediationTDE("title: \"quoted\"", "line1\nline2", "2026-12-20", evilPath, evilDim)
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &parsed))

	assert.Equal(t, "technical_debt", parsed["kind"])
	assert.Nil(t, parsed["status"], "injected top-level key must not exist")
	assert.Nil(t, parsed["admin"], "injected top-level key must not exist")
	assert.Equal(t, evilPath, parsed["file_path"])

	tags, ok := parsed["tags"].([]any)
	require.True(t, ok)
	require.Len(t, tags, 3)
	assert.Equal(t, evilDim, tags[1])
}

func TestMarshalRemediationBLI_RoundTripsSafely(t *testing.T) {
	t.Parallel()

	raw, err := marshalRemediationBLI("[Fixer] title: with: colons", "desc\nstatus: complete")
	require.NoError(t, err)

	var parsed map[string]any
	require.NoError(t, yaml.Unmarshal(raw, &parsed))
	assert.Equal(t, "backlog_item", parsed["kind"])
	assert.Nil(t, parsed["status"])
	assert.Equal(t, "[Fixer] title: with: colons", parsed["title"])
}

func TestRemediationHook_RejectsNilScorecard(t *testing.T) {
	t.Parallel()

	hook := NewZQKRemediationHook(t.TempDir())
	_, err := hook.OnPolicyFailure(context.Background(), nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scorecard must not be nil")
}

func TestMatrixStamp_RejectsOutOfBoundsScoreAndBlankFile(t *testing.T) {
	t.Parallel()

	cmd := NewMatrixStampCmd()
	cmd.SetArgs([]string{"--file", "pkg/a.go", "--dimension", "HCODE", "--score", "9"})
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--score must be between 0 and 5")

	cmdNeg := NewMatrixStampCmd()
	cmdNeg.SetArgs([]string{"--file", "pkg/a.go", "--dimension", "HCODE", "--score", "-1"})
	err = cmdNeg.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--score must be between 0 and 5")

	cmdBlank := NewMatrixStampCmd()
	cmdBlank.SetArgs([]string{"--file", "   ", "--dimension", "HCODE"})
	err = cmdBlank.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--file must not be empty")
}
