package bldr_cli_cmd_v1

import (
	"testing"

	"github.com/spf13/cobra"
)

func TestRollbackCommandBuilders(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		build func() *cobra.Command
		use   string
	}{
		{"rollback", NewRollbackCommandBuilder, "rollback"},
		{"list", NewRollbackListCommandBuilder, "list"},
		{"inspect", NewRollbackInspectCommandBuilder, "inspect"},
		{"verify", NewRollbackVerifyCommandBuilder, "verify"},
		{"apply", NewRollbackApplyCommandBuilder, "apply"},
		{"reconstruct", NewRollbackReconstructCommandBuilder, "reconstruct"},
		{"retain", NewRollbackRetainCommandBuilder, "retain"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cmd := tc.build()
			if cmd == nil {
				t.Fatalf("builder %s returned nil", tc.name)
			}
			if cmd.Use != tc.use {
				t.Fatalf("expected Use=%q, got %q", tc.use, cmd.Use)
			}
			if cmd.Short == "" {
				t.Fatalf("expected non-empty Short description for %s", tc.name)
			}
		})
	}
}
