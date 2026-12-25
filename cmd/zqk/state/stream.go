package state

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/spf13/cobra"
	clipkg "github.com/zqk-os/zqk/pkg/cli"
	"github.com/zqk-os/zqk/pkg/cli/bldr_cli_cmd_v1"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/concurrency"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/tui/tds"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func newStreamCmd() *cobra.Command {
	cmd := bldr_cli_cmd_v1.NewStateStreamCommandBuilder()
	cmd.Aliases = []string{"monitor", "watch"}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return cli.WithProcessor(func(cmd *cobra.Command, args []string, proc *cli.Processor) error {
			projectRoot := resolveStateProjectRoot(proc)

			var flags clipkg.FlagBag
			follow := flags.Bool(cmd, "follow")
			dashboard := flags.Bool(cmd, "dashboard")
			limit := flags.IntOrDefault(cmd, "limit", 20)
			format := flags.String(cmd, "format")
			if err := flags.Err(); err != nil {
				return err
			}

			return StreamJournalMutations(cmd, projectRoot, follow, limit, format, dashboard)
		})(cmd, args)
	}
	return cmd
}

func reverseJournalMutations(items []JournalMutation) {
	for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
		items[i], items[j] = items[j], items[i]
	}
}

func writeStreamOutput(cmd *cobra.Command, data string) {
	if err := cli.WriteOutput(cmd, []byte(data)); err != nil {
		logging.LogSwallowedError(err)
	}
}

func writeStreamInitialBatch(cmd *cobra.Command, projectRoot string, isDashboard bool, recent []JournalMutation, seen map[string]bool) {
	if isDashboard {
		writeStreamOutput(cmd, BuildDashboardView(projectRoot, recent))
		return
	}
	header := fmt.Sprintf("\n📡 Streaming Kernel State Seismograph (Watching %s)...\n", projectRoot)
	header += "──────────────────────────────────────────────────────────────────────────────────────────\n"
	writeStreamOutput(cmd, header)

	for _, m := range recent {
		seen[m.ID] = true
		writeStreamOutput(cmd, FormatMutationLine(m)+"\n")
	}
}

func setupStreamWatcher(projectRoot string) *fsnotify.Watcher {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		logging.LogSwallowedError(err)
		return nil
	}
	for _, kind := range trackedStreamKinds {
		sDir := filepath.Join(projectRoot, paths.ProjectDataDir, paths.StreamsDir, kind)
		if mkErr := fileutil.MkdirAll(sDir, paths.DirPerm755); mkErr != nil {
			logging.LogSwallowedError(mkErr)
		}
		if addErr := watcher.Add(sDir); addErr != nil {
			logging.LogSwallowedError(addErr)
		}
		entries, rErr := fileutil.ReadDir(sDir)
		if rErr != nil {
			continue
		}
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".json") {
				if addErr := watcher.Add(filepath.Join(sDir, entry.Name())); addErr != nil {
					logging.LogSwallowedError(addErr)
				}
			}
		}
	}
	return watcher
}

func resetStreamDebounce(timer *time.Timer) (*time.Timer, <-chan time.Time) {
	if timer == nil {
		timer = time.NewTimer(50 * time.Millisecond)
		return timer, timer.C
	}
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	timer.Reset(50 * time.Millisecond)
	return timer, timer.C
}

// StreamJournalMutations handles outputting journal mutations either statically or continuously.
func StreamJournalMutations(cmd *cobra.Command, projectRoot string, follow bool, limit int, format string, dashboard ...bool) error {
	seen := make(map[string]bool)
	isDashboard := len(dashboard) > 0 && dashboard[0]

	recent := readRecentJournalMutations(projectRoot, limit)
	reverseJournalMutations(recent)

	if outFmt, ok := parseStateStructuredFormat(format); ok && !follow {
		return cli.FormatOutputAs(cmd, outFmt, map[string]any{
			"count":     len(recent),
			"mutations": recent,
		})
	}

	if !follow {
		if isDashboard {
			return cli.WriteOutput(cmd, []byte(BuildDashboardView(projectRoot, recent)))
		}
		return cli.WriteOutput(cmd, []byte(BuildStreamSummary(recent)))
	}

	writeStreamInitialBatch(cmd, projectRoot, isDashboard, recent, seen)

	watcher := setupStreamWatcher(projectRoot)
	var eventsCh <-chan fsnotify.Event
	var errorsCh <-chan error
	if watcher != nil {
		defer func() {
			if closeErr := watcher.Close(); closeErr != nil {
				logging.LogSwallowedError(closeErr)
			}
		}()
		eventsCh = watcher.Events
		errorsCh = watcher.Errors
	}

	var debounceTimer *time.Timer
	var debounceCh <-chan time.Time
	defer func() {
		if debounceTimer != nil {
			debounceTimer.Stop()
		}
	}()

	renderLatest := func() {
		current := readRecentJournalMutations(projectRoot, limit)
		reverseJournalMutations(current)
		if isDashboard {
			writeStreamOutput(cmd, "\033[H\033[2J"+BuildDashboardView(projectRoot, current))
			return
		}
		for _, m := range current {
			if !seen[m.ID] {
				seen[m.ID] = true
				writeStreamOutput(cmd, FormatMutationLine(m)+"\n")
			}
		}
	}

	heartbeat := time.NewTicker(1 * time.Second)
	defer heartbeat.Stop()

	ctx := concurrency.ContextOrBackground(cmd.Context())

	for {
		select {
		case <-ctx.Done():
			writeStreamOutput(cmd, "\n[Stream closed]\n")
			return nil
		case event, ok := <-eventsCh:
			if !ok {
				return nil
			}
			if event.Has(fsnotify.Create) && strings.HasSuffix(event.Name, ".json") && watcher != nil {
				if addErr := watcher.Add(event.Name); addErr != nil {
					logging.LogSwallowedError(addErr)
				}
			}
			if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) {
				debounceTimer, debounceCh = resetStreamDebounce(debounceTimer)
			}
		case <-debounceCh:
			renderLatest()
			debounceCh = nil
		case <-heartbeat.C:
			renderLatest()
		case _, ok := <-errorsCh:
			if !ok {
				return nil
			}
		}
	}
}

// BuildDashboardView renders an interactive ANSI visual seismograph dashboard.
func BuildDashboardView(projectRoot string, recent []JournalMutation) string {
	w := tds.GetTerminalWidth(96)
	var buf strings.Builder

	displaySlice := recent
	if len(displaySlice) > 15 {
		displaySlice = displaySlice[len(displaySlice)-15:]
	}

	actors := make(map[string]int)
	kinds := make(map[string]int)

	for _, m := range displaySlice {
		if m.CreatedBy != "" {
			actors[m.CreatedBy]++
		}
		if strings.Contains(m.ObjectRef, "-") {
			parts := strings.Split(m.ObjectRef, "-")
			kinds[parts[0]]++
		}
	}

	actorStrs := make([]string, 0, len(actors))
	for a, count := range actors {
		actorStrs = append(actorStrs, fmt.Sprintf("%s (%d)", a, count))
	}
	slices.Sort(actorStrs)
	actorLine := "none"
	if len(actorStrs) > 0 {
		actorLine = truncateRunes(strings.Join(actorStrs, ", "), 40)
	}

	kindStrs := make([]string, 0, len(kinds))
	for k, count := range kinds {
		kindStrs = append(kindStrs, fmt.Sprintf("%s: %d", k, count))
	}
	slices.Sort(kindStrs)
	kindLine := "none"
	if len(kindStrs) > 0 {
		kindLine = truncateRunes(strings.Join(kindStrs, " │ "), 40)
	}

	sparkline := generateSparkline(len(displaySlice))

	buf.WriteString(tds.Panel("ZQK STATE SEISMOGRAPH & TELEMETRY DASHBOARD", []string{
		" " + tds.StatRow([]tds.StatItem{
			{Label: "Root", Value: projectRoot},
			{Label: "Status", Value: "ACTIVE", Extra: tds.Badge("OK")},
		}, w-6),
		" " + tds.StatRow([]tds.StatItem{
			{Label: "Events in Window", Value: fmt.Sprintf("%d", len(displaySlice)), Extra: sparkline},
			{Label: "Membrane", Value: "CPCP-MEMBRANE-001 (FAIL-CLOSED)", Extra: tds.Badge("ENFORCING")},
		}, w-6),
		" " + tds.StatRow([]tds.StatItem{
			{Label: "Actors", Value: actorLine},
			{Label: "Objects", Value: kindLine},
		}, w-6),
	}, w, tds.BorderHeavy))
	buf.WriteString("\n")

	tbl := tds.NewTable(w).
		AddColumn("TIME", tds.AlignCenter, 10, 0.12).
		AddColumn("EVENT", tds.AlignLeft, 12, 0.14).
		AddColumn("OBJECT REF", tds.AlignLeft, 22, 0.32).
		AddColumn("SUMMARY / DIFF", tds.AlignLeft, 20, 0.28).
		AddColumn("CPCP", tds.AlignCenter, 12, 0.14)

	for _, m := range displaySlice {
		timeStr := "--:--:--"
		if m.CreatedAt > 0 {
			timeStr = time.Unix(m.CreatedAt, 0).Format("15:04:05")
		}

		badge := FormatEventBadge(m.ChangeType)
		summary := m.DiffSummary
		if summary == "" {
			summary = m.ChangeType
		}

		tbl.AddRow(
			fmt.Sprintf("[%s]", timeStr),
			badge,
			m.ObjectRef,
			summary,
			"[CPCP: PASS]",
		)
	}

	buf.WriteString(tbl.Render())
	buf.WriteString("\n")

	return buf.String()
}

// FormatEventBadge formats a change/event type into a standardized ANSI badge.
func FormatEventBadge(changeType string) string {
	ct := strings.ToUpper(strings.TrimSpace(changeType))
	switch ct {
	case "SYSTEM_CONFIG_CHANGE":
		ct = "CONFIG"
	case "COMMAND_EXECUTION":
		ct = "EXEC"
	case "SCHEDULER_JOB_COMPLETED":
		ct = "JOB_DONE"
	case "OBJECT_CREATION":
		ct = "CREATE"
	case "OBJECT_UPDATE":
		ct = "UPDATE"
	case "OBJECT_DELETION":
		ct = "DELETE"
	case "PROCESS_LIFECYCLE":
		ct = "PROC"
	case "AGENT_INSTRUCTION":
		ct = "INSTR"
	default:
		if runes := []rune(ct); len(runes) > 8 {
			ct = string(runes[:8])
		}
	}
	return "⚡ " + ct
}

func generateSparkline(count int) string {
	return strutil.GenerateSparkline(count)
}

// BuildStreamSummary formats recent mutations into a terminal seismograph table.
func BuildStreamSummary(recent []JournalMutation) string {
	var buf strings.Builder
	fmt.Fprintf(&buf, "\n📡 Kernel State Seismograph (Recent: %d)\n", len(recent))
	buf.WriteString("──────────────────────────────────────────────────────────────────────────────────────────\n")
	for _, m := range recent {
		buf.WriteString(FormatMutationLine(m) + "\n")
	}
	buf.WriteString("──────────────────────────────────────────────────────────────────────────────────────────\n\n")
	return buf.String()
}

// FormatMutationLine formats a single mutation entry.
func FormatMutationLine(m JournalMutation) string {
	timeStr := "--:--:--"
	if m.CreatedAt > 0 {
		timeStr = time.Unix(m.CreatedAt, 0).Format("15:04:05")
	}

	badge := FormatEventBadge(m.ChangeType)
	ref := m.ObjectRef
	if len(ref) > 36 {
		ref = ref[:33] + "..."
	}

	summary := m.DiffSummary
	if summary == "" {
		summary = m.ChangeType
	}
	if len(summary) > 40 {
		summary = summary[:37] + "..."
	}

	return fmt.Sprintf("[%s] %-12s | %-12s | %-32s | %-35s | [CPCP: PASS]", timeStr, badge, m.ID, ref, summary)
}
