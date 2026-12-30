package scheduler

import (
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	schedulerpkg "github.com/zqk-os/zqk/pkg/scheduler"
)

// NewHeartbeatGapsCmd creates the read-only `zqk scheduler heartbeat-gaps` command.
func NewHeartbeatGapsCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSchedulerHeartbeatGapsCommandBuilder()
	cmd.RunE = runHeartbeatGaps
	cli.RequireSchedulerCheck(cmd, false)
	cli.RequireSession(cmd, false)
	return cmd
}

func parseGapDuration(raw string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, errfmt.Errorf("duration cannot be empty")
	}
	if strings.HasSuffix(trimmed, "d") {
		daysStr := strings.TrimSuffix(trimmed, "d")
		days, err := strconv.Atoi(daysStr)
		if err != nil || days <= 0 {
			return 0, errfmt.Errorf("invalid day duration %q", raw)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	dur, err := time.ParseDuration(trimmed)
	if err != nil || dur <= 0 {
		return 0, errfmt.Errorf("invalid duration %q", raw)
	}
	return dur, nil
}

func runHeartbeatGaps(cmd *cobra.Command, _ []string) error {
	projectRoot, err := resolveSchedulerProjectRoot(cmd)
	if err != nil {
		return err
	}
	windowRaw, err := cmd.Flags().GetString("window")
	if err != nil {
		windowRaw = "14d"
	}
	window, err := parseGapDuration(windowRaw)
	if err != nil {
		return err
	}
	minGapRaw, err := cmd.Flags().GetString("min-gap")
	if err != nil {
		minGapRaw = "1h"
	}
	minGap, err := parseGapDuration(minGapRaw)
	if err != nil {
		return err
	}
	report, err := schedulerpkg.AnalyzeHeartbeatGaps(projectRoot, schedulerpkg.HeartbeatGapOptions{
		Window: window,
		MinGap: minGap,
	})
	if err != nil {
		return err
	}
	return cli.FormatOutput(cmd, report)
}
