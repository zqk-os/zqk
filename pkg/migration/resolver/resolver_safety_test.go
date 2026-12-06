package resolver

import (
	"context"
	"testing"
)

func TestReferenceResolver_NilAndCancelledGuards(t *testing.T) {
	var nilResolver *ReferenceResolver
	if _, err := nilResolver.ResolveReference(context.Background(), "OBJ-1"); err == nil {
		t.Fatal("expected error for nil ReferenceResolver")
	}

	r := NewReferenceResolver(nil)
	if _, err := r.ResolveReference(context.Background(), "OBJ-1"); err == nil {
		t.Fatal("expected error for nil conn")
	}

	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.ResolveReference(cancelCtx, "OBJ-1"); err == nil {
		t.Fatal("expected error for nil conn / cancelled ctx")
	}
	if _, err := r.ResolveReference(nil, "OBJ-1"); err == nil {
		t.Fatal("expected error for nil ctx")
	}
}
