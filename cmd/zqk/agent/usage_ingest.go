package agent

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/swarm"
)

const (
	usageIngestFlagVendor = "vendor"
	usageIngestFlagDir    = "dir"
)

// NewUsageIngestCmd creates the `agent usage ingest` subcommand for idempotent ingestion
// of host agent transcripts (e.g., Claude Code main and subagent JSONL files) into the usage ledger.
func NewUsageIngestCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewAgentUsageIngestCommandBuilder()
	cmd.RunE = runAgentUsageIngest
	return cmd
}

func runAgentUsageIngest(cmd *cobra.Command, _ []string) error {
	return withUsageProjectRoot(cmd, func(projectRoot string) error {

		var flags clipkg.FlagBag
		vendor := flags.String(cmd, usageIngestFlagVendor)
		dir := flags.String(cmd, usageIngestFlagDir)
		if err := flags.Err(); err != nil {
			return err
		}

		res, err := swarm.IngestHostUsage(swarm.UsageIngestOptions{
			ProjectRoot:   projectRoot,
			Vendor:        vendor,
			TranscriptDir: dir,
		})
		if err != nil {
			return err
		}

		format := cli.GetFormat(cmd)
		if format == cli.FormatJSON || format == cli.FormatYAML {
			return cli.FormatOutput(cmd, res)
		}

		return cli.WriteOutput(cmd, []byte(renderUsageIngestTable(res)))
	})
}

func renderUsageIngestTable(res swarm.UsageIngestResult) string {
	var b strings.Builder
	b.WriteString("Host LLM Usage Ingest\n")
	b.WriteString("=====================\n\n")
	fmt.Fprintf(&b, "Vendor:             %s\n", res.Vendor)
	fmt.Fprintf(&b, "Transcript Dir:     %s\n", res.TranscriptDir)
	fmt.Fprintf(&b, "Ledger Path:        %s\n", res.LedgerPath)
	fmt.Fprintf(&b, "Files Scanned:      %d (%d main, %d subagent)\n", res.FilesScanned, res.MainFilesScanned, res.SubagentFilesScanned)
	fmt.Fprintf(&b, "Records Parsed:     %d\n", res.RecordsParsed)
	fmt.Fprintf(&b, "Records Ingested:   %d (%d skipped duplicates)\n", res.RecordsIngested, res.SkippedDuplicates)
	if res.AttributedRecords > 0 {
		fmt.Fprintf(&b, "Kernel Attributed:  %d\n", res.AttributedRecords)
	}
	if res.MalformedLines > 0 {
		fmt.Fprintf(&b, "Malformed Lines:    %d\n", res.MalformedLines)
	}
	fmt.Fprintf(&b, "Ingested Tokens:    %d total (%d input, %d output, %d cache_creation, %d cache_read)\n",
		res.IngestedTotalTokens,
		res.IngestedPromptTokens,
		res.IngestedCompletionTokens,
		res.IngestedCacheCreationTokens,
		res.IngestedCacheReadTokens,
	)
	if res.IngestedCostUSD > 0 {
		fmt.Fprintf(&b, "Ingested Cost:      $%.6f\n", res.IngestedCostUSD)
	}
	if res.UnpricedRecords > 0 {
		fmt.Fprintf(&b, "Unpriced Records:   %d (configure %s)\n", res.UnpricedRecords, paths.ModelPricingConfigRel())
	}
	return b.String()
}
