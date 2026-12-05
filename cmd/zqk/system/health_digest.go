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
	healthDigestFlagSince             = "since"
	healthDigestFlagStrict            = "strict"
	healthDigestFlagMinAlignmentScore = "min-alignment-score"
	healthDigestHoursPerDay           = 24
	healthDigestDaysPerWeek           = 7
	healthDigestMinScoreFloor         = 0.0
	healthDigestMaxScoreCeiling       = 100.0
)

// NewHealthDigestCmd creates the read-only workspace executive health digest command.
func NewHealthDigestCmd() *cobra.Command {
	return configureStandaloneSystemCmd(bldr_cli_cmd_v1.NewSystemHealthDigestCommandBuilder(), runSystemHealthDigest)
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

	strict, err := cmd.Flags().GetBool(healthDigestFlagStrict)
	if err != nil {
		return err
	}
	minAlignmentScore, err := cmd.Flags().GetFloat64(healthDigestFlagMinAlignmentScore)
	if err != nil {
		return err
	}
	if err := validateMinAlignmentScore(minAlignmentScore); err != nil {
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

	if err := renderHealthDigestOutput(cmd, digest); err != nil {
		return err
	}

	return evaluateHealthDigestGates(digest, strict, minAlignmentScore)
}

func validateMinAlignmentScore(score float64) error {
	if math.IsNaN(score) || math.IsInf(score, 0) || score < healthDigestMinScoreFloor || score > healthDigestMaxScoreCeiling {
		return errfmt.Errorf("invalid --%s %v: must be between %.0f and %.0f", healthDigestFlagMinAlignmentScore, score, healthDigestMinScoreFloor, healthDigestMaxScoreCeiling)
	}
	return nil
}

func renderHealthDigestOutput(cmd *cobra.Command, digest *pkgsystem.HealthDigest) error {
	format := cli.GetFormat(cmd)
	if format == cli.FormatJSON || format == cli.FormatYAML || format == cli.FormatJSONL {
		return cli.FormatOutput(cmd, digest)
	}
	return cli.WriteOutput(cmd, []byte(pkgsystem.FormatHealthDigestText(digest)))
}

func evaluateHealthDigestGates(digest *pkgsystem.HealthDigest, strict bool, minAlignmentScore float64) error {
	if digest == nil {
		return nil
	}
	if minAlignmentScore > healthDigestMinScoreFloor {
		if !digest.Alignment.Available {
			return errfmt.Errorf("alignment gate failed: cached alignment telemetry is unavailable (required --%s >= %.1f)", healthDigestFlagMinAlignmentScore, minAlignmentScore)
		}
		if digest.Alignment.Score < minAlignmentScore {
			return errfmt.Errorf("alignment gate failed: cached alignment score %.1f is below --%s %.1f", digest.Alignment.Score, healthDigestFlagMinAlignmentScore, minAlignmentScore)
		}
	}
	if strict && digest.OverallStatus != pkgsystem.HealthStatusHealthy {
		return errfmt.Errorf("strict health gate failed: workspace health digest status is %s (%d warning(s))", strings.ToUpper(digest.OverallStatus), len(digest.Warnings))
	}
	return nil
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
