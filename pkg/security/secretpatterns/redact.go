package secretpatterns

import (
	"math"
	"regexp"
	"strings"
)

// RedactedValue is the canonical replacement placeholder for scrubbed credentials.
const RedactedValue = "[REDACTED]"

var (
	sensitiveKeyFragments = []string{
		"token",
		"secret",
		"password",
		"passwd",
		"api_key",
		"apikey",
		"api-key",
		"authorization",
		"auth_token",
		"auth-token",
		"oauth",
		"bearer",
		"webhook",
		"credential",
		"private_key",
		"private-key",
		"signing",
		"cookie",
	}

	reURLUserInfo     = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://)([^/\s@]+)@`)
	reWebhookPath     = regexp.MustCompile(`(?i)(https?://[^/\s]+(?:/api)?/(?:webhooks|services|incomingwebhooks|bot[^/\s]*))/[^\s"'` + "`" + `<>]+`)
	reTelegramBotPath = regexp.MustCompile(`(?i)(/bot)\d+:[A-Za-z0-9_-]+`)
	reQuerySecret     = regexp.MustCompile(`(?i)([?&](?:token|secret|key|api[_-]?key|access[_-]?token|auth|password|passwd|sig|signature|credential|webhook[_-]?secret)=)[^&\s"'` + "`" + `<>]+`)
	reAuthScheme      = regexp.MustCompile(`(?i)\b(Bearer|Basic|Token)\s+[A-Za-z0-9._~+/=-]+`)
	reAuthHeader      = regexp.MustCompile(`(?i)\b((?:proxy-)?authorization|x-api-key|x-auth-token)(\s*:\s*)[^\r\n,;'"` + "`" + `]+`)
	reBasicAuthFlag   = regexp.MustCompile(`(?i)((?:^|\s)(?:-u|--user|--password|--passwd|--token|--secret|--api-key|--apikey|--access-token|--auth-token|--client-secret|--client_secret)(?:\s+|=))(?:"[^"]*"|'[^']*'|[^\s"';]+)`)
	reShortPassFlag   = regexp.MustCompile(`((?:^|\s)-p(?:\s+|=))(?:"[^"]*"|'[^']*'|[^\s"';]+)`)
	reInlineSecret    = regexp.MustCompile(`(?i)\b(auth|[a-z0-9_.-]*(?:token|secret|password|passwd|api[_-]?key|apikey|access[_-]?token|auth[_-]?token|webhook[_-]?url|webhook[_-]?secret|signing[_-]?secret|private[_-]?key|credential))(["']?\s*[:=]\s*)(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^\s"',;]+)`)
	reProviderAPIKey  = regexp.MustCompile(`\bsk-(?:proj-|ant-[a-z0-9-]+-)?[A-Za-z0-9_-]{20,}\b`)
	reZQKNativeSecret = regexp.MustCompile(`\b(?:zqk_ak_[A-Za-z0-9_-]+|zqkcred\.v1\.[A-Za-z0-9._~+/=-]+|(?:ZS|ZQK)-[A-Za-z0-9]{8,}(?:-[A-Za-z0-9]+)*)\b`)
	reBareToken       = regexp.MustCompile(`[A-Za-z0-9_.~+/=-]{20,}`)
	reUUID            = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	reZQKObjectID     = regexp.MustCompile(`^(?:BLI|PRI|GOAL|REQ|CRIT|TST|TD|DEC|ADR|EPIC|MS|PER|APR|GRT|WS|RM|ACC|KER|REM)-[0-9A-Za-z-]+$`)
	rePortMapping     = regexp.MustCompile(`^\d+:\d+$`)
)

// RedactText scrubs canonical secretpatterns.Definitions matches plus Bearer/Basic/Auth
// headers, URL userinfo, webhook paths, secret query parameters, and inline key-value
// credentials so sensitive material never reaches disk.
func RedactText(s string) string {
	if s == "" {
		return ""
	}
	out := s
	for _, def := range Definitions {
		if def.Regex != nil {
			out = def.Regex.ReplaceAllString(out, RedactedValue)
		}
	}
	out = RedactCredentialPatterns(out, CredentialTextPatterns{
		URLUserInfo: reURLUserInfo, WebhookPath: reWebhookPath, TelegramBotPath: reTelegramBotPath,
		QuerySecret: reQuerySecret, AuthScheme: reAuthScheme,
	})
	out = reAuthHeader.ReplaceAllString(out, "${1}${2}"+RedactedValue)
	out = reBasicAuthFlag.ReplaceAllString(out, "${1}"+RedactedValue)
	out = redactShortPasswordFlags(out)
	out = reInlineSecret.ReplaceAllString(out, "${1}${2}"+RedactedValue)
	out = reProviderAPIKey.ReplaceAllString(out, RedactedValue)
	out = reZQKNativeSecret.ReplaceAllString(out, RedactedValue)
	out = redactHighEntropyTokens(out)
	return out
}

func redactShortPasswordFlags(s string) string {
	return reShortPassFlag.ReplaceAllStringFunc(s, func(match string) string {
		sub := reShortPassFlag.FindStringSubmatch(match)
		if len(sub) < 2 {
			return match
		}
		prefix := sub[1]
		val := strings.TrimSpace(strings.TrimPrefix(match, prefix))
		unquoted := strings.Trim(val, `"'`)
		if unquoted == "" || unquoted == RedactedValue {
			return match
		}
		// Preserve common non-secret -p arguments (port mappings and filesystem paths).
		if rePortMapping.MatchString(unquoted) ||
			strings.HasPrefix(unquoted, "/") ||
			strings.HasPrefix(unquoted, "./") ||
			strings.HasPrefix(unquoted, "../") {
			return match
		}
		return prefix + RedactedValue
	})
}

func redactHighEntropyTokens(s string) string {
	return reBareToken.ReplaceAllStringFunc(s, func(tok string) string {
		if isHighEntropySecretToken(tok) {
			return RedactedValue
		}
		return tok
	})
}

func isHighEntropySecretToken(tok string) bool {
	if len(tok) < 20 || tok == RedactedValue || strings.Contains(tok, RedactedValue) {
		return false
	}
	if reUUID.MatchString(tok) || reZQKObjectID.MatchString(tok) {
		return false
	}
	if looksLikeNonSecretPath(tok) {
		return false
	}
	var hasLower, hasUpper, hasDigit, hasSymbol bool
	for _, r := range tok {
		switch {
		case r >= 'a' && r <= 'z':
			hasLower = true
		case r >= 'A' && r <= 'Z':
			hasUpper = true
		case r >= '0' && r <= '9':
			hasDigit = true
		default:
			hasSymbol = true
		}
	}
	hasAlpha := hasLower || hasUpper
	if (!hasDigit || !hasAlpha) && (!hasLower || !hasUpper || !hasSymbol || len(tok) < 24) {
		return false
	}
	return shannonEntropy(tok) >= 3.5
}

func looksLikeNonSecretPath(tok string) bool {
	if strings.Contains(tok, "/") {
		lower := strings.ToLower(tok)
		for _, prefix := range []string{"/", "./", "../", "pkg/", "cmd/", "docs/", ".agents/", ".github/"} {
			if strings.HasPrefix(lower, prefix) {
				return true
			}
		}
		for _, ext := range []string{".go", ".yaml", ".yml", ".json", ".jsonl", ".md", ".sh", ".txt", ".py", ".ts", ".js"} {
			if strings.HasSuffix(lower, ext) {
				return true
			}
		}
	}
	return false
}

func shannonEntropy(s string) float64 {
	if len(s) == 0 {
		return 0
	}
	var counts [256]int
	for i := 0; i < len(s); i++ {
		counts[s[i]]++
	}
	n := float64(len(s))
	var entropy float64
	for _, c := range counts {
		if c == 0 {
			continue
		}
		p := float64(c) / n
		entropy -= p * math.Log2(p)
	}
	return entropy
}

// IsSensitiveKey reports whether a map or JSON field name identifies credential material.
func IsSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return false
	}
	if lower == "auth" {
		return true
	}
	return ContainsSensitiveKeyFragment(lower, sensitiveKeyFragments)
}

// RedactMap returns a deep-scrubbed copy of m with sensitive keys and inline secrets redacted.
func RedactMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if IsSensitiveKey(k) {
			out[k] = RedactedValue
			continue
		}
		out[k] = RedactValue(v)
	}
	return out
}

// RedactStringMap returns a scrubbed copy of a string map.
func RedactStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		if IsSensitiveKey(k) {
			out[k] = RedactedValue
			continue
		}
		out[k] = RedactText(v)
	}
	return out
}

// RedactValue recursively scrubs string, slice, and map values.
func RedactValue(v any) any {
	switch val := v.(type) {
	case string:
		return RedactText(val)
	case map[string]any:
		return RedactMap(val)
	case map[string]string:
		return RedactStringMap(val)
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = RedactValue(elem)
		}
		return out
	case []string:
		out := make([]string, len(val))
		for i, elem := range val {
			out[i] = RedactText(elem)
		}
		return out
	default:
		return v
	}
}

// CredentialTextPatterns groups the regular expressions used to redact credential-bearing text.
type CredentialTextPatterns struct {
	URLUserInfo     *regexp.Regexp
	WebhookPath     *regexp.Regexp
	TelegramBotPath *regexp.Regexp
	QuerySecret     *regexp.Regexp
	AuthScheme      *regexp.Regexp
}

// RedactCredentialPatterns applies the shared URL, webhook, Telegram, query, and auth-scheme redactions.
func RedactCredentialPatterns(out string, patterns CredentialTextPatterns) string {
	out = patterns.URLUserInfo.ReplaceAllString(out, "${1}"+RedactedValue+"@")
	out = patterns.WebhookPath.ReplaceAllString(out, "${1}/"+RedactedValue)
	out = patterns.TelegramBotPath.ReplaceAllString(out, "${1}"+RedactedValue)
	out = patterns.QuerySecret.ReplaceAllString(out, "${1}"+RedactedValue)
	out = patterns.AuthScheme.ReplaceAllString(out, "${1} "+RedactedValue)
	return out
}

// ContainsSensitiveKeyFragment reports whether lower contains any sensitive key fragment.
func ContainsSensitiveKeyFragment(lower string, fragments []string) bool {
	for _, frag := range fragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}
