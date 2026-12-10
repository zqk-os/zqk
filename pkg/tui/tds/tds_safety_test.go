package tds

import (
	"math"
	"strings"
	"testing"
)

func TestTableAndPanel_NaNInfNilAndCRSafety(t *testing.T) {
	t.Run("NaN and Inf weights do not panic in Table.Render", func(t *testing.T) {
		tbl := NewTable(60)
		tbl.AddColumn("A", AlignLeft, 5, math.NaN())
		tbl.AddColumn("B", AlignRight, 5, math.Inf(1))
		tbl.AddColumn("C", AlignCenter, 5, math.Inf(-1))
		tbl.AddRow("one", "two", "three\rfour")
		out := tbl.Render()
		if out == "" {
			t.Fatal("expected non-empty table output")
		}
		if strings.Contains(out, "\r") {
			t.Fatalf("expected carriage returns to be sanitized, got %q", out)
		}
	})

	t.Run("zero-value Table and nil Table do not panic", func(t *testing.T) {
		var nilTbl *Table
		if nilTbl.AddColumn("A", AlignLeft, 5, 1) != nil || nilTbl.AddRow("x") != nil || nilTbl.Render() != "" {
			t.Fatal("expected nil Table methods to be safe no-ops")
		}

		zeroTbl := &Table{
			TotalWidth: 50,
			Columns: []Column{
				{Title: "Col", MinWidth: 0, Weight: math.NaN()},
			},
			Rows: [][]string{{"val"}},
		}
		if out := zeroTbl.Render(); out == "" {
			t.Fatal("expected zero-value Table.Render to succeed")
		}
	})

	t.Run("Panel sanitizes CR in title and lines", func(t *testing.T) {
		out := Panel("Title\r\nLine2", []string{"a\r\nb", "c\rd"}, 40, BorderRounded)
		if strings.Contains(out, "\r") {
			t.Fatalf("expected no carriage returns in Panel output, got %q", out)
		}
	})
}
