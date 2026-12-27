package agentonboard

import (
	"fmt"
	"strings"
)

const hostHookDiffContext = 3

type diffOp struct {
	kind byte // ' ', '-', '+'
	line string
}

// unifiedLineDiff renders a unified diff of before and after, or "" when equal.
func unifiedLineDiff(label string, before, after []byte) string {
	if string(before) == string(after) {
		return ""
	}
	ops := lineDiffOps(splitDiffLines(string(before)), splitDiffLines(string(after)))
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", label, label)
	for _, h := range diffHunks(ops) {
		b.WriteString(h)
	}
	return b.String()
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// lineDiffOps computes a longest-common-subsequence edit script.
func lineDiffOps(a, b []string) []diffOp {
	lcs := make([][]int, len(a))
	for i := range lcs {
		lcs[i] = make([]int, len(b))
	}
	at := func(i, j int) int {
		if i >= len(a) || j >= len(b) {
			return 0
		}
		return lcs[i][j]
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = at(i+1, j+1) + 1
			} else {
				lcs[i][j] = max(at(i+1, j), at(i, j+1))
			}
		}
	}
	var ops []diffOp
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			ops = append(ops, diffOp{kind: ' ', line: a[i]})
			i++
			j++
		case i < len(a) && (j == len(b) || at(i+1, j) >= at(i, j+1)):
			ops = append(ops, diffOp{kind: '-', line: a[i]})
			i++
		default:
			ops = append(ops, diffOp{kind: '+', line: b[j]})
			j++
		}
	}
	return ops
}

// diffHunks groups changed ops with surrounding context into unified hunks.
func diffHunks(ops []diffOp) []string {
	var hunks []string
	for start := 0; start < len(ops); {
		first := nextChange(ops, start)
		if first < 0 {
			break
		}
		lo := max(first-hostHookDiffContext, 0)
		hi := hunkEnd(ops, first)
		hunks = append(hunks, renderHunk(ops, lo, hi))
		start = hi
	}
	return hunks
}

func nextChange(ops []diffOp, from int) int {
	for i := from; i < len(ops); i++ {
		if ops[i].kind != ' ' {
			return i
		}
	}
	return -1
}

func hunkEnd(ops []diffOp, from int) int {
	end := from
	for i := from; i < len(ops); i++ {
		if ops[i].kind != ' ' {
			end = i
			continue
		}
		if i-end > 2*hostHookDiffContext {
			break
		}
	}
	return min(end+hostHookDiffContext+1, len(ops))
}

func renderHunk(ops []diffOp, lo, hi int) string {
	oldStart, newStart := 1, 1
	for _, op := range ops[:lo] {
		if op.kind != '+' {
			oldStart++
		}
		if op.kind != '-' {
			newStart++
		}
	}
	var body strings.Builder
	oldCount, newCount := 0, 0
	for _, op := range ops[lo:hi] {
		if op.kind != '+' {
			oldCount++
		}
		if op.kind != '-' {
			newCount++
		}
		body.WriteByte(op.kind)
		body.WriteString(op.line)
		if !strings.HasSuffix(op.line, "\n") {
			body.WriteString("\n\\ No newline at end of file\n")
		}
	}
	return fmt.Sprintf("@@ -%d,%d +%d,%d @@\n%s",
		hunkStart(oldStart, oldCount), oldCount, hunkStart(newStart, newCount), newCount, body.String())
}

// hunkStart numbers an empty range by the line before it, as unified diffs do.
func hunkStart(start, count int) int {
	if count == 0 {
		return start - 1
	}
	return start
}
