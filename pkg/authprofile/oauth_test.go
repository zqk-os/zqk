package authprofile

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

func makeTestIDToken(t *testing.T, sub, email string) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	payloadBytes, err := json.Marshal(map[string]string{"sub": sub, "email": email})
	require.NoError(t, err)
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	return header + "." + payload + ".sig"
}

func TestLogin_PKCES256_And_NonSecretProfilesYAML(t *testing.T) {
	t.Parallel()

	const (
		expectedAccess  = "ya29.super-secret-access-token"
		expectedRefresh = "1//super-secret-refresh-token"
	)
	expectedIDToken := makeTestIDToken(t, "usr-12345", "alice@example.com")

	var capturedChallenge string
	var capturedMethod string
	var capturedCode string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "authorization_code", r.Form.Get("grant_type"))
			assert.Equal(t, capturedCode, r.Form.Get("code"))
			assert.Equal(t, "client-abc", r.Form.Get("client_id"))
			verifier := r.Form.Get("code_verifier")
			require.NotEmpty(t, verifier)
			assert.Equal(t, "S256", capturedMethod)
			assert.Equal(t, capturedChallenge, ComputeCodeChallengeS256(verifier))

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  expectedAccess,
				"refresh_token": expectedRefresh,
				"id_token":      expectedIDToken,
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
	var out bytes.Buffer

	res, err := Login(context.Background(), LoginOptions{
		Provider:     ProviderGoogle,
		ProfileName:  "work-google",
		ProfilesPath: profilesPath,
		Store:        memStore,
		Out:          &out,
		Overrides: ProviderOverrides{
			ClientID: "client-abc",
			AuthURL:  srv.URL + "/authorize",
			TokenURL: srv.URL + "/token",
			Scopes:   []string{"openid", "email"},
		},
		OpenBrowser: func(authURL string) error {
			u, err := url.Parse(authURL)
			require.NoError(t, err)
			q := u.Query()
			capturedChallenge = q.Get("code_challenge")
			capturedMethod = q.Get("code_challenge_method")
			state := q.Get("state")
			redirectURI := q.Get("redirect_uri")
			require.True(t, strings.HasPrefix(redirectURI, "http://127.0.0.1:"))

			capturedCode = "auth-code-xyz"
			cbURL := redirectURI + "?code=" + url.QueryEscape(capturedCode) + "&state=" + url.QueryEscape(state)
			resp, err := http.Get(cbURL) //nolint:gosec,noctx // test localhost callback
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			return nil
		},
	})
	require.NoError(t, err)
	assert.Equal(t, FlowPKCE, res.Flow)
	assert.Equal(t, "work-google", res.Profile.Name)
	assert.Equal(t, ProviderGoogle, res.Profile.Provider)
	assert.Equal(t, "usr-12345", res.Profile.Subject)
	assert.Equal(t, "alice@example.com", res.Profile.Email)
	assert.Equal(t, "zqk/global/auth/profile/work-google", res.KeychainKeyRef)

	// Verify tokens are in SecretStore.
	bundle, err := LoadTokenBundle(context.Background(), memStore, "work-google")
	require.NoError(t, err)
	assert.Equal(t, expectedAccess, bundle.AccessToken)
	assert.Equal(t, expectedRefresh, bundle.RefreshToken)
	assert.Equal(t, expectedIDToken, bundle.IDToken)

	// Verify profiles.yaml exists with 0600 perms and ZERO plaintext token leaks.
	info, err := os.Stat(profilesPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	rawYAML, err := fileutil.ReadFile(profilesPath)
	require.NoError(t, err)
	yamlStr := string(rawYAML)
	assert.NotContains(t, yamlStr, expectedAccess)
	assert.NotContains(t, yamlStr, expectedRefresh)
	assert.NotContains(t, yamlStr, expectedIDToken)
	assert.Contains(t, yamlStr, "keychain_key_ref: zqk/global/auth/profile/work-google")
	assert.Contains(t, yamlStr, "active: work-google")
}

func TestLogin_PKCE_StateMismatchRejected(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("token endpoint must not be called on state mismatch")
	}))
	defer srv.Close()

	memStore := secretstore.NewMemoryStore()
	profilesPath := filepath.Join(t.TempDir(), "profiles.yaml")

	_, err := Login(context.Background(), LoginOptions{
		Provider:     ProviderGitHub,
		ProfileName:  "gh-personal",
		ProfilesPath: profilesPath,
		Store:        memStore,
		Overrides: ProviderOverrides{
			ClientID: "gh-client",
			AuthURL:  srv.URL + "/authorize",
			TokenURL: srv.URL + "/token",
		},
		OpenBrowser: func(authURL string) error {
			u, err := url.Parse(authURL)
			require.NoError(t, err)
			redirectURI := u.Query().Get("redirect_uri")
			cbURL := redirectURI + "?code=some-code&state=tampered-state"
			resp, err := http.Get(cbURL) //nolint:gosec,noctx // test localhost callback
			require.NoError(t, err)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			return nil
		},
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrStateMismatch)

	keys, listErr := memStore.List(context.Background(), "")
	require.NoError(t, listErr)
	assert.Empty(t, keys)
	_, statErr := os.Stat(profilesPath)
	assert.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestLogin_DeviceFlow_Fallback_And_OIDCDiscovery(t *testing.T) {
	t.Parallel()

	var pollCount atomic.Int32
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"authorization_endpoint":        srvURL + "/auth",
				"token_endpoint":                srvURL + "/token",
				"device_authorization_endpoint": srvURL + "/device",
			})
		case "/device":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "sso-client", r.Form.Get("client_id"))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"device_code":               "dev-code-999",
				"user_code":                 "ABCD-1234",
				"verification_uri":          srvURL + "/verify",
				"verification_uri_complete": srvURL + "/verify?user_code=ABCD-1234",
				"expires_in":                30,
				"interval":                  1,
			})
		case "/token":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "urn:ietf:params:oauth:grant-type:device_code", r.Form.Get("grant_type"))
			assert.Equal(t, "dev-code-999", r.Form.Get("device_code"))
			n := pollCount.Add(1)
			if n == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error": "authorization_pending"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "sso-device-access-token",
				"refresh_token": "sso-device-refresh-token",
				"token_type":    "Bearer",
				"expires_in":    1800,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	srvURL = srv.URL
	defer srv.Close()

	memStore := secretstore.NewMemoryStore()
	profilesPath := filepath.Join(t.TempDir(), "profiles.yaml")
	var out bytes.Buffer

	// Test automatic headless SSH fallback (DeviceFlow=false, SSH_TTY set).
	res, err := Login(context.Background(), LoginOptions{
		Provider:     ProviderSSO,
		ProfileName:  "corp-sso",
		ProfilesPath: profilesPath,
		Store:        memStore,
		Out:          &out,
		Overrides: ProviderOverrides{
			ClientID: "sso-client",
			Issuer:   srv.URL,
		},
		LookupEnv: func(k string) (string, bool) {
			if k == "SSH_TTY" {
				return "/dev/pts/0", true
			}
			return "", false
		},
		Timeout: 15 * time.Second,
	})
	require.NoError(t, err)
	assert.Equal(t, FlowDeviceCode, res.Flow)
	assert.Contains(t, out.String(), "ABCD-1234")
	assert.GreaterOrEqual(t, pollCount.Load(), int32(2))

	bundle, err := LoadTokenBundle(context.Background(), memStore, "corp-sso")
	require.NoError(t, err)
	assert.Equal(t, "sso-device-access-token", bundle.AccessToken)
}

func TestValidationHelpers(t *testing.T) {
	t.Parallel()

	for _, valid := range []string{"google", "GitHub", "microsoft", "SSO"} {
		_, err := ParseProvider(valid)
		assert.NoError(t, err)
	}
	_, err := ParseProvider("okta-unknown")
	assert.ErrorIs(t, err, ErrInvalidProvider)

	assert.NoError(t, ValidateProfileName("work_prod-1.0"))
	assert.ErrorIs(t, ValidateProfileName(""), ErrInvalidProfileName)
	assert.ErrorIs(t, ValidateProfileName("../escape"), ErrInvalidProfileName)
	assert.ErrorIs(t, ValidateProfileName("bad/name"), ErrInvalidProfileName)
	assert.ErrorIs(t, ValidateProfileName("bad name"), ErrInvalidProfileName)
}
