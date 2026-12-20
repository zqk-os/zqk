package cli

import (
	"bytes"
	"context"
	"math"
	"testing"

	"github.com/spf13/cobra"
)

type stubListSource struct {
	items []map[string]any
}

func (s stubListSource) List(_ context.Context, _ ListOptions) ([]map[string]any, int, error) {
	return s.items, len(s.items), nil
}

func TestHarnessPaginationNegativeAndOverflowSafe(t *testing.T) {
	items := []map[string]any{{"id": "1"}, {"id": "2"}, {"id": "3"}}
	got := applyPagination(items, -5, 2)
	if len(got) != 2 || got[0]["id"] != "1" {
		t.Fatalf("applyPagination(offset=-5, limit=2) = %#v, want first 2 items", got)
	}
	gotOverflow := applyPagination(items, 1, math.MaxInt)
	if len(gotOverflow) != 2 || gotOverflow[0]["id"] != "2" {
		t.Fatalf("applyPagination(offset=1, limit=MaxInt) = %#v, want remaining 2 items", gotOverflow)
	}
}

func TestHarnessEmptyColumnsAndNilGuards(t *testing.T) {
	AddListFlags(nil)

	cmd := &cobra.Command{Use: "list"}
	AddListFlags(cmd)
	var buf bytes.Buffer

	if err := Run(context.Background(), cmd, nil, nil, &buf); err == nil {
		t.Fatalf("Run(nil source) should return error")
	}
	if err := Run(context.Background(), cmd, stubListSource{}, nil, nil); err == nil {
		t.Fatalf("Run(nil writer) should return error")
	}

	// Empty item map with no configured columns must not panic on strings.Repeat("-", -1).
	src := stubListSource{items: []map[string]any{{}}}
	if err := Run(nilContext, cmd, src, nil, &buf); err != nil {
		t.Fatalf("Run with empty item map failed: %v", err)
	}
}
