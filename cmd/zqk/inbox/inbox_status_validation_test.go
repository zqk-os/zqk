package inbox

import (
	"strings"
	"testing"

	"github.com/zqk-os/zqk/pkg/testkit"
)

func TestInboxList_RejectsUnknownStatus(t *testing.T) {
	proj := testkit.PrepareIsolatedTempProject(t, &testkit.IsolatedTempProjectOptions{SeedSchemaPlane: true})

	out, err := executeInbox(t, proj.Root, "list", "--status", "bogus")
	if err == nil {
		t.Fatalf("expected non-zero error for unknown --status bogus, got nil (out: %s)", out)
	}
	if !strings.Contains(err.Error(), "invalid --status") || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("unexpected error message: %v", err)
	}
}
