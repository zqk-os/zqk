package semantic

import (
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/semantic"
)

// NewRecommendCmd creates the semantic recommend command.
// It is a thin adaptive interface over semantic assess: it runs the same
// assessment pipeline and focuses output on level + recommendations.
func NewRecommendCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Recommend next semantic steps",
		"Recommend next semantic maturity actions based on the current repository.",
		"",
		"semantic recommend runs the same analysis as semantic assess and prints:",
		"- Current semantic maturity level (0–4)",
		"- Focused list of next-step recommendations tailored to that level",
		"",
		"Examples:",
		"  # Recommend next steps for semantic maturity", paths.RewriteCanonicalCLIInvocations("  zqk semantic recommend"),
	).
		ExcludeCommonFlagsWithout("format")

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSemanticRecommendCommandBuilder(), &cobra.Command{
		Use:   "recommend",
		Short: "Recommend next semantic maturity actions",
		Args:  cobra.NoArgs,
		RunE:  runRecommend,
	})

	return cli.FinalizeCommand(cmd, helpBuilder)
}

func runRecommend(cmd *cobra.Command, args []string) error {
	assessment, err := assessSemanticMaturity(cmd, "recommendation failed")
	if err != nil {
		return err
	}

	return outputRecommendations(cmd, assessment)
}

// outputRecommendations focuses on level and recommendations and honors the same
// format flag as outputAssessment for consistency.
func outputRecommendations(cmd *cobra.Command, assessment *semantic.MaturityAssessment) error {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		// Full assessment shape so callers can inspect indicators if needed.
		return cli.FormatOutput(cmd, assessment)
	default:
		var out textBuffer
		out.println("Semantic Maturity Recommendations")
		out.println("==================================")
		out.printf("Level: %d (%s)\n\n", assessment.Level, assessment.LevelName)

		if len(assessment.Recommendations) == 0 {
			out.println("No specific recommendations were generated for this repository.")
			return out.writeTo(cmd)
		}

		out.println("Next recommended actions:")
		for i, rec := range assessment.Recommendations {
			out.printf("  %d. %s\n", i+1, rec.Recommendation)
			out.printf("     Priority: %s | Effort: %s | Benefit: %s\n", rec.Priority, rec.Effort, rec.Benefit)
		}

		return out.writeTo(cmd)
	}
}
