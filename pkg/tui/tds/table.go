package tds

import (
	"math"
	"strings"

	"github.com/fatih/color"
)

// Alignment specifies cell alignment within a table column.
type Alignment int

const (
	AlignLeft Alignment = iota
	AlignCenter
	AlignRight
)

// Column defines a column specification in a TDS Table.
type Column struct {
	Title     string
	Align     Alignment
	MinWidth  int
	Weight    float64 // Relative flex weight when distributing available width
	allocated int     // Calculated visible width during Render
}

// Table provides flex-width, ANSI-safe tabular rendering.
type Table struct {
	TotalWidth int
	Columns    []Column
	Rows       [][]string
	dimLine    func(a ...interface{}) string
	boldTitle  func(a ...interface{}) string
}

// NewTable initializes a new table targeted to totalWidth.
func NewTable(totalWidth int) *Table {
	if totalWidth < 40 {
		totalWidth = 80
	}
	return &Table{
		TotalWidth: totalWidth,
		Columns:    make([]Column, 0),
		Rows:       make([][]string, 0),
		dimLine:    color.New(color.Faint).SprintFunc(),
		boldTitle:  color.New(color.FgWhite, color.Bold).SprintFunc(),
	}
}

func sanitizeColumnWeight(weight float64) float64 {
	if math.IsNaN(weight) || math.IsInf(weight, 0) || weight <= 0.0001 {
		return 1.0
	}
	return weight
}

// AddColumn appends a column definition.
func (t *Table) AddColumn(title string, align Alignment, minWidth int, weight float64) *Table {
	if t == nil {
		return nil
	}
	if minWidth < 3 {
		minWidth = 3
	}
	weight = sanitizeColumnWeight(weight)
	t.Columns = append(t.Columns, Column{
		Title:    title,
		Align:    align,
		MinWidth: minWidth,
		Weight:   weight,
	})
	return t
}

// AddRow appends a row of cell strings.
func (t *Table) AddRow(cells ...string) *Table {
	if t == nil {
		return nil
	}
	t.Rows = append(t.Rows, cells)
	return t
}

// Render compiles the table into an ANSI-formatted string.
func (t *Table) Render() string {
	if t == nil || len(t.Columns) == 0 {
		return ""
	}
	dimLine := t.dimLine
	if dimLine == nil {
		dimLine = color.New(color.Faint).SprintFunc()
	}
	boldTitle := t.boldTitle
	if boldTitle == nil {
		boldTitle = color.New(color.FgWhite, color.Bold).SprintFunc()
	}

	t.allocateColumnWidths()

	var b strings.Builder
	t.renderHorizontalDivider(&b, dimLine, "┌", "┬", "┐")
	t.renderHeaderRow(&b, dimLine, boldTitle)
	t.renderHorizontalDivider(&b, dimLine, "├", "┼", "┤")
	t.renderDataRows(&b, dimLine)
	t.renderHorizontalDivider(&b, dimLine, "└", "┴", "┘")

	return b.String()
}

func (t *Table) allocateColumnWidths() {
	numCols := len(t.Columns)
	// Overhead: "│ " at left (2), " │ " between cols (3 each), " │\n" at right (2) -> 1 + numCols*3
	overhead := 1 + numCols*3
	availWidth := t.TotalWidth - overhead
	if availWidth < numCols {
		availWidth = numCols
	}

	totalWeight := 0.0
	totalMin := 0
	for i := range t.Columns {
		t.Columns[i].Weight = sanitizeColumnWeight(t.Columns[i].Weight)
		if t.Columns[i].MinWidth < 1 {
			t.Columns[i].MinWidth = 1
		}
		totalWeight += t.Columns[i].Weight
		totalMin += t.Columns[i].MinWidth
	}
	if math.IsNaN(totalWeight) || math.IsInf(totalWeight, 0) || totalWeight <= 0 {
		totalWeight = float64(numCols)
	}

	if availWidth >= totalMin {
		t.allocateExtraWidths(availWidth-totalMin, totalWeight)
		return
	}
	t.allocateConstrainedWidths(availWidth, totalWeight)
}

func (t *Table) allocateExtraWidths(extra int, totalWeight float64) {
	remainingExtra := extra
	for i := range t.Columns {
		add := int(float64(extra) * (t.Columns[i].Weight / totalWeight))
		t.Columns[i].allocated = t.Columns[i].MinWidth + add
		remainingExtra -= add
	}
	for i := 0; remainingExtra > 0 && i < len(t.Columns); i++ {
		t.Columns[i].allocated++
		remainingExtra--
	}
}

func (t *Table) allocateConstrainedWidths(availWidth int, totalWeight float64) {
	const minFloor = 1
	remaining := availWidth
	for i := range t.Columns {
		calc := int(float64(availWidth) * (t.Columns[i].Weight / totalWeight))
		if calc < minFloor {
			calc = minFloor
		}
		t.Columns[i].allocated = calc
		remaining -= calc
	}
	if remaining > 0 {
		for i := 0; remaining > 0 && i < len(t.Columns); i++ {
			t.Columns[i].allocated++
			remaining--
		}
		return
	}
	for i := len(t.Columns) - 1; remaining < 0 && i >= 0; i-- {
		if t.Columns[i].allocated > minFloor {
			reduce := t.Columns[i].allocated - minFloor
			if -remaining < reduce {
				reduce = -remaining
			}
			t.Columns[i].allocated -= reduce
			remaining += reduce
		}
	}
}

func (t *Table) renderHeaderRow(b *strings.Builder, dimLine, boldTitle func(a ...interface{}) string) {
	numCols := len(t.Columns)
	b.WriteString(dimLine("│ "))
	for i, col := range t.Columns {
		paddedTitle := t.formatCell(boldTitle(col.Title), col.allocated, col.Align)
		b.WriteString(paddedTitle)
		if i < numCols-1 {
			b.WriteString(dimLine(" │ "))
		}
	}
	b.WriteString(dimLine(" │\n"))
}

func (t *Table) renderDataRows(b *strings.Builder, dimLine func(a ...interface{}) string) {
	numCols := len(t.Columns)
	for _, row := range t.Rows {
		b.WriteString(dimLine("│ "))
		for i, col := range t.Columns {
			cellContent := ""
			if i < len(row) {
				cellContent = row[i]
			}
			paddedCell := t.formatCell(cellContent, col.allocated, col.Align)
			b.WriteString(paddedCell)
			if i < numCols-1 {
				b.WriteString(dimLine(" │ "))
			}
		}
		b.WriteString(dimLine(" │\n"))
	}
}

func (t *Table) formatCell(content string, width int, align Alignment) string {
	content = strings.ReplaceAll(content, "\r\n", " ")
	content = strings.ReplaceAll(content, "\n", " ")
	content = strings.ReplaceAll(content, "\r", " ")
	vw := VisibleWidth(content)
	if vw > width {
		content = TruncateVisible(content, width, "…")
		vw = VisibleWidth(content)
	}

	diff := width - vw
	if diff <= 0 {
		return content
	}

	switch align {
	case AlignRight:
		return strings.Repeat(" ", diff) + content
	case AlignCenter:
		left := diff / 2
		right := diff - left
		return strings.Repeat(" ", left) + content + strings.Repeat(" ", right)
	case AlignLeft:
		fallthrough
	default:
		return content + strings.Repeat(" ", diff)
	}
}

func (t *Table) renderHorizontalDivider(b *strings.Builder, dimLine func(a ...interface{}) string, left, mid, right string) {
	b.WriteString(dimLine(left))
	for i, col := range t.Columns {
		b.WriteString(dimLine(strings.Repeat("─", col.allocated+2)))
		if i < len(t.Columns)-1 {
			b.WriteString(dimLine(mid))
		}
	}
	b.WriteString(dimLine(right + "\n"))
}
