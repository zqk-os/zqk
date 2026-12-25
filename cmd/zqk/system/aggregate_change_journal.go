package system

import (
	stdcontext "context"
	"time"

	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cliapp"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/storage"
)

// NewAggregateChangeJournalCmd creates a command to aggregate change journal entries
func NewAggregateChangeJournalCmd() *cobra.Command {
	helpBuilder := clipkg.DynamicHelpBuilder(
		"Aggregate change journal entries into metrics",
		"Aggregate change journal entries within a time window into metrics for efficient storage.",
		"",
		"This command:",
		"  - Queries change journal entries in the specified time window",
		"  - Aggregates them into audit_aggregation_metric objects",
		"  - Marks entries as aggregated",
		"  - Optionally archives or deletes processed entries",
	).
		AddExample("Aggregate entries from last 24 hours", "%s system aggregate-change-journal --window 24h").
		AddExample("Aggregate entries from specific date range", "%s system aggregate-change-journal --start \"2025-12-01T00:00:00Z\" --end \"2025-12-02T00:00:00Z\"").
		AddExample("Aggregate and delete processed entries (use with caution)", "%s system aggregate-change-journal --window 24h --delete").
		ExcludeCommonFlags()

	cmd := clipkg.ApplyBuilder(clipkg.NewCommandBuilder("aggregate-change-journal").WithShort("Aggregate change journal entries into metrics").Build(), &cobra.Command{
		Use:  "aggregate-change-journal",
		Args: cobra.NoArgs,
		RunE: runAggregateChangeJournal,
	})

	// Apply help builder to command
	helpBuilder.ApplyToCommand(cmd)

	addAggregationWindowFlags(cmd)
	cmd.Flags().Bool("delete", false, "Delete processed entries after aggregation (use with caution)")

	cli.AddCommonFlags(cmd)
	return cmd
}

func runAggregateChangeJournal(cmd *cobra.Command, args []string) error {
	return RunAggregateChangeJournalViaPipeline(cmd, args)
}

type changeJournalStorageCtx = pkgctx.StorageContext

// executeAggregateChangeJournalCore executes the change-journal aggregation core (storage writes).
func executeAggregateChangeJournalCore(
	service *storage.ChangeJournalAggregationService,
	ctx stdcontext.Context,
	secCtx *pkgctx.SecurityContext,
	storageCtx *changeJournalStorageCtx,
	windowStart, windowEnd time.Time,
) (*storage.ChangeJournalAggregationResult, error) {
	return service.AggregateChangeJournalEntries(ctx, secCtx, storageCtx, windowStart, windowEnd)
}
