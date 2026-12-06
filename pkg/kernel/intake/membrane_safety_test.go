package intake

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntakeMembrane_NilAndNonFiniteThresholdGuards(t *testing.T) {
	var nilM *IntakeMembrane
	_, err := nilM.ProcessIntake([]IntakeRequest{{ID: "R1", Title: "T1"}})
	assert.Error(t, err)
	_, err = nilM.ClusterRequests([]IntakeRequest{{ID: "R1", Title: "T1"}})
	assert.Error(t, err)

	// Nil option and NaN/Inf/out-of-range thresholds must be safely ignored.
	m := NewIntakeMembrane(
		nil,
		WithSimilarityThreshold(math.NaN()),
		WithSimilarityThreshold(math.Inf(1)),
		WithSimilarityThreshold(-0.5),
		WithSimilarityThreshold(1.5),
	)
	assert.Equal(t, SimilarityThreshold, m.similarityThreshold)

	res, err := m.ProcessIntake([]IntakeRequest{
		{ID: "R1", Title: "Alpha storage cache", DomainCategory: "storage"},
	})
	require.NoError(t, err)
	assert.Len(t, res.Clusters, 1)
}
