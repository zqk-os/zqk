package daemon

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	"github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

const (
	topFlagMaxRSSMB     = "max-rss-mb"
	topFlagMaxTestProcs = "max-test-procs"
	topFlagCount        = "count"
	topFlagInterval     = "interval"

	defaultTopCount    = 1
	defaultTopInterval = 2 * time.Second
	topBytesPerMiB     = 1024 * 1024
)

type topOptions struct {
	maxRSSMB     float64
	maxTestProcs int
	count        int
	interval     time.Duration
}

func newTopCmd() *cobra.Command {
	return newTopCmdWithInspector(nil)
}

func newTopCmdWithInspector(inspector overseer.ProcessInspector) *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewDaemonTopCommandBuilder()
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		opts, err := parseTopOptions(cmd)
		if err != nil {
			return err
		}

		currentBin := overseer.CurrentBinaryFingerprint()
		for sampleIdx := 0; sampleIdx < opts.count; sampleIdx++ {
			if sampleIdx > 0 {
				if err := waitTopInterval(cmd.Context(), opts.interval); err != nil {
					return err
				}
			}
			if err := cmd.Context().Err(); err != nil {
				return err
			}

			projectRoot, _, statuses, err := resolveDaemonStatuses(cmd, args)
			if err != nil {
				return err
			}

			for i := range statuses {
				overseer.EnrichDaemonStatus(projectRoot, &statuses[i], currentBin)
			}

			snap, err := overseer.CollectResourceSnapshot(cmd.Context(), statuses, inspector)
			if err != nil {
				return errfmt.Newf("collect daemon resource telemetry").Wrap(err)
			}

			breaches := evaluateTopThresholds(snap, opts)
			if err := cli.FormatOutput(cmd, snap); err != nil {
				return err
			}
			if len(breaches) > 0 {
				return errfmt.Errorf("daemon top threshold breached: %s", strings.Join(breaches, "; "))
			}
		}

		return nil
	}
	cli.AddCommonFlags(cmd)
	return cmd
}

func parseTopOptions(cmd *cobra.Command) (topOptions, error) {
	opts := topOptions{
		count:    defaultTopCount,
		interval: defaultTopInterval,
	}

	if cmd.Flags().Lookup(topFlagMaxRSSMB) != nil {
		v, err := cmd.Flags().GetFloat64(topFlagMaxRSSMB)
		if err != nil {
			return opts, errfmt.Newf("parse --%s", topFlagMaxRSSMB).Wrap(err)
		}
		opts.maxRSSMB = v
	}
	if cmd.Flags().Lookup(topFlagMaxTestProcs) != nil {
		v, err := cmd.Flags().GetInt(topFlagMaxTestProcs)
		if err != nil {
			return opts, errfmt.Newf("parse --%s", topFlagMaxTestProcs).Wrap(err)
		}
		opts.maxTestProcs = v
	}
	if cmd.Flags().Lookup(topFlagCount) != nil {
		v, err := cmd.Flags().GetInt(topFlagCount)
		if err != nil {
			return opts, errfmt.Newf("parse --%s", topFlagCount).Wrap(err)
		}
		opts.count = v
	}
	if cmd.Flags().Lookup(topFlagInterval) != nil {
		v, err := cmd.Flags().GetDuration(topFlagInterval)
		if err != nil {
			return opts, errfmt.Newf("parse --%s", topFlagInterval).Wrap(err)
		}
		opts.interval = v
	}

	if math.IsNaN(opts.maxRSSMB) || math.IsInf(opts.maxRSSMB, 0) || opts.maxRSSMB < 0 {
		return opts, errfmt.Errorf("--%s must be a non-negative finite number (got %v)", topFlagMaxRSSMB, opts.maxRSSMB)
	}
	if opts.maxTestProcs < 0 {
		return opts, errfmt.Errorf("--%s must be >= 0 (got %d)", topFlagMaxTestProcs, opts.maxTestProcs)
	}
	if opts.count < 1 {
		return opts, errfmt.Errorf("--%s must be >= 1 (got %d)", topFlagCount, opts.count)
	}
	if opts.interval < 0 {
		return opts, errfmt.Errorf("--%s must be >= 0 (got %s)", topFlagInterval, opts.interval)
	}

	return opts, nil
}

func evaluateTopThresholds(snap *overseer.HostResourceSnapshot, opts topOptions) []string {
	if snap == nil {
		return nil
	}

	var breaches []string
	if opts.maxRSSMB > 0 {
		totalRSSMiB := float64(snap.TotalRSSBytes) / float64(topBytesPerMiB)
		if totalRSSMiB > opts.maxRSSMB {
			breach := fmt.Sprintf("total managed daemon RSS %.1f MiB exceeds --%s %.1f MiB", totalRSSMiB, topFlagMaxRSSMB, opts.maxRSSMB)
			breaches = append(breaches, breach)
			snap.Warnings = append(snap.Warnings, "threshold breached: "+breach)
		}
	}
	if opts.maxTestProcs > 0 && snap.TestProcessCount > opts.maxTestProcs {
		breach := fmt.Sprintf("host .test process count %d exceeds --%s %d", snap.TestProcessCount, topFlagMaxTestProcs, opts.maxTestProcs)
		breaches = append(breaches, breach)
		snap.Warnings = append(snap.Warnings, "threshold breached: "+breach)
	}
	return breaches
}

func waitTopInterval(ctx context.Context, interval time.Duration) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if interval <= 0 {
		return nil
	}

	timer := time.NewTimer(interval)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
