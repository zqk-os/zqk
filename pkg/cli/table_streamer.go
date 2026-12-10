package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/jedib0t/go-pretty/v6/text"
	"github.com/zqk-os/zqk/pkg/errfmt"
)

// StreamTable formats a table line-by-line to an io.Writer using go-pretty StyleLight.
// It uses exact column widths and truncates strings to avoid building the entire table in memory.
func StreamTable(out io.Writer, title string, columns []string, widths []int, rowChan <-chan []string) error {
	if out == nil {
		return errfmt.Errorf("output writer is nil")
	}

	safeWidths := make([]int, len(widths))
	for i, w := range widths {
		if w > 0 {
			safeWidths[i] = w
		}
	}

	if title != "" {
		fmt.Fprintln(out, title)
	}

	printTop := func() {
		fmt.Fprint(out, "┌")
		for i, w := range safeWidths {
			fmt.Fprint(out, strings.Repeat("─", w+2))
			if i < len(safeWidths)-1 {
				fmt.Fprint(out, "┬")
			}
		}
		fmt.Fprintln(out, "┐")
	}

	printMiddle := func() {
		fmt.Fprint(out, "├")
		for i, w := range safeWidths {
			fmt.Fprint(out, strings.Repeat("─", w+2))
			if i < len(safeWidths)-1 {
				fmt.Fprint(out, "┼")
			}
		}
		fmt.Fprintln(out, "┤")
	}

	printBottom := func() {
		fmt.Fprint(out, "└")
		for i, w := range safeWidths {
			fmt.Fprint(out, strings.Repeat("─", w+2))
			if i < len(safeWidths)-1 {
				fmt.Fprint(out, "┴")
			}
		}
		fmt.Fprintln(out, "┘")
	}

	printRow := func(cells []string) {
		fmt.Fprint(out, "│")
		for i, w := range safeWidths {
			cell := ""
			if i < len(cells) {
				cell = cells[i]
			}
			cell = TruncateString(cell, w)
			// text.Pad right pads the string to width
			padded := text.Pad(cell, w, ' ')
			fmt.Fprint(out, " "+padded+" │")
		}
		fmt.Fprintln(out)
	}

	printTop()

	headers := make([]string, len(columns))
	for i, c := range columns {
		headers[i] = strings.ToUpper(c)
	}
	printRow(headers)
	printMiddle()

	if rowChan != nil {
		for row := range rowChan {
			printRow(row)
		}
	}

	printBottom()
	return nil
}
