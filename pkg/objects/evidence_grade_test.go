package objects

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMeetsMinimumEvidenceGrade(t *testing.T) {
	ok, err := MeetsMinimumEvidenceGrade("", "")
	require.NoError(t, err)
	assert.True(t, ok)

	// Criterion requiring executed cannot be completed by replayed, simulated, attested, or empty.
	for _, weak := range []string{"replayed", "simulated", "attested", ""} {
		ok, err := MeetsMinimumEvidenceGrade(weak, string(EvidenceGradeExecuted))
		assert.False(t, ok, "expected %q to fail minimum executed", weak)
		assert.Error(t, err)
	}

	ok, err = MeetsMinimumEvidenceGrade("executed", string(EvidenceGradeExecuted))
	require.NoError(t, err)
	assert.True(t, ok)

	// Executed satisfies replayed, simulated, attested.
	for _, minG := range []string{"replayed", "simulated", "attested"} {
		ok, err := MeetsMinimumEvidenceGrade("executed", minG)
		require.NoError(t, err)
		assert.True(t, ok)
	}

	// Replayed satisfies replayed, simulated, attested, but not executed.
	ok, err = MeetsMinimumEvidenceGrade("replayed", "simulated")
	require.NoError(t, err)
	assert.True(t, ok)

	// Unknown grade fails closed.
	ok, err = MeetsMinimumEvidenceGrade("guessed", "attested")
	assert.False(t, ok)
	assert.Error(t, err)
}
