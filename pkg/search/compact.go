package search

import (
	"fmt"
	"strings"
)

// FormatCompact renders a SearchResult in a file-grouped compact layout:
//
//	path/to/file.go
//	  42:matching line content
//
// Grouping by file avoids repeating file paths and omits the per-match JSON
// envelope, substantially reducing payload bytes and token usage for AI agents.
// When result.Truncated is true, a single-line footer marker is appended so
// callers are explicitly informed that results were truncated.
func FormatCompact(result *SearchResult) string {
	if result == nil || (len(result.Matches) == 0 && !result.Truncated) {
		return ""
	}

	fileOrder := make([]string, 0, len(result.Matches))
	byFile := make(map[string][]Match)
	for _, m := range result.Matches {
		if _, seen := byFile[m.File]; !seen {
			fileOrder = append(fileOrder, m.File)
		}
		byFile[m.File] = append(byFile[m.File], m)
	}

	var b strings.Builder
	for _, file := range fileOrder {
		b.WriteString(file)
		b.WriteByte('\n')
		for _, m := range byFile[file] {
			formatCompactMatch(&b, m)
		}
	}
	if result.Truncated {
		b.WriteString(formatCompactTruncationFooter(result))
	}
	return b.String()
}

// FormatTruncationFooter returns the single-line truncation marker for a truncated
// SearchResult, or an empty string when result is nil or not truncated.
func FormatTruncationFooter(result *SearchResult) string {
	return formatCompactTruncationFooter(result)
}

func formatCompactTruncationFooter(result *SearchResult) string {
	if result == nil || !result.Truncated {
		return ""
	}
	shown := len(result.Matches)
	totalMatches := result.TotalMatches
	shownFiles := countUniqueMatchFiles(result.Matches)
	totalFiles := result.TotalFiles
	reason := strings.TrimSpace(result.TruncateReason)

	summary := formatTruncationSummary(shown, totalMatches, shownFiles, totalFiles)

	if reason != "" {
		return fmt.Sprintf("# ... truncated (%s; %s)\n", summary, reason)
	}
	return fmt.Sprintf("# ... truncated (%s)\n", summary)
}

func formatTruncationSummary(shown, totalMatches, shownFiles, totalFiles int) string {
	if totalMatches > shown {
		if totalFiles > 0 {
			return fmt.Sprintf("showing %d of %d matches in %d of %d files", shown, totalMatches, shownFiles, totalFiles)
		}
		return fmt.Sprintf("showing %d of %d matches", shown, totalMatches)
	}
	if totalFiles > 0 && totalFiles > shownFiles {
		return fmt.Sprintf("showing %d matches in %d of %d files", shown, shownFiles, totalFiles)
	}
	if totalFiles > 0 {
		return fmt.Sprintf("showing %d matches in %d files", shown, totalFiles)
	}
	return fmt.Sprintf("showing %d matches", shown)
}

func countUniqueMatchFiles(matches []Match) int {
	if len(matches) == 0 {
		return 0
	}
	seen := make(map[string]struct{}, len(matches))
	for _, m := range matches {
		seen[m.File] = struct{}{}
	}
	return len(seen)
}

func formatCompactMatch(b *strings.Builder, m Match) {
	for _, before := range m.ContextBefore {
		b.WriteString("  - ")
		b.WriteString(before)
		b.WriteByte('\n')
	}

	formatCompactMatchBody(b, m)

	for _, after := range m.ContextAfter {
		b.WriteString("  + ")
		b.WriteString(after)
		b.WriteByte('\n')
	}
}

func formatCompactMatchBody(b *strings.Builder, m Match) {
	if m.RefRole != "" {
		formatCompactRefLine(b, m)
		return
	}
	if m.SymbolKind != "" {
		if m.Receiver != "" {
			fmt.Fprintf(b, "  %d:[%s] (%s) %s: %s\n",
				m.Line, m.SymbolKind, m.Receiver, m.SymbolName, strings.TrimSpace(m.LineContent))
			return
		}
		fmt.Fprintf(b, "  %d:[%s] %s: %s\n",
			m.Line, m.SymbolKind, m.SymbolName, strings.TrimSpace(m.LineContent))
		return
	}
	fmt.Fprintf(b, "  %d:%s\n", m.Line, m.LineContent)
}

func formatCompactRefLine(b *strings.Builder, m Match) {
	if m.RefRole == RefRoleDefinition {
		kindPart := m.SymbolKind
		if kindPart == "" {
			kindPart = "symbol"
		}
		if m.Receiver != "" {
			fmt.Fprintf(b, "  %d:[definition %s] (%s) %s: %s\n",
				m.Line, kindPart, m.Receiver, m.SymbolName, strings.TrimSpace(m.LineContent))
			return
		}
		fmt.Fprintf(b, "  %d:[definition %s] %s: %s\n",
			m.Line, kindPart, m.SymbolName, strings.TrimSpace(m.LineContent))
		return
	}
	if m.EnclosingSymbol != "" {
		fmt.Fprintf(b, "  %d:[reference] (in %s) %s\n",
			m.Line, m.EnclosingSymbol, strings.TrimSpace(m.LineContent))
		return
	}
	fmt.Fprintf(b, "  %d:[reference] %s\n",
		m.Line, strings.TrimSpace(m.LineContent))
}

// FormatFilesWithMatches renders unique matching file paths, one per line.
func FormatFilesWithMatches(result *SearchResult) string {
	if result == nil || len(result.Files) == 0 {
		return ""
	}
	var b strings.Builder
	for _, f := range result.Files {
		b.WriteString(f)
		b.WriteByte('\n')
	}
	return b.String()
}

// FormatFileCounts renders per-file match counts as "<path>: <count>\n".
func FormatFileCounts(result *SearchResult) string {
	if result == nil || len(result.FileCounts) == 0 {
		return ""
	}
	var b strings.Builder
	for _, fc := range result.FileCounts {
		fmt.Fprintf(&b, "%s: %d\n", fc.File, fc.Count)
	}
	return b.String()
}

func extractSearchResultMeta(result *SearchResult) SearchResultMeta {
	if result == nil {
		return SearchResultMeta{}
	}
	return SearchResultMeta{
		FilesSearched:   result.FilesSearched,
		Duration:        result.Duration,
		DurationMs:      result.DurationMs,
		EstimatedTokens: result.EstimatedTokens,
		Truncated:       result.Truncated,
		TruncateReason:  result.TruncateReason,
	}
}

// ToFilesWithMatchesResult projects a SearchResult into the structured JSON/YAML payload for -l/--files-with-matches.
func ToFilesWithMatchesResult(result *SearchResult) FilesWithMatchesResult {
	out := FilesWithMatchesResult{
		Files:            []string{},
		SearchResultMeta: extractSearchResultMeta(result),
	}
	if result != nil && len(result.Files) > 0 {
		out.Files = append(out.Files, result.Files...)
	}
	out.TotalFiles = len(out.Files)
	return out
}

// ToCountResult projects a SearchResult into the structured JSON/YAML payload for -c/--count.
func ToCountResult(result *SearchResult) CountResult {
	out := CountResult{
		Counts:           []FileMatchCount{},
		SearchResultMeta: extractSearchResultMeta(result),
	}
	if result != nil {
		if len(result.FileCounts) > 0 {
			out.Counts = append(out.Counts, result.FileCounts...)
		}
		out.TotalMatches = result.TotalMatches
	}
	out.TotalFiles = len(out.Counts)
	return out
}
