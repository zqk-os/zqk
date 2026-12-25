package system

import (
	"context"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cli/flagutil"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/config"
	"github.com/zqk-os/zqk/pkg/diskusage"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/resourcehygiene"
)

// NewResourceHygieneCmd creates the resource-hygiene command.
func NewResourceHygieneCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemResourceHygieneCommandBuilder()
	cmd.Flags().Bool("reap-processes", true, "Reap orphaned background zqk processes")
	cmd.Flags().Bool("reap-scorecards", true, "Reap orphaned matrix scorecards for deleted source files")
	cmd.Flags().Bool("reap-metrics", true, "Reap aged metrics time-series chunks")
	cmd.Flags().String("metrics-max-age", "14d", "Maximum age for metric time-series chunks")
	cmd.RunE = runResourceHygiene
	return cmd
}

func parseResourceHygieneOptions(cmd *cobra.Command) resourcehygiene.HygieneOptions {
	lockThreshold := 15 * time.Minute
	if raw := flagutil.String(cmd, "lock-threshold"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil {
			lockThreshold = d
		}
	}
	tempThreshold := 30 * time.Minute
	if raw := flagutil.String(cmd, "temp-threshold"); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil {
			tempThreshold = d
		}
	}
	metricsMaxAge := 14 * 24 * time.Hour
	if raw := flagutil.String(cmd, "metrics-max-age"); raw != "" {
		if d, err := config.ParseDuration(raw); err == nil {
			metricsMaxAge = d
		}
	}
	logMaxAge := 48 * time.Hour
	if raw := flagutil.String(cmd, "log-max-age"); raw != "" {
		if d, err := config.ParseDuration(raw); err == nil {
			logMaxAge = d
		}
	}
	logMaxSize := int64(10 * 1024 * 1024)
	if raw := flagutil.String(cmd, "log-max-size"); raw != "" {
		if sz, err := diskusage.ParseSize(raw); err == nil {
			logMaxSize = sz
		}
	}

	return resourcehygiene.HygieneOptions{
		ReapLocks:        flagutil.Bool(cmd, "reap-locks"),
		ReapTemp:         flagutil.Bool(cmd, "reap-temp"),
		ReapProcesses:    flagutil.Bool(cmd, "reap-processes"),
		EnforceRetention: flagutil.Bool(cmd, "enforce-retention"),
		ReapScorecards:   flagutil.Bool(cmd, "reap-scorecards"),
		ReapMetrics:      flagutil.Bool(cmd, "reap-metrics"),
		DryRun:           flagutil.Bool(cmd, "dry-run"),
		LockThreshold:    lockThreshold,
		TempThreshold:    tempThreshold,
		LogMaxAge:        logMaxAge,
		LogMaxSize:       logMaxSize,
		MetricsMaxAge:    metricsMaxAge,
	}
}

func renderResourceHygieneReport(cmd *cobra.Command, report *resourcehygiene.HygieneExecutionReport, telemetry *resourcehygiene.IOResourceTelemetry) {
	cmd.Printf("Resource Hygiene Report (dry_run: %t)\n", report.DryRun)
	cmd.Printf("=========================================\n")
	cmd.Printf("Locks reaped:      %d\n", report.LocksReaped)
	cmd.Printf("Temp reaped:       %d\n", report.TempReaped)
	cmd.Printf("Processes reaped:  %d\n", report.ProcessesReaped)
	cmd.Printf("Logs pruned:       %d\n", report.LogsPruned)
	cmd.Printf("Scorecards reaped: %d\n", report.ScorecardsReaped)
	cmd.Printf("Metrics reaped:    %d\n", report.MetricsReaped)
	cmd.Printf("Root artifacts:    %d\n", report.RootArtifactsReaped)
	cmd.Printf("Bytes reclaimed:   %s (%d bytes)\n", diskusage.FormatBytes(report.BytesReclaimed), report.BytesReclaimed)
	if len(report.ReapedPaths) > 0 {
		cmd.Printf("\nReaped Artifacts:\n")
		for _, p := range report.ReapedPaths {
			cmd.Printf("  • %s\n", p)
		}
	}
	if telemetry != nil {
		cmd.Printf("\nCurrent I/O Telemetry:\n")
		cmd.Printf("  • Open FDs:          %d / %d\n", telemetry.OpenFileDescriptors, telemetry.MaxFileDescriptors)
		cmd.Printf("  • .zqk Storage:      %d files (%s)\n", telemetry.TotalZqkFiles, diskusage.FormatBytes(telemetry.TotalZqkBytes))
		cmd.Printf("  • Stale locks:       %d\n", telemetry.StaleLocksCount)
		cmd.Printf("  • Orphaned temps:    %d\n", telemetry.OrphanedTempCount)
		cmd.Printf("  • Orphaned procs:    %d\n", telemetry.OrphanedProcessCount)
	}
}

func runResourceHygiene(cmd *cobra.Command, args []string) error {
	return cli.WithProcessor(func(cmd *cobra.Command, _ []string, proc *cli.Processor) error {
		root := flagutil.String(cmd, "project-root")
		if root == "" {
			root = proc.ProjectRoot()
		}
		if root == "" {
			return errfmt.Errorf("project root required")
		}

		opts := parseResourceHygieneOptions(cmd)
		report, err := resourcehygiene.ExecuteHygiene(root, opts)
		if err != nil {
			return errfmt.Newf("execute resource hygiene").Wrap(err)
		}

		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		telemetry, telemetryErr := resourcehygiene.InspectIOResources(ctx, root)
		if telemetryErr != nil {
			telemetry = nil
		}

		formatFlag := flagutil.String(cmd, "format")
		if outFmt, ok := parseStructuredOutputFormat(formatFlag); ok {
			return cli.FormatOutputAs(cmd, outFmt, map[string]any{
				objects.FieldKeyStatus: objects.ObjectStatusSuccess,
				"report":               report,
				"telemetry":            telemetry,
			})
		}

		renderResourceHygieneReport(cmd, report, telemetry)
		return nil
	})(cmd, args)
}
