package bldr_cli_cmd_v1

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestRefactorAndImpactCommandBuilders(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		cmd   *cobra.Command
		flags []string
	}{
		{"refactor", NewRefactorCommandBuilder(), nil},
		{"rename", NewRefactorRenameCommandBuilder(), []string{"apply", "decl-file", "kind", "dir", "lang", "format"}},
		{"move", NewRefactorMoveCommandBuilder(), []string{"apply", "dir", "lang", "format"}},
		{"edit", NewRefactorEditCommandBuilder(), []string{"apply", "action", "target", "template", "dir"}},
		{"impact", NewImpactCommandBuilder(), []string{"decl-path", "dir", "lang", "format"}},
	}
	for _, tc := range cases {
		if tc.cmd == nil || tc.cmd.Name() != tc.name {
			t.Fatalf("builder %s produced %v", tc.name, tc.cmd)
		}
		for _, f := range tc.flags {
			if tc.cmd.Flags().Lookup(f) == nil {
				t.Fatalf("%s missing flag %q", tc.name, f)
			}
		}
	}
	if f := NewRefactorRenameCommandBuilder().Flags().Lookup("apply"); f.DefValue != "false" {
		t.Fatalf("apply must default to false, got %q", f.DefValue)
	}
}
