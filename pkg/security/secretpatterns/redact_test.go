package secretpatterns

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedactText_Comprehensive(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "", RedactText(""))

	awsKey := "AK" + "IA" + "1234567890ABCDEF"
	ghPat := "gh" + "p_" + "1234567890abcdefghijklmnopqrstuvwxyz"
	slackTok := "xo" + "xb-123456789012-123456789012-abcdefghijklmnopqrstuvwx"
	skKey := "sk-" + "proj-abcdefghijklmnopqrstuvwxyz123456"
	bearerTok := "synthetic-bearer-9988"
	basicCred := "dXNlcjpwYXNz"
	urlPass := "super-url-pass-77"
	queryTok := "query-secret-55"
	envSecret := "gh-env-secret-44"
	privKey := "-----BEGIN " + "OPENSSH " + "PRI" + "VATE KEY-----"

	cases := []struct {
		name   string
		input  string
		secret string
	}{
		{name: "aws", input: "export KEY=" + awsKey, secret: awsKey},
		{name: "gh_pat", input: "curl -u user:" + ghPat + " https://api.github.com", secret: ghPat},
		{name: "slack", input: "SLACK=" + slackTok, secret: slackTok},
		{name: "sk_key", input: "OPENAI_KEY=" + skKey, secret: skKey},
		{name: "private_key", input: privKey, secret: privKey},
		{name: "bearer", input: "Authorization: Bearer " + bearerTok, secret: bearerTok},
		{name: "basic", input: "Proxy-Authorization: Basic " + basicCred, secret: basicCred},
		{name: "x_api_key", input: "X-API-Key: header-secret-111", secret: "header-secret-111"},
		{name: "url_userinfo", input: "https://alice:" + urlPass + "@git.example.com/repo.git", secret: urlPass},
		{name: "basic_auth_flag", input: "curl -u alice:" + urlPass + " https://git.example.com", secret: urlPass},
		{name: "query_param", input: "https://example.com/cb?token=" + queryTok + "&ok=1", secret: queryTok},
		{name: "inline_kv", input: "GITHUB_TOKEN=" + envSecret + " git push", secret: envSecret},
		{name: "quoted_kv", input: `password: "my secret pass" && echo ok`, secret: "my secret pass"},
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

	// Non-secret text remains untouched.
	safe := `search "password" pkg/observer --session session_id=sess-123 author=alice`
	assert.Equal(t, safe, RedactText(safe))
}

func TestIsSensitiveKeyAndRedactMap(t *testing.T) {
	t.Parallel()

	assert.True(t, IsSensitiveKey("api_key"))
	assert.True(t, IsSensitiveKey("Authorization"))
	assert.True(t, IsSensitiveKey("auth"))
	assert.True(t, IsSensitiveKey("x-auth-token"))
	assert.False(t, IsSensitiveKey("session_id"))
	assert.False(t, IsSensitiveKey("author"))
	assert.False(t, IsSensitiveKey(""))

	require.Nil(t, RedactMap(nil))
	require.Nil(t, RedactStringMap(nil))

	secretVal := "secret-val-999"
	bearerVal := "bearer-val-888"
	in := map[string]any{
		"session_id": "sess-01",
		"author":     "bob",
		"api_key":    secretVal,
		"nested": map[string]any{
			"token": secretVal,
			"args":  []any{"--header", "Bearer " + bearerVal},
		},
		"tags": []string{"safe", "token=" + secretVal},
	}

	scrubbed := RedactMap(in)
	assert.Equal(t, "sess-01", scrubbed["session_id"])
	assert.Equal(t, "bob", scrubbed["author"])
	assert.Equal(t, RedactedValue, scrubbed["api_key"])

	nested, ok := scrubbed["nested"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, RedactedValue, nested["token"])
	args, ok := nested["args"].([]any)
	require.True(t, ok)
	assert.False(t, strings.Contains(args[1].(string), bearerVal))
	assert.Contains(t, args[1].(string), RedactedValue)

	tags, ok := scrubbed["tags"].([]string)
	require.True(t, ok)
	assert.Equal(t, "safe", tags[0])
	assert.NotContains(t, tags[1], secretVal)

	// Original input was not mutated.
	assert.Equal(t, secretVal, in["api_key"])
}
