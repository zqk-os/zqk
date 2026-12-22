package vet

import (
	"bufio"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	checkIDCEFSummaryParity = "doc/cef_summary_parity"

	cefFollowUpDocRelPath = "docs/quality/cef-follow-up-v0.15.md"

	cefSummaryHeading       = "## Summary"
	cefHeadingPrefix        = "## "
	cefMarkdownTablePrefix  = "|"
	cefSummaryHeaderCol0    = "Disposition"
	cefDispositionApplied   = "Applied"
	cefDispositionStillOpen = "Still open"
	cefDispositionDeferred  = "Intentionally deferred"
	cefDispositionTotal     = "Total"

	cefMinSummaryColumns   = 2
	cefMinInventoryColumns = 4
	cefSummaryDispCol      = 0
	cefSummaryCountCol     = 1
	cefInventoryIDCol      = 0
	cefInventoryDispCol    = 2
	cefDefaultErrorLine    = 1
)

var (
	cefFindingIDPattern   = regexp.MustCompile(`^F-[A-Z]+-[0-9]+$`)
	cefTableSepCellRegexp = regexp.MustCompile(`^:?-{3,}:?$`)
)

type cefSummaryEntry struct {
	count int
	line  int
}

type cefDocParseState struct {
	sawSummaryHeading bool
	summaryCounts     map[string]cefSummaryEntry
	actualCounts      map[string]int
	seenFindingLines  map[string]int
	totalFindings     int
	findings          []Finding
}

func newCEFParityFinding(line int, format string, args ...any) Finding {
	return Finding{
		CheckID:  checkIDCEFSummaryParity,
		Suite:    suiteDocs,
		File:     cefFollowUpDocRelPath,
		Line:     line,
		Message:  fmt.Sprintf(format, args...),
		Severity: SeverityError,
	}
}

func checkCEFFollowUpSummaryParity(root string) []Finding {
	targetPath := filepath.Join(root, filepath.FromSlash(cefFollowUpDocRelPath))
	contentBytes, err := fileutil.ReadFile(targetPath)
	if err != nil {
		if fileutil.IsNotExist(err) {
			return nil
		}
		return []Finding{newCEFParityFinding(cefDefaultErrorLine, "failed to read CEF follow-up inventory: %v", err)}
	}
	return validateCEFFollowUpSummaryParity(string(contentBytes))
}

func validateCEFFollowUpSummaryParity(content string) []Finding {
	state, err := parseCEFFollowUpDocument(content)
	if err != nil {
		return []Finding{newCEFParityFinding(cefDefaultErrorLine, "failed to scan CEF follow-up inventory: %v", err)}
	}
	return compareCEFSummaryParity(state)
}

func parseCEFFollowUpDocument(content string) (*cefDocParseState, error) {
	state := &cefDocParseState{
		summaryCounts:    make(map[string]cefSummaryEntry),
		actualCounts:     make(map[string]int),
		seenFindingLines: make(map[string]int),
	}

	scanner := bufio.NewScanner(strings.NewReader(content))
	scanner.Buffer(make([]byte, 0, docScannerInitBuf), docScannerMaxBuf)

	inSummary := false
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		trimmed := strings.TrimSpace(scanner.Text())
		if trimmed == cefSummaryHeading {
			inSummary = true
			state.sawSummaryHeading = true
			continue
		}
		if inSummary && strings.HasPrefix(trimmed, cefHeadingPrefix) {
			inSummary = false
		}

		cells := splitMarkdownTableCells(trimmed)
		if len(cells) == 0 {
			continue
		}
		if inSummary {
			parseCEFSummaryRow(lineNum, cells, state)
			continue
		}
		parseCEFInventoryRow(lineNum, cells, state)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return state, nil
}

func splitMarkdownTableCells(trimmed string) []string {
	if !strings.HasPrefix(trimmed, cefMarkdownTablePrefix) {
		return nil
	}
	inner := strings.TrimPrefix(trimmed, cefMarkdownTablePrefix)
	inner = strings.TrimSuffix(inner, cefMarkdownTablePrefix)
	raw := strings.Split(inner, cefMarkdownTablePrefix)
	cells := make([]string, 0, len(raw))
	for _, cell := range raw {
		cells = append(cells, strings.TrimSpace(cell))
	}
	return cells
}

func isMarkdownSeparatorRow(cells []string) bool {
	if len(cells) == 0 {
		return false
	}
	for _, cell := range cells {
		if !cefTableSepCellRegexp.MatchString(cell) {
			return false
		}
	}
	return true
}

func isValidCEFDisposition(disposition string) bool {
	switch disposition {
	case cefDispositionApplied, cefDispositionStillOpen, cefDispositionDeferred:
		return true
	default:
		return false
	}
}

func isValidCEFSummaryLabel(label string) bool {
	return isValidCEFDisposition(label) || label == cefDispositionTotal
}

func parseCEFSummaryRow(lineNum int, cells []string, state *cefDocParseState) {
	if isMarkdownSeparatorRow(cells) {
		return
	}
	if len(cells) < cefMinSummaryColumns {
		state.findings = append(state.findings, newCEFParityFinding(
			lineNum,
			"malformed summary table row: expected at least %d columns, got %d",
			cefMinSummaryColumns,
			len(cells),
		))
		return
	}

	label := cells[cefSummaryDispCol]
	if strings.EqualFold(label, cefSummaryHeaderCol0) {
		return
	}
	if !isValidCEFSummaryLabel(label) {
		state.findings = append(state.findings, newCEFParityFinding(
			lineNum,
			"unexpected summary disposition %q",
			label,
		))
		return
	}

	countStr := cells[cefSummaryCountCol]
	count, err := strconv.Atoi(countStr)
	if err != nil || count < 0 {
		state.findings = append(state.findings, newCEFParityFinding(
			lineNum,
			"invalid summary count %q for %q",
			countStr,
			label,
		))
		return
	}

	if prev, exists := state.summaryCounts[label]; exists {
		state.findings = append(state.findings, newCEFParityFinding(
			lineNum,
			"duplicate summary row for %q (first declared at line %d)",
			label,
			prev.line,
		))
		return
	}

	state.summaryCounts[label] = cefSummaryEntry{count: count, line: lineNum}
}

func parseCEFInventoryRow(lineNum int, cells []string, state *cefDocParseState) {
	if len(cells) == 0 || !cefFindingIDPattern.MatchString(cells[cefInventoryIDCol]) {
		return
	}
	findingID := cells[cefInventoryIDCol]
	if len(cells) < cefMinInventoryColumns {
		state.findings = append(state.findings, newCEFParityFinding(
			lineNum,
			"malformed inventory row for %s: expected at least %d columns, got %d",
			findingID,
			cefMinInventoryColumns,
			len(cells),
		))
		return
	}

	if prevLine, duplicate := state.seenFindingLines[findingID]; duplicate {
		state.findings = append(state.findings, newCEFParityFinding(
			lineNum,
			"duplicate finding ID %s in inventory (first seen at line %d)",
			findingID,
			prevLine,
		))
		return
	}
	state.seenFindingLines[findingID] = lineNum

	disposition := cells[cefInventoryDispCol]
	if !isValidCEFDisposition(disposition) {
		state.findings = append(state.findings, newCEFParityFinding(
			lineNum,
			"unexpected disposition %q for finding %s",
			disposition,
			findingID,
		))
		return
	}

	state.actualCounts[disposition]++
	state.totalFindings++
}

func compareCEFSummaryParity(state *cefDocParseState) []Finding {
	findings := append([]Finding(nil), state.findings...)
	if !state.sawSummaryHeading {
		return append(findings, newCEFParityFinding(
			cefDefaultErrorLine,
			"missing %q section in CEF follow-up inventory",
			cefSummaryHeading,
		))
	}

	requiredDispositions := []string{
		cefDispositionApplied,
		cefDispositionStillOpen,
		cefDispositionDeferred,
	}
	for _, disp := range requiredDispositions {
		entry, ok := state.summaryCounts[disp]
		actual := state.actualCounts[disp]
		if !ok {
			findings = append(findings, newCEFParityFinding(
				cefDefaultErrorLine,
				"missing summary row for %q (inventory has %d)",
				disp,
				actual,
			))
			continue
		}
		if entry.count != actual {
			findings = append(findings, newCEFParityFinding(
				entry.line,
				"summary count mismatch for %q: summary declares %d, inventory has %d",
				disp,
				entry.count,
				actual,
			))
		}
	}

	if totalEntry, hasTotal := state.summaryCounts[cefDispositionTotal]; hasTotal {
		if totalEntry.count != state.totalFindings {
			findings = append(findings, newCEFParityFinding(
				totalEntry.line,
				"summary count mismatch for %q: summary declares %d, inventory has %d",
				cefDispositionTotal,
				totalEntry.count,
				state.totalFindings,
			))
		}
	}

	return findings
}
