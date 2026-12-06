package projecttemp

import (
	"testing"

	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/pipeline"
)

func TestIsUnsafeStripRoot_BlocksWhitespaceDotAndFilesystemRoot(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{"", "   ", ".", "..", "/", "./", "../"} {
		if !isUnsafeStripRoot(bad) {
			t.Fatalf("expected %q to be rejected as unsafe strip root", bad)
		}
		pl := NewIsolatedRootStripPipeline()
		pctx := &pipeline.Context{Ctx: pkgctx.NewSystemContext(), Outcome: make(map[string]any)}
		if _, err := pl.Run(pctx, bad); err != nil {
			t.Fatalf("pipeline error for %q: %v", bad, err)
		}
		if skipped, _ := pctx.Outcome[OutcomeStripSkippedEmpty].(bool); !skipped {
			t.Fatalf("expected OutcomeStripSkippedEmpty=true for unsafe root %q", bad)
		}
	}

	if isUnsafeStripRoot(t.TempDir()) {
		t.Fatal("expected temp dir to be allowed as strip root")
	}
}
