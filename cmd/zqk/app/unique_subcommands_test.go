package app_test

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/zqk-os/zqk/cmd/zqk/app"
)

func TestRootCommand_NoDuplicateSubcommandNames(t *testing.T) {
	root := app.NewRootCommand()

	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		seen := make(map[string]bool)
		for _, sub := range cmd.Commands() {
			name := sub.Name()
			assert.False(t, seen[name], "duplicate subcommand %q registered under %q", name, cmd.CommandPath())
			seen[name] = true
			walk(sub)
		}
	}
	walk(root)
}
