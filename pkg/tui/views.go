package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/tui/tds"
)

var (
	cyanBold   = color.New(color.FgCyan, color.Bold).SprintFunc()
	cyan       = color.New(color.FgCyan).SprintFunc()
	whiteBold  = color.New(color.FgWhite, color.Bold).SprintFunc()
	yellowBold = color.New(color.FgYellow, color.Bold).SprintFunc()
	yellow     = color.New(color.FgYellow).SprintFunc()
	greenBold  = color.New(color.FgGreen, color.Bold).SprintFunc()
	redBold    = color.New(color.FgRed, color.Bold).SprintFunc()
	dim        = color.New(color.Faint).SprintFunc()
	reverse    = color.New(color.ReverseVideo).SprintFunc()
)

// Render formats the entire TUI screen into an ANSI string.
func Render(m *UIModel) string {
	if m.ShowHelp {
		return renderHelpOverlay()
	}
	if m.DetailModal != nil {
		return renderDetailModal(m)
	}

	var headerBuf strings.Builder
	renderHeader(&headerBuf, m)

	var bodyBuf strings.Builder
	renderActiveTabBody(&bodyBuf, m)

	var footerBuf strings.Builder
	renderFooter(&footerBuf, m)

	headerStr := headerBuf.String()
	bodyStr := bodyBuf.String()
	footerStr := footerBuf.String()

	if m.Height > 0 {
		return clipRenderToViewport(headerStr, bodyStr, footerStr, m)
	}
	return headerStr + bodyStr + footerStr
}

func renderHelpOverlay() string {
	return strings.Join([]string{
		"Key bindings",
		"  ?          toggle this help",
		"  z / Z      cycle editor profile (newb, pro, jedi)",
		"  r / R      refresh",
		"  j / k      move selection and scroll down / up",
		"  Tab        next tab",
		"  Shift+Tab  previous tab",
		"  1-8        select tab",
		"  Enter      open selected item",
		"  a          acknowledge selected inbox item on the swarm tab",
		"  y          reply to an inbox item from its detail view",
		"  Esc        quit",
		"  /          search",
		"  q          quit",
		"",
		"Press ? to close help.",
	}, "\n") + "\n"
}

func renderActiveTabBody(b *strings.Builder, m *UIModel) {
	switch m.ActiveTab {
	case TabState:
		renderStateTab(b, m)
	case TabAudit:
		renderAuditTab(b, m)
	case TabSwarm:
		renderSwarmTab(b, m)
	case TabPM:
		renderPMTab(b, m)
	case TabMetrics:
		renderMetricsTab(b, m)
	case TabScheduler:
		renderSchedulerTab(b, m)
	case TabQA:
		renderQATab(b, m)
	case TabHealth:
		renderHealthTab(b, m)
	default:
		renderStateTab(b, m)
	}
}

func splitTrimmedLines(s string) []string {
	if len(s) == 0 {
		return nil
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		return lines[:len(lines)-1]
	}
	return lines
}

func clipRenderToViewport(headerStr, bodyStr, footerStr string, m *UIModel) string {
	headerLines := splitTrimmedLines(headerStr)
	footerLines := splitTrimmedLines(footerStr)
	bodyLines := splitTrimmedLines(bodyStr)

	middleBudget := m.Height - len(headerLines) - len(footerLines)
	if middleBudget < 1 {
		middleBudget = 1
	}

	w := m.Width
	if w < 70 {
		w = 80
	}

	middleLines := bodyLines
	if len(bodyLines) > middleBudget {
		start := 0
		if m.SelectedIndex >= middleBudget {
			start = m.SelectedIndex - middleBudget + 1
			if start > len(bodyLines)-middleBudget {
				start = len(bodyLines) - middleBudget
			}
		}
		end := start + middleBudget
		if end > len(bodyLines) {
			end = len(bodyLines)
		}
		middleLines = bodyLines[start:end]
	}

	var resultLines []string
	resultLines = append(resultLines, headerLines...)
	resultLines = append(resultLines, middleLines...)
	resultLines = append(resultLines, footerLines...)

	if len(resultLines) > m.Height {
		resultLines = resultLines[:m.Height]
	}
	for i := range resultLines {
		if tds.VisibleWidth(resultLines[i]) > w {
			resultLines[i] = tds.TruncateVisible(resultLines[i], w, "")
		}
	}
	return strings.Join(resultLines, "\n")
}

type headerTabEntry struct {
	idx     int
	full    string
	tight   string
	compact string
}

var headerTabEntries = []headerTabEntry{
	{TabState, "1: ⚡ State", "1: ⚡ State", "1:State"},
	{TabAudit, "2: 📜 Audit", "2: 📜 Audit", "2:Audit"},
	{TabSwarm, "3: 🤖 Swarm", "3: 🤖 Swarm", "3:Swarm"},
	{TabPM, "4: 📋 PM", "4: 📋 PM", "4:PM"},
	{TabMetrics, "5: 📊 Metrics", "5: 📊 Metrics", "5:Metrics"},
	{TabScheduler, "6: ⏱️ Sched", "6: ⏱️ Sched", "6:Sched"},
	{TabQA, "7: 🧪 QA", "7: 🧪 QA", "7:QA"},
	{TabHealth, "8: 🛡️ Health", "8: 🛡️ Health", "8:Health"},
}

func buildHeaderTabLine(activeTab int, mode, sep string) string {
	var tabStrs []string
	for _, t := range headerTabEntries {
		var label string
		switch mode {
		case "full":
			label = t.full
		case "tight":
			label = t.tight
		default:
			label = t.compact
		}
		if t.idx == activeTab {
			tabStrs = append(tabStrs, reverse(fmt.Sprintf("[%s]", label)))
		} else {
			tabStrs = append(tabStrs, dim(fmt.Sprintf(" %s ", label)))
		}
	}
	return strings.Join(tabStrs, sep)
}

func selectProTabLine(activeTab, w int) string {
	if w >= 115 {
		return buildHeaderTabLine(activeTab, "full", "│")
	}
	if w >= 90 {
		return buildHeaderTabLine(activeTab, "tight", "│")
	}
	return buildHeaderTabLine(activeTab, "compact", "│")
}

func selectNewbTabLine(activeTab, w int) string {
	if w >= 120 {
		return buildHeaderTabLine(activeTab, "full", " │ ")
	}
	if w >= 110 {
		return buildHeaderTabLine(activeTab, "full", "│")
	}
	if w >= 92 {
		return buildHeaderTabLine(activeTab, "compact", " │ ")
	}
	return buildHeaderTabLine(activeTab, "compact", "│")
}

func renderHeader(b *strings.Builder, m *UIModel) {
	w := m.Width
	if w < 70 {
		w = 80
	}

	if m.EditorProfile == ProfileJedi {
		renderSearchBar(b, m, w)
		return
	}

	if m.EditorProfile == ProfilePro {
		tabLine := selectProTabLine(m.ActiveTab, w)
		proHeader := cyanBold("⚡ ZQK") + " " + yellowBold("[PRO]") + " │ " + tabLine
		if tds.VisibleWidth(proHeader) > w {
			proHeader = tds.TruncateVisible(proHeader, w, "")
		}
		b.WriteString(tds.PadRight(proHeader, w) + "\n")
		b.WriteString(dim(strings.Repeat("─", w)) + "\n")
		renderDynamicMessage(b, m, w)
		b.WriteString(dim(strings.Repeat("─", w)) + "\n")
		renderSearchBar(b, m, w)
		return
	}

	b.WriteString("╔" + strings.Repeat("═", w-2) + "╗\n")
	title := "ZQK KNOWLEDGE KERNEL — MISSION CONTROL CONSOLE"
	innerW := w - 2
	if tds.VisibleWidth(title) > innerW-2 {
		title = tds.TruncateVisible(title, innerW-4, "…")
	}
	b.WriteString("║" + tds.PadCenter(cyanBold(title), innerW) + "║\n")
	b.WriteString("╚" + strings.Repeat("═", w-2) + "╝\n")

	tabLine := selectNewbTabLine(m.ActiveTab, w)
	if tds.VisibleWidth(tabLine) > w {
		tabLine = tds.TruncateVisible(tabLine, w, "")
	}
	b.WriteString(tds.PadRight(tabLine, w) + "\n")
	b.WriteString(dim(strings.Repeat("─", w)) + "\n")
	renderDynamicMessage(b, m, w)
	b.WriteString(dim(strings.Repeat("─", w)) + "\n")
	renderSearchBar(b, m, w)
}

func colorizeDynamicMessage(raw, clean string) string {
	if strings.Contains(raw, "✓") {
		return greenBold(clean)
	}
	if strings.Contains(raw, "⚡") || strings.Contains(raw, "⏳") {
		return yellowBold(clean)
	}
	if strings.Contains(raw, "✗") || strings.Contains(raw, "FAIL") || strings.Contains(raw, "ERR") {
		return redBold(clean)
	}
	return cyan(clean)
}

func renderDynamicMessage(b *strings.Builder, m *UIModel, w int) {
	msg := m.GetDynamicMessage()
	if msg == "" {
		msg = "System operating normally — ambient telemetry stream active"
	}
	prefix := cyanBold("🔔 MESSAGE: ")
	prefixW := tds.VisibleWidth("🔔 MESSAGE: ")
	maxMsgW := w - prefixW - 2
	if maxMsgW < 10 {
		maxMsgW = 10
	}
	msgClean := tds.TruncateVisible(msg, maxMsgW, "…")

	dynamicLine := prefix + colorizeDynamicMessage(msg, msgClean)
	if tds.VisibleWidth(dynamicLine) > w {
		dynamicLine = tds.TruncateVisible(dynamicLine, w, "")
	}
	b.WriteString(tds.PadRight(dynamicLine, w) + "\n")
}

func renderSearchBar(b *strings.Builder, m *UIModel, w int) {
	if m.IsSearching {
		searchPrompt := cyanBold("🔍 SEARCH: ") + "[/" + whiteBold(m.SearchBuffer) + cyanBold("█") + "]" + dim("  (Press Enter to lock search, Esc to cancel)")
		if tds.VisibleWidth(searchPrompt) > w {
			searchPrompt = tds.TruncateVisible(searchPrompt, w, "")
		}
		b.WriteString(tds.PadRight(searchPrompt, w) + "\n")
		b.WriteString(dim(strings.Repeat("─", w)) + "\n")
	} else if m.SearchQuery != "" {
		matchCount := m.GetCurrentRowCount()
		matchStr := fmt.Sprintf("%d match", matchCount)
		if matchCount != 1 {
			matchStr += "es"
		}
		filterBanner := cyanBold("🔍 SEARCH: ") + "\"" + yellowBold(m.SearchQuery) + "\" " + greenBold(fmt.Sprintf("(%s)", matchStr)) +
			dim(" │ [/] Edit │ [n/N] Next/Prev │ [g/G] Top/Bottom │ [Esc] Clear")
		if tds.VisibleWidth(filterBanner) > w {
			filterBanner = tds.TruncateVisible(filterBanner, w, "")
		}
		b.WriteString(tds.PadRight(filterBanner, w) + "\n")
		b.WriteString(dim(strings.Repeat("─", w)) + "\n")
	}
}

func sliceJournalStreamWindow(items []JournalMutation, autoScroll bool, selectedIndex, availRows int) (int, []JournalMutation) {
	total := len(items)
	if total == 0 {
		return 0, nil
	}
	if autoScroll {
		start := total - availRows
		if start < 0 {
			start = 0
		}
		return start, items[start:]
	}
	start := selectedIndex - availRows + 1
	if start < 0 {
		start = 0
	}
	if start > total {
		start = total
	}
	end := start + availRows
	if end > total {
		end = total
	}
	return start, items[start:end]
}

func streamScrollModeBadge(m *UIModel) string {
	if !m.AutoScroll {
		return yellowBold(fmt.Sprintf("[PAUSED: +%d]", m.ScrollOffset))
	}
	return greenBold("[AUTO-SCROLL: ON]")
}

// renderStateTab renders real-time state mutations, instructions, and lifecycles (excluding high-volume audit logs).
func renderStateTab(b *strings.Builder, m *UIModel) {
	w := m.Width
	if w < 70 {
		w = 80
	}

	mutations := m.GetVisibleMutations()
	kindCounts := make(map[string]int)
	for _, mut := range mutations {
		parts := strings.Split(mut.ObjectRef, ":")
		if len(parts) > 0 && parts[0] != "" {
			kindCounts[parts[0]]++
		}
	}

	vitals := []tds.StatItem{
		{Label: "Status", Value: greenBold("ENFORCING")},
		{Label: "Buffer", Value: fmt.Sprintf("%d state mutations", len(mutations))},
		{Label: "Rate", Value: generateSparkline(len(mutations))},
		{Label: "Mode", Value: streamScrollModeBadge(m)},
	}
	b.WriteString(tds.Panel("State Engine & Real-Time Mutation Journal (WAL)", []string{
		tds.StatRow(vitals, w-4),
		tds.StatRow([]tds.StatItem{
			{Label: "Types", Value: formatSymbolCounters(kindCounts)},
		}, w-4),
	}, w, tds.BorderRounded))
	b.WriteString("\n")

	stateTable := tds.NewTable(w).
		AddColumn("TIME", tds.AlignLeft, 12, 0.12).
		AddColumn("EVENT", tds.AlignLeft, 14, 0.16).
		AddColumn("OBJECT REF", tds.AlignLeft, 28, 0.32).
		AddColumn("SUMMARY / DIFF", tds.AlignLeft, 30, 0.40)

	availRows := m.Height - 12 + m.ProfileSpacingBonus()
	if availRows < 6 {
		availRows = 6
	}

	total := len(mutations)
	if total == 0 {
		msg := "[No state mutations recorded in stream buffer yet]"
		if m.SearchQuery != "" {
			msg = fmt.Sprintf("[No state mutations matching search query \"%s\"]", m.SearchQuery)
		}
		stateTable.AddRow("-", "-", "-", msg)
		b.WriteString(stateTable.Render())
		return
	}

	start, visible := sliceJournalStreamWindow(mutations, m.AutoScroll, m.SelectedIndex, availRows)
	formatBadge := FormatEventBadge
	if m.Ports.State != nil {
		formatBadge = m.Ports.State.FormatEventBadge
	}
	for i, mut := range visible {
		tStr := "--:--:--"
		if mut.CreatedAt > 0 {
			tStr = time.Unix(mut.CreatedAt, 0).Format("15:04:05")
		}
		badge := formatBadge(mut.ChangeType)
		ref := strings.ReplaceAll(strings.ReplaceAll(mut.ObjectRef, "\r", ""), "\n", " ")
		summary := strings.ReplaceAll(strings.ReplaceAll(mut.DiffSummary, "\r", ""), "\n", " ")
		if summary == "" {
			summary = mut.ChangeType
		}
		actualIdx := start + i
		isSel := actualIdx == m.SelectedIndex || (m.AutoScroll && (m.SelectedIndex < start || m.SelectedIndex >= total) && actualIdx == total-1)
		stateTable.AddRow(tds.RowCursor(isSel, fmt.Sprintf("[%s]", tStr)), badge, ref, summary)
	}
	b.WriteString(stateTable.Render())
}

func formatAuditActorsLine(auditEvents []JournalMutation, w int) string {
	actors := make(map[string]int)
	for _, a := range auditEvents {
		act := a.CreatedBy
		if act == "" {
			act = a.Actor
		}
		if act == "" {
			act = "system"
		}
		actors[act]++
	}
	var actorParts []string
	for act, cnt := range actors {
		actorParts = append(actorParts, fmt.Sprintf("%s (%d)", act, cnt))
	}
	sort.Strings(actorParts)
	actorLine := strings.Join(actorParts, ", ")
	if maxActorRunes := w - 25; maxActorRunes > 3 {
		if runes := []rune(actorLine); len(runes) > maxActorRunes && len(runes) > 20 {
			actorLine = string(runes[:maxActorRunes-3]) + "..."
		}
	}
	return actorLine
}

// renderAuditTab renders the dedicated high-volume operational audit stream.
func renderAuditTab(b *strings.Builder, m *UIModel) {
	w := m.Width
	if w < 70 {
		w = 80
	}

	auditEvents := m.GetVisibleAuditEvents()
	vitals := []tds.StatItem{
		{Label: "Stream", Value: cyanBold("audit_event")},
		{Label: "Buffer", Value: fmt.Sprintf("%d audit events", len(auditEvents))},
		{Label: "Rate", Value: generateSparkline(len(auditEvents))},
		{Label: "Mode", Value: streamScrollModeBadge(m)},
	}
	b.WriteString(tds.Panel("Operational Audit Stream & Cryptographic Provenance", []string{
		tds.StatRow(vitals, w-4),
		tds.StatRow([]tds.StatItem{
			{Label: "Actors", Value: formatAuditActorsLine(auditEvents, w)},
		}, w-4),
	}, w, tds.BorderRounded))
	b.WriteString("\n")

	auditTable := tds.NewTable(w).
		AddColumn("TIME", tds.AlignLeft, 10, 0.10).
		AddColumn("ACTOR", tds.AlignLeft, 14, 0.15).
		AddColumn("OPERATION", tds.AlignLeft, 14, 0.15).
		AddColumn("OBJECT REF", tds.AlignLeft, 26, 0.30).
		AddColumn("DETAILS / PAYLOAD", tds.AlignLeft, 24, 0.30)

	availRows := m.Height - 12 + m.ProfileSpacingBonus()
	if availRows < 6 {
		availRows = 6
	}

	total := len(auditEvents)
	if total == 0 {
		msg := "[No audit events recorded in audit stream yet]"
		if m.SearchQuery != "" {
			msg = fmt.Sprintf("[No audit events matching search query \"%s\"]", m.SearchQuery)
		}
		auditTable.AddRow("-", "-", "-", "-", msg)
		b.WriteString(auditTable.Render())
		return
	}

	start, visible := sliceJournalStreamWindow(auditEvents, m.AutoScroll, m.SelectedIndex, availRows)
	for i, aud := range visible {
		tStr := "--:--:--"
		if aud.CreatedAt > 0 {
			tStr = time.Unix(aud.CreatedAt, 0).Format("15:04:05")
		}
		act := aud.CreatedBy
		if act == "" {
			act = aud.Actor
		}
		if act == "" {
			act = "system"
		}
		op := aud.Operation
		if op == "" {
			op = aud.ChangeType
		}
		detail := strings.ReplaceAll(strings.ReplaceAll(aud.DiffSummary, "\r", ""), "\n", " ")
		if detail == "" {
			detail = "--"
		}
		ref := strings.ReplaceAll(strings.ReplaceAll(aud.ObjectRef, "\r", ""), "\n", " ")
		actualIdx := start + i
		isSel := actualIdx == m.SelectedIndex || (m.AutoScroll && (m.SelectedIndex < start || m.SelectedIndex >= total) && actualIdx == total-1)
		auditTable.AddRow(tds.RowCursor(isSel, fmt.Sprintf("[%s]", tStr)), act, op, ref, detail)
	}
	b.WriteString(auditTable.Render())
}

func renderSwarmTab(b *strings.Builder, m *UIModel) {
	w := m.Width
	if w < 70 {
		w = 80
	}

	if m.SwarmData == nil {
		b.WriteString(tds.Panel("Multi-Agent Swarm Orchestration & Throughput (MMORCH)", []string{
			"  [Swarm status initializing or storage unavailable...]",
		}, w, tds.BorderRounded))
		b.WriteString("\n")
		renderSwarmInbox(b, m, w)
		return
	}

	hint := fmt.Sprintf("%v", m.SwarmData["throughput_hint"])
	plans := fmt.Sprintf("%v", m.SwarmData["active_priority_plans"])
	tasks := fmt.Sprintf("%v", m.SwarmData["executing_agent_tasks"])
	instTotal := fmt.Sprintf("%v", m.SwarmData["agent_instructions_total"])

	// 1. Throughput Vitals Panel
	vitals := []tds.StatItem{
		{Label: "Throughput Status", Value: hint, Extra: tds.Badge(ternary(hint == "executing" || hint == "active", "ACTIVE", "PENDING"))},
		{Label: "Active Priority Plans", Value: plans},
		{Label: "Executing Agent Tasks", Value: tasks},
		{Label: "Total Instructions", Value: instTotal},
	}
	vitalsLines := []string{
		tds.StatRow(vitals[:2], w-4),
		tds.StatRow(vitals[2:], w-4),
	}
	b.WriteString(tds.Panel("Multi-Agent Swarm Orchestration & Throughput (MMORCH)", vitalsLines, w, tds.BorderRounded))
	b.WriteString("\n")

	// 2. Seating & Personas Card
	var seatingLines []string
	if personaInfo, ok := m.SwarmData["persona_skill_bound"].(map[string]any); ok {
		bound := fmt.Sprintf("%v", personaInfo["bound"])
		total := fmt.Sprintf("%v", personaInfo["total"])
		unbound := fmt.Sprintf("%v", personaInfo["unbound"])
		seatingItems := []tds.StatItem{
			{Label: "Bound Personas", Value: bound, Extra: tds.Badge("OK")},
			{Label: "Unbound Personas", Value: unbound, Extra: tds.Badge(ternary(unbound == "0", "OK", "WARN"))},
			{Label: "Total Swarm Personas", Value: total},
		}
		seatingLines = append(seatingLines, tds.StatRow(seatingItems, w-4))
	}

	if capJob, ok := m.SwarmData["cap_orchestrator_job"].(map[string]any); ok {
		id := fmt.Sprintf("%v", capJob["id"])
		present := fmt.Sprintf("%v", capJob["present"])
		capItem := []tds.StatItem{
			{Label: "CAP Orchestrator Daemon", Value: id, Extra: tds.Badge(ternary(present == "true", "ACTIVE", "WARN"))},
		}
		seatingLines = append(seatingLines, tds.StatRow(capItem, w-4))
	}
	if len(seatingLines) > 0 {
		b.WriteString(tds.Panel("Agent Swarm Seating & Continuous Autonomous Loop (CAP)", seatingLines, w, tds.BorderRounded))
		b.WriteString("\n")
	}

	// 3. Instruction Breakdown
	if instByStatus, ok := m.SwarmData["agent_instructions_by_status"].(map[string]any); ok && len(instByStatus) > 0 {
		var instItems []tds.StatItem
		for status, count := range instByStatus {
			instItems = append(instItems, tds.StatItem{
				Label: strings.ToUpper(status),
				Value: fmt.Sprintf("%v", count),
			})
		}
		var breakdownLines []string
		for i := 0; i < len(instItems); i += 4 {
			end := i + 4
			if end > len(instItems) {
				end = len(instItems)
			}
			breakdownLines = append(breakdownLines, tds.StatRow(instItems[i:end], w-4))
		}
		b.WriteString(tds.Panel("Instruction Queue & Backlog Breakdown", breakdownLines, w, tds.BorderRounded))
		b.WriteString("\n")
	}

	// 4. Operator & Swarm Inbox Section
	renderSwarmInbox(b, m, w)
}

// renderSwarmInbox renders the Swarm and Operator inbox table for correspondence and staged interrupt envelopes.
func renderSwarmInbox(b *strings.Builder, m *UIModel, w int) {
	inboxItems := m.GetVisibleInboxItems()
	b.WriteString(tds.SectionDivider("SWARM & OPERATOR INBOX (Press Enter to inspect, [a] to ack, [r] to reply)", w))
	if len(inboxItems) == 0 {
		b.WriteString("  " + dim("[No unacknowledged correspondence or staged envelopes in inbox]") + "\n\n")
		return
	}

	inboxTable := tds.NewTable(w).
		AddColumn("ITEM ID", tds.AlignLeft, 24, 0.25).
		AddColumn("TYPE", tds.AlignCenter, 14, 0.15).
		AddColumn("SENDER", tds.AlignLeft, 14, 0.15).
		AddColumn("TARGET", tds.AlignLeft, 14, 0.15).
		AddColumn("STATUS", tds.AlignCenter, 10, 0.10).
		AddColumn("SUMMARY", tds.AlignLeft, 20, 0.20)
	for i, item := range inboxItems {
		isSelected := (i == m.SelectedIndex)
		statusBadge := yellowBold(item.Status)
		if item.Status == "committed" || item.Status == "acked" {
			statusBadge = greenBold(item.Status)
		}
		summary := strings.ReplaceAll(strings.ReplaceAll(item.Summary, "\r", ""), "\n", " ")
		if runes := []rune(summary); len(runes) > 40 {
			summary = string(runes[:37]) + "..."
		}
		inboxTable.AddRow(
			tds.RowCursor(isSelected, item.ID),
			item.Type,
			item.Sender,
			item.Target,
			statusBadge,
			summary,
		)
	}
	b.WriteString(inboxTable.Render())
	b.WriteString("\n")
}

func ternary[T any](cond bool, a, b T) T {
	if cond {
		return a
	}
	return b
}

func selectProNavLine(w int, triggerActionHint string) string {
	if w >= 115 {
		return whiteBold("[1-8/Tab]") + " Nav  " +
			whiteBold("[j/k]") + " Select  " +
			whiteBold("[g/G]") + " Top/Bot  " +
			whiteBold("[/]") + " Search  " +
			whiteBold("[Enter]") + " Inspect  " +
			whiteBold(triggerActionHint) + "  " +
			whiteBold("[z/?]") + " Profile (pro)  " +
			whiteBold("[q]") + " Exit"
	}
	if w >= 85 {
		return whiteBold("[1-8]") + " Nav  " +
			whiteBold("[j/k]") + " Select  " +
			whiteBold("[/]") + " Search  " +
			whiteBold("[Enter]") + " Inspect  " +
			whiteBold("[z/?]") + " Profile (pro)  " +
			whiteBold("[q]") + " Exit"
	}
	return whiteBold("[1-8]") + " Nav  " +
		whiteBold("[j/k]") + " Select  " +
		whiteBold("[Enter]") + " Inspect  " +
		whiteBold("[q]") + " Exit"
}

func selectNewbLegendLine(w int) string {
	if w >= 115 {
		return dim("Legend: ") + "⚡ State │ 📜 Audit │ 🤖 Swarm │ 📋 PM │ 📊 Metrics │ ⏱️ Sched │ 🧪 QA │ 🛡️ Health/Actions"
	}
	if w >= 85 {
		return dim("Tabs: ") + "1:State │ 2:Audit │ 3:Swarm │ 4:PM │ 5:Metrics │ 6:Sched │ 7:QA │ 8:Health"
	}
	return dim("Tabs: ") + "1:State 2:Audit 3:Swarm 4:PM 5:Metrics 6:Sched 7:QA 8:Health"
}

func selectNewbNavLine(w int, triggerActionHint string) string {
	if w >= 135 {
		return whiteBold("[Tab/1-8]") + " View  " +
			whiteBold("[↑/↓/j/k]") + " Select  " +
			whiteBold("[/]") + " Search  " +
			whiteBold("[Enter]") + " Inspect  " +
			whiteBold(triggerActionHint) + "  " +
			whiteBold("[Space]") + " Pause  " +
			whiteBold("[r]") + " Refresh  " +
			whiteBold("[z/?]") + " Profile (newb)  " +
			whiteBold("[q]") + " Exit"
	}
	if w >= 115 {
		return whiteBold("[Tab/1-8]") + " Switch View  " +
			whiteBold("[↑/↓]") + " Select  " +
			whiteBold("[Enter]") + " Inspect  " +
			whiteBold(triggerActionHint) + "  " +
			whiteBold("[z/?]") + " Profile (newb)  " +
			whiteBold("[r]") + " Refresh  " +
			whiteBold("[q]") + " Exit"
	}
	if w >= 75 {
		return whiteBold("[Tab/1-8]") + " View  " +
			whiteBold("[↑/↓]") + " Select  " +
			whiteBold("[Enter]") + " Inspect  " +
			whiteBold("[r]") + " Refresh  " +
			whiteBold("[q]") + " Exit"
	}
	return whiteBold("[Tab]") + " Nav  " +
		whiteBold("[↑/↓]") + " Select  " +
		whiteBold("[Enter]") + " Inspect  " +
		whiteBold("[q]") + " Exit"
}

func renderFooter(b *strings.Builder, m *UIModel) {
	if m.EditorProfile == ProfileJedi {
		b.WriteString(dim("jedi profile: press z to change profile, ? for help") + "\n")
		return
	}

	w := m.Width
	if w < 70 {
		w = 80
	}
	b.WriteString(dim(strings.Repeat("─", w)) + "\n")

	triggerActionHint := "[Keys] Action"
	switch m.ActiveTab {
	case TabScheduler:
		triggerActionHint = "[t/d] Trigger Job"
	case TabQA:
		triggerActionHint = "[t] Re-scan Matrix"
	case TabSwarm:
		triggerActionHint = "[a] Ack [r] Reply"
	}

	if m.EditorProfile == ProfilePro {
		proNavLine := selectProNavLine(w, triggerActionHint)
		if tds.VisibleWidth(proNavLine) > w {
			proNavLine = tds.TruncateVisible(proNavLine, w, "")
		}
		b.WriteString(tds.PadRight(proNavLine, w) + "\n")
		return
	}

	legendLine := selectNewbLegendLine(w)
	if tds.VisibleWidth(legendLine) > w {
		legendLine = tds.TruncateVisible(legendLine, w, "")
	}
	b.WriteString(tds.PadRight(legendLine, w) + "\n")

	navLine := selectNewbNavLine(w, triggerActionHint)
	if tds.VisibleWidth(navLine) > w {
		navLine = tds.TruncateVisible(navLine, w, "")
	}
	b.WriteString(tds.PadRight(navLine, w) + "\n")
}

func formatSymbolCounters(counts map[string]int) string {
	mapping := []struct {
		kind   string
		symbol string
		tag    string
	}{
		{"change_journal_entry", "📦", "CHA"},
		{"agent_instruction", "📨", "AGI"},
		{"process_lifecycle", "🔄", "PRC"},
		{"agent_task", "🤖", "ATK"},
		{"backlog_item", "📋", "BLI"},
		{"requirement", "🎯", "REQ"},
		{"test_case", "🧪", "TCA"},
		{"scheduler_job", "⚙️", "SCH"},
	}

	var parts []string
	for _, m := range mapping {
		if c, ok := counts[m.kind]; ok && c > 0 {
			parts = append(parts, fmt.Sprintf("%s%s: %d", tds.IconPad(m.symbol), m.tag, c))
		}
	}

	if len(parts) == 0 {
		return dim("none")
	}
	return strings.Join(parts, "  │  ")
}

func generateSparkline(count int) string {
	return strutil.GenerateSparkline(count)
}

func formatDurationMs(ms float64) string {
	return strutil.FormatDurationMs(ms)
}

// computeVisibleWindow calculates [start, end) indices for scrolling lists.
func computeVisibleWindow(selectedIndex, availRows, total int) (int, int) {
	start := 0
	if selectedIndex >= availRows {
		start = selectedIndex - availRows + 1
	}
	if start+availRows > total {
		start = total - availRows
	}
	if start < 0 {
		start = 0
	}
	end := start + availRows
	if end > total {
		end = total
	}
	return start, end
}
