package io

import (
	"fmt"
	"strings"
)

// DiffClean generates a clean line-based unified diff between previous and current text.
func DiffClean(previous, current string, labelOld, labelNew string) string {
	if previous == current {
		return "No changes detected between fetches."
	}
	if labelOld == "" {
		labelOld = "previous"
	}
	if labelNew == "" {
		labelNew = "current"
	}

	prevLines := strings.Split(previous, "\n")
	currLines := strings.Split(current, "\n")

	// Standard Longest Common Subsequence (LCS) matrix
	n, m := len(prevLines), len(currLines)
	dp := append(make([][]int, n), nil)
	for i := range dp {
		dp[i] = append(make([]int, m), 0)
	}

	for i := 0; i < n; i++ {
		for j := 0; j < m; j++ {
			switch {
			case prevLines[i] == currLines[j]:
				dp[i+1][j+1] = dp[i][j] + 1
			case dp[i+1][j] >= dp[i][j+1]:
				dp[i+1][j+1] = dp[i+1][j]
			default:
				dp[i+1][j+1] = dp[i][j+1]
			}
		}
	}

	// Backtrack to build diff ops
	type diffOp struct {
		typ  rune // ' ', '-', '+'
		line string
	}
	var ops []diffOp
	i, j := n, m
	for i > 0 || j > 0 {
		switch {
		case i > 0 && j > 0 && prevLines[i-1] == currLines[j-1]:
			ops = append(ops, diffOp{typ: ' ', line: prevLines[i-1]})
			i--
			j--
		case j > 0 && (i == 0 || dp[i][j-1] >= dp[i-1][j]):
			ops = append(ops, diffOp{typ: '+', line: currLines[j-1]})
			j--
		case i > 0 && (j == 0 || dp[i][j-1] < dp[i-1][j]):
			ops = append(ops, diffOp{typ: '-', line: prevLines[i-1]})
			i--
		}
	}

	// Reverse ops
	for l, r := 0, len(ops)-1; l < r; l, r = l+1, r-1 {
		ops[l], ops[r] = ops[r], ops[l]
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "--- %s\n", labelOld)
	fmt.Fprintf(&sb, "+++ %s\n", labelNew)

	hasChanges := false
	for _, op := range ops {
		if op.typ != ' ' {
			hasChanges = true
		}
		fmt.Fprintf(&sb, "%c %s\n", op.typ, op.line)
	}

	if !hasChanges {
		return "No changes detected between fetches."
	}
	return strings.TrimRight(sb.String(), "\n")
}
