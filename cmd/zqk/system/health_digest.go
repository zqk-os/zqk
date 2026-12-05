package system

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	bldr_cli_cmd_v1 "github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/errfmt"
	pkgsystem "github.com/zqk-os/zqk/pkg/system"
)

const (
	healthDigestFlagSince   = "since"
	healthDigestHoursPerDay = 24
	healthDigestDaysPerWeek = 7
)

// NewHealthDigestCmd creates the read-only workspace executive health digest command.
func NewHealthDigestCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewSystemHealthDigestCommandBuilder()
	cli.AddCommonFlags(cmd)
	cli.RequireSession(cmd, false)
	cli.RequireStorage(cmd, false)
	cmd.RunE = runSystemHealthDigest
	return cmd
}

func runSystemHealthDigest(cmd *cobra.Command, _ []string) error {
	return runSystemHealthDigestWithNow(cmd, nil)
}

func runSystemHealthDigestWithNow(cmd *cobra.Command, nowFn func() time.Time) error {
	projectRoot := resolveUpgradeProjectRoot(cmd)
	if projectRoot == emptyValue {
		return errfmt.Errorf("project root not found")
	}

	sinceRaw, err := cmd.Flags().GetString(healthDigestFlagSince)
	if err != nil {
		return err
	}
	window, err := parseHealthDigestSince(sinceRaw)
	if err != nil {
		return err
	}

	digest, err := pkgsystem.BuildHealthDigest(pkgsystem.HealthDigestOptions{
		ProjectRoot: projectRoot,
		Since:       window,
		Now:         nowFn,
	})
	if err != nil {
		return err
	}

	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		return cli.FormatOutput(cmd, digest)
	}
	return cli.WriteOutput(cmd, []byte(pkgsystem.FormatHealthDigestText(digest)))
}

// parseHealthDigestSince parses a positive lookback duration supporting standard
// Go durations (e.g. 24h, 168h, 30m) as well as day/week suffixes (e.g. 7d, 2w).
func parseHealthDigestSince(raw string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == emptyValue {
		return pkgsystem.DefaultHealthDigestWindow, nil
	}

	lower := strings.ToLower(trimmed)
	if strings.HasSuffix(lower, "d") {
		daysStr := strings.TrimSpace(lower[:len(lower)-1])
		days, err := strconv.Atoi(daysStr)
		if err != nil || days <= 0 {
			return 0, errfmt.Errorf("invalid --since duration %q: expected a positive duration such as 24h, 7d, or 168h", raw)
		}
		maxDays := math.MaxInt64 / int64(healthDigestHoursPerDay*time.Hour)
		if int64(days) > maxDays {
			return 0, errfmt.Errorf("invalid --since duration %q: value overflows duration", raw)
		}
		return time.Duration(days) * healthDigestHoursPerDay * time.Hour, nil
	}
	if strings.HasSuffix(lower, "w") {
		weeksStr := strings.TrimSpace(lower[:len(lower)-1])
		weeks, err := strconv.Atoi(weeksStr)
		if err != nil || weeks <= 0 {
			return 0, errfmt.Errorf("invalid --since duration %q: expected a positive duration such as 24h, 7d, or 168h", raw)
		}
		maxWeeks := math.MaxInt64 / int64(healthDigestDaysPerWeek*healthDigestHoursPerDay*time.Hour)
		if int64(weeks) > maxWeeks {
			return 0, errfmt.Errorf("invalid --since duration %q: value overflows duration", raw)
		}
		return time.Duration(weeks) * healthDigestDaysPerWeek * healthDigestHoursPerDay * time.Hour, nil
	}

	dur, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, errfmt.Errorf("invalid --since duration %q: %w", raw, err)
	}
	if dur <= 0 {
		return 0, errfmt.Errorf("invalid --since duration %q: must be positive (e.g. 24h, 7d, 168h)", raw)
	}
	return dur, nil
}
