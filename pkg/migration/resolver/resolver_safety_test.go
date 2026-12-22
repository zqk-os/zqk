package resolver

import (
	"context"
	"testing"

	"github.com/zqk-os/zqk/pkg/graph/provider"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

type nilResultConn struct {
	provider.GraphConnection
}

func (nilResultConn) ExecuteQuery(context.Context, provider.Query) (*provider.QueryResult, error) {
	return nil, nil
}

func TestReferenceResolverSafetyGuards(t *testing.T) {
	t.Parallel()

	var nilRes *ReferenceResolver
	if _, err := nilRes.ResolveReference(context.Background(), "OBJ-1"); err == nil {
		t.Fatal("nil ReferenceResolver expected error, got nil")
	}

	if _, err := NewReferenceResolver(nil).ResolveReference(context.Background(), "OBJ-1"); err == nil {
		t.Fatal("nil GraphConnection expected error, got nil")
	}

	r := NewReferenceResolver(nilResultConn{})
	if _, err := r.ResolveReference(context.Background(), "   "); err == nil {
		t.Fatal("blank refID expected error, got nil")
	}

	// Nil QueryResult and nil ctx must not panic.
	//lint:ignore SA1012 intentionally testing nil context fallback
	exists, err := r.ResolveReference(nilContext, " OBJ-1 ")
	if err != nil {
		t.Fatalf("unexpected error on nil QueryResult: %v", err)
	}
	if exists {
		t.Fatal("expected exists=false on nil QueryResult")
	}
}
