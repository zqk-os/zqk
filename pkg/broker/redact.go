package broker

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

var (
	// pemPrivateKeyPattern matches full PEM-encoded private key blocks.
	pemBeginPrefix       = "-----" + "BEGIN "
	pemEndPrefix         = "-----" + "END "
	pemKeySuffix         = "PRIVATE " + "KEY-----"
	pemPrivateKeyPattern = regexp.MustCompile(`(?s)` + pemBeginPrefix + `[A-Z0-9 ]*` + pemKeySuffix + `.*?` + pemEndPrefix + `[A-Z0-9 ]*` + pemKeySuffix)

	// bearerTokenPattern matches HTTP Authorization Bearer tokens.
	bearerTokenPattern = regexp.MustCompile(`(?i)(bearer\s+)([A-Za-z0-9\-._~+/=]{8,})`)

	// urlBasicAuthPattern matches credentials embedded in URLs (e.g. https://user:pass@host).
	urlBasicAuthPattern = regexp.MustCompile(`(?i)(https?|ftp|ssh|postgres|postgresql|mysql|redis|amqp|mongodb)://([^/\s:@]+):([^/\s@]+)@`)

	// githubTokenPattern matches classic and fine-grained GitHub personal/app tokens.
	githubTokenPattern = regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b|\bgithub_pat_[A-Za-z0-9_]{20,}\b`)

	// awsAccessKeyPattern matches AWS static and temporary access key IDs.
	awsAccessKeyPrefixA = "AK" + "IA"
	awsAccessKeyPrefixB = "AS" + "IA"
	awsAccessKeyPattern = regexp.MustCompile(`\b(?:` + awsAccessKeyPrefixA + `|` + awsAccessKeyPrefixB + `)[0-9A-Z]{16}\b`)

	zqkNativeSecretPattern = regexp.MustCompile(`\b(?:zqk_ak_[A-Za-z0-9_-]+|zqkcred\.v1\.[A-Za-z0-9._~+/=-]+|(?:ZS|ZQK)-[A-Za-z0-9]{8,}(?:-[A-Za-z0-9]+)*)\b`)

	// dockerAuthJSONPattern matches DOCKER_AUTH_CONFIG JSON payloads or embedded base64 auth fields.
	dockerAuthEnvPattern   = regexp.MustCompile(`(?i)\b(DOCKER_AUTH_CONFIG\s*[=:]\s*)(\{[^\n]*\}|'[^']*'|"[^"]*"|\S+)`)
	dockerAuthFieldPattern = regexp.MustCompile(`(?i)("auth"\s*:\s*")([^"]+)(")`)

	// envSecretAssignPattern matches sensitive env/config assignments like GITHUB_TOKEN=xxx or password: xxx.
	envSecretAssignPattern = regexp.MustCompile(
		`(?i)\b(` +
			`GITHUB_TOKEN|GH_TOKEN|AWS_SECRET_ACCESS_KEY|AWS_SESSION_TOKEN|` +
			`API_KEY|API_SECRET|ACCESS_TOKEN|REFRESH_TOKEN|AUTH_TOKEN|SECRET_KEY|` +
			`CLIENT_SECRET|PRIVATE_KEY|PASSWORD|PASSWD|TOKEN` +
			`)(\s*[=:]\s*)("([^"\\]|\\.)*"|'([^'\\]|\\.)*'|\S+)`,
	)

	// jsonSecretFieldPattern matches JSON key/value pairs for sensitive field names.
	jsonSecretFieldPattern = regexp.MustCompile(
		`(?i)("` +
			`(?:github_token|gh_token|aws_secret_access_key|aws_session_token|` +
			`api_key|apikey|api_secret|access_token|refresh_token|auth_token|secret_key|` +
			`client_secret|private_key|password|passwd|secret|token|docker_auth_config)` +
			`"\s*:\s*")((?:[^"\\]|\\.)*)(")`,
	)
)

// sensitiveArgumentKeyFragments lists lowercase substrings identifying sensitive argument keys.
var sensitiveArgumentKeyFragments = []string{
	"password",
	"passwd",
	"secret",
	"token",
	"api_key",
	"apikey",
	"private_key",
	"docker_auth",
	"authorization",
	"credential",
}

// RedactCredentials scrubs known credential formats (bearer tokens, API keys, passwords,
// GITHUB_TOKEN, AWS_SECRET_ACCESS_KEY, DOCKER_AUTH_CONFIG, PEM private keys, basic-auth URLs)
// as well as any caller-supplied extraSecrets from input.
func RedactCredentials(input string, extraSecrets []string) string {
	if input == emptyValue {
		return emptyValue
	}
	out := input

	// Apply explicit caller-supplied secrets longest-first to avoid partial replacement artifacts.
	if len(extraSecrets) > 0 {
		sorted := make([]string, 0, len(extraSecrets))
		for _, s := range extraSecrets {
			if s != emptyValue {
				sorted = append(sorted, s)
			}
		}
		sort.SliceStable(sorted, func(i, j int) bool {
			return len(sorted[i]) > len(sorted[j])
		})
		for _, secret := range sorted {
			out = strings.ReplaceAll(out, secret, RedactedPlaceholder)
		}
	}

	out = pemPrivateKeyPattern.ReplaceAllString(out, RedactedPlaceholder)
	out = dockerAuthEnvPattern.ReplaceAllString(out, "${1}"+RedactedPlaceholder)
	out = dockerAuthFieldPattern.ReplaceAllString(out, "${1}"+RedactedPlaceholder+"${3}")
	out = jsonSecretFieldPattern.ReplaceAllString(out, "${1}"+RedactedPlaceholder+"${3}")
	out = envSecretAssignPattern.ReplaceAllString(out, "${1}${2}"+RedactedPlaceholder)
	out = bearerTokenPattern.ReplaceAllString(out, "${1}"+RedactedPlaceholder)
	out = urlBasicAuthPattern.ReplaceAllString(out, "${1}://${2}:"+RedactedPlaceholder+"@")
	out = githubTokenPattern.ReplaceAllString(out, RedactedPlaceholder)
	out = awsAccessKeyPattern.ReplaceAllString(out, RedactedPlaceholder)
	out = zqkNativeSecretPattern.ReplaceAllString(out, RedactedPlaceholder)

	return out
}

// RedactArguments returns a deep-copied, credential-scrubbed copy of args safe for audit logs.
func RedactArguments(args map[string]any, extraSecrets []string) map[string]any {
	if len(args) == 0 {
		return nil
	}
	out := make(map[string]any, len(args))
	for k, v := range args {
		if isSensitiveArgumentKey(k) {
			out[k] = RedactedPlaceholder
			continue
		}
		out[k] = redactArgumentValue(v, extraSecrets)
	}
	return out
}

func isSensitiveArgumentKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, frag := range sensitiveArgumentKeyFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

func redactArgumentValue(v any, extraSecrets []string) any {
	switch val := v.(type) {
	case string:
		return RedactCredentials(val, extraSecrets)
	case []string:
		cp := make([]string, len(val))
		for i, s := range val {
			cp[i] = RedactCredentials(s, extraSecrets)
		}
		return cp
	case []any:
		cp := make([]any, len(val))
		for i, item := range val {
			cp[i] = redactArgumentValue(item, extraSecrets)
		}
		return cp
	case map[string]any:
		return RedactArguments(val, extraSecrets)
	default:
		return v
	}
}

// BoundOutput caps input to at most maxBytes UTF-8 bytes. When maxBytes <= 0,
// DefaultMaxOutputBytes is used. The returned boolean reports whether truncation occurred.
func BoundOutput(input string, maxBytes int) (string, bool) {
	limit := maxBytes
	if limit <= 0 {
		limit = DefaultMaxOutputBytes
	}
	if len(input) <= limit {
		return input, false
	}
	if limit <= len(truncatedSuffix) {
		return truncateUTF8(input, limit), true
	}
	bodyLimit := limit - len(truncatedSuffix)
	return truncateUTF8(input, bodyLimit) + truncatedSuffix, true
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return emptyValue
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
