package system

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/telemetry/llmtranscript"
)

// NewLLMMetricsCmd creates a subcommand to analyze LLM transcript telemetry,
// rank model correctness, and generate prompt honing feedback streams.
func NewLLMMetricsCmd() *cobra.Command {
	return clipkg.ApplyBuilder(bldr_cli_cmd_v1.NewSystemMetricsLlmCommandBuilder(), &cobra.Command{
		Use:  "llm",
		Args: cobra.NoArgs,
		RunE: runLLMMetrics,
	})
}

func runLLMMetrics(cmd *cobra.Command, args []string) error {
	filePath, err := cmd.Flags().GetString("file")
	if err != nil {
		return err
	}
	dirPath, err := cmd.Flags().GetString("dir")
	if err != nil {
		return err
	}
	modelOverride, err := cmd.Flags().GetString("model")
	if err != nil {
		return err
	}
	format, err := cmd.Flags().GetString("format")
	if err != nil {
		return err
	}

	report, err := buildEvaluationReport(filePath, dirPath, strings.TrimSpace(modelOverride))
	if err != nil {
		return err
	}

	return renderReport(cmd, report, format)
}

func buildEvaluationReport(filePath, dirPath, model string) (*llmtranscript.EvaluationReport, error) {
	filePath = strings.TrimSpace(filePath)
	dirPath = strings.TrimSpace(dirPath)
	if filePath == "" && dirPath == "" {
		return nil, errfmt.Newf("provide --file <transcript.jsonl> or --dir <transcript-root>; no vendor default path is assumed")
	}

	if filePath != "" {
		steps, err := llmtranscript.ParseTranscriptFile(filePath)
		if err != nil {
			return nil, fmt.Errorf("failed to parse transcript file %s: %w", filePath, err)
		}
		turns := llmtranscript.ExtractTurns(steps, model)
		rankings := llmtranscript.EvaluateTurns(turns)
		return &llmtranscript.EvaluationReport{
			ConversationsAnalyzed: 1,
			TotalSteps:            len(steps),
			TotalTurns:            len(turns),
			ModelRankings:         rankings,
		}, nil
	}

	return llmtranscript.AnalyzeDirectory(dirPath, model)
}

func renderReport(cmd *cobra.Command, report *llmtranscript.EvaluationReport, format string) error {
	switch format {
	case "json":
		return cli.FormatOutputAs(cmd, cli.FormatJSON, report)
	case "yaml":
		return cli.FormatOutputAs(cmd, cli.FormatYAML, report)
	default:
		return cli.WriteOutput(cmd, []byte(formatTableReport(report)))
	}
}

func formatTableReport(report *llmtranscript.EvaluationReport) string {
	var buf strings.Builder
	fmt.Fprintf(&buf, "\n=== LLM Interaction Telemetry & Model Correctness Report ===\n")
	fmt.Fprintf(&buf, "Conversations Analyzed: %d | Total Steps: %d | Total Evaluated Turns: %d\n\n",
		report.ConversationsAnalyzed, report.TotalSteps, report.TotalTurns)

	if len(report.ModelRankings) == 0 {
		buf.WriteString("No model interaction turns detected.\n")
		return buf.String()
	}

	writeRankingTable(&buf, report.ModelRankings)
	writeModelPatternsAndTips(&buf, report.ModelRankings)
	buf.WriteByte('\n')
	return buf.String()
}

var llmRankingHeaders = []string{"RANK", "MODEL", "SCORE", "TOOL ACCURACY", "RECOVERY RATE", "TOOL CALLS", "TOKENS/SUCCESS"}

func writeRankingTable(buf *strings.Builder, rankings []llmtranscript.ModelMetrics) {
	rows := make([][]string, 0, len(rankings))
	for _, m := range rankings {
		rows = append(rows, []string{
			fmt.Sprintf("#%d", m.Rank),
			m.Model,
			fmt.Sprintf("%.1f/100", m.CompositeScore),
			fmt.Sprintf("%.1f%%", m.ToolAccuracy*100),
			fmt.Sprintf("%.1f%%", m.SelfCorrectionRate*100),
			fmt.Sprintf("%d/%d", m.SuccessfulToolCalls, m.TotalToolCalls),
			fmt.Sprintf("%.0f", m.TokensPerSuccess),
		})
	}
	buf.WriteString(strutil.Table{
		Headers:         llmRankingHeaders,
		HeaderUnderline: "-",
		Rows:            rows,
		Separator:       strutil.WideColumnSeparator,
	}.String())
}

func writeModelPatternsAndTips(buf *strings.Builder, rankings []llmtranscript.ModelMetrics) {
	for _, m := range rankings {
		if len(m.TopFailurePatterns) > 0 {
			fmt.Fprintf(buf, "\n--- Empirical Failure Archetypes: %s ---\n", m.Model)
			for _, p := range m.TopFailurePatterns {
				fmt.Fprintf(buf, "  • [%s] %s (count: %d)\n", p.Tool, p.Pattern, p.Count)
				if p.Sample != "" {
					fmt.Fprintf(buf, "    Sample: %s\n", llmSampleTruncation.Apply(p.Sample, 80))
				}
			}
		}

		if len(m.PromptHoningTips) > 0 {
			fmt.Fprintf(buf, "\n--- Actionable Prompt Honing Guidance: %s ---\n", m.Model)
			for _, tip := range m.PromptHoningTips {
				fmt.Fprintf(buf, "  → %s\n", tip)
			}
		}
	}
}

var llmSampleTruncation = strutil.Truncation{Marker: strutil.EllipsisASCII, MarkerWithinLimit: true, SingleLine: true}
