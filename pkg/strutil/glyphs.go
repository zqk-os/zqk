package strutil

// Status glyphs printed in CLI and report output, named by semantic role.
// The values are part of the output contract; callers concatenate them with
// their own spacing, for example strutil.GlyphSuccess + " saved".
const (
	// GlyphSuccess is the check mark (U+2713) for a passed or completed step.
	GlyphSuccess = "✓"
	// GlyphFailure is the ballot X (U+2717) for a failed step.
	GlyphFailure = "✗"
	// GlyphWarning is the warning sign in emoji presentation (U+26A0 U+FE0F).
	// Output that follows it usually adds two spaces because terminals render
	// it two columns wide.
	GlyphWarning = "⚠️"
	// GlyphWarningText is the warning sign in text presentation (U+26A0),
	// without the emoji variation selector.
	GlyphWarningText = "⚠"
	// GlyphSuccessEmoji is the white heavy check mark emoji (U+2705) for a
	// passed or completed result in summaries and reports.
	GlyphSuccessEmoji = "✅"
	// GlyphFailureEmoji is the cross mark emoji (U+274C) for a failed result
	// in summaries and reports.
	GlyphFailureEmoji = "❌"
	// GlyphInfo is the information source sign in emoji presentation
	// (U+2139 U+FE0F) for informational notices.
	GlyphInfo = "ℹ️"
	// GlyphInfoText is the information source sign in text presentation
	// (U+2139), without the emoji variation selector.
	GlyphInfoText = "ℹ"
	// GlyphPending is the hourglass with flowing sand (U+23F3) for work that
	// is waiting or still running.
	GlyphPending = "⏳"
	// GlyphStarted is the play button in emoji presentation (U+25B6 U+FE0F)
	// for work that has just started. Output that follows it usually adds two
	// spaces because terminals render it two columns wide.
	GlyphStarted = "▶️"
	// GlyphArrow is the rightwards arrow (U+2192) for transitions and
	// "from → to" mappings.
	GlyphArrow = "→"
	// GlyphPassASCII is the ASCII pass marker for plain-text output.
	GlyphPassASCII = "[PASS]"
	// GlyphFailASCII is the ASCII fail marker for plain-text output.
	GlyphFailASCII = "[FAIL]"
	// GlyphSkipASCII is the ASCII skip marker for plain-text output.
	GlyphSkipASCII = "[SKIP]"
)
