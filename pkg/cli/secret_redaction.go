package cli

import (
	"math"
	"regexp"
	"strings"
)

const (
	redactedPlaceholder   = "<redacted>"
	minHighEntropyLen     = 32
	minHighEntropyBits    = 4.2
	minHighEntropyClasses = 3
)

var (
	reAWSAccessKey = regexp.MustCompile(`\b(?:A3T[A-Z0-9]|AKIA|ASIA|AGPA|AIDA|AROA|AIPA|ANPA|ANVA)[A-Z0-9]{16}\b`)
	pemBeginPrefix = "-----" + "BEGIN "
	pemEndPrefix   = "-----" + "END "
	pemKeySuffix   = "PRIVATE " + "KEY-----"
	rePEMBlock     = regexp.MustCompile(pemBeginPrefix + `[A-Z0-9 ]*` + pemKeySuffix + `[\s\S]*?(?:` + pemEndPrefix + `[A-Z0-9 ]*` + pemKeySuffix + `|$)`)
	reGitHubToken  = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9_]{20,}|github_pat_[A-Za-z0-9_]{20,})\b`)
	reAPIKeyToken  = regexp.MustCompile(`\b(?:sk-(?:proj-|ant-)?[A-Za-z0-9_-]{20,}|zqk_ak_[A-Za-z0-9_-]{12,})\b`)
	reBearerToken  = regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	reKVSecret     = regexp.MustCompile(`(?i)\b(token|api[_-]?key|secret|password|passwd|pwd|auth(?:orization)?|credential|private[_-]?key)(\s*[:=]\s*)[^\s,;'"` + "`" + `]+`)
	reLongToken    = regexp.MustCompile(`[A-Za-z0-9+/=_-]{32,}`)
)

var sensitiveValueFlags = map[string]struct{}{
	"--title":       {},
	"--description": {},
	"--body":        {},
	"--field":       {},
	"--value":       {},
	"--message":     {},
	"--reason":      {},
	"--prompt":      {},
	"--content":     {},
	"--token":       {},
	"--key":         {},
	"--secret":      {},
	"--password":    {},
	"--api-key":     {},
	"--credential":  {},
	"--auth":        {},
	"--file":        {},
	"-f":            {},
	"-m":            {},
	"-o":            {},
}

func isSensitiveValueFlag(arg string) bool {
	if arg == "" || arg[0] != '-' || strings.Contains(arg, "=") {
		return false
	}
	_, ok := sensitiveValueFlags[strings.ToLower(arg)]
	return ok
}

// ContainsSecret reports whether input matches any known secret pattern or high-entropy token.
func ContainsSecret(input string) bool {
	if strings.TrimSpace(input) == "" {
		return false
	}
	return RedactSecrets(input) != input
}

// RedactSecrets replaces recognizable secrets (AWS keys, PEM private keys, GitHub/API tokens,
// Bearer headers, key=value secret assignments, and long high-entropy tokens) with <redacted>.
func RedactSecrets(input string) string {
	if strings.TrimSpace(input) == "" {
		return input
	}
	out := rePEMBlock.ReplaceAllString(input, redactedPlaceholder)
	out = reAWSAccessKey.ReplaceAllString(out, redactedPlaceholder)
	out = reGitHubToken.ReplaceAllString(out, redactedPlaceholder)
	out = reAPIKeyToken.ReplaceAllString(out, redactedPlaceholder)
	out = reBearerToken.ReplaceAllString(out, "${1}"+redactedPlaceholder)
	out = reKVSecret.ReplaceAllString(out, "${1}${2}"+redactedPlaceholder)
	out = reLongToken.ReplaceAllStringFunc(out, func(tok string) string {
		if looksLikeHighEntropySecret(tok) {
			return redactedPlaceholder
		}
		return tok
	})
	return out
}

func looksLikeHighEntropySecret(tok string) bool {
	if len(tok) < minHighEntropyLen {
		return false
	}
	var hasLower, hasUpper, hasDigit, hasSym bool
	counts := make(map[byte]int, len(tok))
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		counts[c]++
		switch {
		case c >= 'a' && c <= 'z':
			hasLower = true
		case c >= 'A' && c <= 'Z':
			hasUpper = true
		case c >= '0' && c <= '9':
			hasDigit = true
		default:
			hasSym = true
		}
	}
	classes := 0
	if hasLower {
		classes++
	}
	if hasUpper {
		classes++
	}
	if hasDigit {
		classes++
	}
	if hasSym {
		classes++
	}
	if classes < minHighEntropyClasses {
		return false
	}
	length := float64(len(tok))
	var entropy float64
	for _, n := range counts {
		p := float64(n) / length
		entropy -= p * math.Log2(p)
	}
	return entropy >= minHighEntropyBits
}

func sanitizeFlagMap(flags map[string]any) map[string]any {
	if len(flags) == 0 {
		return make(map[string]any)
	}
	out := make(map[string]any, len(flags))
	for k, v := range flags {
		if s, ok := v.(string); ok {
			out[k] = RedactSecrets(s)
		} else {
			out[k] = v
		}
	}
	return out
}
