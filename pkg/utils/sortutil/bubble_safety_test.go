package sortutil

import (
	"slices"
	"testing"
)

func TestBubbleSort_NilLessNoOp(t *testing.T) {
	in := []int{3, 1, 2}
	BubbleSort(in, nil)
	if !slices.Equal(in, []int{3, 1, 2}) {
		t.Fatalf("expected slice unchanged on nil less, got %v", in)
	}
}
