package databook

import (
	"reflect"
	"testing"
)

func TestExtractStringList_AllBranches(t *testing.T) {
	if got := extractStringList(nil); got != nil {
		t.Fatalf("expected nil for nil input, got %v", got)
	}
	if got := extractStringList([]string{"a", "b"}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("unexpected []string result: %v", got)
	}
	if got := extractStringList([]any{"x", "", 42, "y"}); !reflect.DeepEqual(got, []string{"x", "y"}) {
		t.Fatalf("unexpected []any result: %v", got)
	}
	if got := extractStringList("solo"); !reflect.DeepEqual(got, []string{"solo"}) {
		t.Fatalf("unexpected string result: %v", got)
	}
	if got := extractStringList(""); got != nil {
		t.Fatalf("expected nil for empty string, got %v", got)
	}
	if got := extractStringList(123); got != nil {
		t.Fatalf("expected nil for unsupported type, got %v", got)
	}
}
