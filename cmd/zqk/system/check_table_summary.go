package system

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	pkgcli "github.com/zqk-os/zqk/pkg/cli"
	cli "github.com/zqk-os/zqk/pkg/cliapp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	fileutil "github.com/zqk-os/zqk/pkg/utils/fileutil"
)

type kindStatusKey struct {
	kind   string
	status string
}

type kindStatusMemo struct {
	terminal    map[kindStatusKey]bool
	preliminary map[kindStatusKey]bool
}

func newKindStatusMemo() *kindStatusMemo {
	return &kindStatusMemo{
		terminal:    make(map[kindStatusKey]bool, 64),
		preliminary: make(map[kindStatusKey]bool, 64),
	}
}

func (m *kindStatusMemo) isTerminal(kind, status string) bool {
	if status == "" || kind == "" {
		return false
	}
	key := kindStatusKey{kind: kind, status: status}
	if v, ok := m.terminal[key]; ok {
		return v
	}
	v, _ := objects.GetGlobalLifecycleLoader().IsTerminalStatusForKind(kind, status)
	m.terminal[key] = v
	return v
}

func (m *kindStatusMemo) isPreliminary(kind, status string) bool {
	if status == "" || kind == "" {
		return false
	}
	key := kindStatusKey{kind: kind, status: status}
	if v, ok := m.preliminary[key]; ok {
		return v
	}
	v, _ := objects.GetGlobalLifecycleLoader().IsPreliminaryStatusForKind(kind, status)
	m.preliminary[key] = v
	return v
}

func (m *kindStatusMemo) preliminaryCASIssue(r CheckResult) (Issue, bool) {
	if r.Status == "" || r.ObjectKind == "" || isStaticConfigKind(r.ObjectKind) {
		return Issue{}, false
	}
	if r.ObjectKind == objects.KindAgentInstruction && strings.EqualFold(strings.TrimSpace(r.Status), objects.ObjectStatusProposed) {
		return Issue{}, false
	}
	if !m.isPreliminary(r.ObjectKind, r.Status) {
		return Issue{}, false
	}
	return Issue{
		Category: categoryIntegrity,
		Message:  fmt.Sprintf(preliminaryCASMessage, r.Status),
		Tier:     1,
	}, true
}

// Objects that have not crossed the membrane are not layered — see writeObjectDraftPlaneSummary.
func writeLayeredSummary(buf *strings.Builder, results []CheckResult, cmd *cobra.Command) {
	if checkFastModeEnabled(cmd) {
		buf.WriteString(checkFastPartialVerdict)
		buf.WriteString("\n\n")
	}
	var layer0Issues []CheckResult
	var activeIssues []CheckResult
	var readyObjects []CheckResult
	var completeObjects []CheckResult
	var staticObjects []CheckResult
	includeIds, _ := cmd.Flags().GetBool("include-ids")
	detailsFlag, _ := cmd.Flags().GetBool("details")
	details := includeIds || detailsFlag
	statusMemo := newKindStatusMemo()

	for _, r := range results {
		status := strings.ToLower(r.Status)
		status = strings.ReplaceAll(status, " ", "_")
		isTerminal := statusMemo.isTerminal(r.ObjectKind, r.Status)

		// Treat "error" or "failed" status as a lifecycle blocker issue
		if status == "error" || status == "failed" {
			hasErrorStatusIssue := false
			for _, issue := range r.Issues {
				if strings.Contains(issue.Message, "status is") {
					hasErrorStatusIssue = true
					break
				}
			}
			if !hasErrorStatusIssue {
				r.Issues = append(r.Issues, Issue{
					Category: "lifecycle",
					Message:  fmt.Sprintf("Object is in %q status", r.Status),
					Tier:     1,
				})
			}
		}

		if len(r.Issues) == 0 {
			if r.Status == "" || isStaticConfigKind(r.ObjectKind) {
				staticObjects = append(staticObjects, r)
			} else if isTerminal {
				completeObjects = append(completeObjects, r)
			} else {
				if issue, isPreliminary := statusMemo.preliminaryCASIssue(r); isPreliminary {
					r.Issues = append(r.Issues, issue)
					layer0Issues = append(layer0Issues, r)
				} else {
					readyObjects = append(readyObjects, r)
				}
			}
		} else {
			// Check if there are any Layer 0 (CAS/Integrity) issues
			hasCASIssue := false
			for _, issue := range r.Issues {
				if issue.Category == categoryIntegrity || issue.Category == categoryRegistration {
					hasCASIssue = true
					break
				}
			}

			if hasCASIssue {
				layer0Issues = append(layer0Issues, r)
			} else {
				// Layer 1 = any in-membrane object with non-CAS issues. Do not require
				// status∈{active,in_progress,planned}: identified/exploring/complete (and empty
				// status from incomplete metadata) still need fixes. A preliminary status inside
				// CAS means the membrane crossing was illegitimate, so it belongs to Layer 0.
				if issue, isPreliminary := statusMemo.preliminaryCASIssue(r); isPreliminary {
					r.Issues = append(r.Issues, issue)
					layer0Issues = append(layer0Issues, r)
				} else {
					activeIssues = append(activeIssues, r)
				}
			}
		}
	}

	colors := newConsoleColors()
	bold, cyan, green, yellow, dim := colors.Bold, colors.Cyan, colors.Green, colors.Yellow, colors.Dim

	fmt.Fprintf(buf, "\n%s\n\n",
		bold(cyan("=== System Check: High-Level Layered Summary ===")))

	// Layer 0: CAS & Integrity Blockers
	{
		headers := []string{"Issue", "Severity", "Kind"}
		var rows [][]string
		if len(layer0Issues) > 0 {
			rows = getGroupedLayer0Rows(layer0Issues, details)
		} else {
			rows = append(rows, []string{green("✓ No CAS or integrity blockers found."), "-", "-"})
		}
		buf.WriteString(renderTableWithTitle("Layer 0: CAS & Integrity Blockers", headers, rows))
		buf.WriteString("\n")
	}

	// Layer 1: CAS objects with non-integrity validation issues.
	{
		headers := []string{"Issue", "Severity", "Kind"}
		var rows [][]string
		if len(activeIssues) > 0 {
			rows = getGroupedIssueRows(activeIssues, details)
		} else {
			rows = append(rows, []string{green("✓ No CAS object issues found."), "-", "-"})
		}
		buf.WriteString(renderTableWithTitle("Layer 1: Objects Needing Fixes (Inside CAS Membrane)", headers, rows))
		buf.WriteString("\n")
	}

	// Layer 2: Ready for Execution/Promotion
	{
		headers := []string{"Kind", "Ready Count", "Status Breakdown"}
		var rows [][]string
		if len(readyObjects) > 0 {
			byKind := make(map[string][]CheckResult)
			for _, r := range readyObjects {
				byKind[r.ObjectKind] = append(byKind[r.ObjectKind], r)
			}
			var kinds []string
			for k := range byKind {
				kinds = append(kinds, k)
			}
			sort.Strings(kinds)

			for _, kind := range kinds {
				objs := byKind[kind]
				statusCounts := make(map[string]int)
				for _, r := range objs {
					status := strings.ToLower(r.Status)
					if status == "" {
						status = "unknown"
					}
					statusCounts[status]++
				}
				var parts []string
				var statuses []string
				for s := range statusCounts {
					statuses = append(statuses, s)
				}
				sort.Strings(statuses)
				for _, s := range statuses {
					cnt := statusCounts[s]
					sColored := s
					switch s {
					case "active", "in_progress", "metrics_captured", "originated", "planned":
						sColored = yellow(s)
					case "approved", "ready":
						sColored = cyan(s)
					}
					parts = append(parts, fmt.Sprintf("%d %s", cnt, sColored))
				}
				statusStr := strings.Join(parts, ", ")
				rows = append(rows, []string{formatColumnHeader(kind), fmt.Sprintf("%d", len(objs)), statusStr})
			}
		} else {
			rows = append(rows, []string{"-", "-", "No objects ready for execution or promotion."})
		}
		buf.WriteString(renderTableWithTitle("Layer 2: Objects Ready for Execution/Promotion", headers, rows))
		buf.WriteString("\n")
	}

	// Layer 3: Completed Items
	{
		headers := []string{"Kind", "Completed Count", "Status Breakdown"}
		var rows [][]string
		if len(completeObjects) > 0 {
			byKind := make(map[string][]CheckResult)
			for _, r := range completeObjects {
				byKind[r.ObjectKind] = append(byKind[r.ObjectKind], r)
			}
			var kinds []string
			for k := range byKind {
				kinds = append(kinds, k)
			}
			sort.Strings(kinds)

			for _, kind := range kinds {
				objs := byKind[kind]
				statusCounts := make(map[string]int)
				for _, r := range objs {
					status := strings.ToLower(r.Status)
					if status == "" {
						status = "unknown"
					}
					statusCounts[status]++
				}
				var parts []string
				var statuses []string
				for s := range statusCounts {
					statuses = append(statuses, s)
				}
				sort.Strings(statuses)
				for _, s := range statuses {
					cnt := statusCounts[s]
					sColored := s
					switch s {
					case "complete", "implemented", "success", "resolved", "validated", "verified":
						sColored = green(s)
					case "archived", "deprecated":
						sColored = dim(s)
					case "deferred", "rejected":
						sColored = yellow(s)
					}
					parts = append(parts, fmt.Sprintf("%d %s", cnt, sColored))
				}
				statusStr := strings.Join(parts, ", ")
				rows = append(rows, []string{formatColumnHeader(kind), fmt.Sprintf("%d", len(objs)), statusStr})
			}
		} else {
			rows = append(rows, []string{"-", "-", "No completed objects found in this check run."})
		}
		buf.WriteString(renderTableWithTitle("Layer 3: Completed and Validated Items", headers, rows))
		buf.WriteString("\n")
	}

	// Static Configuration Health
	if len(staticObjects) > 0 {
		byKind := make(map[string]int)
		for _, r := range staticObjects {
			byKind[r.ObjectKind]++
		}
		var kinds []string
		for k := range byKind {
			kinds = append(kinds, k)
		}
		sort.Strings(kinds)

		var headers = []string{"Kind", "Compliant Count"}
		var rows [][]string
		for _, kind := range kinds {
			rows = append(rows, []string{formatColumnHeader(kind), fmt.Sprintf("%d", byKind[kind])})
		}
		buf.WriteString(renderTableWithTitle("Static configurations and specifications", headers, rows))
		buf.WriteString("\n")
	}

	// Git Hooks Guard & Attention Hailing
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot != "" {
		gitDir := filepath.Join(projectRoot, ".git")
		if _, err := fileutil.Stat(gitDir); err == nil {
			prePush := filepath.Join(gitDir, "hooks", "pre-push")
			preCommit := filepath.Join(gitDir, "hooks", "pre-commit")
			hasPush := false
			hasCommit := false
			if info, err := fileutil.Stat(prePush); err == nil && info.Mode()&0111 != 0 {
				hasPush = true
			}
			if info, err := fileutil.Stat(preCommit); err == nil && info.Mode()&0111 != 0 {
				hasCommit = true
			}
			if !hasPush || !hasCommit {
				fmt.Fprintf(buf, "%s %s\n",
					yellow("⚠️  [Git Hooks Attention]"),
					"Repository git hooks are not configured or executable in .git/hooks/:")
				if !hasCommit {
					fmt.Fprintf(buf, "   • %s missing or not executable\n", filepath.Join(".git", "hooks", "pre-commit"))
				}
				if !hasPush {
					fmt.Fprintf(buf, "   • %s missing or not executable\n", filepath.Join(".git", "hooks", "pre-push"))
				}
				fmt.Fprintf(buf, "   👉 Run '%s' to install and activate git hooks.\n\n", paths.CLIInvocation("system sync-git-hooks"))
			}
		}
	}
}

type groupedIssueKey struct {
	Kind    string
	Status  string
	Message string
}

type groupedIssueInfo struct {
	Tier        int
	AutoFixable bool
	IDs         []string
}

func groupAndFormatIssueRows(results []CheckResult, details bool, filter func(issue Issue) bool, includeStatus bool) [][]string {
	groups := make(map[groupedIssueKey]*groupedIssueInfo)
	var keys []groupedIssueKey

	for _, r := range results {
		for _, issue := range r.Issues {
			if filter != nil && !filter(issue) {
				continue
			}
			normMsg := normalizeErrorMessage(issue.Message)
			status := ""
			if includeStatus {
				status = r.Status
			}
			key := groupedIssueKey{
				Kind:    r.ObjectKind,
				Status:  status,
				Message: normMsg,
			}
			info, exists := groups[key]
			if !exists {
				info = &groupedIssueInfo{
					Tier:        issue.Tier,
					AutoFixable: issue.AutoFixable,
				}
				groups[key] = info
				keys = append(keys, key)
			}
			info.IDs = append(info.IDs, r.ObjectID)
			if issue.AutoFixable {
				info.AutoFixable = true
			}
		}
	}

	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Message != keys[j].Message {
			return keys[i].Message < keys[j].Message
		}
		return keys[i].Kind < keys[j].Kind
	})

	var rows [][]string
	var lastMessage string
	for _, key := range keys {
		info := groups[key]
		severitySymbol := "🟡"
		switch info.Tier {
		case 1:
			severitySymbol = "❌"
		case 3:
			severitySymbol = "🔹"
		case 4:
			severitySymbol = "💡"
		}

		fixableStr := ""
		if info.AutoFixable {
			fixableStr = "  🔧 [Auto-fix]"
		}

		var suffix string
		if details {
			suffix = fixableStr + fmt.Sprintf(" (IDs: %s)", strings.Join(info.IDs, ", "))
		} else {
			suffix = fixableStr
		}

		var kindVal string
		if key.Status != "" && !strings.Contains(strings.ToLower(key.Message), strings.ToLower(key.Status)) {
			kindVal = fmt.Sprintf("%s (%d, status: %q)", formatColumnHeader(key.Kind), len(info.IDs), key.Status)
		} else {
			kindVal = fmt.Sprintf("%s (%d)", formatColumnHeader(key.Kind), len(info.IDs))
		}

		msgText := key.Message + suffix
		displayMsg := msgText
		displaySeverity := severitySymbol
		if displayMsg == lastMessage {
			displayMsg = ""
			displaySeverity = ""
		} else {
			lastMessage = displayMsg
		}

		rows = append(rows, []string{displayMsg, displaySeverity, kindVal})
	}
	return rows
}

func getGroupedLayer0Rows(results []CheckResult, details bool) [][]string {
	return groupAndFormatIssueRows(results, details, func(issue Issue) bool {
		return issue.Category == categoryIntegrity || issue.Category == categoryRegistration
	}, false)
}

func getGroupedIssueRows(results []CheckResult, details bool) [][]string {
	return groupAndFormatIssueRows(results, details, nil, true)
}

func renderTableWithTitle(title string, headers []string, rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}

	// Determine optimal column widths to sum up to exactly:
	// - 93 for 2 columns (overhead = 7, total = 100)
	// - 90 for 3 columns (overhead = 10, total = 100)
	widths := make([]int, len(headers))
	if len(headers) == 2 {
		// Static configurations
		widths[0] = 30
		widths[1] = 63
	} else if len(headers) == 3 {
		h0 := ""
		h1 := ""
		if len(headers) > 0 {
			h0 = headers[0]
		}
		if len(headers) > 1 {
			h1 = headers[1]
		}
		if h0 == "ISSUE" || h0 == "Issue" {
			// Layer 0 and Layer 1: Issue, Severity, Kind
			widths[0] = 55 // Issue message
			widths[1] = 10 // Severity icon
			widths[2] = 25 // Kind (count, status)
		} else if h1 == "READY COUNT" || h1 == "Ready Count" {
			// Layer 2
			widths[0] = 30
			widths[1] = 15
			widths[2] = 45
		} else if h1 == "COMPLETED COUNT" || h1 == "Completed Count" {
			// Layer 3
			widths[0] = 30
			widths[1] = 17
			widths[2] = 43
		} else if h0 == "METRIC" || h0 == "Metric" {
			// Layer 4: METRIC, VALUE, STATUS
			widths[0] = 30
			widths[1] = 20
			widths[2] = 40
		} else {
			widths[0] = 30
			widths[1] = 15
			widths[2] = 45
		}
	} else {
		// Fallback dynamic width calculation
		for i, h := range headers {
			widths[i] = len(h)
		}
		for _, row := range rows {
			for i, val := range row {
				if i < len(widths) {
					if len(val) > widths[i] {
						widths[i] = len(val)
					}
				}
			}
		}
	}

	return pkgcli.RenderTableWithTitleAndWrap(title, headers, widths, rows)
}

func renderTable(headers []string, rows [][]string) string {
	return renderTableWithTitle("", headers, rows)
}

func formatColumnHeader(s string) string {
	s = strings.ReplaceAll(s, "_", " ")
	if len(s) == 0 {
		return ""
	}
	return strings.ToUpper(s[0:1]) + s[1:]
}

func filterResultsByLayer(results []CheckResult, layer int) []CheckResult {
	var filtered []CheckResult
	statusMemo := newKindStatusMemo()
	for _, r := range results {
		status := strings.ToLower(r.Status)
		isTerminal := statusMemo.isTerminal(r.ObjectKind, r.Status)
		hasIssues := len(r.Issues) > 0 || status == "error" || status == "failed"

		// Identify CAS/Integrity layer 0 issue
		hasCASIssue := false
		if len(r.Issues) > 0 {
			for _, issue := range r.Issues {
				if issue.Category == categoryIntegrity || issue.Category == categoryRegistration {
					hasCASIssue = true
					break
				}
			}
		}

		isPreliminary := statusMemo.isPreliminary(r.ObjectKind, r.Status)

		switch layer {
		case 0:
			if hasCASIssue {
				filtered = append(filtered, r)
			}
		case 1:
			if (hasIssues && !hasCASIssue) || (!hasIssues && r.Status != "" && !isTerminal && isPreliminary) {
				filtered = append(filtered, r)
			}
		case 2:
			if !hasIssues && r.Status != "" && !isTerminal && !isPreliminary {
				filtered = append(filtered, r)
			}
		case 3:
			if !hasIssues && r.Status != "" && isTerminal {
				filtered = append(filtered, r)
			}
		}
	}
	return filtered
}

var (
	normSchedRe   = regexp.MustCompile(`SCH-run-bundle-\d+`)
	normHexYamlRe = regexp.MustCompile(`[a-f0-9]{64}\.yaml`)
	normObjIDRe   = regexp.MustCompile(`object\s+([A-Z0-9][A-Za-z0-9_-]*:[A-Za-z0-9_-]+|[A-Z0-9]{2,10}-[A-Za-z0-9_-]+)`)
	normPathRe    = regexp.MustCompile(`/(?:Users|home)/[A-Za-z0-9_./-]+`)
	normFileModRe = regexp.MustCompile(`file modified\s+[0-9a-zA-Z.]+\s+ago`)
	normHexDotsRe = regexp.MustCompile(`(?i)[a-f0-9]{8,64}\.\.\.*`)
)

func normalizeErrorMessage(msg string) string {
	// 1. Normalize scheduler job IDs (SCH-run-bundle-XX)
	msg = normSchedRe.ReplaceAllString(msg, "SCH-run-bundle-*")

	// 2. Normalize hex yaml filenames (64 hex characters + .yaml)
	msg = normHexYamlRe.ReplaceAllString(msg, "<hash>.yaml")

	// 3. Normalize general IDs in the message, e.g., "for object XXX" or "object XXX"
	// Only match strings starting with uppercase letters/digits or containing dashes/colons (avoiding lowercase words like get, exists, cache)
	msg = normObjIDRe.ReplaceAllString(msg, "object <id>")

	// 4. Normalize file paths (anything containing .zqk/process/ or absolute paths)
	msg = normPathRe.ReplaceAllString(msg, "<path>")

	// 5. Normalize modification durations, e.g. "file modified 4m31s ago"
	msg = normFileModRe.ReplaceAllString(msg, "file modified <duration> ago")

	// 6. Normalize any hex hashes with dots, e.g. "fc4c134c51989081..." or "fc4c134c51989081...."
	msg = normHexDotsRe.ReplaceAllString(msg, "<hash>...")

	return msg
}
