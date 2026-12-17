package validation

import (
	"path/filepath"
	"testing"
)

// TestInferKindFromID_PipelineStageDoesNotStealPIPPrefix locks the brownfield
// failure mode where pipeline_stage.yaml used a legacy "prefix:" field that
// IDValidator ignores, so ontology inference assigned PIP- to pipeline_stage and
// collided with pipeline (intermittent unknown object kind: pipeline_stage).
func TestInferKindFromID_PipelineStageDoesNotStealPIPPrefix(t *testing.T) {
	specsDir, err := filepath.Abs("../../packs/pipeline/specs")
	if err != nil {
		t.Fatal(err)
	}
	v := NewIDValidator(specsDir)
	if err := v.LoadPatterns(); err != nil {
		t.Fatalf("LoadPatterns: %v", err)
	}

	if got := v.InferKindFromID("PIP-ORCH-TEST-001"); got != "pipeline" {
		t.Fatalf("PIP-ORCH-TEST-001 -> %q, want pipeline", got)
	}
	if got := v.InferKindFromID("PLS-STAGE-001"); got != "pipeline_stage" {
		t.Fatalf("PLS-STAGE-001 -> %q, want pipeline_stage", got)
	}

	patterns := v.snapshotPatterns()
	stage := patterns["pipeline_stage"]
	if stage == nil {
		t.Fatal("pipeline_stage pattern missing")
	}
	for _, p := range stage.Prefixes {
		if p == "PIP-" {
			t.Fatalf("pipeline_stage must not claim PIP-; prefixes=%v", stage.Prefixes)
		}
	}
}
