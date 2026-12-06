package strutil

import "math"

const maxLevenshteinStringLen = 4096

// LevenshteinDistance calculates the Unicode rune-level Levenshtein distance between two strings.
func LevenshteinDistance(s1, s2 string) int {
	r1, r2 := []rune(s1), []rune(s2)
	la, lb := len(r1), len(r2)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	if la > maxLevenshteinStringLen || lb > maxLevenshteinStringLen {
		if la > lb {
			return la
		}
		return lb
	}

	// Swap so r2 is always the shorter slice for O(min(la, lb)) space
	if la < lb {
		r1, r2 = r2, r1
		la, lb = lb, la
	}

	cols := lb
	if cols < math.MaxInt {
		cols++
	}

	prev := make([]int, cols)
	curr := make([]int, cols)
	for j := 0; j < cols; j++ {
		prev[j] = j
	}

	for i := 1; i <= la; i++ {
		curr[0] = i
		for j := 1; j < cols; j++ {
			cost := 1
			if r1[i-1] == r2[j-1] {
				cost = 0
			}
			curr[j] = min(prev[j]+1, min(curr[j-1]+1, prev[j-1]+cost))
		}
		copy(prev, curr)
	}
	return prev[lb]
}
