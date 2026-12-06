package tds

import (
	"strings"
	"testing"
)

func TestSectionDivider_Variants(t *testing.T) {
	if got := StripANSI(SectionDivider("", 10)); !strings.Contains(got, strings.Repeat("─", 80)) {
		t.Fatalf("expected default width 80 divider, got %q", got)
	}
	if got := StripANSI(SectionDivider("Overview", 40)); !strings.Contains(got, "─── Overview ") {
		t.Fatalf("expected titled divider, got %q", got)
	}
	if got := StripANSI(SectionDivider("VeryLongSectionTitleThatExceedsWidth", 20)); !strings.Contains(got, "…") {
		t.Fatalf("expected truncated divider, got %q", got)
	}
}

func TestRowCursor_And_StatRow(t *testing.T) {
	if got := StripANSI(RowCursor(true, "BLI-1")); got != "> BLI-1" {
		t.Fatalf("selected RowCursor = %q, want '> BLI-1'", got)
	}
	if got := StripANSI(RowCursor(false, "BLI-1")); got != "  BLI-1" {
		t.Fatalf("unselected RowCursor = %q, want '  BLI-1'", got)
	}

	if got := StatRow(nil, 80); got != "" {
		t.Fatalf("empty StatRow = %q, want empty", got)
	}
	row := StripANSI(StatRow([]StatItem{
		{Label: "Pass", Value: "10", Extra: "(100%)"},
		{Label: "Fail", Value: "0"},
	}, 30))
	if !strings.Contains(row, "Pass: 10 (100%)") || !strings.Contains(row, "Fail: 0") {
		t.Fatalf("unexpected StatRow output: %q", row)
	}
}

func TestIcons_And_GetTerminalWidth(t *testing.T) {
	if !IsWideIcon("🚀") || !IsWideIcon("⚙") || !IsWideIcon("⏱") || !IsWideIcon("⚠️") {
		t.Fatal("expected emoji/pictographic symbols to be wide icons")
	}
	if IsWideIcon("✓") || IsWideIcon("✗") || IsWideIcon("➔") || IsWideIcon("A") {
		t.Fatal("expected compact symbols not to be wide icons")
	}

	if got := IconPad(""); got != "" {
		t.Fatalf("IconPad empty = %q", got)
	}
	if got := IconPad("🚀"); got != "🚀  " {
		t.Fatalf("IconPad wide = %q", got)
	}
	if got := IconPad("✓"); got != "✓ " {
		t.Fatalf("IconPad compact = %q", got)
	}

	if got := Icon("", "Status"); got != "Status" {
		t.Fatalf("Icon empty symbol = %q", got)
	}
	if got := Icon("🚀", "Launch"); got != "🚀  Launch" {
		t.Fatalf("Icon wide = %q", got)
	}
	if got := Icon("✓", "Done"); got != "✓ Done" {
		t.Fatalf("Icon compact = %q", got)
	}

	if w := GetTerminalWidth(80); w <= 0 {
		t.Fatalf("GetTerminalWidth returned non-positive width: %d", w)
	}
}
