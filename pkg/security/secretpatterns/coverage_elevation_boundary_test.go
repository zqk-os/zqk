package secretpatterns

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildSyntheticSecrets() map[string]string {
	return map[string]string{
		"aws":          strings.Join([]string{"AK", "IA", strings.Repeat("A", 16)}, ""),
		"gh_pat":       strings.Join([]string{"gh", "p_", strings.Repeat("b", 36)}, ""),
		"gh_oauth":     strings.Join([]string{"gh", "o_", strings.Repeat("c", 36)}, ""),
		"gh_fg":        strings.Join([]string{"git", "hub_pat_", strings.Repeat("d", 82)}, ""),
		"slack_tok":    strings.Join([]string{"xo", "xp-111111111111-222222222222-", strings.Repeat("e", 24)}, ""),
		"slack_hook":   strings.Join([]string{"https://", "hooks.slack.com/services/", "T999/B888/xyz789"}, ""),
		"priv_key":     strings.Join([]string{"-----BEGIN ", "EC ", "PRI", "VATE KEY-----"}, ""),
		"provider_key": strings.Join([]string{"s", "k-ant-api03-", strings.Repeat("f", 24)}, ""),
		"zqk_ak":       strings.Join([]string{"zqk_", "ak_", strings.Repeat("g", 16)}, ""),
		"zqk_cred":     strings.Join([]string{"zqk", "cred.v1.", strings.Repeat("h", 16)}, ""),
		"zqk_token":    strings.Join([]string{"Z", "QK-", "ABCDEF1234", "-9999"}, ""),
	}
}

func TestRedactStringMap_BoundaryAndImmutability(t *testing.T) {
	t.Parallel()

	assert.Nil(t, RedactStringMap(nil))

	empty := RedactStringMap(map[string]string{})
	require.NotNil(t, empty)
	assert.Empty(t, empty)

	secrets := buildSyntheticSecrets()
	input := map[string]string{
		"api_key":        "raw-api-key-val",
		"Authorization":  "Bearer top-secret",
		"auth":           "direct-auth-val",
		"webhook_secret": "whsec-12345",
		"private-key":    "pem-body",
		"signing_salt":   "salt-val",
		"cookie":         "sid=abc",
		"note":           "leaked=" + secrets["aws"] + " and " + secrets["zqk_ak"],
		"safe_label":     "build-42",
	}

	got := RedactStringMap(input)
	require.Len(t, got, len(input))
	for _, k := range []string{"api_key", "Authorization", "auth", "webhook_secret", "private-key", "signing_salt", "cookie"} {
		assert.Equal(t, RedactedValue, got[k], "sensitive key %q should be redacted", k)
	}
	assert.NotContains(t, got["note"], secrets["aws"])
	assert.NotContains(t, got["note"], secrets["zqk_ak"])
	assert.Contains(t, got["note"], RedactedValue)
	assert.Equal(t, "build-42", got["safe_label"])

	// Verify caller map was not mutated.
	assert.Equal(t, "raw-api-key-val", input["api_key"])
	assert.Contains(t, input["note"], secrets["aws"])
}

func TestRedactValue_AllSupportedTypesAndPassthrough(t *testing.T) {
	t.Parallel()

	secrets := buildSyntheticSecrets()
	type customPayload struct {
		Count int
		Label string
	}
	payload := customPayload{Count: 7, Label: "opaque"}

	strMap := map[string]string{
		"token":    "hidden-tok",
		"endpoint": "https://user:pass99@host.example.com/path",
		"clean":    "ok",
	}
	var nilStrMap map[string]string

	gotStrMap, ok := RedactValue(strMap).(map[string]string)
	require.True(t, ok)
	assert.Equal(t, RedactedValue, gotStrMap["token"])
	assert.NotContains(t, gotStrMap["endpoint"], "pass99")
	assert.Equal(t, "ok", gotStrMap["clean"])
	assert.Nil(t, RedactValue(nilStrMap))

	nested := RedactValue([]any{
		secrets["gh_oauth"],
		strMap,
		[]string{"clean", secrets["zqk_cred"]},
		42,
		true,
		3.14,
		nil,
		payload,
	})
	items, ok := nested.([]any)
	require.True(t, ok)
	require.Len(t, items, 8)
	assert.Equal(t, RedactedValue, items[0])
	assert.Equal(t, RedactedValue, items[1].(map[string]string)["token"])
	assert.Equal(t, []string{"clean", RedactedValue}, items[2])
	assert.Equal(t, 42, items[3])
	assert.Equal(t, true, items[4])
	assert.Equal(t, 3.14, items[5])
	assert.Nil(t, items[6])
	assert.Equal(t, payload, items[7])
}

func TestRedactText_AdditionalCredentialCategories(t *testing.T) {
	t.Parallel()

	secrets := buildSyntheticSecrets()
	cases := []struct {
		name   string
		input  string
		secret string
	}{
		{name: "gh_oauth", input: "tok=" + secrets["gh_oauth"], secret: secrets["gh_oauth"]},
		{name: "gh_fine_grained", input: "tok=" + secrets["gh_fg"], secret: secrets["gh_fg"]},
		{name: "slack_webhook", input: "hook=" + secrets["slack_hook"], secret: secrets["slack_hook"]},
		{name: "provider_key", input: "key " + secrets["provider_key"], secret: secrets["provider_key"]},
		{name: "zqk_ak", input: "use " + secrets["zqk_ak"], secret: secrets["zqk_ak"]},
		{name: "zqk_cred", input: "cred " + secrets["zqk_cred"], secret: secrets["zqk_cred"]},
		{name: "zqk_token", input: "id " + secrets["zqk_token"], secret: secrets["zqk_token"]},
		{name: "telegram_bot", input: "https://api.telegram.org/bot123456:SyntheticBotSecret_9/getMe", secret: "123456:SyntheticBotSecret_9"},
		{name: "generic_webhook", input: "https://chat.example.com/api/webhooks/112233/super-secret-hook", secret: "super-secret-hook"},
		{name: "token_scheme", input: "Header Token synthetic-token-4455", secret: "synthetic-token-4455"},
		{name: "x_auth_token", input: "X-Auth-Token: header-tok-9911", secret: "header-tok-9911"},
		{name: "user_flag_eq", input: "curl --user=alice:flagpass99 https://example.com", secret: "flagpass99"},
		{name: "user_flag_quoted", input: `curl -u "bob:quotedpass88" https://example.com`, secret: "quotedpass88"},
		{name: "single_quoted_kv", input: "signing_secret='single quoted val' done", secret: "single quoted val"},
		{name: "query_sig", input: "https://example.com/hook?ok=1&signature=sigval777&mode=fast", secret: "sigval777"},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := RedactText(tc.input)
			assert.NotContains(t, got, tc.secret)
			assert.Contains(t, got, RedactedValue)
		})
	}
}

func TestRedactCredentialPatterns_DirectInvocation(t *testing.T) {
	t.Parallel()

	patterns := CredentialTextPatterns{
		URLUserInfo:     regexp.MustCompile(`(https://)([^/@]+)@`),
		WebhookPath:     regexp.MustCompile(`(https://[^/]+/webhooks)/[^\s]+`),
		TelegramBotPath: regexp.MustCompile(`(/bot)\d+:[A-Za-z0-9]+`),
		QuerySecret:     regexp.MustCompile(`(\?sig=)[^&\s]+`),
		AuthScheme:      regexp.MustCompile(`\b(Bearer)\s+[A-Za-z0-9]+`),
	}

	raw := "https://u:p@h.test https://h.test/webhooks/sec1 /bot99:abc123 https://h.test/x?sig=s99 Bearer tok55"
	got := RedactCredentialPatterns(raw, patterns)
	for _, leaked := range []string{"u:p", "sec1", "99:abc123", "s99", "tok55"} {
		assert.NotContains(t, got, leaked)
	}
	assert.Equal(t, 5, strings.Count(got, RedactedValue))
}

func TestIsSensitiveKeyAndContainsFragment_Boundaries(t *testing.T) {
	t.Parallel()

	assert.False(t, IsSensitiveKey("   \t  "))
	assert.True(t, IsSensitiveKey("  AUTH  "))
	assert.True(t, IsSensitiveKey("OAuth_Refresh"))
	assert.True(t, IsSensitiveKey("X-Cookie-Header"))
	assert.True(t, IsSensitiveKey("client_credential"))
	assert.False(t, IsSensitiveKey("author_name"))
	assert.False(t, IsSensitiveKey("display_title"))

	assert.False(t, ContainsSensitiveKeyFragment("secret", nil))
	assert.False(t, ContainsSensitiveKeyFragment("clean_field", []string{"token", "secret"}))
	assert.True(t, ContainsSensitiveKeyFragment("my_token_id", []string{"secret", "token"}))
}

func TestDetectDetectAllRedactAndAllRegexes_Boundaries(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", Redact(""))
	assert.Equal(t, "*", Redact("a"))
	assert.Equal(t, "********", Redact("abcdefgh"))
	assert.Equal(t, "abcd*fghi", Redact("abcdefghi"))

	nineRunes := "αβγδεζηθι"
	gotUTF8 := Redact(nineRunes)
	assert.True(t, utf8.ValidString(gotUTF8))
	assert.Equal(t, "αβγδ*ζηθι", gotUTF8)

	secrets := buildSyntheticSecrets()
	multi := strings.Join([]string{
		secrets["aws"],
		secrets["aws"],
		secrets["gh_pat"],
		secrets["priv_key"],
		secrets["slack_tok"],
	}, "\n")

	firstMatches := Detect(multi)
	allMatches := DetectAll(multi)
	assert.Len(t, firstMatches, 4)
	assert.Len(t, allMatches, 5)
	assert.Contains(t, firstMatches, secrets["aws"])
	assert.Contains(t, firstMatches, secrets["gh_pat"])
	assert.Contains(t, firstMatches, secrets["priv_key"])
	assert.Contains(t, firstMatches, secrets["slack_tok"])

	// Mutating returned AllRegexes slice must not affect subsequent calls.
	regs := AllRegexes()
	require.NotEmpty(t, regs)
	regs[0] = nil
	regsAgain := AllRegexes()
	require.Len(t, regsAgain, len(Definitions))
	assert.NotNil(t, regsAgain[0])
}
