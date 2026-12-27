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
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/paths"
	"github.com/zqk-os/zqk/pkg/strutil"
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
	v, err := objects.GetGlobalLifecycleLoader().IsTerminalStatusForKind(kind, status)
	if err != nil {
		logging.LogSwallowedError(err)
		v = isFallbackTerminalStatus(status)
	}
	m.terminal[key] = v
	return v
}

// isFallbackTerminalStatus mirrors IsPreliminaryStatusForKind's fallback for
// unseeded environments (e.g., staged release-gate checkouts without .zqk/process/internal/lifecycles).
func isFallbackTerminalStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case objects.ObjectStatusComplete,
		objects.ObjectStatusCompleted,
		objects.ObjectStatusResolved,
		objects.ObjectStatusArchived,
		objects.ObjectStatusCancelled,
		objects.ObjectStatusDeprecated,
		objects.ObjectStatusRejected,
		objects.ObjectStatusImplemented,
		objects.ObjectStatusSuperseded,
		objects.ObjectStatusFailed:
		return true
	default:
		return false
	}
}

func (m *kindStatusMemo) isPreliminary(kind, status string) bool {
	if status == "" || kind == "" {
		return false
	}
	key := kindStatusKey{kind: kind, status: status}
	if v, ok := m.preliminary[key]; ok {
		return v
	}
	v, err := objects.GetGlobalLifecycleLoader().IsPreliminaryStatusForKind(kind, status)
	if err != nil {
		logging.LogSwallowedError(err)
	}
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

type wave5LayeredPartition struct {
	layer0Issues    []CheckResult
	activeIssues    []CheckResult
	readyObjects    []CheckResult
	completeObjects []CheckResult
	staticObjects   []CheckResult
}

// Objects that have not crossed the membrane are not layered — see writeObjectDraftPlaneSummary.
func writeLayeredSummary(buf *strings.Builder, results []CheckResult, cmd *cobra.Command) {
	writeLayeredSummaryWithUnfiltered(buf, results, nil, cmd)
}

func writeLayeredSummaryWithUnfiltered(buf *strings.Builder, results, unfilteredResults []CheckResult, cmd *cobra.Command) {
	if checkFastModeEnabled(cmd) {
		buf.WriteString(checkFastPartialVerdict)
		buf.WriteString("\n\n")
	}
	details := wave5ReadLayeredSummaryDetails(cmd)
	statusMemo := newKindStatusMemo()
	layers := wave5PartitionLayeredResults(results, statusMemo)
	tierFilter := checkIntFlag(cmd, "tier")
	if tierFilter > 0 && len(unfilteredResults) > 0 {
		// --tier filters Layer 0/1 issue findings without discarding clean objects from
		// Layer 2 (ready), Layer 3 (completed), or static configuration tables.
		unfilteredLayers := wave5PartitionLayeredResults(unfilteredResults, statusMemo)
		layers.readyObjects = unfilteredLayers.readyObjects
		layers.completeObjects = unfilteredLayers.completeObjects
		layers.staticObjects = unfilteredLayers.staticObjects
	}

	colors := newConsoleColors()
	fmt.Fprintf(buf, "\n%s\n\n",
		colors.Bold(colors.Cyan("=== System Check: High-Level Layered Summary ===")))

	layer1EmptyMsg := strutil.GlyphSuccess + " No CAS object issues found."
	if tierFilter > 0 {
		layer1EmptyMsg = fmt.Sprintf(strutil.GlyphSuccess+" No Tier %d CAS object issues found.", tierFilter)
	}
	wave5RenderIssueLayerTable(buf, "Layer 0: CAS & Integrity Blockers", strutil.GlyphSuccess+" No CAS or integrity blockers found.",
		layers.layer0Issues, getGroupedLayer0Rows, details, colors.Green)
	wave5RenderIssueLayerTable(buf, "Layer 1: Objects Needing Fixes (Inside CAS Membrane)", layer1EmptyMsg,
		layers.activeIssues, getGroupedIssueRows, details, colors.Green)

	wave5RenderStatusBreakdownLayer(buf, "Layer 2: Objects Ready for Execution/Promotion", "Ready Count",
		"No objects ready for execution or promotion.", layers.readyObjects,
		func(s string) string {
			switch s {
			case "active", "in_progress", "metrics_captured", "originated", "planned":
				return colors.Yellow(s)
			case "approved", "ready":
				return colors.Cyan(s)
			default:
				return s
			}
		})

	wave5RenderStatusBreakdownLayer(buf, "Layer 3: Completed and Validated Items", "Completed Count",
		"No completed objects found in this check run.", layers.completeObjects,
		func(s string) string {
			switch s {
			case "complete", "implemented", "success", "resolved", "validated", "verified":
				return colors.Green(s)
			case "archived", "deprecated":
				return colors.Dim(s)
			case "deferred", "rejected":
				return colors.Yellow(s)
			default:
				return s
			}
		})

	wave5RenderStaticConfigTable(buf, layers.staticObjects)
	wave5RenderGitHooksAttention(buf, colors.Yellow)
}

func wave5ReadLayeredSummaryDetails(cmd *cobra.Command) bool {
	if cmd == nil {
		return false
	}
	var flags pkgcli.FlagBag
	var includeIds, detailsFlag bool
	if cmd.Flags().Lookup("include-ids") != nil {
		includeIds = flags.Bool(cmd, "include-ids")
	}
	if cmd.Flags().Lookup("details") != nil {
		detailsFlag = flags.Bool(cmd, "details")
	}
	if err := flags.Err(); err != nil {
		logging.LogSwallowedError(err)
	}
	return includeIds || detailsFlag
}

func wave5PartitionLayeredResults(results []CheckResult, statusMemo *kindStatusMemo) wave5LayeredPartition {
	var out wave5LayeredPartition
	for _, r := range results {
		status := strings.ReplaceAll(strings.ToLower(r.Status), " ", "_")
		isTerminal := statusMemo.isTerminal(r.ObjectKind, r.Status)
		if status == "error" || status == "failed" {
			r = wave5EnsureErrorStatusIssue(r)
		}
		if len(r.Issues) == 0 {
			wave5ClassifyCleanLayeredResult(r, isTerminal, statusMemo, &out)
			continue
		}
		if wave5HasLayer0CASIssue(r.Issues) {
			out.layer0Issues = append(out.layer0Issues, r)
			continue
		}
		// Layer 1 = any in-membrane object with non-CAS issues. A preliminary status inside
		// CAS means the membrane crossing was illegitimate, so it belongs to Layer 0.
		if issue, isPreliminary := statusMemo.preliminaryCASIssue(r); isPreliminary {
			r.Issues = append(r.Issues, issue)
			out.layer0Issues = append(out.layer0Issues, r)
			continue
		}
		out.activeIssues = append(out.activeIssues, r)
	}
	return out
}

func wave5EnsureErrorStatusIssue(r CheckResult) CheckResult {
	for _, issue := range r.Issues {
		if strings.Contains(issue.Message, "status is") {
			return r
		}
	}
	r.Issues = append(r.Issues, Issue{
		Category: "lifecycle",
		Message:  fmt.Sprintf("Object is in %q status", r.Status),
		Tier:     1,
	})
	return r
}

func wave5ClassifyCleanLayeredResult(r CheckResult, isTerminal bool, statusMemo *kindStatusMemo, out *wave5LayeredPartition) {
	if r.Status == "" || isStaticConfigKind(r.ObjectKind) {
		out.staticObjects = append(out.staticObjects, r)
		return
	}
	if isTerminal {
		out.completeObjects = append(out.completeObjects, r)
		return
	}
	if issue, isPreliminary := statusMemo.preliminaryCASIssue(r); isPreliminary {
		r.Issues = append(r.Issues, issue)
		out.layer0Issues = append(out.layer0Issues, r)
		return
	}
	out.readyObjects = append(out.readyObjects, r)
}

func wave5HasLayer0CASIssue(issues []Issue) bool {
	for _, issue := range issues {
		if issue.Category == categoryIntegrity || issue.Category == categoryRegistration {
			return true
		}
	}
	return false
}

func wave5RenderIssueLayerTable(
	buf *strings.Builder,
	title, emptyMsg string,
	items []CheckResult,
	rowBuilder func([]CheckResult, bool) [][]string,
	details bool,
	green func(...any) string,
) {
	headers := []string{"Issue", "Severity", "Kind"}
	var rows [][]string
	if len(items) > 0 {
		rows = rowBuilder(items, details)
	} else {
		rows = append(rows, []string{green(emptyMsg), "-", "-"})
	}
	buf.WriteString(renderTableWithTitle(title, headers, rows))
	buf.WriteString("\n")
}

func wave5RenderStatusBreakdownLayer(
	buf *strings.Builder,
	title, countHeader, emptyMsg string,
	items []CheckResult,
	colorStatus func(string) string,
) {
	headers := []string{"Kind", countHeader, "Status Breakdown"}
	var rows [][]string
	if len(items) == 0 {
		rows = append(rows, []string{"-", "-", emptyMsg})
		buf.WriteString(renderTableWithTitle(title, headers, rows))
		buf.WriteString("\n")
		return
	}

	byKind := make(map[string][]CheckResult)
	for _, r := range items {
		byKind[r.ObjectKind] = append(byKind[r.ObjectKind], r)
	}
	kinds := wave5SortedMapKeys(byKind)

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
		statuses := wave5SortedMapKeys(statusCounts)
		parts := make([]string, 0, len(statuses))
		for _, s := range statuses {
			parts = append(parts, fmt.Sprintf("%d %s", statusCounts[s], colorStatus(s)))
		}
		rows = append(rows, []string{formatColumnHeader(kind), fmt.Sprintf("%d", len(objs)), strings.Join(parts, ", ")})
	}
	buf.WriteString(renderTableWithTitle(title, headers, rows))
	buf.WriteString("\n")
}

func wave5SortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func wave5RenderStaticConfigTable(buf *strings.Builder, staticObjects []CheckResult) {
	if len(staticObjects) == 0 {
		return
	}
	byKind := make(map[string]int)
	for _, r := range staticObjects {
		byKind[r.ObjectKind]++
	}
	kinds := wave5SortedMapKeys(byKind)

	headers := []string{"Kind", "Compliant Count"}
	rows := make([][]string, 0, len(kinds))
	for _, kind := range kinds {
		rows = append(rows, []string{formatColumnHeader(kind), fmt.Sprintf("%d", byKind[kind])})
	}
	buf.WriteString(renderTableWithTitle("Static configurations and specifications", headers, rows))
	buf.WriteString("\n")
}

func wave5RenderGitHooksAttention(buf *strings.Builder, yellow func(...any) string) {
	projectRoot := cli.ResolveProjectRoot(".")
	if projectRoot == "" {
		return
	}
	gitDir := filepath.Join(projectRoot, ".git")
	if _, err := fileutil.Stat(gitDir); err != nil {
		return
	}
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
	if hasPush && hasCommit {
		return
	}
	fmt.Fprintf(buf, "%s %s\n",
		yellow(strutil.GlyphWarning+"  [Git Hooks Attention]"),
		"Repository git hooks are not configured or executable in .git/hooks/:")
	if !hasCommit {
		fmt.Fprintf(buf, "   • %s missing or not executable\n", filepath.Join(".git", "hooks", "pre-commit"))
	}
	if !hasPush {
		fmt.Fprintf(buf, "   • %s missing or not executable\n", filepath.Join(".git", "hooks", "pre-push"))
	}
	fmt.Fprintf(buf, "   👉 Run '%s' to install and activate git hooks.\n\n", paths.CLIInvocation("system sync-git-hooks"))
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
			severitySymbol = strutil.GlyphFailureEmoji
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
	widths := wave5ResolveTableColumnWidths(headers, rows)
	return pkgcli.RenderTableWithTitleAndWrap(title, headers, widths, rows)
}

func wave5ResolveTableColumnWidths(headers []string, rows [][]string) []int {
	switch len(headers) {
	case 2:
		return []int{30, 63}
	case 3:
		h0, h1 := headers[0], headers[1]
		switch {
		case h0 == "ISSUE" || h0 == "Issue":
			return []int{55, 10, 25}
		case h1 == "READY COUNT" || h1 == "Ready Count":
			return []int{30, 15, 45}
		case h1 == "COMPLETED COUNT" || h1 == "Completed Count":
			return []int{30, 17, 43}
		case h0 == "METRIC" || h0 == "Metric":
			return []int{30, 20, 40}
		default:
			return []int{30, 15, 45}
		}
	default:
		widths := make([]int, len(headers))
		for i, h := range headers {
			widths[i] = len(h)
		}
		for _, row := range rows {
			for i, val := range row {
				if i < len(widths) && len(val) > widths[i] {
					widths[i] = len(val)
				}
			}
		}
		return widths
	}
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
