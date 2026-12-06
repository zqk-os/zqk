package intake

import (
	"math"
	"testing"
)

func TestIntakeMembrane_NilAndNonFiniteThresholdGuards(t *testing.T) {
	var nilMembrane *IntakeMembrane
	if _, err := nilMembrane.ProcessIntake([]IntakeRequest{{ID: "1", Title: "t"}}); err == nil {
		t.Fatal("expected error from nil IntakeMembrane.ProcessIntake")
	}
	if _, err := nilMembrane.ClusterRequests([]IntakeRequest{{ID: "1", Title: "t"}}); err == nil {
		t.Fatal("expected error from nil IntakeMembrane.ClusterRequests")
	}

	m := NewIntakeMembrane(nil, WithSimilarityThreshold(math.NaN()), WithSimilarityThreshold(-0.5), WithSimilarityThreshold(2.0))
	if m.similarityThreshold != SimilarityThreshold {
		t.Fatalf("expected invalid thresholds to be ignored, got %v", m.similarityThreshold)
	}
}
