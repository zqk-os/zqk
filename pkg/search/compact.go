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
func FormatCompact(result *SearchResult) string {
	if result == nil || len(result.Matches) == 0 {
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
	return b.String()
}

func formatCompactMatch(b *strings.Builder, m Match) {
	for _, before := range m.ContextBefore {
		b.WriteString("  - ")
		b.WriteString(before)
		b.WriteByte('\n')
	}

	if m.SymbolKind != "" {
		if m.Receiver != "" {
			fmt.Fprintf(b, "  %d:[%s] (%s) %s: %s\n",
				m.Line, m.SymbolKind, m.Receiver, m.SymbolName, strings.TrimSpace(m.LineContent))
		} else {
			fmt.Fprintf(b, "  %d:[%s] %s: %s\n",
				m.Line, m.SymbolKind, m.SymbolName, strings.TrimSpace(m.LineContent))
		}
	} else {
		fmt.Fprintf(b, "  %d:%s\n", m.Line, m.LineContent)
	}

	for _, after := range m.ContextAfter {
		b.WriteString("  + ")
		b.WriteString(after)
		b.WriteByte('\n')
	}
}
