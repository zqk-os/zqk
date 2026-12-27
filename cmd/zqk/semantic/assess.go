package semantic

import (
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/semantic"
	"github.com/zqk-os/zqk/pkg/strutil"
)

const emptyValue = ""

// NewAssessCmd creates the semantic assess command
func NewAssessCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Assess organization's semantic maturity level",
		"Assess the organization's semantic maturity level and provide recommendations.",
		"",
		"The assessment analyzes:",
		"- Structured data (YAML, JSON, etc.)",
		"- Formal schemas (JSON Schema, XSD, etc.)",
		"- Ontologies (RDF/OWL files)",
		"- Semantic repositories (SPARQL endpoints)",
		"",
		"Maturity levels:",
		"- Level 0 (Naive): No structured data, no taxonomies",
		"- Level 1 (Aware): Some structured data, basic taxonomies",
		"- Level 2 (Practicing): Formal schemas, structured databases",
		"- Level 3 (Advanced): RDF/OWL files, SPARQL endpoints",
		"- Level 4 (Expert): Multiple ontologies, semantic reasoning",
	).
		ExcludeCommonFlags()

	cmd := clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSemanticAssessCommandBuilder(), &cobra.Command{
		Use:  "assess",
		Args: cobra.NoArgs,
		RunE: runAssess,
	})

	return cli.FinalizeCommand(cmd, helpBuilder)
}

func runAssess(cmd *cobra.Command, args []string) error {
	assessment, err := assessSemanticMaturity(cmd, "assessment failed")
	if err != nil {
		return err
	}

	// Output results
	return outputAssessment(cmd, assessment)
}

// outputAssessment outputs the assessment results to the command stream.
func outputAssessment(cmd *cobra.Command, assessment *semantic.MaturityAssessment) error {
	switch cli.GetFormat(cmd) {
	case cli.FormatJSON, cli.FormatJSONL, cli.FormatYAML:
		return cli.FormatOutput(cmd, assessment)
	default:
		return outputTable(cmd, assessment)
	}
}

// outputTable outputs assessment in human-readable form via WriteOutput.
func outputTable(cmd *cobra.Command, assessment *semantic.MaturityAssessment) error {
	var out textBuffer
	out.println("Semantic Maturity Assessment")
	out.println("============================")
	out.printf("Level: %d (%s)\n\n", assessment.Level, assessment.LevelName)

	out.println("Indicators:")
	for _, indicator := range assessment.Indicators {
		status := strutil.GlyphFailureEmoji + " Not found"
		if indicator.Found {
			status = strutil.GlyphSuccessEmoji + " Found"
		}
		out.printf("  - %s: %s\n", indicator.Type, status)
		if len(indicator.Examples) > 0 {
			out.printf("    Examples: %s\n", strings.Join(indicator.Examples, ", "))
		}
		out.printf("    Sophistication: %s\n", indicator.Sophistication)
	}

	out.println("\nRecommendations:")
	for i, rec := range assessment.Recommendations {
		out.printf("  %d. %s\n", i+1, rec.Recommendation)
		out.printf("     Priority: %s | Effort: %s | Benefit: %s\n", rec.Priority, rec.Effort, rec.Benefit)
	}

	return out.writeTo(cmd)
}
