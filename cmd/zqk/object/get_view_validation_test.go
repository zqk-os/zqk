package object

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/objectget"
)

func TestResolveGetViewAndHydration_RejectsUnknownView(t *testing.T) {
	t.Parallel()

	cmd := &cobra.Command{Use: "get"}
	cmd.Flags().String("view", "bogus", "")
	cmd.Flags().String("link-hydration", "", "")

	_, _, err := resolveGetViewAndHydration(cmd)
	if err == nil {
		t.Fatalf("expected error for unknown --view bogus, got nil")
	}
	if !strings.Contains(err.Error(), "unknown --view") || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("unexpected error message: %v", err)
	}

	// Valid views still succeed.
	for _, valid := range []string{"", objectget.ViewDefault, objectget.ViewMilestoneCompletionReport, objectget.ViewMilestoneProgressReport} {
		cmdValid := &cobra.Command{Use: "get"}
		cmdValid.Flags().String("view", valid, "")
		cmdValid.Flags().String("link-hydration", "", "")
		if _, _, err := resolveGetViewAndHydration(cmdValid); err != nil {
			t.Errorf("expected valid view %q to succeed, got: %v", valid, err)
		}
	}
}
