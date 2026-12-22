package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/agentrules"
)

// RunRulesGenerate delegates 'rules generate' execution to pkg/agentrules.
func RunRulesGenerate(cmd *cobra.Command, args []string) error {
	return agentrules.RunRulesGenerate(cmd, args)
}
