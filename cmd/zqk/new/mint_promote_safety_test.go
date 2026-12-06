package newcmd

import (
	"strings"
	"testing"
)

func TestEnqueueMintPromoteJob_RejectsBlankAndFlagInjection(t *testing.T) {
	t.Parallel()

	if _, err := enqueueMintPromoteJob("   ", "BLI-1"); err == nil {
		t.Fatal("expected error for whitespace-only projectRoot")
	}
	if _, err := enqueueMintPromoteJob(t.TempDir(), "   "); err == nil {
		t.Fatal("expected error for whitespace-only objectID")
	}
	if _, err := enqueueMintPromoteJob(t.TempDir(), "--force"); err == nil || !strings.Contains(err.Error(), "must not start with '-'") {
		t.Fatalf("expected flag injection error, got %v", err)
	}
}
