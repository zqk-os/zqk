package strutil

import (
	"io"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultColumnSeparator is used when Table.Separator or KeyValueBlock.Separator
	// is empty. It reproduces text/tabwriter.NewWriter(w, 0|2, n, 2, ' ', 0).
	DefaultColumnSeparator = "  "
	// NarrowColumnSeparator reproduces fmt layouts such as "%-8s %-32s %s".
	NarrowColumnSeparator = " "
	// WideColumnSeparator reproduces text/tabwriter.NewWriter(w, 0, n, 3, ' ', 0).
	WideColumnSeparator = "   "

	padRune = " "
)

// Align selects which side of a padded cell receives the padding.
type Align int

const (
	// AlignLeft pads after the text, like fmt "%-Ns".
	AlignLeft Align = iota
	// AlignRight pads before the text, like fmt "%Ns".
	AlignRight
)

// Table renders rows as plain-text aligned columns. Widths are counted in runes,
// the same unit as fmt width verbs and text/tabwriter; use pkg/tui/tds for
// terminal display width and ANSI-aware layout.
//
// Columns without a fixed width fit their content exactly like text/tabwriter
// with padchar ' ' and no flags: a cell is padded when another cell follows it
// on the same line, and widths are shared by consecutive lines that pad that
// column. The last cell of a line is written unpadded unless its column has a
// fixed width or is right-aligned. Cells should not contain tabs or newlines.
//
// Example:
//
//	strutil.Table{Headers: []string{"NAME", "STATUS"}, Rows: rows}.Render(w)
type Table struct {
	// Headers is the optional first line, written as given.
	Headers []string
	// HeaderUnderline, when set, adds an aligned line under Headers whose cells
	// repeat it once per header rune ("----  -----").
	HeaderUnderline string
	// HeaderRule, when set, adds a line of HeaderRule repeated HeaderRuleWidth
	// times after the headers. The rule does not take part in column alignment.
	HeaderRule string
	// HeaderRuleWidth is the rule length; zero uses the header line's rune width.
	HeaderRuleWidth int
	// Rows holds the body cells; rows may have different lengths.
	Rows [][]string
	// Indent prefixes every line.
	Indent string
	// Separator is written between cells; empty means DefaultColumnSeparator.
	Separator string
	// Widths fixes column widths like fmt "%-Ns": shorter cells are padded and
	// longer cells overflow. Zero or missing entries fit the content.
	Widths []int
	// Align sets per-column alignment; missing entries are AlignLeft.
	Align []Align
	// Truncation, when set, shortens cells in fixed-width columns to the width.
	Truncation *Truncation
}

// String renders the table, one "\n"-terminated line per header, rule and row.
func (t Table) String() string {
	grid, headerLines := t.grid()
	widths := t.cellWidths(grid)
	var b strings.Builder
	for i, cells := range grid {
		line := t.renderLine(cells, widths[i])
		b.WriteString(line)
		if i == headerLines-1 && t.HeaderRule != emptyString {
			b.WriteString(t.ruleLine(line))
		}
	}
	return b.String()
}

// Render writes the table to w.
func (t Table) Render(w io.Writer) error {
	_, err := io.WriteString(w, t.String())
	return err
}

// grid returns header, underline and body lines with fixed-width cells
// truncated, and the number of leading header lines.
func (t Table) grid() ([][]string, int) {
	var grid [][]string
	if len(t.Headers) > 0 {
		grid = append(grid, t.Headers)
		if t.HeaderUnderline != emptyString {
			grid = append(grid, underline(t.Headers, t.HeaderUnderline))
		}
	}
	headerLines := len(grid)
	grid = append(grid, t.Rows...)
	if t.Truncation == nil {
		return grid, headerLines
	}
	for i, cells := range grid {
		grid[i] = t.truncateFixed(cells)
	}
	return grid, headerLines
}

func underline(headers []string, unit string) []string {
	cells := make([]string, len(headers))
	for i, h := range headers {
		cells[i] = strings.Repeat(unit, utf8.RuneCountInString(h))
	}
	return cells
}

func (t Table) truncateFixed(cells []string) []string {
	out := make([]string, len(cells))
	for col, cell := range cells {
		out[col] = cell
		if width := t.fixedWidth(col); width > 0 {
			out[col] = t.Truncation.Apply(cell, width)
		}
	}
	return out
}

// cellWidths returns the padded width of every cell; zero means unpadded.
// Fit-content columns share a width across each run of consecutive lines that
// pad the column, which is how text/tabwriter forms column blocks.
func (t Table) cellWidths(grid [][]string) [][]int {
	widths := make([][]int, len(grid))
	maxCols := 0
	for i, cells := range grid {
		widths[i] = make([]int, len(cells))
		maxCols = max(maxCols, len(cells))
	}
	for col := range maxCols {
		for start := 0; start < len(grid); {
			end := start
			for end < len(grid) && t.padsCell(grid[end], col) {
				end++
			}
			t.fillBlock(grid[start:end], widths[start:end], col)
			start = max(end, start+1)
		}
	}
	return widths
}

func (t Table) fillBlock(lines [][]string, widths [][]int, col int) {
	width := t.fixedWidth(col)
	if width <= 0 {
		for _, cells := range lines {
			width = max(width, utf8.RuneCountInString(cells[col]))
		}
	}
	for i := range widths {
		widths[i][col] = width
	}
}

func (t Table) padsCell(cells []string, col int) bool {
	switch {
	case col < len(cells)-1:
		return true
	case col == len(cells)-1:
		return t.fixedWidth(col) > 0 || t.align(col) == AlignRight
	default:
		return false
	}
}

func (t Table) fixedWidth(col int) int {
	if col < len(t.Widths) {
		return t.Widths[col]
	}
	return 0
}

func (t Table) align(col int) Align {
	if col < len(t.Align) {
		return t.Align[col]
	}
	return AlignLeft
}

func (t Table) separator() string {
	if t.Separator == emptyString {
		return DefaultColumnSeparator
	}
	return t.Separator
}

func (t Table) renderLine(cells []string, widths []int) string {
	var b strings.Builder
	b.WriteString(t.Indent)
	for col, cell := range cells {
		if col > 0 {
			b.WriteString(t.separator())
		}
		b.WriteString(padCell(cell, widths[col], t.align(col)))
	}
	b.WriteByte('\n')
	return b.String()
}

func padCell(cell string, width int, align Align) string {
	fill := width - utf8.RuneCountInString(cell)
	if fill <= 0 {
		return cell
	}
	if align == AlignRight {
		return strings.Repeat(padRune, fill) + cell
	}
	return cell + strings.Repeat(padRune, fill)
}

func (t Table) ruleLine(headerLine string) string {
	width := t.HeaderRuleWidth
	if width <= 0 {
		body := strings.TrimSuffix(strings.TrimPrefix(headerLine, t.Indent), "\n")
		width = utf8.RuneCountInString(body)
	}
	return t.Indent + strings.Repeat(t.HeaderRule, width) + "\n"
}

// KeyValue is one line of a KeyValueBlock.
type KeyValue struct {
	Key   string
	Value string
}

// KeyValueBlock renders "key  value" lines with the values aligned. It is a
// two-column Table whose key column is padded and whose values are unpadded.
//
// Example:
//
//	strutil.KeyValueBlock{Pairs: pairs, KeySuffix: ":", Separator: strutil.NarrowColumnSeparator}.Render(w)
type KeyValueBlock struct {
	// Pairs are written in order.
	Pairs []KeyValue
	// Indent prefixes every line.
	Indent string
	// KeySuffix is appended to each key before padding, for example ":".
	KeySuffix string
	// Separator follows the padded key; empty means DefaultColumnSeparator.
	Separator string
	// KeyWidth fixes the key column width like fmt "%-Ns"; zero fits the longest key.
	KeyWidth int
}

// String renders the block, one "\n"-terminated line per pair.
func (k KeyValueBlock) String() string {
	return k.table().String()
}

// Render writes the block to w.
func (k KeyValueBlock) Render(w io.Writer) error {
	return k.table().Render(w)
}

func (k KeyValueBlock) table() Table {
	rows := make([][]string, len(k.Pairs))
	for i, pair := range k.Pairs {
		rows[i] = []string{pair.Key + k.KeySuffix, pair.Value}
	}
	return Table{Rows: rows, Indent: k.Indent, Separator: k.Separator, Widths: []int{k.KeyWidth}}
}
