package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/cmd/zqk/app"
	"github.com/zqk-os/zqk/pkg/authprofile"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func TestAuthProfileLoginAndListCommands(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/token":
			require.NoError(t, r.ParseForm())
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "cli-test-access-token",
				"refresh_token": "cli-test-refresh-token",
				"token_type":    "Bearer",
				"expires_in":    3600,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	memStore := secretstore.NewMemoryStore()
	profilesPath := filepath.Join(t.TempDir(), ".zqk", "profiles.yaml")

	opts := app.ProfileAuthOptions{
		OpenStore: func() (secretstore.Store, error) {
			return memStore, nil
		},
		ProfilesPath: func() (string, error) {
			return profilesPath, nil
		},
		OpenBrowser: func(authURL string) error {
			u, err := url.Parse(authURL)
			require.NoError(t, err)
			q := u.Query()
			cb := q.Get("redirect_uri") + "?code=cli-code&state=" + url.QueryEscape(q.Get("state"))
			resp, err := http.Get(cb) //nolint:gosec,noctx // test localhost callback
			require.NoError(t, err)
			_ = resp.Body.Close()
			return nil
		},
	}

	loginCmd := app.NewLoginCmdWithProfileOptions(opts)
	var loginOut bytes.Buffer
	loginCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &loginOut))
	loginCmd.SetOut(&loginOut)
	loginCmd.SetErr(&loginOut)
	loginCmd.SetArgs([]string{
		"--provider", "github",
		"--profile", "gh-work",
		"--client-id", "gh-cid",
		"--auth-url", srv.URL + "/authorize",
		"--token-url", srv.URL + "/token",
		"--scopes", "read:user,user:email",
	})
	require.NoError(t, loginCmd.Execute())
	assert.Contains(t, loginOut.String(), `Authenticated profile "gh-work"`)
	assert.NotContains(t, loginOut.String(), "cli-test-access-token")

	// Verify SecretStore received the token and profiles.yaml did not.
	bundle, err := authprofile.LoadTokenBundle(context.Background(), memStore, "gh-work")
	require.NoError(t, err)
	assert.Equal(t, "cli-test-access-token", bundle.AccessToken)

	rawYAML, err := fileutil.ReadFile(profilesPath)
	require.NoError(t, err)
	assert.NotContains(t, string(rawYAML), "cli-test-access-token")

	// List profiles via `auth profiles -f json`.
	profilesCmd := app.NewAuthProfilesCmdWithOptions(opts)
	var listOut bytes.Buffer
	profilesCmd.SetContext(pkgctx.WithCommandOutputWriter(context.Background(), &listOut))
	profilesCmd.SetOut(&listOut)
	profilesCmd.SetErr(&listOut)
	profilesCmd.SetArgs([]string{"-f", "json"})
	require.NoError(t, profilesCmd.Execute())

	var parsed authprofile.ProfileStore
	require.NoError(t, json.Unmarshal(listOut.Bytes(), &parsed))
	assert.Equal(t, "gh-work", parsed.Active)
	require.Contains(t, parsed.Profiles, "gh-work")
	assert.Equal(t, authprofile.ProviderGitHub, parsed.Profiles["gh-work"].Provider)
}

func TestAuthProfileLogin_ProfileWithoutProviderFails(t *testing.T) {
	t.Parallel()

	loginCmd := app.NewLoginCmdWithProfileOptions(app.ProfileAuthOptions{
		OpenStore: func() (secretstore.Store, error) {
			return secretstore.NewMemoryStore(), nil
		},
		ProfilesPath: func() (string, error) {
			return filepath.Join(t.TempDir(), "profiles.yaml"), nil
		},
	})
	var buf bytes.Buffer
	loginCmd.SetOut(&buf)
	loginCmd.SetErr(&buf)
	loginCmd.SetArgs([]string{"--profile", "only-profile"})
	err := loginCmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--provider is required")
}
