package intake

import (
	"errors"
	"math"
	"testing"
)

func TestIntakeMembrane_OptionsAndScopeValidation(t *testing.T) {
	t.Parallel()

	m := NewIntakeMembrane(
		WithSimilarityThreshold(0.55),
		WithSimilarityThreshold(math.Inf(1)),
		WithStrictAntiChain(false),
	)
	if m.similarityThreshold != 0.55 {
		t.Fatalf("expected valid similarity threshold 0.55, got %v", m.similarityThreshold)
	}
	if m.strictAntiChain {
		t.Fatal("expected strictAntiChain to be false")
	}

	// Missing ID or whitespace Title fails closed with ErrMissingOperationalScope.
	for _, badReq := range []IntakeRequest{
		{ID: "   ", Title: "Valid Title"},
		{ID: "REQ-1", Title: "   "},
	} {
		_, err := m.ProcessIntake([]IntakeRequest{badReq})
		if !errors.Is(err, ErrMissingOperationalScope) {
			t.Fatalf("expected ErrMissingOperationalScope for %+v, got %v", badReq, err)
		}
	}

	// With strictAntiChain disabled, 3 unrelated requests in same domain succeed.
	fragmented := []IntakeRequest{
		{ID: "F1", Title: "Alpha parser module", DomainCategory: "ops", TargetPaths: []string{"pkg/a.go"}},
		{ID: "F2", Title: "Beta metrics exporter", DomainCategory: "ops", TargetPaths: []string{"pkg/b.go"}},
		{ID: "F3", Title: "Gamma signal router", DomainCategory: "ops", TargetPaths: []string{"pkg/c.go"}},
	}
	res, err := m.ProcessIntake(fragmented)
	if err != nil {
		t.Fatalf("expected ProcessIntake to succeed with strictAntiChain=false, got %v", err)
	}
	if len(res.Clusters) != 3 || res.TotalInputCount != 3 || res.DeduplicatedCount != 0 {
		t.Fatalf("unexpected synthesis result: %+v", res)
	}
}

func TestIntakeMembrane_ClusteringAndTopologyBoundaries(t *testing.T) {
	t.Parallel()

	m := NewIntakeMembrane()

	// Item 2 clusters with item 0, so when outer loop visits item 1, inner loop skips already-assigned item 2.
	reqs := []IntakeRequest{
		{ID: "R0", Title: "Storage journal flush recovery", DomainCategory: "storage", TargetPaths: []string{"pkg/s/j.go"}},
		{ID: "R1", Title: "Unrelated terminal color renderer", DomainCategory: "ui", TargetPaths: []string{"pkg/ui/c.go"}},
		{ID: "R2", Title: "Storage journal flush verification", DomainCategory: "storage", TargetPaths: []string{"pkg/s/j.go"}},
	}
	clusters, err := m.ClusterRequests(reqs)
	if err != nil {
		t.Fatalf("ClusterRequests failed: %v", err)
	}
	if len(clusters) != 2 {
		t.Fatalf("expected 2 clusters, got %d", len(clusters))
	}

	// Nil and empty clusters fail closed in SynthesizeTopology.
	if _, err := m.SynthesizeTopology(nil); !errors.Is(err, ErrEmptyIntakeRequests) {
		t.Fatalf("expected ErrEmptyIntakeRequests for nil cluster, got %v", err)
	}
	if _, err := m.SynthesizeTopology(&ClusteredWorkstream{}); !errors.Is(err, ErrEmptyIntakeRequests) {
		t.Fatalf("expected ErrEmptyIntakeRequests for empty cluster, got %v", err)
	}

	// All consecutive items overlapping yields ModeSequential.
	seqCluster := &ClusteredWorkstream{
		ClusterID: "CW-SEQ-01",
		Requests: []IntakeRequest{
			{ID: "S1", Title: "Edit shared file step 1", TargetPaths: []string{"pkg/shared.go"}},
			{ID: "S2", Title: "Edit shared file step 2", TargetPaths: []string{"pkg/shared.go"}},
			{ID: "S3", Title: "Edit shared file step 3", TargetPaths: []string{"pkg/shared.go"}},
		},
	}
	topo, err := m.SynthesizeTopology(seqCluster)
	if err != nil {
		t.Fatalf("SynthesizeTopology failed: %v", err)
	}
	if topo.Mode != ModeSequential || len(topo.Batches) != 3 {
		t.Fatalf("expected ModeSequential with 3 batches, got mode=%s batches=%v", topo.Mode, topo.Batches)
	}
}

func TestIntakeMembrane_HelperEdgeCases(t *testing.T) {
	t.Parallel()

	empty := map[string]struct{}{}
	nonEmpty := map[string]struct{}{"storage": {}}

	if sim := jaccardSimilarity(empty, empty); sim != 1.0 {
		t.Fatalf("expected 1.0 for two empty token sets, got %v", sim)
	}
	if sim := jaccardSimilarity(empty, nonEmpty); sim != 0.0 {
		t.Fatalf("expected 0.0 when one token set is empty, got %v", sim)
	}
	if sim := jaccardSimilarity(nonEmpty, empty); sim != 0.0 {
		t.Fatalf("expected 0.0 when second token set is empty, got %v", sim)
	}

	if common := findCommonPaths(nil); common != nil {
		t.Fatalf("expected nil common paths for empty slice, got %v", common)
	}
	if common := findCommonPaths([]IntakeRequest{}); common != nil {
		t.Fatalf("expected nil common paths for zero-length slice, got %v", common)
	}
}
