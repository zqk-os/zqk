package tui

import (
	"fmt"
	"strings"

	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/tui/tds"
)

// renderPMTab renders the dedicated PM & Process Admin dashboard (Strategic cascade, delivery pipeline, blockers).
func renderPMTab(b *strings.Builder, m *UIModel) {
	w := m.Width
	if w < 70 {
		w = 80
	}

	mis := m.MissionTitle
	if mis == "" {
		mis = "Continuous Autonomous Development"
	}
	bs := m.BacklogSummary
	fmt.Fprintf(b, "%s │ %s: %s\n",
		whiteBold("📋 PM & Process Administration"),
		cyanBold("Mission"), cyanBold(mis))
	fmt.Fprintf(b, "%s │ %s: %d  %s: %d  %s: %d  %s: %d  (%s claimed)\n",
		whiteBold(fmt.Sprintf("BLI Pipeline (%d)", bs.Total)),
		cyanBold("Planned"), bs.Planned,
		yellowBold("InProg"), bs.InProgress,
		redBold("Blocked"), bs.Blocked,
		greenBold("Done"), bs.Done,
		greenBold(fmt.Sprintf("%d", bs.Claimed)))

	effectiveHeight := m.Height + m.ProfileSpacingBonus()

	// 2. Priority Plans Table
	plans := m.GetVisiblePriorityPlans()
	blks := m.GetVisibleBlockers()
	backlog := m.GetVisibleBacklog()
	debt := m.GetVisibleTechnicalDebt()

	if len(plans) > 0 {
		b.WriteString(tds.SectionDivider("ACTIVE PRIORITY PLANS (Press Enter to inspect)", w))
		planTable := tds.NewTable(w).
			AddColumn("PLAN ID", tds.AlignLeft, 16, 0.22).
			AddColumn("STATUS", tds.AlignCenter, 12, 0.14).
			AddColumn("BLIS", tds.AlignRight, 6, 0.08).
			AddColumn("WORKSTREAMS", tds.AlignLeft, 14, 0.18).
			AddColumn("TITLE", tds.AlignLeft, 24, 0.38)

		limit := 2
		if effectiveHeight >= 40 {
			limit = 3
		}
		if len(plans) < limit {
			limit = len(plans)
		}
		start := 0
		if m.SelectedIndex < len(plans) && m.SelectedIndex >= limit {
			start = m.SelectedIndex - limit + 1
		}
		if start+limit > len(plans) {
			start = len(plans) - limit
		}
		if start < 0 {
			start = 0
		}
		for i := 0; i < limit && (start+i) < len(plans); i++ {
			actualIdx := start + i
			p := plans[actualIdx]
			wsStr := strings.Join(p.Workstreams, ", ")
			if wsStr == "" {
				wsStr = "core"
			}
			stBadge := yellowBold(p.Status)
			if p.Status == "complete" || p.Status == "done" {
				stBadge = greenBold(p.Status)
			}
			idCell := tds.RowCursor(actualIdx == m.SelectedIndex, p.ID)
			planTable.AddRow(
				idCell,
				stBadge,
				fmt.Sprintf("%d", p.BLICount),
				wsStr,
				p.Title,
			)
		}
		b.WriteString(planTable.Render())
	}

	// 3. Active Blockers & Risks
	if len(blks) > 0 {
		b.WriteString(tds.SectionDivider("ACTIVE RISKS & BLOCKERS (Press Enter to inspect)", w))
		blkTable := tds.NewTable(w).
			AddColumn("RISK ID", tds.AlignLeft, 16, 0.22).
			AddColumn("SEVERITY", tds.AlignCenter, 10, 0.12).
			AddColumn("STATUS", tds.AlignCenter, 10, 0.12).
			AddColumn("TITLE", tds.AlignLeft, 30, 0.54)

		limit := 2
		if effectiveHeight >= 40 {
			limit = 3
		}
		if len(blks) < limit {
			limit = len(blks)
		}
		blkOffset := len(plans)
		start := 0
		if m.SelectedIndex >= blkOffset && m.SelectedIndex < blkOffset+len(blks) {
			curr := m.SelectedIndex - blkOffset
			if curr >= limit {
				start = curr - limit + 1
			}
		}
		if start+limit > len(blks) {
			start = len(blks) - limit
		}
		if start < 0 {
			start = 0
		}
		for i := 0; i < limit && (start+i) < len(blks); i++ {
			actualBlkIdx := start + i
			blk := blks[actualBlkIdx]
			sev := redBold(blk.Severity)
			switch blk.Severity {
			case "low", "info":
				sev = dim(blk.Severity)
			case "medium":
				sev = yellowBold(blk.Severity)
			}
			actualIdx := blkOffset + actualBlkIdx
			idCell := tds.RowCursor(actualIdx == m.SelectedIndex, blk.ID)
			blkTable.AddRow(
				idCell,
				sev,
				blk.Status,
				blk.Title,
			)
		}
		b.WriteString(blkTable.Render())
	}

	// 4. Recent Work Units (Backlog Items) Table
	if len(backlog) > 0 {
		b.WriteString(tds.SectionDivider("RECENT WORK UNITS (BACKLOG ITEMS)", w))
		bliTable := tds.NewTable(w).
			AddColumn("BLI ID", tds.AlignLeft, 16, 0.18).
			AddColumn("PRIO", tds.AlignCenter, 6, 0.08).
			AddColumn("STATUS", tds.AlignCenter, 12, 0.14).
			AddColumn("CLAIMANT", tds.AlignLeft, 10, 0.10).
			AddColumn("TITLE", tds.AlignLeft, 30, 0.50)

		bliLimit := 3
		if effectiveHeight >= 40 {
			bliLimit = 6
		} else if effectiveHeight >= 32 {
			bliLimit = 4
		}
		if len(backlog) < bliLimit {
			bliLimit = len(backlog)
		}

		bliOffset := len(plans) + len(blks)
		bliStart := 0
		if m.SelectedIndex >= bliOffset && m.SelectedIndex < bliOffset+len(backlog) {
			curr := m.SelectedIndex - bliOffset
			if curr >= bliLimit {
				bliStart = curr - bliLimit + 1
			}
		}
		if bliStart+bliLimit > len(backlog) {
			bliStart = len(backlog) - bliLimit
		}
		if bliStart < 0 {
			bliStart = 0
		}

		for i := 0; i < bliLimit && (bliStart+i) < len(backlog); i++ {
			actualBliIdx := bliStart + i
			item := backlog[actualBliIdx]
			stBadge := item.Status
			switch item.Status {
			case "done", "completed", "complete":
				stBadge = greenBold(item.Status)
			case "in_progress", "active", "executing":
				stBadge = yellowBold(item.Status)
			case "blocked":
				stBadge = redBold(item.Status)
			case "originated", "planned", "ready":
				stBadge = cyanBold(item.Status)
			}

			claimed := item.ClaimedBy
			if claimed == "" || claimed == "<nil>" || claimed == "unassigned" {
				claimed = dim("-")
			}

			actualIdx := bliOffset + actualBliIdx
			isSelected := (actualIdx == m.SelectedIndex)
			idCell := tds.RowCursor(isSelected, item.ID)

			bliTable.AddRow(
				idCell,
				item.Priority,
				stBadge,
				claimed,
				item.Title,
			)
		}
		b.WriteString(bliTable.Render())
	}

	// 5. Technical Debt Items Table
	if len(debt) > 0 {
		b.WriteString(tds.SectionDivider("TECHNICAL DEBT & HYGIENE ITEMS", w))
		debtTable := tds.NewTable(w).
			AddColumn("DEBT ID", tds.AlignLeft, 16, 0.22).
			AddColumn("PRIORITY", tds.AlignCenter, 10, 0.12).
			AddColumn("CATEGORY", tds.AlignCenter, 14, 0.16).
			AddColumn("TITLE", tds.AlignLeft, 26, 0.50)

		debtLimit := 2
		if effectiveHeight >= 40 {
			debtLimit = 4
		} else if effectiveHeight >= 32 {
			debtLimit = 3
		}
		if len(debt) < debtLimit {
			debtLimit = len(debt)
		}

		debtOffset := len(plans) + len(blks) + len(backlog)
		debtStart := 0
		if m.SelectedIndex >= debtOffset {
			currDebtIdx := m.SelectedIndex - debtOffset
			if currDebtIdx >= debtLimit {
				debtStart = currDebtIdx - debtLimit + 1
			}
		}
		if debtStart+debtLimit > len(debt) {
			debtStart = len(debt) - debtLimit
		}
		if debtStart < 0 {
			debtStart = 0
		}

		for i := 0; i < debtLimit && (debtStart+i) < len(debt); i++ {
			actualDebtIdx := debtStart + i
			d := debt[actualDebtIdx]
			isSelected := (debtOffset+actualDebtIdx == m.SelectedIndex)
			idCell := tds.RowCursor(isSelected, d.ID)

			debtTable.AddRow(
				idCell,
				yellowBold(d.Priority),
				d.Category,
				d.Title,
			)
		}
		b.WriteString(debtTable.Render())
	}
}

// renderMetricsTab renders kernel telemetry, command metrics, scheduler health, and lock hygiene.
func renderMetricsTab(b *strings.Builder, m *UIModel) {
	w := m.Width
	if w < 70 {
		w = 80
	}

	// 1. System Vitals & Resource Hygiene Card (using TDS Panel)
	var vitalsLines []string
	if m.TSDB != nil && m.TSDB.HygieneStats.MaxFileDescriptors > 0 {
		h := m.TSDB.HygieneStats
		fdItem := tds.StatItem{
			Label: "File Descriptors",
			Value: fmt.Sprintf("%d / %d (%.2f%%)", h.OpenFileDescriptors, h.MaxFileDescriptors, h.FDUsagePercent),
			Extra: tds.Badge(h.Status),
		}
		storItem := tds.StatItem{
			Label: "Storage Volume",
			Value: h.StorageSizeStr,
			Extra: dim(fmt.Sprintf("(%d files)", h.TotalStorageFiles)),
		}
		vitalsLines = append(vitalsLines, tds.StatRow([]tds.StatItem{fdItem, storItem}, w-4))

		lockItem := tds.StatItem{
			Label: "Lock Contention",
			Value: fmt.Sprintf("%d stale locks", h.StaleLocksCount),
			Extra: tds.Badge(ternary(h.StaleLocksCount == 0, "HEALTHY", "ATTENTION")),
		}
		draftItem := tds.StatItem{
			Label: "Draft Plane",
			Value: fmt.Sprintf("%d awaiting crossing", h.DraftObjectsCount),
			Extra: tds.Badge(ternary(h.DraftObjectsCount == 0, "OK", "PENDING")),
		}
		vitalsLines = append(vitalsLines, tds.StatRow([]tds.StatItem{lockItem, draftItem}, w-4))
	} else {
		h := m.Hygiene
		row1 := tds.StatItem{
			Label: "Resource Hygiene",
			Value: fmt.Sprintf("%d process objects", h.ProcessObjectCount),
			Extra: dim(fmt.Sprintf("(%d kinds)", h.KindCount)),
		}
		row2 := tds.StatItem{
			Label: "Active Streams",
			Value: fmt.Sprintf("%d lanes", h.ActiveStreams),
			Extra: dim(fmt.Sprintf("(%d files)", h.StreamFileCount)),
		}
		vitalsLines = append(vitalsLines, tds.StatRow([]tds.StatItem{row1, row2}, w-4))
	}
	b.WriteString(tds.Panel("Knowledge Kernel Telemetry & Resource Hygiene", vitalsLines, w, tds.BorderRounded))
	b.WriteString("\n")

	// 2. Kernel Object Volumes (CAS Storage)
	if m.TSDB != nil && len(m.TSDB.KindVolumes) > 0 {
		b.WriteString(tds.SectionDivider("KERNEL OBJECT INVENTORY (CAS STORAGE)", w))
		var items []tds.StatItem
		for _, kv := range m.TSDB.KindVolumes {
			items = append(items, tds.StatItem{
				Label: kv.Kind,
				Value: fmt.Sprintf("%d", kv.CurrentCount),
			})
		}
		for i := 0; i < len(items); i += 4 {
			end := i + 4
			if end > len(items) {
				end = len(items)
			}
			b.WriteString("  " + tds.StatRow(items[i:end], w-4) + "\n")
		}
		b.WriteString("\n")
	}

	// 3. Stream Ingestion Velocity
	if m.TSDB != nil && len(m.TSDB.StreamRates) > 0 {
		b.WriteString(tds.SectionDivider("STREAM INGESTION VOLUME", w))
		var sItems []tds.StatItem
		for _, sr := range m.TSDB.StreamRates {
			sItems = append(sItems, tds.StatItem{
				Label: sr.StreamName,
				Value: fmt.Sprintf("%d files", sr.TotalFiles),
			})
		}
		for i := 0; i < len(sItems); i += 3 {
			end := i + 3
			if end > len(sItems) {
				end = len(sItems)
			}
			b.WriteString("  " + tds.StatRow(sItems[i:end], w-4) + "\n")
		}
		b.WriteString("\n")
	}

	// 4. CLI Command Velocity
	if m.TSDB != nil && len(m.TSDB.TopCommands) > 0 {
		b.WriteString(tds.SectionDivider("TOP CLI COMMAND VELOCITY (command_metrics)", w))
		cmdTable := tds.NewTable(w).
			AddColumn("COMMAND", tds.AlignLeft, 24, 0.45).
			AddColumn("RUNS", tds.AlignRight, 6, 0.12).
			AddColumn("AVG LATENCY", tds.AlignRight, 10, 0.18).
			AddColumn("FAILURES", tds.AlignRight, 8, 0.10).
			AddColumn("STATUS", tds.AlignCenter, 10, 0.15)

		for i, cm := range m.TSDB.TopCommands {
			errStr := fmt.Sprintf("%d", cm.Failures)
			stBadge := tds.Badge("PASS")
			if cm.Failures > 0 {
				errStr = redBold(errStr)
				stBadge = tds.Badge("WARN")
			}
			isSelected := (i == m.SelectedIndex)
			cmdTable.AddRow(
				tds.RowCursor(isSelected, cm.Command),
				fmt.Sprintf("%d", cm.Invocations),
				formatDurationMs(cm.AvgLatencyMs),
				errStr,
				stBadge,
			)
		}
		b.WriteString(cmdTable.Render())
		b.WriteString("\n")
	} else if cmdMetrics := m.GetVisibleCommandMetrics(); len(cmdMetrics) > 0 {
		b.WriteString(tds.SectionDivider("COMMAND EXECUTION TELEMETRY (command_metric)", w))
		cmdTable := tds.NewTable(w).
			AddColumn("COMMAND", tds.AlignLeft, 24, 0.35).
			AddColumn("CALLS", tds.AlignRight, 8, 0.15).
			AddColumn("DURATION", tds.AlignRight, 12, 0.20).
			AddColumn("LAST RUN", tds.AlignCenter, 19, 0.30)
		for i, cm := range cmdMetrics {
			isSelected := (i == m.SelectedIndex)
			cmdTable.AddRow(
				tds.RowCursor(isSelected, cm.CommandName),
				fmt.Sprintf("%d", cm.ExecCount),
				cm.AvgDuration,
				cm.LastRunAt,
			)
		}
		b.WriteString(cmdTable.Render())
		b.WriteString("\n")
	}

	// 5. Scheduler Health Telemetry
	if len(m.SchedulerHealth) > 0 {
		b.WriteString(tds.SectionDivider("SCHEDULER HEALTH TELEMETRY (scheduler_health_metric)", w))
		shTable := tds.NewTable(w).
			AddColumn("HEALTH RECORD", tds.AlignLeft, 22, 0.30).
			AddColumn("HEARTBEAT", tds.AlignCenter, 19, 0.25).
			AddColumn("EXECUTIONS", tds.AlignRight, 10, 0.15).
			AddColumn("FAILURES", tds.AlignRight, 8, 0.15).
			AddColumn("STATUS", tds.AlignCenter, 10, 0.15)

		healthRows := m.SchedulerHealth
		// If all heartbeats are empty/zero, limit to at most 3 rows to save vertical space
		allInactive := true
		for _, sh := range healthRows {
			if sh.HeartbeatAt != "--" && sh.HeartbeatAt != "" && sh.Executions > 0 {
				allInactive = false
				break
			}
		}
		if allInactive && len(healthRows) > 3 {
			healthRows = healthRows[:3]
		}

		for _, sh := range healthRows {
			failStr := fmt.Sprintf("%d", sh.Failures)
			stBadge := tds.Badge("HEALTHY")
			if sh.Failures > 0 {
				failStr = redBold(failStr)
				stBadge = tds.Badge("DEGRADED")
			}
			shTable.AddRow(
				sh.ID,
				sh.HeartbeatAt,
				fmt.Sprintf("%d", sh.Executions),
				failStr,
				stBadge,
			)
		}
		b.WriteString(shTable.Render())
		b.WriteString("\n")
	}

	// 6. Scheduler Job Execution Performance & Latency Matrix
	if m.TSDB != nil && len(m.TSDB.JobSummaries) > 0 {
		b.WriteString(tds.SectionDivider("SCHEDULER JOB LATENCY & RELIABILITY (TSDB — % vs historical avg)", w))
		schedTable := tds.NewTable(w).
			AddColumn("JOB IDENTIFIER", tds.AlignLeft, 22, 0.28).
			AddColumn("RUNS", tds.AlignRight, 5, 0.08).
			AddColumn("SUCC", tds.AlignRight, 5, 0.08).
			AddColumn("FAIL", tds.AlignRight, 5, 0.08).
			AddColumn("AVG LAT", tds.AlignRight, 9, 0.14).
			AddColumn("MIN / MAX", tds.AlignRight, 14, 0.16).
			AddColumn("LAST RUN", tds.AlignCenter, 8, 0.08).
			AddColumn("LAT TREND", tds.AlignCenter, 10, 0.10)

		limit := 8
		if len(m.TSDB.JobSummaries) < limit {
			limit = len(m.TSDB.JobSummaries)
		}
		for i := 0; i < limit; i++ {
			j := m.TSDB.JobSummaries[i]
			lastRunStr := "--:--:--"
			if !j.LastRunAt.IsZero() {
				lastRunStr = j.LastRunAt.Format("15:04:05")
			}
			failBadge := fmt.Sprintf("%d", j.Failures)
			if j.Failures > 0 {
				failBadge = redBold(failBadge)
			}
			trendStr := j.Sparkline
			if strings.HasPrefix(trendStr, "▲") {
				trendStr = yellowBold(trendStr)
			} else if strings.HasPrefix(trendStr, "▼") {
				trendStr = greenBold(trendStr)
			} else if strings.Contains(trendStr, "STABLE") {
				trendStr = cyan(trendStr)
			}
			schedTable.AddRow(
				j.JobID,
				fmt.Sprintf("%d", j.Executions),
				fmt.Sprintf("%d", j.Successes),
				failBadge,
				formatDurationMs(j.AvgDurationMs),
				fmt.Sprintf("%s / %s", formatDurationMs(j.MinDurationMs), formatDurationMs(j.MaxDurationMs)),
				lastRunStr,
				trendStr,
			)
		}
		b.WriteString(schedTable.Render())
		b.WriteString("\n")
	}
}

func renderSchedulerTab(b *strings.Builder, m *UIModel) {
	w := m.Width
	if w < 70 {
		w = 80
	}
	b.WriteString(tds.SectionDivider("Autonomous Scheduler & Background Daemons (Press [Enter] to inspect, [t] to trigger)", w))

	jobs := m.GetVisibleSchedulerJobs()
	if len(jobs) == 0 {
		if m.SearchQuery != "" {
			b.WriteString(dim(fmt.Sprintf("  [No scheduler jobs matching search query \"%s\"]\n\n", m.SearchQuery)))
		} else {
			b.WriteString(dim("  [No scheduler jobs registered or scheduler not initialized]\n\n"))
		}
		return
	}

	schedTable := tds.NewTable(w).
		AddColumn("JOB IDENTIFIER", tds.AlignLeft, 22, 0.30).
		AddColumn("SCHEDULE", tds.AlignLeft, 14, 0.20).
		AddColumn("LAST RUN", tds.AlignCenter, 19, 0.20).
		AddColumn("NEXT RUN", tds.AlignCenter, 19, 0.20).
		AddColumn("STATUS", tds.AlignCenter, 10, 0.10)

	availRows := m.Height - 12 + m.ProfileSpacingBonus()
	if availRows < 6 {
		availRows = 6
	}

	total := len(jobs)
	start, end := computeVisibleWindow(m.SelectedIndex, availRows, total)
	visible := jobs[start:end]

	for i, job := range visible {
		stBadge := greenBold(job.Status)
		switch job.Status {
		case "failed", "error":
			stBadge = redBold(job.Status)
		case "paused":
			stBadge = yellowBold(job.Status)
		}

		actualIdx := start + i
		isSelected := (actualIdx == m.SelectedIndex)

		schedTable.AddRow(
			tds.RowCursor(isSelected, job.ID),
			job.Schedule,
			job.LastRunAt,
			job.NextRunAt,
			stBadge,
		)
	}

	b.WriteString(schedTable.Render())
	b.WriteString("\n")
}

// renderQATab renders the unified QA, test cases, and lineage traceability dashboard.
func renderQATab(b *strings.Builder, m *UIModel) {
	w := m.Width
	if w < 70 {
		w = 80
	}

	qs := m.QASummary

	// 1. Traceability & DoD Vitals Card (TDS Panel)
	dodStatus := tds.Badge("PASS")
	if qs.TotalTestCases == 0 {
		dodStatus = tds.Badge("PENDING")
	} else if !qs.DoDCompliant {
		dodStatus = tds.Badge("FAIL")
	}

	chainStatus := tds.Badge("OK")
	if qs.TotalTestCases == 0 {
		chainStatus = tds.Badge("EMPTY")
	} else if qs.IntactChains < qs.TotalTestCases {
		chainStatus = tds.Badge("WARN")
	}

	unboundStatus := tds.Badge("OK")
	if qs.UnboundCriteria > 0 {
		unboundStatus = tds.Badge("WARN")
	}

	critPct := 0.0
	if qs.TotalCriteria > 0 {
		critPct = float64(qs.SatisfiedCriteria) / float64(qs.TotalCriteria)
	}

	bliPct := 0.0
	if qs.TotalBLICount > 0 {
		bliPct = float64(qs.VerifiedBLICount) / float64(qs.TotalBLICount)
	}

	dodText := ternary(qs.DoDCompliant, "100% Intact", "Action Needed")
	if qs.TotalTestCases == 0 {
		dodText = "0% (No Test Suites)"
	}

	row1 := []tds.StatItem{
		{Label: "Traceability DoD", Value: dodText, Extra: dodStatus},
		{Label: "Intact Chains", Value: fmt.Sprintf("%d / %d", qs.IntactChains, qs.TotalTestCases), Extra: chainStatus},
		{Label: "Unbound Criteria", Value: fmt.Sprintf("%d", qs.UnboundCriteria), Extra: unboundStatus},
	}
	critText := fmt.Sprintf("%d / %d", qs.SatisfiedCriteria, qs.TotalCriteria)
	if qs.TotalCriteria > 0 {
		critText = fmt.Sprintf("%d / %d (%.0f%%)", qs.SatisfiedCriteria, qs.TotalCriteria, critPct*100)
	}
	row2 := []tds.StatItem{
		{Label: "In-Flight / Regress", Value: fmt.Sprintf("%d / %d", qs.InFlightCount, qs.RegressionCount)},
		{Label: "Criteria Met", Value: critText},
		{Label: "BLI Coverage", Value: fmt.Sprintf("%d / %d", qs.VerifiedBLICount, qs.TotalBLICount), Extra: tds.ProgressBar(bliPct, 8)},
	}

	panelLines := []string{
		tds.StatRow(row1, w-4),
		tds.StatRow(row2, w-4),
	}
	b.WriteString(tds.Panel("QA, Verification & Lineage Traceability (DoD Gate)", panelLines, w, tds.BorderRounded))
	b.WriteString("\n")

	// 2. Active Test Cases Table
	testCases := m.GetVisibleTestCases()
	if len(testCases) == 0 {
		if m.SearchQuery != "" {
			b.WriteString(yellow(fmt.Sprintf("  ⚠  No test cases matching search query \"%s\".\n\n", m.SearchQuery)))
		} else {
			b.WriteString(yellow("  ⚠  No active test case objects discovered in test_dashboard_lite.json or CAS storage.\n"))
			b.WriteString(dim(fmt.Sprintf("     To generate test suites and link criteria, run '%s' or '%s'.\n\n", paths.CLIInvocation("test bind"), paths.CLIInvocation("workflow whats-next"))))
		}
		return
	}

	b.WriteString(tds.SectionDivider("TEST SUITES & DOWNWARD TRACEABILITY (Press Enter to inspect, [t] to re-scan)", w))
	tcTable := tds.NewTable(w).
		AddColumn("TEST CASE ID", tds.AlignLeft, 32, 0.32).
		AddColumn("STATUS", tds.AlignCenter, 10, 0.10).
		AddColumn("LINEAGE", tds.AlignCenter, 10, 0.10).
		AddColumn("CRITERIA", tds.AlignCenter, 10, 0.10).
		AddColumn("TITLE", tds.AlignLeft, 24, 0.38)

	overhead := 18
	if len(m.UnboundCriteria) > 0 {
		overhead += 4
	}
	if len(m.RecentQAEvents) > 0 {
		overhead += 4
	}
	availRows := m.Height - overhead + m.ProfileSpacingBonus()
	if availRows < 3 {
		availRows = 3
	}

	total := len(testCases)
	start, end := computeVisibleWindow(m.SelectedIndex, availRows, total)
	visible := testCases[start:end]

	for i, tc := range visible {
		// Status Badge
		stBadge := yellowBold(tc.Status)
		switch tc.Status {
		case "complete", "passed", "active":
			stBadge = greenBold(tc.Status)
		case "error", "failed":
			stBadge = redBold(tc.Status)
		}

		// Lineage Badge
		lineageBadge := greenBold("✓ INTACT")
		if tc.Lineage == nil || !tc.Lineage.IsIntact {
			lineageBadge = redBold("✗ BROKEN")
		}

		// Criteria progress
		crStr := fmt.Sprintf("%d/%d ok", tc.CompletedCriteria, tc.TotalCriteria)

		// Indicate row cursor if selected
		actualIdx := start + i
		idCell := tds.RowCursor(actualIdx == m.SelectedIndex, tc.ID)

		tcTable.AddRow(
			idCell,
			stBadge,
			lineageBadge,
			crStr,
			tc.Title,
		)
	}

	b.WriteString(tcTable.Render())

	// 3. Unbound Test Criteria notice if any exist
	if len(m.UnboundCriteria) > 0 {
		b.WriteString(tds.SectionDivider("⚠️ UNBOUND CRITERIA (Missing test_case binding)", w))
		critLimit := 2
		if len(m.UnboundCriteria) < critLimit {
			critLimit = len(m.UnboundCriteria)
		}
		for i := 0; i < critLimit; i++ {
			unc := m.UnboundCriteria[i]
			fmt.Fprintf(b, "  • %s  %s  %s\n",
				cyanBold(unc.ID), yellowBold("["+unc.Status+"]"), unc.Title)
		}
		b.WriteString("\n")
	}

	// 4. Recent Criteria Satisfied Ticker
	if len(m.RecentQAEvents) > 0 {
		b.WriteString(tds.SectionDivider("LIVE CRITERIA SATISFACTION TICKER", w))
		tickerLimit := 2
		if len(m.RecentQAEvents) < tickerLimit {
			tickerLimit = len(m.RecentQAEvents)
		}
		for i := 0; i < tickerLimit; i++ {
			ev := m.RecentQAEvents[i]
			tsStr := ev.Timestamp.Format("15:04:05")
			fmt.Fprintf(b, "  ⚡ [%s] %s\n", dim(tsStr), greenBold(ev.Message))
		}
		b.WriteString("\n")
	}
}
