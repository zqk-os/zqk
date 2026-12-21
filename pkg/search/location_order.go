package search

import "cmp"

// compareMatchLocation orders matches by normalized path, line, and column.
func compareMatchLocation(a, b Match) int {
	if c := cmp.Compare(normalizeMatchPath(a.File), normalizeMatchPath(b.File)); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Line, b.Line); c != 0 {
		return c
	}
	return cmp.Compare(a.Column, b.Column)
}
