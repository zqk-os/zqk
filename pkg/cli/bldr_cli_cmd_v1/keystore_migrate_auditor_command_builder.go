package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
)

// NewKeystoreMigrateAuditorCommandBuilder creates a new keystore_migrate_auditor command.
func NewKeystoreMigrateAuditorCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("migrate-auditor")
	builder.WithShort("Safely migrate .zqk/keystore/auditor.priv outside the project root")
	help := clipkg.DynamicHelpBuilder("Safely migrate .zqk/keystore/auditor.priv outside the project root")
	help.WithDescriptionLines("Atomically copies .zqk/keystore/auditor.priv to ~/.config/zqk/auditor.priv (0600),")
	help.WithDescriptionLines("verifies byte-for-byte equality and permissions, ensures .zqk/keystore/auditor.pub")
	help.WithDescriptionLines("remains in place for verification, and removes the project-root private key.")
	help.WithDescriptionLines("")
	help.WithDescriptionLines("This command is idempotent: if auditor.priv has already been migrated, it verifies")
	help.WithDescriptionLines("permissions and reports already_migrated without error.")
	help.AddExample("Migrate auditor.priv to ~/.config/zqk/auditor.priv", "%s keystore migrate-auditor")
	help.AddExample("Preview migration without modifying files", "%s keystore migrate-auditor --dry-run")
	help.AddExample("Migrate to a custom external path", "%s keystore migrate-auditor --dest ~/.config/zqk/custom-auditor.priv")
	builder.WithHelpBuilder(help)
	builder.WithArgs(cobra.NoArgs)
	builder.AddStringFlag("dest", "", "", "Destination path outside project root (defaults to ~/.config/zqk/auditor.priv)")
	builder.AddBoolFlag("dry-run", "", false, "Preview migration without writing or removing files")
	builder.WithCommonFlags(false, nil)
	return builder.Build()
}
