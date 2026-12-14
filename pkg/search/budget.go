package search

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	// DefaultMaxTokens is the default token budget for search results (approx 4000 tokens).
	DefaultMaxTokens = 4000

	// DefaultMaxMatches is the default upper bound on matches returned.
	DefaultMaxMatches = 100

	// BytesPerToken is the approximate UTF-8 bytes per token (chars/4) used consistently
	// across --max-tokens budget enforcement, SearchResult.EstimatedTokens, and benchmarks.
	BytesPerToken = 4

	// jsonResultEnvelopeBytes accounts for the outer indented SearchResult JSON wrapper
	// ("matches", "total_matches", "total_files", "files_searched", "duration_ns", "duration_ms",
	// "estimated_tokens", "truncated", "truncate_reason").
	jsonResultEnvelopeBytes = 264

	// jsonBaseMatchOverheadBytes accounts for the indented JSON keys, punctuation,
	// indentation, and integer fields of a single Match object.
	jsonBaseMatchOverheadBytes = 104
)

// EstimateTokensFromBytes calculates an approximate token count from a serialized byte length
// using ceiling division by BytesPerToken (approx chars/4).
func EstimateTokensFromBytes(n int) int {
	if n <= 0 {
		return 0
	}
	return (n + BytesPerToken - 1) / BytesPerToken
}

// EstimateTokens calculates an approximate token count for a string (approx chars/4).
func EstimateTokens(s string) int {
	return EstimateTokensFromBytes(len(s))
}

// EstimateMatchTokens estimates token cost for a single Match struct when serialized as JSON.
func EstimateMatchTokens(m Match) int {
	return EstimateTokensFromBytes(estimateJSONMatchBytes(m))
}

// EnvelopePayloadBytes returns the fixed outer payload overhead in bytes for a given output format.
func EnvelopePayloadBytes(format string) int {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "compact", "lines", "text", "table":
		return 0
	default:
		return jsonResultEnvelopeBytes
	}
}

// EstimateMatchPayloadBytes estimates the serialized byte contribution of a single Match
// for the given output format ("compact", "lines"/"text"/"table", or default "json").
func EstimateMatchPayloadBytes(m Match, format string, includeFileHeader bool) int {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "compact":
		return estimateCompactMatchBytes(m, includeFileHeader)
	case "lines", "text", "table":
		return estimateTextMatchBytes(m)
	default:
		return estimateJSONMatchBytes(m)
	}
}

func estimateCompactMatchBytes(m Match, includeFileHeader bool) int {
	var b strings.Builder
	if includeFileHeader {
		b.WriteString(m.File)
		b.WriteByte('\n')
	}
	formatCompactMatch(&b, m)
	return b.Len()
}

func estimateTextMatchBytes(m Match) int {
	n := len(m.File) + len(m.LineContent) + 16
	if m.RefRole != "" {
		n += len(m.RefRole) + len(m.EnclosingSymbol) + 12
	}
	if m.SymbolKind != "" {
		n += len(m.SymbolKind) + len(m.SymbolName) + len(m.Receiver) + 8
	}
	for _, c := range m.ContextBefore {
		n += len(m.File) + len(c) + 3
	}
	for _, c := range m.ContextAfter {
		n += len(m.File) + len(c) + 3
	}
	return n
}

func estimateJSONMatchBytes(m Match) int {
	n := jsonBaseMatchOverheadBytes + jsonEscapedLen(m.File) + jsonEscapedLen(m.LineContent)
	if m.EndLine > 0 {
		n += 24
	}
	if m.SymbolKind != "" {
		n += 26 + jsonEscapedLen(m.SymbolKind)
	}
	if m.SymbolName != "" {
		n += 26 + jsonEscapedLen(m.SymbolName)
	}
	if m.Receiver != "" {
		n += 22 + jsonEscapedLen(m.Receiver)
	}
	if m.RefRole != "" {
		n += 22 + jsonEscapedLen(m.RefRole)
	}
	if m.EnclosingSymbol != "" {
		n += 30 + jsonEscapedLen(m.EnclosingSymbol)
	}
	if len(m.ContextBefore) > 0 {
		n += 36
		for _, c := range m.ContextBefore {
			n += 12 + jsonEscapedLen(c)
		}
	}
	if len(m.ContextAfter) > 0 {
		n += 36
		for _, c := range m.ContextAfter {
			n += 12 + jsonEscapedLen(c)
		}
	}
	// Account for multi-digit line/column numbers beyond 3 digits.
	if m.Line >= 1000 {
		n += len(fmt.Sprintf("%d", m.Line)) - 3
	}
	return n
}

func estimateFileSummaryBytes(file string, count int, opts SearchOptions) int {
	switch strings.ToLower(strings.TrimSpace(opts.OutputFormat)) {
	case "compact", "lines", "text", "table":
		if opts.Count {
			return len(file) + len(strconv.Itoa(count)) + 3
		}
		return len(file) + 1
	default:
		if opts.Count {
			return jsonEscapedLen(file) + len(strconv.Itoa(count)) + 48
		}
		return jsonEscapedLen(file) + 8
	}
}

func jsonEscapedLen(s string) int {
	n := len(s)
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\\', '\n', '\r', '\t', '\b', '\f':
			n++
		case '<', '>', '&':
			// Go's encoding/json HTML-escapes <, >, & as \u003c, \u003e, \u0026 (+5 bytes).
			n += 5
		default:
			if s[i] < 0x20 {
				n += 5
			}
		}
	}
	return n
}
