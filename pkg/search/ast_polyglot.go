package search

import (
	"regexp"
	"strings"
)

// SupportedASTExtensions returns the canonical file extensions supported by
// ZQK's zero-dependency in-process polyglot AST extractor registry.
func SupportedASTExtensions() []string {
	return DefaultASTRegistry().SupportedExtensions()
}

type polyglotSymbol struct {
	Kind     string
	Name     string
	Receiver string
	Line     int // 1-based
	Column   int // 1-based
}

func isPolyglotASTExt(ext string) bool {
	norm := normalizeASTExt(ext)
	if norm == "" || norm == goExt {
		return false
	}
	_, ok := DefaultASTRegistry().ForPath("file" + norm)
	return ok
}

func matchASTName(query, name string, queryRegex *regexp.Regexp, caseInsensitive bool) bool {
	if query == "" {
		return true
	}
	if queryRegex != nil {
		return queryRegex.MatchString(name)
	}
	if caseInsensitive {
		return strings.Contains(strings.ToLower(name), strings.ToLower(query))
	}
	return strings.Contains(name, query)
}

var astKindAliases = map[string]map[string]bool{
	"func":      {"method": true},
	"function":  {"func": true, "method": true},
	"type":      {"struct": true, "interface": true, "class": true, "enum": true, "trait": true, "record": true, "union": true, "typedef": true},
	"class":     {"struct": true, "record": true},
	"struct":    {"class": true, "record": true, "union": true},
	"trait":     {"interface": true},
	"interface": {"trait": true},
	"component": {"func": true, "class": true},
}

func matchASTKind(astKind, kind string) bool {
	if astKind == "" || strings.EqualFold(astKind, "any") {
		return true
	}
	target := strings.ToLower(strings.TrimSpace(astKind))
	kind = strings.ToLower(kind)
	if target == kind {
		return true
	}
	return astKindAliases[target][kind]
}

func matchASTReceiver(target, recv string, caseInsensitive bool) bool {
	target = strings.TrimPrefix(target, "*")
	recv = strings.TrimPrefix(recv, "*")
	if caseInsensitive {
		return strings.EqualFold(recv, target)
	}
	return recv == target
}

func collectASTContext(lines [][]byte, lineIdx, contextLines int) ([]string, []string) {
	if contextLines <= 0 {
		return nil, nil
	}
	numLines := len(lines)
	from := lineIdx - contextLines
	if from < 0 {
		from = 0
	}
	var before []string
	for i := from; i < lineIdx; i++ {
		before = append(before, string(lines[i]))
	}
	to := lineIdx + contextLines + 1
	if to > numLines {
		to = numLines
	}
	var after []string
	for i := lineIdx + 1; i < to; i++ {
		after = append(after, string(lines[i]))
	}
	return before, after
}
