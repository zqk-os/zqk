package agent

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/swarm"
)

const (
	usageIngestFlagVendor = "vendor"
	usageIngestFlagDir    = "dir"
)

// NewUsageIngestCmd creates the `agent usage ingest` subcommand for idempotent ingestion
// of host agent transcripts (e.g., Claude Code main and subagent JSONL files) into the usage ledger.
func NewUsageIngestCmd() *cobra.Command {
	builder := clipkg.NewCommandBuilder("ingest")
	builder.WithShort("Ingest host agent JSONL transcripts into the workspace LLM usage ledger")
	help := clipkg.DynamicHelpBuilder("Ingest host agent JSONL transcripts into the workspace LLM usage ledger")
	help.WithDescriptionLines("Parses host agent session and subagent JSONL transcripts, deduplicates repeated")
	help.WithDescriptionLines("message IDs idempotently, preserves separate cache-read and cache-creation token")
	help.WithDescriptionLines("counts, attributes records to kernel personas/objects where available, and appends")
	help.WithDescriptionLines("new entries into .zqk/state/llm_usage.jsonl.")
	help.AddExample("Ingest Claude Code transcripts for the current project", "%s agent usage ingest --vendor claude_code")
	help.AddExample("Ingest from an explicit transcript directory in JSON", "%s agent usage ingest --vendor claude_code --dir /path/to/transcripts -f json")
	builder.WithHelpBuilder(help)
	builder.WithArgs(cobra.NoArgs)
	builder.AddStringFlag(usageIngestFlagVendor, "", swarm.UsageVendorClaudeCode, "Host agent vendor format (claude_code)")
	builder.AddStringFlag(usageIngestFlagDir, "", "", "Optional transcript directory override (defaults to vendor project transcript dir)")
	builder.WithCommonFlagsDefault(cli.AddCommonFlags)
	cmd := builder.Build()
	cli.RequireStorage(cmd, false)
	cli.RequireSession(cmd, false)
	cli.RequireSchedulerCheck(cmd, false)
	cmd.RunE = runAgentUsageIngest
	return cmd
}

func runAgentUsageIngest(cmd *cobra.Command, _ []string) error {
	projectRoot, err := resolveUsageProjectRoot(cmd)
	if err != nil {
		return err
	}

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
	return b.String()
}
