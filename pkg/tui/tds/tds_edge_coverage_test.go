package tds

import (
	"strings"
	"testing"
)

func TestEdgeCoverage_PanelBranches(t *testing.T) {
	t.Parallel()

	// width < 20 falls back to 80; empty title renders plain top border.
	out := Panel("", []string{"line1\nline2", strings.Repeat("x", 100)}, 10, BorderLight)
	if !strings.Contains(out, "line1") || !strings.Contains(out, "line2") || !strings.Contains(out, "…") {
		t.Fatalf("expected flattened multiline and truncated long line in Panel: %q", out)
	}

	// Title longer than innerWidth-2 triggers title truncation branch.
	longTitle := strings.Repeat("LongTitle", 10)
	out2 := Panel(longTitle, []string{"body"}, 24, BorderHeavy)
	if !strings.Contains(out2, "…") {
		t.Fatalf("expected truncated title in Panel: %q", out2)
	}
}

func TestEdgeCoverage_ComponentsBranches(t *testing.T) {
	t.Parallel()

	for _, status := range []string{"PASS", "WARN", "FAIL", "IDLE", "CUSTOM_STATUS"} {
		if got := Badge(status); !strings.Contains(got, status) {
			t.Fatalf("Badge(%q) = %q missing status", status, got)
		}
	}

	// ProgressBar clamping and color thresholds (green, yellow >0.85, red >0.95).
	if got := ProgressBar(-0.5, 2); !strings.Contains(got, "0%") {
		t.Fatalf("expected clamped 0%%, got %q", got)
	}
	if got := ProgressBar(1.5, 10); !strings.Contains(got, "100%") {
		t.Fatalf("expected clamped 100%%, got %q", got)
	}
	if got := ProgressBar(0.90, 10); !strings.Contains(got, "90%") {
		t.Fatalf("expected 90%%, got %q", got)
	}
	if got := ProgressBar(0.98, 10); !strings.Contains(got, "98%") {
		t.Fatalf("expected 98%%, got %q", got)
	}

	// Sparkline maxLen slicing, flat rangeVal==0, and descending values.
	if got := Sparkline([]float64{5, 5, 5}, 0); !strings.Contains(got, "▄▄▄") {
		t.Fatalf("expected flat sparkline, got %q", got)
	}
	if got := Sparkline([]float64{10, 5, 1, 8, 2}, 3); got == "" {
		t.Fatalf("expected non-empty sliced sparkline")
	}
}

func TestEdgeCoverage_TableBranches(t *testing.T) {
	t.Parallel()

	// NewTable <40 falls back to 80; empty columns renders "".
	empty := NewTable(10)
	if empty.TotalWidth != 80 {
		t.Fatalf("expected fallback width 80, got %d", empty.TotalWidth)
	}
	if empty.Render() != "" {
		t.Fatalf("expected empty string for table with no columns")
	}

	// AddColumn clamps minWidth < 3 and weight <= 0.0001.
	tbl := NewTable(40).
		AddColumn("A", AlignLeft, 1, 0).
		AddColumn("B", AlignCenter, 20, 1.0).
		AddColumn("C", AlignRight, 20, 10.0)
	tbl.AddRow("only-one-cell")
	if out := tbl.Render(); !strings.Contains(out, "on") || !strings.Contains(out, "…") {
		t.Fatalf("constrained table render missing truncated cell: %q", out)
	}

	// Constrained table where floor clamping causes remaining < 0 reduction loop.
	tight := NewTable(40)
	tight.TotalWidth = 10 // forces availWidth < numCols -> availWidth = numCols
	tight.Columns = []Column{
		{Title: "X", Align: AlignLeft, MinWidth: 10, Weight: 0},
		{Title: "Y", Align: AlignCenter, MinWidth: 10, Weight: 0},
		{Title: "Z", Align: AlignRight, MinWidth: 10, Weight: 0},
	}
	tight.AddRow("a", "b", "c")
	if out := tight.Render(); out == "" {
		t.Fatalf("expected non-empty tight table render")
	}

	// Constrained table with uneven weights where floor bump creates remaining < 0.
	uneven := NewTable(40)
	uneven.TotalWidth = 22 // overhead for 4 cols = 13 -> availWidth = 9 < totalMin(40)
	uneven.Columns = []Column{
		{Title: "C1", Align: AlignLeft, MinWidth: 10, Weight: 0.01},
		{Title: "C2", Align: AlignLeft, MinWidth: 10, Weight: 0.01},
		{Title: "C3", Align: AlignLeft, MinWidth: 10, Weight: 0.01},
		{Title: "C4", Align: AlignLeft, MinWidth: 10, Weight: 100.0},
	}
	uneven.AddRow("1", "2", "3", "4")
	if out := uneven.Render(); out == "" {
		t.Fatalf("expected non-empty uneven constrained table render")
	}
}

func TestEdgeCoverage_WidthAndIcons(t *testing.T) {
	t.Parallel()

	if w := GetTerminalWidth(10); w < 40 {
		t.Fatalf("expected GetTerminalWidth fallback >= 40, got %d", w)
	}
	if got := PadRight("abcdef", 3); got != "abcdef" {
		t.Fatalf("PadRight wide string = %q", got)
	}
	if got := PadLeft("abcdef", 3); got != "abcdef" {
		t.Fatalf("PadLeft wide string = %q", got)
	}
	if got := PadCenter("abcdef", 3); got != "abcdef" {
		t.Fatalf("PadCenter wide string = %q", got)
	}

	// TruncateVisible edge cases: maxWidth<=0, budget<=0, ANSI sequences.
	if got := TruncateVisible("hello", 0, "…"); got != "" {
		t.Fatalf("expected empty for maxWidth=0, got %q", got)
	}
	if got := TruncateVisible("hello world", 2, "..."); got == "" {
		t.Fatalf("expected padded tail for budget<=0")
	}
	ansi := "\x1b[32mhello world\x1b[0m"
	trunc := TruncateVisible(ansi, 6, "…")
	if !strings.Contains(trunc, "\x1b[0m…") {
		t.Fatalf("expected ANSI reset + tail, got %q", trunc)
	}

	// IsWideIcon variation selector 16 (0xfe0f) and non-wide ASCII.
	if !IsWideIcon("a\ufe0f") {
		t.Fatalf("expected variation selector 16 to be wide")
	}
	if IsWideIcon("abc") {
		t.Fatalf("expected ASCII not to be wide")
	}
}
