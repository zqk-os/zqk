package strutil

import (
	"net/url"
	"strings"
)

// CommandLineScanner holds the state shared by command-line tokenizers and quote scanners.
type CommandLineScanner struct {
	Tokens        []string
	Current       strings.Builder
	InSingleQuote bool
	InDoubleQuote bool
	Escaped       bool
	InToken       bool
}

// ParseTrimmedURL trims raw and parses it as a URL.
// It reports false when the trimmed input is empty or cannot be parsed.
func ParseTrimmedURL(raw string) (*url.URL, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, false
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, false
	}
	return u, true
}
