package bldr_cli_cmd_v1

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/paths"
)

// NewNewCommandBuilder creates a new new command
func NewNewCommandBuilder() *cobra.Command {
	builder := clipkg.NewCommandBuilder("new")
	builder.WithShort("Write draft YAML templates for object create and scenario bundles")
	help := clipkg.DynamicHelpBuilder("Write draft YAML templates for object create and scenario bundles")
	help.WithDescriptionLines("Materialize editable drafts derived from object specs (cliexamples) or a minimal scenario bundle.")
	help.WithDescriptionLines(paths.RewriteCanonicalCLIInvocations("For a new kind definition file (object_specs YAML), use: zqk new object-spec <ontology> [--extends base_object]"))
	help.WithDescriptionLines("Kind commands mint the object onto the draft plane. To persist an edited draft file:")
	help.WithDescriptionLines(paths.RewriteCanonicalCLIInvocations("  zqk object create <kind>   (after a default-path draft, --file is optional)"))
	help.WithDescriptionLines(paths.RewriteCanonicalCLIInvocations("  zqk internal create <kind>   (privileged kinds; same last-draft pointer)"))
	help.WithDescriptionLines(paths.RewriteCanonicalCLIInvocations("  zqk system validate-scenario --file <draft>"))
	help.WithDescriptionLines("")
	help.WithDescriptionLines("Kind commands mint the object. --output is optional: a path also writes the minted YAML, and --output - prints it to stdout.")
	help.WithDescriptionLines("object-spec, bundle, and swarm still default to .zqk/drafts/ when --output is omitted.")
	help.ExcludeFlag("format")
	help.ExcludeFlag("output")
	help.ExcludeFlag("verbose")
	help.ExcludeFlag("quiet")
	help.ExcludeFlag("timeout")
	help.ExcludeFlag("columns")
	builder.WithHelpBuilder(help)
	builder.WithCommonFlags(false, nil)
	cmd := builder.Build()
	return cmd
}
