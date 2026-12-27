package object

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/fatih/color"

	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/strutil"
	"github.com/zqk-os/zqk/pkg/tui/tds"
)

// Render formats the entire ANSI TUI screen frame.
func (m *InspectTUIModel) Render() string {
	w := m.Width
	if w < 60 {
		w = 80
	}
	h := m.Height
	if h < 20 {
		h = 24
	}

	var out strings.Builder
	m.renderHeaderBanner(&out, w)

	// Action Palette Overlay
	if m.ActionPaletteOpen && m.SelectedIndex < len(m.VisibleProjections) {
		out.WriteString(m.renderActionPaletteOverlay(w, h))
		return out.String()
	}

	// Drill-Down Detail Modal Overlay
	if m.DetailModalOpen && m.SelectedIndex < len(m.VisibleProjections) {
		out.WriteString(m.renderDetailModal(w, h))
		return out.String()
	}

	// Policy Studio Overlay
	if m.PolicyStudioOpen {
		out.WriteString(m.renderPolicyStudioOverlay(w, h))
		return out.String()
	}

	m.renderMasterTable(&out, w, h)
	m.renderLowerPane(&out, w)
	m.renderFooterBar(&out)

	return out.String()
}

func (m *InspectTUIModel) renderHeaderBanner(out *strings.Builder, w int) {
	filterPillStr := fmt.Sprintf("[%s]", strings.ToUpper(m.FilterPill))
	sortPillStr := fmt.Sprintf("[%s %s]", m.SortBy, map[bool]string{true: "▲", false: "▼"}[m.SortAsc])
	searchIndicator := ""
	if m.SearchQuery != "" {
		searchIndicator = fmt.Sprintf("  │ Search: '%s'", m.SearchQuery)
	}

	switch m.EditorProfile {
	case "jedi":
		// Jedi mode: completely collapse top header banner unless searching
	case "pro":
		proHeader := fmt.Sprintf("🔍 ZQK │ Kind: %s (%d) │ %s %s%s │ %s",
			m.ActiveKind, len(m.AllObjects),
			color.New(color.FgCyan, color.Bold).Sprint(filterPillStr),
			color.New(color.FgYellow).Sprint(sortPillStr),
			searchIndicator,
			color.New(color.FgYellow, color.Bold).Sprint("[PRO]"),
		)
		if m.StatusMessage != "" && time.Now().Before(m.StatusExpiresAt) {
			proHeader += fmt.Sprintf(" │ %s", color.New(color.FgGreen, color.Bold).Sprint(m.StatusMessage))
		}
		if tds.VisibleWidth(proHeader) > w {
			proHeader = tds.TruncateVisible(proHeader, w, "")
		}
		out.WriteString(tds.PadRight(proHeader, w) + "\n")
		out.WriteString(dim(strings.Repeat("─", w)) + "\n")
	default: // "newb"
		bannerTitle := fmt.Sprintf("🔍 ZQK OBJECT INSPECTOR — [Kind: %s] (%d active)", m.ActiveKind, len(m.AllObjects))
		var headerLines []string
		statusLine := fmt.Sprintf("Filter: %s  │ Sort: %s%s  │ Match: %d/%d",
			color.New(color.FgCyan, color.Bold).Sprint(filterPillStr),
			color.New(color.FgYellow).Sprint(sortPillStr),
			searchIndicator,
			len(m.VisibleProjections),
			len(m.AllObjects),
		)
		if m.StatusMessage != "" && time.Now().Before(m.StatusExpiresAt) {
			statusLine += fmt.Sprintf("  │ %s", color.New(color.FgGreen, color.Bold).Sprint(m.StatusMessage))
		}
		headerLines = append(headerLines, statusLine)
		out.WriteString(tds.Panel(bannerTitle, headerLines, w, tds.BorderHeavy))
		out.WriteString("\n")
	}
}

func (m *InspectTUIModel) computeMasterTableRows(h int) int {
	switch m.EditorProfile {
	case "jedi":
		tableRows := h - 4
		if m.IsSearching {
			tableRows -= 2
		}
		if tableRows < 5 {
			tableRows = 5
		}
		return tableRows
	case "pro":
		tableRows := (h - 10) * 2 / 3
		if tableRows < 6 {
			tableRows = 6
		}
		return tableRows
	default: // "newb"
		tableRows := (h - 14) / 2
		if tableRows < 5 {
			tableRows = 5
		}
		return tableRows
	}
}

func (m *InspectTUIModel) renderMasterTable(out *strings.Builder, w, h int) {
	tableRows := m.computeMasterTableRows(h)

	table := tds.NewTable(w - 2)
	table.AddColumn("ID", tds.AlignLeft, 18, 1.2)
	table.AddColumn("PRI", tds.AlignCenter, 5, 0.4)
	table.AddColumn("STATUS", tds.AlignLeft, 14, 1.0)
	table.AddColumn("OWNER", tds.AlignLeft, 14, 1.0)
	table.AddColumn("TITLE", tds.AlignLeft, 32, 2.4)

	start := m.SelectedIndex - (tableRows / 2)
	if start < 0 {
		start = 0
	}
	end := start + tableRows
	if end > len(m.VisibleProjections) {
		end = len(m.VisibleProjections)
		start = end - tableRows
		if start < 0 {
			start = 0
		}
	}

	if len(m.VisibleProjections) == 0 {
		table.AddRow("-", "-", "[EMPTY]", "-", "No objects matching active filter/search")
	} else {
		for i := start; i < end; i++ {
			p := m.VisibleProjections[i]
			isSel := i == m.SelectedIndex
			idCell := tds.RowCursor(isSel, p.ID)
			statusBadge := tds.Badge(p.Status)
			table.AddRow(
				idCell,
				defaultStr(p.Priority, "-"),
				statusBadge,
				defaultStr(p.ClaimedBy, "unassigned"),
				strutil.TruncateRunes(p.Title, 45),
			)
		}
	}
	out.WriteString(table.Render())
	out.WriteString("\n")
}

func (m *InspectTUIModel) renderLowerPane(out *strings.Builder, w int) {
	if m.EditorProfile == "jedi" {
		return
	}
	if m.SelectedIndex < len(m.VisibleProjections) {
		sel := m.VisibleProjections[m.SelectedIndex]
		out.WriteString(m.renderPropertyCard(sel, w))
	} else {
		emptyCard := tds.Panel("INSPECTED OBJECT", []string{"No object selected"}, w, tds.BorderRounded)
		out.WriteString(emptyCard)
	}
	out.WriteString("\n")
}

func (m *InspectTUIModel) renderFooterBar(out *strings.Builder) {
	if m.IsSearching {
		prompt := fmt.Sprintf("🔍 Search regex/substring: %s█  (Press [Enter] to apply, [Esc] to cancel)", m.SearchBuffer)
		out.WriteString(color.New(color.FgCyan, color.Bold).Sprint(prompt))
		out.WriteString("\n")
		return
	}
	switch m.EditorProfile {
	case "jedi":
		// Zen mode: no footer help bar
	case "pro":
		helpBar := "Nav: [Tab] Kind │ [j/k/g/G] Select │ [/] Search │ [Enter] Drill-down │ [z/?] jedi │ [q] Quit"
		out.WriteString(color.New(color.Faint).Sprint(helpBar))
		out.WriteString("\n")
	default: // "newb"
		helpBar := "Nav: [Tab] Kind │ [j/k] Select │ [g/G] Top/Bottom │ [f] Filter │ [s] Sort │ [/] Search │ [Enter] Drill-down │ [p] Policy │ [z/?] Profile (newb) │ [q] Quit"
		out.WriteString(color.New(color.Faint).Sprint(helpBar))
		out.WriteString("\n")
	}
}

func (m *InspectTUIModel) renderPropertyCard(p SemanticAgentProjection, width int) string {
	var lines []string

	headerStats := []tds.StatItem{
		{Label: "Kind", Value: p.Kind},
		{Label: "Status", Value: p.Status, Extra: tds.Badge(p.Status)},
		{Label: "Priority", Value: defaultStr(p.Priority, "-")},
		{Label: "Owner", Value: defaultStr(p.ClaimedBy, "unassigned")},
	}
	lines = append(lines, tds.StatRow(headerStats, width-6))

	if p.Title != "" {
		lines = append(lines, fmt.Sprintf("Title: %s", color.New(color.FgWhite, color.Bold).Sprint(p.Title)))
	}

	// CAS Storage Profile
	if p.StorageProfile != nil {
		hashSnippet := p.StorageProfile.CASHash
		if len(hashSnippet) > 18 {
			hashSnippet = hashSnippet[:8] + "…" + hashSnippet[len(hashSnippet)-6:]
		}
		lines = append(lines, fmt.Sprintf("Storage: [%s] │ Hash: %s │ Size: %d B │ Mode: %s │ Mod: %s",
			strings.ToUpper(p.StorageProfile.StoragePlane),
			hashSnippet,
			p.StorageProfile.ByteSize,
			p.StorageProfile.Permissions,
			p.StorageProfile.LastModified,
		))
	}

	// Ontology & Schema Profile
	if p.Ontology != nil {
		traitsList := "none"
		if len(p.Ontology.Traits) > 0 {
			traitsList = strings.Join(p.Ontology.Traits, ", ")
		}
		lines = append(lines, fmt.Sprintf("Ontology: ns:%s │ ctx:%s │ profile:%s │ fields:%d │ traits:[%s]",
			p.Ontology.Namespace,
			p.Ontology.VersionContext,
			p.Ontology.StorageProfile,
			p.Ontology.RegisteredFieldsCount,
			traitsList,
		))
	}

	// Lineage Radar Summary
	if p.Lineage != nil {
		chainParts := []string{}
		if p.Lineage.Goal != "" {
			chainParts = append(chainParts, fmt.Sprintf("[goal %s]", p.Lineage.Goal))
		}
		if p.Lineage.Milestone != "" {
			chainParts = append(chainParts, fmt.Sprintf("[milestone %s]", p.Lineage.Milestone))
		}
		if p.Lineage.Requirement != "" {
			chainParts = append(chainParts, fmt.Sprintf("[req %s]", p.Lineage.Requirement))
		}
		if p.Lineage.PriorityPlan != "" {
			chainParts = append(chainParts, fmt.Sprintf("[plan %s]", p.Lineage.PriorityPlan))
		}
		chainStr := strings.Join(chainParts, " ➔ ")
		if chainStr == "" {
			chainStr = "(root or self-contained)"
		}
		intactBadge := tds.Badge("PASS")
		if !p.Lineage.IsIntact {
			intactBadge = tds.Badge("WARN")
		}
		lines = append(lines, fmt.Sprintf("Lineage: %s  %s", chainStr, intactBadge))
	}

	// Criteria Summary
	if p.CriteriaSummary != nil && p.CriteriaSummary.Total > 0 {
		pct := float64(p.CriteriaSummary.Satisfied) / float64(p.CriteriaSummary.Total)
		bar := tds.ProgressBar(pct, 16)
		lines = append(lines, fmt.Sprintf("Criteria: %d/%d satisfied (%d open)  %s",
			p.CriteriaSummary.Satisfied, p.CriteriaSummary.Total, p.CriteriaSummary.Pending, bar))
	}

	lines = append(lines, "Actions: [a] Action Palette │ [Enter] Full Drill-Down │ [p] Policy Studio │ [c] Claim │ [t] State")

	cardTitle := fmt.Sprintf("── INSPECTED OBJECT: %s (Press [a] for Actions / [Enter] for Drill-Down) ──", p.ID)
	return tds.Panel(cardTitle, lines, width, tds.BorderRounded)
}

func (m *InspectTUIModel) renderDetailModal(width, height int) string {
	p := m.VisibleProjections[m.SelectedIndex]
	var rawObj map[string]any
	if m.SelectedIndex < len(m.RawVisibleObjects) {
		rawObj = m.RawVisibleObjects[m.SelectedIndex]
	}

	var lines []string
	lines = append(lines, fmt.Sprintf("Object Identifier : %s", color.New(color.FgCyan, color.Bold).Sprint(p.ID)))
	lines = append(lines, fmt.Sprintf("Schema Kind       : %s", p.Kind))
	lines = append(lines, fmt.Sprintf("Workflow Status   : %s  %s", p.Status, tds.Badge(p.Status)))
	lines = append(lines, fmt.Sprintf("Priority Tier     : %s", defaultStr(p.Priority, "normal")))
	lines = append(lines, fmt.Sprintf("Claimed Owner     : %s", defaultStr(p.ClaimedBy, "unassigned")))
	lines = append(lines, fmt.Sprintf("Title / Summary   : %s", p.Title))
	lines = append(lines, "")

	// CAS Storage & Data-Cell Profile
	if p.StorageProfile != nil {
		lines = append(lines, "── CAS Storage & Data-Cell Profile ──")
		lines = append(lines, fmt.Sprintf("  • Storage Plane      : %s", p.StorageProfile.StoragePlane))
		lines = append(lines, fmt.Sprintf("  • CAS Content Hash   : %s", p.StorageProfile.CASHash))
		lines = append(lines, fmt.Sprintf("  • Content Size       : %d bytes", p.StorageProfile.ByteSize))
		lines = append(lines, fmt.Sprintf("  • Permissions / Mode : %s", p.StorageProfile.Permissions))
		lines = append(lines, fmt.Sprintf("  • Last Modified Time : %s", p.StorageProfile.LastModified))
		if p.StorageProfile.FilePath != "" {
			lines = append(lines, fmt.Sprintf("  • File Path          : %s", p.StorageProfile.FilePath))
		}
		lines = append(lines, "")
	}

	// Ontology Profile
	if p.Ontology != nil {
		lines = append(lines, "── Ontology & Schema Profile ──")
		lines = append(lines, fmt.Sprintf("  • Namespace          : %s", p.Ontology.Namespace))
		lines = append(lines, fmt.Sprintf("  • Version Context    : %s", p.Ontology.VersionContext))
		lines = append(lines, fmt.Sprintf("  • Storage Profile    : %s", p.Ontology.StorageProfile))
		lines = append(lines, fmt.Sprintf("  • Registered Fields  : %d fields", p.Ontology.RegisteredFieldsCount))
		if len(p.Ontology.Traits) > 0 {
			lines = append(lines, fmt.Sprintf("  • Declared Traits    : %s", strings.Join(p.Ontology.Traits, ", ")))
		}
		lines = append(lines, "")
	}

	// Traceability Radar
	lines = append(lines, "── End-to-End Lineage Hierarchy ──")
	if p.Lineage != nil {
		lines = append(lines, fmt.Sprintf("  • Goal Reference     : %s", defaultStr(p.Lineage.Goal, "(none)")))
		lines = append(lines, fmt.Sprintf("  • Milestone Ref      : %s", defaultStr(p.Lineage.Milestone, "(none)")))
		lines = append(lines, fmt.Sprintf("  • Requirement Ref    : %s", defaultStr(p.Lineage.Requirement, "(none)")))
		lines = append(lines, fmt.Sprintf("  • Priority Plan Ref  : %s", defaultStr(p.Lineage.PriorityPlan, "(none)")))
		if len(p.Lineage.TestCases) > 0 {
			lines = append(lines, fmt.Sprintf("  • Bound Test Cases   : %s", strings.Join(p.Lineage.TestCases, ", ")))
		}
		lines = append(lines, fmt.Sprintf("  • Lineage Intact     : %t", p.Lineage.IsIntact))
	} else {
		lines = append(lines, "  (No upstream or downstream lineage references)")
	}
	lines = append(lines, "")

	// Raw Fields & Attributes
	if rawObj != nil {
		lines = append(lines, "── Object Attributes & Custom Properties ──")
		keys := make([]string, 0, len(rawObj))
		for k := range rawObj {
			if !strings.HasPrefix(k, "_") {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			valStr := fmt.Sprintf("%v", rawObj[k])
			if runes := []rune(valStr); len(runes) > 60 {
				valStr = string(runes[:57]) + "..."
			}
			lines = append(lines, fmt.Sprintf("  %-20s: %s", k, valStr))
		}
		lines = append(lines, "")
	}

	lines = append(lines, "Navigation: [Esc]/[q] Close Drill-Down │ [a] Action Palette │ [t] Status Transition │ [e] Edit Object │ [p] Policy Studio")
	modalTitle := fmt.Sprintf("DEEP OBJECT INSPECTION: %s", p.ID)
	return tds.Panel(modalTitle, lines, width, tds.BorderHeavy)
}

func (m *InspectTUIModel) renderActionPaletteOverlay(width, height int) string {
	if m.SelectedIndex >= len(m.VisibleProjections) {
		return ""
	}
	p := m.VisibleProjections[m.SelectedIndex]
	items := m.prepareActionItems()

	actor := "anonymous"
	roles := "[]"
	perms := "[]"
	if m.SecCtx != nil {
		if m.SecCtx.AccountID != "" {
			actor = m.SecCtx.AccountID
		}
		if len(m.SecCtx.Roles) > 0 {
			roles = fmt.Sprintf("[%s]", strings.Join(m.SecCtx.Roles, ", "))
		}
		if len(m.SecCtx.Permissions) > 0 {
			perms = fmt.Sprintf("[%s]", strings.Join(m.SecCtx.Permissions, ", "))
		}
	}

	var lines []string
	lines = append(lines, fmt.Sprintf("Target Object   : %s  │ Kind: %s  │ Status: %s %s",
		color.New(color.FgCyan, color.Bold).Sprint(p.ID),
		p.Kind,
		p.Status,
		tds.Badge(p.Status),
	))
	lines = append(lines, fmt.Sprintf("Caller Security : Actor: %s │ Roles: %s │ Permissions: %s",
		color.New(color.FgYellow).Sprint(actor),
		roles,
		perms,
	))
	lines = append(lines, "")
	lines = append(lines, "── Available Actions (Role-Gated) ──")

	for i, item := range items {
		cursor := "  "
		if i == m.ActionIndex {
			cursor = color.New(color.FgCyan, color.Bold).Sprint("➔ ")
		}

		keyBadge := color.New(color.FgWhite, color.Bold).Sprintf("[%c]", item.Key)
		labelStr := color.New(color.Bold).Sprint(item.Label)
		if item.Gated {
			labelStr = color.New(color.Faint).Sprint(item.Label)
			gateNotice := color.New(color.FgRed).Sprintf(" [LOCKED: %s]", item.GateReason)
			lines = append(lines, fmt.Sprintf("%s%s %-20s - %s%s", cursor, keyBadge, labelStr, color.New(color.Faint).Sprint(item.Description), gateNotice))
		} else {
			lines = append(lines, fmt.Sprintf("%s%s %-20s - %s", cursor, keyBadge, labelStr, color.New(color.FgHiBlack).Sprint(item.Description)))
		}
	}

	lines = append(lines, "")
	lines = append(lines, "Hotkeys: [↑/↓/j/k] Navigate │ [Enter] Execute Selected │ [c/t/e/p/d] Trigger │ [Esc] Close")

	title := fmt.Sprintf("⚡ ROLE-GATED ACTION PALETTE: %s", p.ID)
	return tds.Panel(title, lines, width, tds.BorderHeavy)
}

func (m *InspectTUIModel) renderPolicyStudioOverlay(width, height int) string {
	if len(m.PolicyRules) == 0 {
		m.PolicyRules = DefaultPolicyRulesForKind(m.ActiveKind)
		m.RefreshPolicyStudioDryRun()
	}

	reg := objects.GetGlobalFieldRegistry()
	var registeredFields []string
	if reg != nil {
		if kf, err := reg.GetFieldsForKind(m.ActiveKind); err == nil && kf != nil {
			for _, f := range kf.AllFields {
				registeredFields = append(registeredFields, f.Name)
			}
		}
	}
	sort.Strings(registeredFields)

	var lines []string
	headerStr := fmt.Sprintf("Target Kind: %s  │  Available Schema Fields: %d",
		color.New(color.FgCyan, color.Bold).Sprint(m.ActiveKind),
		len(registeredFields),
	)
	lines = append(lines, headerStr, "")
	lines = append(lines, "── Active Evaluation Rules (Select with [j/k], [c] to Edit Condition, [t] to Test) ──")
	for i, rule := range m.PolicyRules {
		cursor := "  "
		if i == m.ActiveRuleIndex {
			cursor = "❯ "
		}

		statusBadge := tds.Badge("PASS")
		violStr := ""
		if i < len(m.DryRunResults) {
			r := m.DryRunResults[i]
			if !r.Passed {
				statusBadge = tds.Badge("FAIL")
				violStr = fmt.Sprintf(" (%d violations)", r.ViolationsCount)
			}
		}

		line := fmt.Sprintf("%s[%s] %s  %s%s", cursor, rule.ID, rule.Name, statusBadge, violStr)
		if i == m.ActiveRuleIndex {
			line = color.New(color.FgHiWhite, color.Bold).Sprint(line)
		}
		lines = append(lines, line)
		lines = append(lines, fmt.Sprintf("    DSL: %s", color.New(color.FgYellow).Sprint(rule.Expression)))
	}
	lines = append(lines, "")

	if m.DSLEditMode {
		lines = append(lines, m.renderPolicyStudioDSLEditorLines()...)
	} else {
		if len(m.DryRunResults) > 0 && m.ActiveRuleIndex < len(m.DryRunResults) {
			res := m.DryRunResults[m.ActiveRuleIndex]
			lines = append(lines, "── Dry-Run Verification Summary ──")
			lines = append(lines, fmt.Sprintf("  • Status      : %s", res.Summary))
			if len(res.OffendingIDs) > 0 {
				lines = append(lines, fmt.Sprintf("  • Violations  : %s", strings.Join(res.OffendingIDs, ", ")))
			}
			lines = append(lines, "")
		}
		lines = append(lines, "Actions: [c] Edit Condition │ [t] Re-run Dry Run │ [j/k] Navigate │ [Esc]/[q] Close Studio")
	}

	title := fmt.Sprintf("LIVE POLICY RULE STUDIO: %s", strings.ToUpper(m.ActiveKind))
	return tds.Panel(title, lines, width, tds.BorderHeavy)
}

func (m *InspectTUIModel) renderPolicyStudioDSLEditorLines() []string {
	var lines []string
	lines = append(lines, "── Live DSL Predicate Editor ──")
	inputDisplay := fmt.Sprintf("Condition > %s", m.DSLInputBuffer)
	lines = append(lines, color.New(color.FgGreen, color.Bold).Sprint(inputDisplay)+"█")

	if len(m.DSLSuggestions) > 0 {
		lines = append(lines, "", "Autocomplete Suggestions (Press [Tab] to insert, [↑/↓] to cycle):")
		var pills []string
		maxShow := 8
		if len(m.DSLSuggestions) < maxShow {
			maxShow = len(m.DSLSuggestions)
		}
		for si := 0; si < maxShow; si++ {
			s := m.DSLSuggestions[si]
			pillText := fmt.Sprintf("[%s]", s.Token)
			if si == m.DSLSuggestionIndex {
				pills = append(pills, color.New(color.BgCyan, color.FgBlack, color.Bold).Sprint(pillText))
			} else {
				pills = append(pills, color.New(color.FgCyan).Sprint(pillText))
			}
		}
		if len(m.DSLSuggestions) > maxShow {
			pills = append(pills, fmt.Sprintf("+%d more", len(m.DSLSuggestions)-maxShow))
		}
		lines = append(lines, "  "+strings.Join(pills, " "))
		if m.DSLSuggestionIndex < len(m.DSLSuggestions) {
			sel := m.DSLSuggestions[m.DSLSuggestionIndex]
			lines = append(lines, fmt.Sprintf("  ↳ %s: %s", sel.Token, sel.Description))
		}
	}
	lines = append(lines, "", "Actions: [Tab] Complete Token  │  [Enter] Apply Rule  │  [Esc] Cancel Edit")
	return lines
}

func writeInspectScreen(s string) {
	lines := strings.Split(s, "\n")
	var buf strings.Builder
	buf.WriteString(ansiHomeCursor)
	for i, line := range lines {
		buf.WriteString(line)
		buf.WriteString(ansiClearToEOL)
		if i < len(lines)-1 {
			buf.WriteString(crlf)
		}
	}
	buf.WriteString(ansiClearToBottom)
	if _, err := os.Stdout.WriteString(buf.String()); err != nil {
		return
	}
}

func dim(s string) string {
	return color.New(color.Faint).Sprint(s)
}
