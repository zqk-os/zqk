// BLI-STARTER-COMMUNITY-030 / PRI-STARTER-COMMUNITY-030 coverage elevation
package objectrecord

import (
	"context"
	"testing"
)

// nilContext is a nil context for calls that intentionally pass or clear a nil context.
var nilContext context.Context

func TestWithRecorder_NilGuards(t *testing.T) {
	t.Parallel()
	rec := &fakeRecorder{}
	if WithRecorder(nilContext, rec) != nil {
		t.Fatal("nil ctx")
	}
	ctx := context.Background()
	if WithRecorder(ctx, nil) != ctx {
		t.Fatal("nil recorder should return same ctx")
	}
	if FromContext(nilContext) != nil {
		t.Fatal("nil from")
	}
}
