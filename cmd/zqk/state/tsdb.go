package state

import (
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
)

var (
	tsdbCyanBold   = color.New(color.FgCyan, color.Bold).SprintFunc()
	tsdbWhiteBold  = color.New(color.FgWhite, color.Bold).SprintFunc()
	tsdbYellowBold = color.New(color.FgYellow, color.Bold).SprintFunc()
	tsdbGreenBold  = color.New(color.FgGreen, color.Bold).SprintFunc()
	tsdbRedBold    = color.New(color.FgRed, color.Bold).SprintFunc()
	tsdbDim        = color.New(color.Faint).SprintFunc()
)

func newTsdbCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewStateTsdbCommandBuilder()
	cmd.Aliases = []string{"timeseries", "metrics-history"}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
			projectRoot := resolveStateProjectRoot(proc)

			var flags clipkg.FlagBag
			limit := flags.IntOrDefault(cmd, "limit", 20)
			sinceStr := flags.String(cmd, "since")
			jobIDFilter := flags.String(cmd, "job-id")
			format := flags.String(cmd, "format")
			if err := flags.Err(); err != nil {
				return err
			}

			return RunStateTSDB(cmd, projectRoot, sinceStr, jobIDFilter, limit, format)
		})(cmd, args)
	}
	return cmd
}

// RunStateTSDB queries and outputs kernel TSDB telemetry.
func RunStateTSDB(cmd *cobra.Command, projectRoot string, sinceStr string, jobIDFilter string, limit int, format string) error {
	var sinceDur time.Duration
	if sinceStr != "" {
		d, err := time.ParseDuration(sinceStr)
		if err == nil {
			sinceDur = d
		} else {
			switch strings.ToLower(sinceStr) {
			case "1d", "today", "24h":
				sinceDur = 24 * time.Hour
			case "7d", "1w", "week":
				sinceDur = 7 * 24 * time.Hour
			case "30d", "1m", "month":
				sinceDur = 30 * 24 * time.Hour
			}
		}
	}

	telem := ReadTSDBTelemetry(projectRoot, sinceDur, limit)

	// If job-id filter applied, filter summaries
	if jobIDFilter != "" {
		filtered := make([]TSDBJobSummary, 0)
		for _, js := range telem.JobSummaries {
			if strings.Contains(strings.ToLower(js.JobID), strings.ToLower(jobIDFilter)) {
				filtered = append(filtered, js)
			}
		}
		telem.JobSummaries = filtered

		filteredPts := make([]TSDBPointView, 0)
		for _, pt := range telem.RecentPoints {
			if pt.Tags != nil && strings.Contains(strings.ToLower(pt.Tags["job_id"]), strings.ToLower(jobIDFilter)) {
				filteredPts = append(filteredPts, pt)
			}
		}
		telem.RecentPoints = filteredPts
	}

	if outFmt, ok := parseStateStructuredFormat(format); ok {
		return cli.FormatOutputAs(cmd, outFmt, telem)
	}

	out := FormatTSDBTelemetryText(telem, sinceStr)
	return cli.WriteOutput(cmd, []byte(out))
}

// FormatTSDBTelemetryText formats TSDB telemetry into a human-readable table.
func FormatTSDBTelemetryText(telem *TSDBTelemetry, sinceStr string) string {
	if telem == nil {
		telem = &TSDBTelemetry{}
	}
	var buf strings.Builder

	formatTSDBHeaderSection(&buf, telem, sinceStr)
	formatTSDBHygieneSection(&buf, telem.HygieneStats)
	formatTSDBVolumesSection(&buf, telem.KindVolumes)
	formatTSDBStreamRatesSection(&buf, telem.StreamRates)
	formatTSDBTopCommandsSection(&buf, telem.TopCommands)
	formatTSDBJobSummariesSection(&buf, telem.JobSummaries)
	formatTSDBRecentPointsSection(&buf, telem.RecentPoints)

	return buf.String()
}

func formatTSDBHeaderSection(buf *strings.Builder, telem *TSDBTelemetry, sinceStr string) {
	buf.WriteString("\n⚡ ZQK Knowledge Kernel Time-Series Database (TSDB) Telemetry\n")
	buf.WriteString("──────────────────────────────────────────────────────────────────────────────────────────\n")

	windowStr := "All Time"
	if sinceStr != "" {
		windowStr = fmt.Sprintf("Last %s", sinceStr)
	}

	measStr := strings.Join(telem.Measurements, ", ")
	if measStr == "" {
		measStr = "none"
	}

	seriesStr := strings.Join(telem.ChunkStats.SeriesNames, ", ")
	if seriesStr != "" {
		seriesStr = " [" + seriesStr + "]"
	}
	buf.WriteString(strutil.KeyValueBlock{
		Pairs: []strutil.KeyValue{
			{Key: "Storage", Value: fmt.Sprintf("%s (%d data points across %d files, %s)",
				path.Join(paths.ProjectDataDir, paths.SchedulerDir, "tsdb"), telem.TotalPoints, telem.TotalFiles, telem.DiskSizeStr)},
			{Key: "Chunk Store", Value: fmt.Sprintf("%s (%d chunks across %d series%s, %s)",
				path.Join(paths.ProjectDataDir, paths.MetricsDir), telem.ChunkStats.TotalChunks, len(telem.ChunkStats.SeriesNames), seriesStr, telem.ChunkStats.DiskSizeStr)},
			{Key: "Measurements", Value: tsdbCyanBold(measStr)},
			{Key: "Time Window", Value: tsdbYellowBold(windowStr)},
		},
		KeySuffix: ":",
		Separator: strutil.NarrowColumnSeparator,
		KeyWidth:  tsdbHeaderKeyWidth,
	}.String())
	buf.WriteString("──────────────────────────────────────────────────────────────────────────────────────────\n")
}

func formatTSDBHygieneSection(buf *strings.Builder, stats TSDBHygieneStats) {
	if stats.MaxFileDescriptors <= 0 {
		return
	}
	buf.WriteString(tsdbWhiteBold("System Vitals & Resource Hygiene:\n"))
	fdStatus := tsdbGreenBold("[" + strutil.GlyphSuccess + " HEALTHY]")
	switch stats.Status {
	case "ATTENTION":
		fdStatus = tsdbYellowBold("[" + strutil.GlyphWarning + " ATTENTION]")
	case "CRITICAL":
		fdStatus = tsdbRedBold("[" + strutil.GlyphFailure + " CRITICAL]")
	}
	buf.WriteString(strutil.KeyValueBlock{
		Pairs: []strutil.KeyValue{
			{Key: "File Descriptors", Value: fmt.Sprintf("%d / %d (%.2f%%) %s",
				stats.OpenFileDescriptors, stats.MaxFileDescriptors, stats.FDUsagePercent, fdStatus)},
			{Key: "Storage Volume", Value: fmt.Sprintf("%s (%d files in .zqk) │ Stale Locks: %d │ Orphaned Temp: %d │ Drafts: %d",
				stats.StorageSizeStr, stats.TotalStorageFiles, stats.StaleLocksCount, stats.OrphanedTempCount, stats.DraftObjectsCount)},
		},
		Indent:    "  ",
		KeySuffix: ":",
		Separator: strutil.NarrowColumnSeparator,
		KeyWidth:  tsdbHygieneKeyWidth,
	}.String())
	buf.WriteString(tsdbDim(strings.Repeat("─", 90)) + "\n")
}

func formatTSDBVolumesSection(buf *strings.Builder, volumes []TSDBKindVolume) {
	if len(volumes) == 0 {
		return
	}
	buf.WriteString(tsdbWhiteBold("Kernel Object Volumes (CAS Storage):\n"))
	items := make([]string, 0, len(volumes))
	for _, kv := range volumes {
		items = append(items, fmt.Sprintf("%s: %s", tsdbDim(kv.Kind), tsdbCyanBold(fmt.Sprintf("%d", kv.CurrentCount))))
	}
	writeTSDBWrappedColumns(buf, items, 4)
	buf.WriteString(tsdbDim(strings.Repeat("─", 90)) + "\n")
}

func formatTSDBStreamRatesSection(buf *strings.Builder, rates []TSDBStreamRate) {
	if len(rates) == 0 {
		return
	}
	buf.WriteString(tsdbWhiteBold("Active Streams Ingestion Volume:\n"))
	items := make([]string, 0, len(rates))
	for _, sr := range rates {
		items = append(items, fmt.Sprintf("%s: %s files", tsdbDim(sr.StreamName), tsdbYellowBold(fmt.Sprintf("%d", sr.TotalFiles))))
	}
	writeTSDBWrappedColumns(buf, items, 3)
	buf.WriteString(tsdbDim(strings.Repeat("─", 90)) + "\n")
}

func writeTSDBWrappedColumns(buf *strings.Builder, items []string, perRow int) {
	for i := 0; i < len(items); i += perRow {
		end := i + perRow
		if end > len(items) {
			end = len(items)
		}
		buf.WriteString("  " + strings.Join(items[i:end], " │ ") + "\n")
	}
}

func formatTSDBTopCommandsSection(buf *strings.Builder, cmds []TSDBCommandMetric) {
	if len(cmds) == 0 {
		return
	}
	buf.WriteString(tsdbWhiteBold("CLI Command Velocity (Top Invocations):\n"))
	const (
		cmdColW = 36
		invColW = 8
		latColW = 12
		errColW = 8
	)
	rows := make([][]string, 0, len(cmds))
	for _, c := range cmds {
		errStr := strconv.Itoa(c.Failures)
		if c.Failures > 0 {
			errStr = tsdbRedBold(errStr)
		}
		rows = append(rows, []string{
			truncateRunes(c.Command, cmdColW),
			strconv.Itoa(c.Invocations),
			formatDurationMs(c.AvgLatencyMs),
			errStr,
		})
	}
	writeTSDBTable(buf, strutil.Table{
		Indent:    "  ",
		Separator: tsdbColumnSeparator,
		Widths:    []int{cmdColW, invColW, latColW, errColW},
	}, tsdbCommandHeaders, "  "+tsdbDim(strings.Repeat("─", cmdColW+invColW+latColW+errColW+9))+"\n", rows)
	buf.WriteString(tsdbDim(strings.Repeat("─", 90)) + "\n")
}

func formatTSDBJobSummariesSection(buf *strings.Builder, summaries []TSDBJobSummary) {
	if len(summaries) == 0 {
		buf.WriteString(tsdbDim("  [No scheduler job execution data recorded in the specified window]\n\n"))
		return
	}
	buf.WriteString(tsdbWhiteBold("Scheduler Job Execution Performance & Latency Matrix:\n\n"))
	const (
		idW     = 28
		runsW   = 6
		succW   = 7
		failW   = 5
		avgW    = 12
		minMaxW = 18
		lastW   = 10
	)
	rows := make([][]string, 0, len(summaries))
	for _, j := range summaries {
		lastRunStr := "--:--:--"
		if !j.LastRunAt.IsZero() {
			lastRunStr = j.LastRunAt.Format("15:04:05")
		}
		failBadge := strconv.Itoa(j.Failures)
		if j.Failures > 0 {
			failBadge = tsdbRedBold(failBadge)
		}
		rows = append(rows, []string{
			truncateRunes(j.JobID, idW),
			strconv.Itoa(j.Executions),
			strconv.Itoa(j.Successes),
			failBadge,
			formatDurationMs(j.AvgDurationMs),
			fmt.Sprintf("%s / %s", formatDurationMs(j.MinDurationMs), formatDurationMs(j.MaxDurationMs)),
			lastRunStr,
			j.Sparkline,
		})
	}
	writeTSDBTable(buf, strutil.Table{
		Separator: tsdbColumnSeparator,
		Widths:    []int{idW, runsW, succW, failW, avgW, minMaxW, lastW},
	}, tsdbJobHeaders, tsdbDim(strings.Repeat("─", 106))+"\n", rows)
	buf.WriteString("\n")
}

const (
	tsdbHeaderKeyWidth  = 13
	tsdbHygieneKeyWidth = 17
	tsdbColumnSeparator = " │ "
)

var (
	tsdbCommandHeaders = []string{"COMMAND", "RUNS", "AVG LATENCY", "ERRORS"}
	tsdbJobHeaders     = []string{"JOB IDENTIFIER", "RUNS", "SUCCESS", "FAIL", "AVG LATENCY", "MIN / MAX", "LAST RUN", "LATENCY TREND"}
)

// writeTSDBTable writes the header row, ruleLine, then rows. The rule is passed
// pre-rendered because it carries ANSI styling that Table.HeaderRule would repeat per rune.
func writeTSDBTable(buf *strings.Builder, table strutil.Table, headers []string, ruleLine string, rows [][]string) {
	table.Rows = [][]string{headers}
	buf.WriteString(table.String())
	buf.WriteString(ruleLine)
	table.Rows = rows
	buf.WriteString(table.String())
}

func formatTSDBRecentPointsSection(buf *strings.Builder, points []TSDBPointView) {
	if len(points) == 0 {
		return
	}
	buf.WriteString(tsdbWhiteBold(fmt.Sprintf("Recent Time-Series Points (Latest %d):\n", len(points))))
	buf.WriteString(tsdbDim(strings.Repeat("─", 80)) + "\n")
	for _, pt := range points {
		tStr := pt.Timestamp.Format("15:04:05")
		fmt.Fprintf(buf, "[%s] %s\n", tsdbDim(tStr), pt.Summary)
	}
	buf.WriteString("\n")
}

func formatDurationMs(ms float64) string {
	if math.IsNaN(ms) || math.IsInf(ms, 0) || ms < 0 {
		return "0.00ms"
	}
	return strutil.FormatDurationMs(ms)
}
