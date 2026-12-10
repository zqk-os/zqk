package mutation

import (
	"strings"
	"testing"
)

func TestZQLParser_DepthBoundNumericOverflowAndNilReceiver(t *testing.T) {
	var nilParser *ZQLParser
	if _, err := nilParser.Parse(); err == nil {
		t.Fatal("expected error for nil ZQLParser.Parse")
	}

	// Deeply nested list literal exceeding maxZQLNestingDepth must fail closed with syntax error.
	deep := "LET $x = " + strings.Repeat("[", maxZQLNestingDepth+5) + "1" + strings.Repeat("]", maxZQLNestingDepth+5) + ";"
	p, err := NewZQLParser(deep)
	if err != nil {
		t.Fatalf("NewZQLParser deep: %v", err)
	}
	if _, err := p.Parse(); err == nil || !strings.Contains(err.Error(), ErrCodeZQLSyntaxError) {
		t.Fatalf("expected syntax error for excessive nesting depth, got %v", err)
	}

	// Integer overflow literal must fail closed instead of silently becoming 0.
	overflowInt := "LET $x = 99999999999999999999999999999999;"
	p2, err := NewZQLParser(overflowInt)
	if err != nil {
		t.Fatalf("NewZQLParser overflowInt: %v", err)
	}
	if _, err := p2.Parse(); err == nil || !strings.Contains(err.Error(), ErrCodeZQLSyntaxError) {
		t.Fatalf("expected syntax error for integer overflow, got %v", err)
	}

	// Float overflow / malformed float literal must fail closed.
	badFloat := "LET $x = 1.2.3;"
	p3, err := NewZQLParser(badFloat)
	if err != nil {
		t.Fatalf("NewZQLParser badFloat: %v", err)
	}
	if _, err := p3.Parse(); err == nil || !strings.Contains(err.Error(), ErrCodeZQLSyntaxError) {
		t.Fatalf("expected syntax error for malformed float, got %v", err)
	}
}
