package tui

import (
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/daemon/overseer"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/tui/tds"
)

// renderDetailModal renders an overlay modal dialog showing full record details.
func renderDetailModal(m *UIModel) string {
	w := m.Width
	if w < 70 {
		w = 80
	}
	h := m.Height
	if h < 20 {
		h = 24
	}

	modal := m.DetailModal
	if modal == nil {
		return ""
	}

	var lines []string
	lines = append(lines, "")
	lines = append(lines, fmt.Sprintf("  %s %s │ %s %s",
		dim("OBJECT ID:"), whiteBold(modal.ID),
		dim("KIND:"), cyanBold(modal.Kind)))
	lines = append(lines, fmt.Sprintf("  %s %s │ %s %s",
		dim("STATUS   :"), greenBold(modal.Status),
		dim("TITLE:"), whiteBold(modal.Title)))
	if modal.Actor != "" {
		lines = append(lines, fmt.Sprintf("  %s %s", dim("ACTOR / OWNER :"), modal.Actor))
	}
	if modal.Timestamp != "" {
		lines = append(lines, fmt.Sprintf("  %s %s", dim("TIMESTAMP     :"), modal.Timestamp))
	}
	lines = append(lines, dim("  "+strings.Repeat("─", w-8)))

	if modal.Summary != "" {
		lines = append(lines, whiteBold("  DETAILED DIAGNOSTIC MESSAGE / SUMMARY:"))
		for _, sl := range strings.Split(modal.Summary, "\n") {
			slTrim := strings.TrimSpace(sl)
			if slTrim != "" {
				lines = append(lines, "    "+cyan(slTrim))
			}
		}
		lines = append(lines, "")
	}

	if len(modal.Details) > 0 {
		lines = append(lines, whiteBold("  PROPERTIES & METRICS:"))
		for _, d := range modal.Details {
			parts := strings.Split(d, "\n")
			for j, p := range parts {
				if j == 0 {
					lines = append(lines, "    "+p)
				} else {
					lines = append(lines, "      "+p)
				}
			}
		}
		lines = append(lines, "")
	}

	if len(modal.Lineage) > 0 {
		lines = append(lines, whiteBold("  TRACEABILITY & LINEAGE CHAIN:"))
		for _, l := range modal.Lineage {
			lines = append(lines, "    "+l)
		}
		lines = append(lines, "")
	}

	if len(modal.Criteria) > 0 {
		lines = append(lines, whiteBold("  BOUND CRITERIA & VERIFICATION:"))
		for _, c := range modal.Criteria {
			lines = append(lines, "    "+c)
		}
		lines = append(lines, "")
	}

	lines = append(lines, dim("  "+strings.Repeat("─", w-8)))
	switch modal.Kind {
	case objects.KindTestCase:
		lines = append(lines, dim("  [t] Re-scan QA Matrix │ [Esc]/[q] Close Modal"))
	case objects.KindSchedulerJob:
		lines = append(lines, dim("  [t] Run Immediately │ [d] Run in 10s │ [Esc]/[q] Close Modal"))
	case "correspondence", "tde_envelope", "inbox_item":
		lines = append(lines, dim("  [a] Acknowledge Item │ [y] Quick Reply │ [Esc]/[q] Close Modal"))
	default:
		lines = append(lines, dim("  Press [Esc] or [Backspace] or [q] to close modal and return to table view"))
	}
	lines = append(lines, "")

	// Pad or truncate to fit height
	maxLines := h - 4
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}

	panelTitle := fmt.Sprintf("🔍 DETAILED RECORD INSPECTION — %s", modal.ID)
	return tds.Panel(panelTitle, lines, w, tds.BorderHeavy)
}

// renderHealthTab renders the System Health & Action Center tab.
func renderHealthTab(b *strings.Builder, m *UIModel) {
	w := m.Width
	if w < 70 {
		w = 80
	}

	renderHealthVitalsPanel(b, m, w)
	renderOverseerDaemonSection(b, m, w)
	renderActionCenterSection(b, m, w)
	renderHealthViolationsSection(b, m, w)
}

func resolveFreshnessBadge(freshnessVal string) string {
	if strings.HasPrefix(freshnessVal, "FRESH") {
		return tds.Badge("OK")
	}
	if strings.HasPrefix(freshnessVal, "STALE") {
		return tds.Badge("WARN")
	}
	if freshnessVal == "N/A" || freshnessVal == "NO SNAPSHOT" {
		return tds.Badge("N/A")
	}
	return tds.Badge("UNKNOWN")
}

func resolveIntegrityBadge(integrityStatus string) string {
	switch integrityStatus {
	case "HEALTHY":
		return tds.Badge("HEALTHY")
	case "BLOCKED":
		return tds.Badge("FAIL")
	case "ATTENTION":
		return tds.Badge("WARN")
	case "NOTICE":
		return tds.Badge("NOTICE")
	default:
		return tds.Badge("UNKNOWN")
	}
}

func isOverseerUnknownState(hs HealthSummary) bool {
	return !hs.OverseerRunning &&
		(strings.EqualFold(hs.OverseerState, "UNKNOWN") ||
			strings.EqualFold(hs.OverseerState, string(overseer.OverseerStateUnverifiable)))
}

func renderHealthVitalsPanel(b *strings.Builder, m *UIModel, w int) {
	hs := m.HealthSummary
	integrityStatus := strings.TrimSpace(hs.OverallStatus)
	if integrityStatus == "" {
		integrityStatus = "UNKNOWN"
	}

	freshnessVal := strings.TrimSpace(hs.CheckFreshness)
	if freshnessVal == "" {
		freshnessVal = "N/A"
	}

	overseerValue := fmt.Sprintf("%d/%d running", hs.DaemonsRunning, hs.DaemonsTotal)
	overseerBadge := tds.Badge("ACTIVE")
	if !hs.OverseerRunning {
		if isOverseerUnknownState(hs) {
			overseerValue = "UNKNOWN"
			overseerBadge = tds.Badge("UNKNOWN")
		} else {
			overseerBadge = tds.Badge("STANDBY")
		}
	}

	violationsValue := fmt.Sprintf("%d total", hs.TotalViolations)
	violationsExtra := dim(fmt.Sprintf("(%d fixable)", hs.AutoFixableCount))
	if integrityStatus == "UNKNOWN" && hs.TotalViolations == 0 {
		violationsValue = "N/A"
		violationsExtra = dim("(unavailable)")
	}

	storSize := strings.TrimSpace(hs.StorageSizeStr)
	storageValue := "N/A"
	if storSize != "" && storSize != "N/A" && storSize != "UNKNOWN" {
		storageValue = fmt.Sprintf("%s (%d objs)", storSize, hs.StorageFiles)
	} else if hs.StorageFiles > 0 {
		storageValue = fmt.Sprintf("N/A (%d objs)", hs.StorageFiles)
	}

	fdValue := "N/A"
	if hs.OpenFileDesc >= 0 && hs.MaxFileDesc > 0 {
		fdValue = fmt.Sprintf("%d / %d", hs.OpenFileDesc, hs.MaxFileDesc)
	}
	fdExtra := tds.Badge("UNKNOWN")
	if hs.StaleLocksKnown || (hs.StaleLocksCount >= 0 && hs.MaxFileDesc > 0 && storSize != "" && storSize != "N/A" && storSize != "UNKNOWN") {
		fdExtra = tds.Badge(ternary(hs.StaleLocksCount == 0, "CLEAN", "LOCKS"))
	}

	row1 := []tds.StatItem{
		{Label: "Kernel Integrity", Value: integrityStatus, Extra: resolveIntegrityBadge(integrityStatus)},
		{Label: "Validation Cache", Value: freshnessVal, Extra: resolveFreshnessBadge(freshnessVal)},
		{Label: "Active Violations", Value: violationsValue, Extra: violationsExtra},
	}
	row2 := []tds.StatItem{
		{Label: "Process Overseer", Value: overseerValue, Extra: overseerBadge},
		{Label: "Storage Membrane", Value: storageValue},
		{Label: "File Descriptors", Value: fdValue, Extra: fdExtra},
	}

	var panelLines []string
	if w >= 125 {
		panelLines = []string{
			tds.StatRow(row1, w-4),
			tds.StatRow(row2, w-4),
		}
	} else {
		panelLines = []string{
			tds.StatRow(row1[:2], w-4),
			tds.StatRow([]tds.StatItem{row1[2], row2[0]}, w-4),
			tds.StatRow(row2[1:], w-4),
		}
	}
	b.WriteString(tds.Panel("Kernel Integrity Radar & System Health", panelLines, w, tds.BorderRounded))
	b.WriteString("\n")
}

func resolveOverseerHeader(hs HealthSummary) string {
	const prefix = "⚡ PROCESS GROUP OVERSEER & DAEMONS"
	if hs.OverseerRunning {
		return prefix + " [OVERSEER ACTIVE]"
	}
	if isOverseerUnknownState(hs) {
		return prefix + " [OVERSEER UNKNOWN]"
	}
	return prefix + " [OVERSEER STANDBY]"
}

func renderOverseerDaemonSection(b *strings.Builder, m *UIModel, w int) {
	if len(m.DaemonHealth) == 0 {
		return
	}
	b.WriteString(tds.SectionDivider(resolveOverseerHeader(m.HealthSummary), w))

	dTable := tds.NewTable(w).
		AddColumn("DAEMON", tds.AlignLeft, 14, 0.16).
		AddColumn("DESIRED", tds.AlignCenter, 10, 0.12).
		AddColumn("ACTUAL", tds.AlignCenter, 10, 0.12).
		AddColumn("PID", tds.AlignCenter, 8, 0.10).
		AddColumn("PGID", tds.AlignCenter, 8, 0.10).
		AddColumn("RESTARTS", tds.AlignCenter, 10, 0.12).
		AddColumn("UPTIME", tds.AlignCenter, 12, 0.14).
		AddColumn("STATUS", tds.AlignCenter, 10, 0.14)

	for _, d := range m.DaemonHealth {
		stBadge := dim(d.Status)
		switch d.Status {
		case "HEALTHY", "RUNNING":
			stBadge = greenBold(d.Status)
		case "BACKOFF", "UNKNOWN":
			stBadge = yellowBold(d.Status)
		case "CRASHED", "FAIL":
			stBadge = redBold(d.Status)
		}

		pidStr := "--"
		if d.PID > 0 {
			pidStr = fmt.Sprintf("%d", d.PID)
		}
		pgidStr := "--"
		if d.PGID > 0 {
			pgidStr = fmt.Sprintf("%d", d.PGID)
		}
		uptimeStr := d.Uptime
		if strings.TrimSpace(uptimeStr) == "" {
			uptimeStr = "N/A"
		}

		dTable.AddRow(
			cyanBold(d.Name),
			d.DesiredState,
			d.ActualState,
			pidStr,
			pgidStr,
			fmt.Sprintf("%d", d.RestartCount),
			uptimeStr,
			stBadge,
		)
	}
	b.WriteString(dTable.Render())
	b.WriteString("\n")
}

func renderActionCenterSection(b *strings.Builder, m *UIModel, w int) {
	if len(m.ActionItems) == 0 {
		return
	}
	b.WriteString(tds.SectionDivider("⚡ ACTION CENTER (Press key to trigger background scheduler job)", w))
	var actionLines []string
	for _, item := range m.ActionItems {
		keyBadge := whiteBold(fmt.Sprintf("[%s]", strings.ToUpper(item.Key)))
		nameStr := cyanBold(item.Name)
		stStr := dim(item.JobID)
		if item.IsTriggered {
			switch item.Status {
			case "completed", "processed":
				stStr = greenBold(strutil.GlyphSuccess + " PROCESSED")
			case "processing":
				stStr = yellowBold("⚡ PROCESSING")
			case "failed":
				stStr = redBold(strutil.GlyphFailure + " FAILED")
			default:
				stStr = cyanBold(strutil.GlyphPending + " ENQUEUED")
			}
		}
		actionLines = append(actionLines, fmt.Sprintf("  %s %-24s %-40s %s", keyBadge, nameStr, item.Description, stStr))
	}
	limit := 4
	if m.Height >= 40 {
		limit = 6
	}
	if len(actionLines) < limit {
		limit = len(actionLines)
	}
	for i := 0; i < limit; i++ {
		b.WriteString(actionLines[i] + "\n")
	}
	b.WriteString("\n")
}

func renderHealthViolationsSection(b *strings.Builder, m *UIModel, w int) {
	violations := m.GetVisibleHealthViolations()
	if len(violations) == 0 {
		b.WriteString(tds.SectionDivider("ACTIVE VIOLATIONS & INTEGRITY WARNINGS", w))
		if m.SearchQuery != "" {
			b.WriteString(dim(fmt.Sprintf("  [No integrity violations matching search query \"%s\"]\n\n", m.SearchQuery)))
		} else {
			b.WriteString(dim("  [No integrity violations found in validation cache — kernel is clean]\n\n"))
		}
		return
	}

	b.WriteString(tds.SectionDivider("ACTIVE VIOLATIONS & INTEGRITY WARNINGS (Press Enter to inspect)", w))
	vTable := tds.NewTable(w).
		AddColumn("TIER", tds.AlignCenter, 6, 0.08).
		AddColumn("SEVERITY", tds.AlignCenter, 10, 0.12).
		AddColumn("KIND", tds.AlignLeft, 14, 0.16).
		AddColumn("OBJECT ID", tds.AlignLeft, 16, 0.20).
		AddColumn("MESSAGE", tds.AlignLeft, 30, 0.44)

	overhead := 21
	if len(m.DaemonHealth) > 0 {
		overhead += len(m.DaemonHealth) + 4
	}
	if len(m.ActionItems) > 0 {
		overhead += 5
	}
	availRows := m.Height - overhead + m.ProfileSpacingBonus()
	if availRows < 3 {
		availRows = 3
	}

	start, end := computeVisibleWindow(m.SelectedIndex, availRows, len(violations))
	visible := violations[start:end]

	for i, v := range visible {
		tierStr := fmt.Sprintf("T%d", v.Tier)
		sevBadge := dim(v.Severity)
		switch v.Tier {
		case 1:
			sevBadge = redBold(v.Severity)
			tierStr = redBold(tierStr)
		case 2:
			sevBadge = yellowBold(v.Severity)
			tierStr = yellowBold(tierStr)
		case 3:
			sevBadge = cyanBold(v.Severity)
			tierStr = cyanBold(tierStr)
		}

		actualIdx := start + i
		idCell := tds.RowCursor(actualIdx == m.SelectedIndex, v.ObjectID)
		vTable.AddRow(tierStr, sevBadge, v.Kind, idCell, v.Message)
	}

	b.WriteString(vTable.Render())
	b.WriteString("\n")
}
