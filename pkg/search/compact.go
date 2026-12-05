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

func formatCompactTruncationFooter(result *SearchResult) string {
	if result == nil || !result.Truncated {
		return ""
	}
	shown := len(result.Matches)
	reason := strings.TrimSpace(result.TruncateReason)
	if result.TotalMatches > shown {
		if reason != "" {
			return fmt.Sprintf("# ... truncated (showing %d of %d matches; %s)\n", shown, result.TotalMatches, reason)
		}
		return fmt.Sprintf("# ... truncated (showing %d of %d matches)\n", shown, result.TotalMatches)
	}
	if reason != "" {
		return fmt.Sprintf("# ... truncated (showing %d matches; %s)\n", shown, reason)
	}
	return fmt.Sprintf("# ... truncated (showing %d matches)\n", shown)
}

func formatCompactMatch(b *strings.Builder, m Match) {
	for _, before := range m.ContextBefore {
		b.WriteString("  - ")
		b.WriteString(before)
		b.WriteByte('\n')
	}

	if m.RefRole != "" {
		if m.RefRole == RefRoleDefinition {
			kindPart := m.SymbolKind
			if kindPart == "" {
				kindPart = "symbol"
			}
			if m.Receiver != "" {
				fmt.Fprintf(b, "  %d:[definition %s] (%s) %s: %s\n",
					m.Line, kindPart, m.Receiver, m.SymbolName, strings.TrimSpace(m.LineContent))
			} else {
				fmt.Fprintf(b, "  %d:[definition %s] %s: %s\n",
					m.Line, kindPart, m.SymbolName, strings.TrimSpace(m.LineContent))
			}
		} else {
			if m.EnclosingSymbol != "" {
				fmt.Fprintf(b, "  %d:[reference] (in %s) %s\n",
					m.Line, m.EnclosingSymbol, strings.TrimSpace(m.LineContent))
			} else {
				fmt.Fprintf(b, "  %d:[reference] %s\n",
					m.Line, strings.TrimSpace(m.LineContent))
			}
		}
	} else if m.SymbolKind != "" {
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
