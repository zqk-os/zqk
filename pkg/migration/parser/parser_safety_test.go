package parser

import "testing"

func TestYAMLParserNilGuardsAndDepthBound(t *testing.T) {
	t.Parallel()

	var nilParser *YAMLParser
	if refs := nilParser.ExtractReferenceFields(map[string]any{"goal_ref": "G-1"}); len(refs) != 0 {
		t.Fatalf("expected empty refs on nil parser, got %v", refs)
	}

	p := NewYAMLParser()
	if got := p.ExtractEmbeddingText(nil); got != "" {
		t.Fatalf("expected empty embedding text for nil object, got %q", got)
	}

	// Build a deeply nested map exceeding maxRefFieldDepth to confirm bounded recursion.
	deep := map[string]any{"leaf_ref": "OBJ-DEEP"}
	for range maxRefFieldDepth + 10 {
		deep = map[string]any{"nested": deep}
	}
	refs := p.ExtractReferenceFields(deep)
	if len(refs) != 0 {
		t.Fatalf("expected ref beyond maxRefFieldDepth to be skipped, got %v", refs)
	}

	// Shallow ref must still be extracted.
	shallow := map[string]any{"nested": map[string]any{"goal_ref": "GOAL-1"}}
	gotRefs := p.ExtractReferenceFields(shallow)
	if gotRefs["nested.goal_ref"] != "GOAL-1" {
		t.Fatalf("expected shallow goal_ref to be extracted, got %v", gotRefs)
	}
}
