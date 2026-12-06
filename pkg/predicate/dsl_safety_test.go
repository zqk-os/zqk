package predicate

import "testing"

func TestSplitPredicates_RejectsUnterminatedQuotes(t *testing.T) {
	t.Parallel()

	for _, expr := range []string{
		`field_matches:title:"unterminated`,
		`field_matches:title:'unterminated`,
		"field_matches:title:`unterminated",
	} {
		if _, err := SplitPredicates(expr); err == nil {
			t.Fatalf("expected error for unterminated quote in %q", expr)
		}
		if err := ValidatePredicateSyntax(expr); err == nil {
			t.Fatalf("expected ValidatePredicateSyntax error for unterminated quote in %q", expr)
		}
	}
}

func TestValidatePredicateSyntax_RejectsNegativeCohesionAndPathTraversal(t *testing.T) {
	t.Parallel()

	if err := ValidatePredicateSyntax("title_body_cohesion:-1"); err == nil {
		t.Fatal("expected error for negative title_body_cohesion threshold")
	}
	if err := ValidatePredicateSyntax("title_body_cohesion:0"); err != nil {
		t.Fatalf("expected title_body_cohesion:0 to remain valid, got %v", err)
	}
	if err := ValidatePredicateSyntax("content_size_positive:../../etc/passwd"); err == nil {
		t.Fatal("expected error for path traversal in content_size_positive")
	}
}
