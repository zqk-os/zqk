package secretpatterns

import (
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
	reBasicAuthFlag   = regexp.MustCompile(`(?i)((?:^|\s)(?:-u|--user)(?:\s+|=))(?:"[^"]*"|'[^']*'|[^\s"';]+)`)
	reInlineSecret    = regexp.MustCompile(`(?i)\b(auth|[a-z0-9_.-]*(?:token|secret|password|passwd|api[_-]?key|apikey|access[_-]?token|auth[_-]?token|webhook[_-]?url|webhook[_-]?secret|signing[_-]?secret|private[_-]?key|credential))(\s*[:=]\s*)(?:"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^\s"',;]+)`)
	reProviderAPIKey  = regexp.MustCompile(`\bsk-(?:proj-|ant-[a-z0-9-]+-)?[A-Za-z0-9_-]{20,}\b`)
	reZQKNativeSecret = regexp.MustCompile(`\b(?:zqk_ak_[A-Za-z0-9_-]+|zqkcred\.v1\.[A-Za-z0-9._~+/=-]+|(?:ZS|ZQK)-[A-Za-z0-9]{8,}(?:-[A-Za-z0-9]+)*)\b`)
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
	out = reInlineSecret.ReplaceAllString(out, "${1}${2}"+RedactedValue)
	out = reProviderAPIKey.ReplaceAllString(out, RedactedValue)
	out = reZQKNativeSecret.ReplaceAllString(out, RedactedValue)
	return out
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
