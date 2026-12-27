// Package strutil provides string manipulation, token extraction, and text formatting utilities.
//
// strutil is the common text formatting utility for project-specific output
// (GH #3567). It imports only the standard library, so any package in cmd/ or
// pkg/ can depend on it without layering concerns. New code should use these
// helpers instead of declaring private formatters, and existing private
// formatters are migrated here in small batches.
//
// # Truncation
//
// Truncation describes every supported way of shortening text: limit measured
// in runes or UTF-8 bytes (never splitting a rune), an optional marker that is
// appended after the limit or counted within it, whether a limit of zero or less
// keeps or empties the text, and optional newline flattening and trimming.
// TruncateRunes, TruncateRunesWithSuffix, TruncateRunesWithEllipsis, CutRunes and
// CutUTF8Bytes are the named presets; callers with another combination declare a
// Truncation value once and call Apply.
//
// # Related formatting homes
//
// Formatting that needs more than the standard library stays in the package that
// already owns it and builds on strutil:
//
//   - pkg/tui/tds: terminal display width, ANSI-aware padding and truncation.
//   - pkg/cli: tables (RenderTable, RenderTableWithTitle) and the colour palette.
//   - pkg/cliapp: -f output formats (json, yaml, csv, table) for command results.
//
// # Other formatters
//
// ShortHash shortens ASCII digests, commit SHAs and hash-like IDs for display, and
// FormatDurationMs formats millisecond durations. Byte sizes, counts and
// pluralisation, and status glyphs join strutil in later migration batches
// recorded on the GH #3567 backlog items.
package strutil
