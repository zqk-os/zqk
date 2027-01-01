package authprofile

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/secretstore"
	"github.com/zqk-os/zqk/pkg/strutil"
)

const (
	// FlowPKCE indicates Authorization Code flow with PKCE S256 on 127.0.0.1:0.
	FlowPKCE = "pkce_s256"

	// FlowDeviceCode indicates RFC 8628 Device Authorization Grant flow.
	FlowDeviceCode = "device_code"

	defaultAuthTimeout      = 2 * time.Minute
	defaultHTTPTimeout      = 15 * time.Second
	defaultDevicePollPeriod = 5 * time.Second
)

var (
	// ErrStateMismatch is returned when the OAuth callback state fails CSRF verification.
	ErrStateMismatch = errors.New("oauth state mismatch (possible CSRF)")

	// ErrMissingClientID is returned when no OAuth client ID is configured.
	ErrMissingClientID = errors.New("oauth client_id is required")

	// ErrMissingEndpoint is returned when a required OAuth endpoint is missing.
	ErrMissingEndpoint = errors.New("oauth endpoint is required")
)

// ProviderConfig holds resolved OAuth 2.0 / OIDC endpoints and defaults.
type ProviderConfig struct {
	Provider      Provider
	ClientID      string
	Issuer        string
	AuthURL       string
	TokenURL      string
	DeviceAuthURL string
	Scopes        []string
}

// ProviderOverrides allows callers/CLI flags/tests to override provider defaults.
type ProviderOverrides struct {
	ClientID      string
	Issuer        string
	AuthURL       string
	TokenURL      string
	DeviceAuthURL string
	Scopes        []string
}

// LoginOptions configures an OAuth 2.0 PKCE or Device Flow login.
type LoginOptions struct {
	Provider     Provider
	ProfileName  string
	Overrides    ProviderOverrides
	DeviceFlow   bool
	Timeout      time.Duration
	HTTPClient   *http.Client
	OpenBrowser  func(authURL string) error
	Out          io.Writer
	Store        secretstore.Store
	ProfilesPath string
	LookupEnv    func(string) (string, bool)
	GOOS         string
	Now          func() time.Time
}

// LoginResult summarizes a completed OAuth login without exposing secrets.
type LoginResult struct {
	Profile        Profile `json:"profile"`
	Flow           string  `json:"flow"`
	ProfilesPath   string  `json:"profiles_path"`
	KeychainKeyRef string  `json:"keychain_key_ref"`
}

// ResolveProviderConfig resolves endpoints, client ID, and scopes for a provider,
// applying environment variables, optional OIDC discovery, and explicit overrides.
func ResolveProviderConfig(ctx context.Context, provider Provider, overrides ProviderOverrides, httpClient *http.Client, lookupEnv func(string) (string, bool)) (ProviderConfig, error) {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}

	cfg := defaultProviderConfig(provider, lookupEnv)
	if v := strings.TrimSpace(overrides.Issuer); v != "" {
		cfg.Issuer = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(overrides.ClientID); v != "" {
		cfg.ClientID = v
	}
	if v := strings.TrimSpace(overrides.AuthURL); v != "" {
		cfg.AuthURL = v
	}
	if v := strings.TrimSpace(overrides.TokenURL); v != "" {
		cfg.TokenURL = v
	}
	if v := strings.TrimSpace(overrides.DeviceAuthURL); v != "" {
		cfg.DeviceAuthURL = v
	}
	if len(overrides.Scopes) > 0 {
		cfg.Scopes = normalizeScopes(overrides.Scopes)
	}

	// OIDC discovery when an issuer is configured and auth or token URL is missing.
	if cfg.Issuer != "" && (cfg.AuthURL == "" || cfg.TokenURL == "") {
		if err := applyOIDCDiscovery(ctx, httpClient, &cfg); err != nil {
			return ProviderConfig{}, err
		}
	}

	if err := strutil.ErrorOnBlank(cfg.ClientID, "%w for provider %q: pass --client-id or set ZQK_OAUTH_CLIENT_ID", ErrMissingClientID, provider); err != nil {
		return ProviderConfig{}, err
	}
	return cfg, nil
}

func defaultProviderConfig(provider Provider, lookupEnv func(string) (string, bool)) ProviderConfig {
	envOrGlobal := func(specific string) string {
		if v, ok := lookupEnv(specific); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		if v, ok := lookupEnv("ZQK_OAUTH_CLIENT_ID"); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
		return ""
	}

	switch provider {
	case ProviderGoogle:
		return ProviderConfig{ //nolint:gosec // G101: public OAuth2 endpoint URLs, not credentials
			Provider:      ProviderGoogle,
			ClientID:      envOrGlobal("ZQK_OAUTH_GOOGLE_CLIENT_ID"),
			Issuer:        "https://accounts.google.com",
			AuthURL:       "https://accounts.google.com/o/oauth2/v2/auth",
			TokenURL:      "https://oauth2.googleapis.com/token",
			DeviceAuthURL: "https://oauth2.googleapis.com/device/code",
			Scopes:        []string{"openid", "email", "profile"},
		}
	case ProviderGitHub:
		return ProviderConfig{ //nolint:gosec // G101: public OAuth2 endpoint URLs, not credentials
			Provider:      ProviderGitHub,
			ClientID:      envOrGlobal("ZQK_OAUTH_GITHUB_CLIENT_ID"),
			Issuer:        "https://github.com",
			AuthURL:       "https://github.com/login/oauth/authorize",
			TokenURL:      "https://github.com/login/oauth/access_token",
			DeviceAuthURL: "https://github.com/login/device/code",
			Scopes:        []string{"read:user", "user:email"},
		}
	case ProviderMicrosoft:
		return ProviderConfig{ //nolint:gosec // G101: public OAuth2 endpoint URLs, not credentials
			Provider:      ProviderMicrosoft,
			ClientID:      envOrGlobal("ZQK_OAUTH_MICROSOFT_CLIENT_ID"),
			Issuer:        "https://login.microsoftonline.com/common/v2.0",
			AuthURL:       "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
			TokenURL:      "https://login.microsoftonline.com/common/oauth2/v2.0/token",
			DeviceAuthURL: "https://login.microsoftonline.com/common/oauth2/v2.0/devicecode",
			Scopes:        []string{"openid", "email", "profile", "offline_access"},
		}
	case ProviderSSO:
		issuer, _ := lookupEnv("ZQK_OAUTH_SSO_ISSUER")
		return ProviderConfig{
			Provider: ProviderSSO,
			ClientID: envOrGlobal("ZQK_OAUTH_SSO_CLIENT_ID"),
			Issuer:   strings.TrimRight(strings.TrimSpace(issuer), "/"),
			Scopes:   []string{"openid", "email", "profile"},
		}
	default:
		return ProviderConfig{Provider: provider}
	}
}

type oidcDiscoveryDoc struct {
	AuthorizationEndpoint       string `json:"authorization_endpoint"`
	TokenEndpoint               string `json:"token_endpoint"`
	DeviceAuthorizationEndpoint string `json:"device_authorization_endpoint"`
}

func applyOIDCDiscovery(ctx context.Context, client *http.Client, cfg *ProviderConfig) error {
	discURL := strings.TrimRight(cfg.Issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discURL, nil)
	if err != nil {
		return fmt.Errorf("build OIDC discovery request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch OIDC discovery %s: %w", discURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("OIDC discovery %s returned HTTP %d", discURL, resp.StatusCode)
	}

	var doc oidcDiscoveryDoc
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
		return fmt.Errorf("decode OIDC discovery %s: %w", discURL, err)
	}
	if cfg.AuthURL == "" {
		cfg.AuthURL = doc.AuthorizationEndpoint
	}
	if cfg.TokenURL == "" {
		cfg.TokenURL = doc.TokenEndpoint
	}
	if cfg.DeviceAuthURL == "" {
		cfg.DeviceAuthURL = doc.DeviceAuthorizationEndpoint
	}
	return nil
}

// GenerateCodeVerifier returns a 43-character RFC 7636 PKCE code verifier.
func GenerateCodeVerifier() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate pkce code_verifier: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// ComputeCodeChallengeS256 returns the S256 PKCE code challenge for verifier.
func ComputeCodeChallengeS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// GenerateState returns a cryptographically random OAuth state parameter.
func GenerateState() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate oauth state: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// IsHeadlessEnv detects SSH or display-less environments where an interactive
// browser cannot be opened and RFC 8628 Device Flow should be preferred.
func IsHeadlessEnv(lookupEnv func(string) (string, bool), goos string) bool {
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if goos == "" {
		goos = runtime.GOOS
	}
	if v, ok := lookupEnv("SSH_CONNECTION"); ok && v != "" {
		return true
	}
	if v, ok := lookupEnv("SSH_TTY"); ok && v != "" {
		return true
	}
	if goos == "linux" {
		disp, hasDisp := lookupEnv("DISPLAY")
		way, hasWay := lookupEnv("WAYLAND_DISPLAY")
		if (!hasDisp || disp == "") && (!hasWay || way == "") {
			return true
		}
	}
	return false
}

// Login executes either the PKCE S256 localhost callback flow or the RFC 8628
// Device Authorization Grant fallback, persists tokens in SecretStore, and
// writes non-secret metadata to profiles.yaml.
func Login(ctx context.Context, opts LoginOptions) (*LoginResult, error) {
	provider, err := ParseProvider(string(opts.Provider))
	if err != nil {
		return nil, err
	}
	if err := ValidateProfileName(opts.ProfileName); err != nil {
		return nil, err
	}
	if opts.Store == nil {
		return nil, secretstore.ErrBackendUnavailable
	}

	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	lookupEnv := opts.LookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultAuthTimeout
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	profilesPath := opts.ProfilesPath
	if strings.TrimSpace(profilesPath) == "" {
		profilesPath, err = DefaultProfilesPath()
		if err != nil {
			return nil, err
		}
	}

	cfg, err := ResolveProviderConfig(ctx, provider, opts.Overrides, httpClient, lookupEnv)
	if err != nil {
		return nil, err
	}

	flowCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	useDevice := opts.DeviceFlow || (opts.OpenBrowser == nil && IsHeadlessEnv(lookupEnv, opts.GOOS) && cfg.DeviceAuthURL != "")
	var (
		bundle TokenBundle
		flow   string
	)
	if useDevice {
		flow = FlowDeviceCode
		bundle, err = runDeviceFlow(flowCtx, httpClient, cfg, opts.Out, nowFn)
	} else {
		flow = FlowPKCE
		bundle, err = runPKCEFlow(flowCtx, httpClient, cfg, opts.OpenBrowser, opts.Out, nowFn)
	}
	if err != nil {
		return nil, err
	}

	keyRef, err := SaveTokenBundle(ctx, opts.Store, opts.ProfileName, bundle)
	if err != nil {
		return nil, err
	}

	sub, email := extractIDTokenIdentity(bundle.IDToken)
	endpoint := cfg.TokenURL
	if endpoint == "" {
		endpoint = cfg.AuthURL
	}
	profile := Profile{
		Name:           opts.ProfileName,
		Provider:       provider,
		Issuer:         cfg.Issuer,
		Endpoint:       endpoint,
		ClientID:       cfg.ClientID,
		Scopes:         append([]string(nil), cfg.Scopes...),
		KeychainKeyRef: keyRef,
		Subject:        sub,
		Email:          email,
		ExpiresAt:      bundle.ExpiresAt,
		UpdatedAt:      nowFn().UTC(),
	}

	pStore, err := LoadProfiles(profilesPath)
	if err != nil {
		return nil, err
	}
	pStore.Profiles[opts.ProfileName] = profile
	pStore.Active = opts.ProfileName
	if err := SaveProfiles(profilesPath, pStore); err != nil {
		return nil, err
	}

	return &LoginResult{
		Profile:        profile,
		Flow:           flow,
		ProfilesPath:   profilesPath,
		KeychainKeyRef: keyRef,
	}, nil
}

func runPKCEFlow(
	ctx context.Context,
	client *http.Client,
	cfg ProviderConfig,
	openBrowser func(string) error,
	out io.Writer,
	nowFn func() time.Time,
) (TokenBundle, error) {
	if err := strutil.ErrorOnBlank(cfg.AuthURL, "%w: authorization_endpoint", ErrMissingEndpoint); err != nil {
		return TokenBundle{}, err
	}
	if err := strutil.ErrorOnBlank(cfg.TokenURL, "%w: token_endpoint", ErrMissingEndpoint); err != nil {
		return TokenBundle{}, err
	}

	verifier, err := GenerateCodeVerifier()
	if err != nil {
		return TokenBundle{}, err
	}
	challenge := ComputeCodeChallengeS256(verifier)
	expectedState, err := GenerateState()
	if err != nil {
		return TokenBundle{}, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return TokenBundle{}, fmt.Errorf("bind ephemeral localhost callback: %w", err)
	}
	defer func() { _ = ln.Close() }()

	redirectURI := fmt.Sprintf("http://%s/callback", ln.Addr().String())
	authURL, err := buildAuthorizationURL(cfg, redirectURI, expectedState, challenge)
	if err != nil {
		return TokenBundle{}, err
	}

	type callbackResult struct {
		code string
		err  error
	}
	resCh := make(chan callbackResult, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if errParam := q.Get("error"); errParam != "" {
			desc := q.Get("error_description")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "<html><body><h3>Authentication failed</h3><p>You may close this window.</p></body></html>")
			select {
			case resCh <- callbackResult{err: fmt.Errorf("oauth authorization error %q: %s", errParam, desc)}:
			default:
			}
			return
		}

		gotState := q.Get("state")
		if len(gotState) != len(expectedState) || subtle.ConstantTimeCompare([]byte(gotState), []byte(expectedState)) != 1 {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "<html><body><h3>Invalid OAuth state</h3></body></html>")
			select {
			case resCh <- callbackResult{err: ErrStateMismatch}:
			default:
			}
			return
		}

		code := q.Get("code")
		if code == "" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, "<html><body><h3>Missing authorization code</h3></body></html>")
			select {
			case resCh <- callbackResult{err: errors.New("oauth callback missing authorization code")}:
			default:
			}
			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "<html><body><h3>Authentication complete</h3><p>You may close this browser tab.</p></body></html>")
		select {
		case resCh <- callbackResult{code: code}:
		default:
		}
	})

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	goroutinelabels.NewGoroutine("authprofile-pkce-callback", "serve ephemeral localhost OAuth callback").
		WithLifecycleContext(ctx).
		StartSimple(func() {
			_ = srv.Serve(ln)
		})
	defer func() {
		shutCtx, shutCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer shutCancel()
		_ = srv.Shutdown(shutCtx)
	}()

	if openBrowser == nil {
		openBrowser = defaultOpenBrowser
	}
	if err := openBrowser(authURL); err != nil && out != nil {
		_, _ = fmt.Fprintf(out, "Open the following URL in your browser to authenticate:\n%s\n", authURL)
	}

	select {
	case <-ctx.Done():
		return TokenBundle{}, fmt.Errorf("oauth callback timed out or cancelled: %w", ctx.Err())
	case res := <-resCh:
		if res.err != nil {
			return TokenBundle{}, res.err
		}
		return exchangeAuthorizationCode(ctx, client, cfg, res.code, redirectURI, verifier, nowFn)
	}
}

func buildAuthorizationURL(cfg ProviderConfig, redirectURI, state, challenge string) (string, error) {
	u, err := url.Parse(cfg.AuthURL)
	if err != nil {
		return "", fmt.Errorf("invalid auth_url %q: %w", cfg.AuthURL, err)
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	if len(cfg.Scopes) > 0 {
		q.Set("scope", strings.Join(cfg.Scopes, " "))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

type tokenEndpointResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	IDToken          string `json:"id_token"`
	TokenType        string `json:"token_type"`
	ExpiresIn        int64  `json:"expires_in"`
	Scope            string `json:"scope"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func exchangeAuthorizationCode(
	ctx context.Context,
	client *http.Client,
	cfg ProviderConfig,
	code, redirectURI, verifier string,
	nowFn func() time.Time,
) (TokenBundle, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", cfg.ClientID)
	form.Set("code_verifier", verifier)

	tr, err := postTokenForm(ctx, client, cfg.TokenURL, form)
	if err != nil {
		return TokenBundle{}, err
	}
	if tr.Error != "" {
		return TokenBundle{}, fmt.Errorf("token exchange failed (%s): %s", tr.Error, tr.ErrorDescription)
	}
	if err := strutil.ErrorOnBlank(tr.AccessToken, "token endpoint returned empty access_token"); err != nil {
		return TokenBundle{}, err
	}
	return tokenBundleFromResponse(tr, nowFn), nil
}

type deviceAuthResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int64  `json:"expires_in"`
	Interval                int64  `json:"interval"`
	Error                   string `json:"error"`
	ErrorDescription        string `json:"error_description"`
}

func runDeviceFlow(
	ctx context.Context,
	client *http.Client,
	cfg ProviderConfig,
	out io.Writer,
	nowFn func() time.Time,
) (TokenBundle, error) {
	if err := strutil.ErrorOnBlank(cfg.DeviceAuthURL, "%w: device_authorization_endpoint", ErrMissingEndpoint); err != nil {
		return TokenBundle{}, err
	}
	if err := strutil.ErrorOnBlank(cfg.TokenURL, "%w: token_endpoint", ErrMissingEndpoint); err != nil {
		return TokenBundle{}, err
	}

	form := url.Values{}
	form.Set("client_id", cfg.ClientID)
	if len(cfg.Scopes) > 0 {
		form.Set("scope", strings.Join(cfg.Scopes, " "))
	}

	var dar deviceAuthResponse
	if _, err := postFormJSON(ctx, client, cfg.DeviceAuthURL, form, &dar); err != nil {
		return TokenBundle{}, fmt.Errorf("device authorization request failed: %w", err)
	}
	if dar.Error != "" {
		return TokenBundle{}, fmt.Errorf("device authorization failed (%s): %s", dar.Error, dar.ErrorDescription)
	}
	if dar.DeviceCode == "" || dar.UserCode == "" {
		return TokenBundle{}, errors.New("device authorization response missing device_code or user_code")
	}

	if out != nil {
		if dar.VerificationURIComplete != "" {
			_, _ = fmt.Fprintf(out, "To authenticate, open %s (or visit %s and enter code: %s)\n", dar.VerificationURIComplete, dar.VerificationURI, dar.UserCode)
		} else {
			_, _ = fmt.Fprintf(out, "To authenticate, visit %s and enter code: %s\n", dar.VerificationURI, dar.UserCode)
		}
	}

	interval := defaultDevicePollPeriod
	if dar.Interval > 0 {
		interval = time.Duration(dar.Interval) * time.Second
	}

	pollCtx := ctx
	var cancel context.CancelFunc
	if dar.ExpiresIn > 0 {
		pollCtx, cancel = context.WithTimeout(ctx, time.Duration(dar.ExpiresIn)*time.Second)
		defer cancel()
	}

	for {
		timer := time.NewTimer(interval)
		select {
		case <-pollCtx.Done():
			timer.Stop()
			return TokenBundle{}, fmt.Errorf("device authorization timed out or cancelled: %w", pollCtx.Err())
		case <-timer.C:
		}

		pollForm := url.Values{}
		pollForm.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
		pollForm.Set("device_code", dar.DeviceCode)
		pollForm.Set("client_id", cfg.ClientID)

		tr, err := postTokenForm(pollCtx, client, cfg.TokenURL, pollForm)
		if err != nil {
			return TokenBundle{}, err
		}
		switch tr.Error {
		case "":
			if err := strutil.ErrorOnBlank(tr.AccessToken, "token endpoint returned empty access_token"); err != nil {
				return TokenBundle{}, err
			}
			return tokenBundleFromResponse(tr, nowFn), nil
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
			continue
		default:
			return TokenBundle{}, fmt.Errorf("device token polling failed (%s): %s", tr.Error, tr.ErrorDescription)
		}
	}
}

func postFormJSON(ctx context.Context, client *http.Client, endpoint string, form url.Values, dst any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, fmt.Errorf("build form request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()

	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(dst); err != nil {
		return resp.StatusCode, fmt.Errorf("decode response (HTTP %d): %w", resp.StatusCode, err)
	}
	return resp.StatusCode, nil
}

func postTokenForm(ctx context.Context, client *http.Client, tokenURL string, form url.Values) (tokenEndpointResponse, error) {
	var tr tokenEndpointResponse
	statusCode, err := postFormJSON(ctx, client, tokenURL, form, &tr)
	if err != nil {
		return tokenEndpointResponse{}, fmt.Errorf("token request failed: %w", err)
	}
	if statusCode >= 400 && tr.Error == "" {
		return tokenEndpointResponse{}, fmt.Errorf("token endpoint returned HTTP %d", statusCode)
	}
	return tr, nil
}

func tokenBundleFromResponse(tr tokenEndpointResponse, nowFn func() time.Time) TokenBundle {
	var expiresAt time.Time
	if tr.ExpiresIn > 0 {
		expiresAt = nowFn().UTC().Add(time.Duration(tr.ExpiresIn) * time.Second)
	}
	return TokenBundle{
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		IDToken:      tr.IDToken,
		TokenType:    tr.TokenType,
		ExpiresAt:    expiresAt,
		Scope:        tr.Scope,
	}
}

func extractIDTokenIdentity(idToken string) (subject, email string) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 {
		return "", ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", ""
	}
	var claims struct {
		Sub   string `json:"sub"`
		Email string `json:"email"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", ""
	}
	return claims.Sub, claims.Email
}

func normalizeScopes(scopes []string) []string {
	var out []string
	for _, s := range scopes {
		for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

func defaultOpenBrowser(authURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", authURL) //nolint:gosec // G204: authURL is constructed from validated OAuth endpoint
	case "linux":
		cmd = exec.Command("xdg-open", authURL) //nolint:gosec // G204: authURL is constructed from validated OAuth endpoint
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", authURL) //nolint:gosec // G204: authURL is constructed from validated OAuth endpoint
	default:
		return fmt.Errorf("unsupported OS %q for browser launch", runtime.GOOS)
	}
	return cmd.Start()
}
