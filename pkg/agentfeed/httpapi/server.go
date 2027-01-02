// Package httpapi exposes a private (node-local) HTTP surface for agent_feed I/O
// so operators and swarm peers can steer/ack/pending without an IDE.
package httpapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge"
	"github.com/zqk-os/zqk/pkg/agentfeed/bridge/notify"
	pkgctx "github.com/zqk-os/zqk/pkg/context"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/goroutinelabels"
	"github.com/zqk-os/zqk/pkg/logging"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/objects"
	"github.com/zqk-os/zqk/pkg/pki"
	"github.com/zqk-os/zqk/pkg/utils/fileutil"
)

const (
	pathHealth                        = "/v1/health"
	pathFeedSteer                     = "/v1/feed/steer"
	pathFeedAck                       = "/v1/feed/ack"
	pathFeedPending                   = "/v1/feed/pending"
	pathFeedWake                      = "/v1/feed/wake"
	pathFeedStream                    = "/v1/feed/stream"
	pathBridgePrefix                  = "/v1/bridge/"
	pathBridgeActionsPrefix           = "/v1/bridge/actions/"
	pathBridgeStatus                  = "/v1/bridge/status"
	pathBridgeDLQ                     = "/v1/bridge/dlq"
	pathBridgeCommandsAudit           = "/v1/bridge/commands/audit"
	pathBridgeMetrics                 = "/v1/bridge/metrics"
	pathOpenAPI                       = "/v1/openapi.json"
	defaultAgentID                    = "http_api"
	maxBodyBytes                      = 1 << 20 // 1 MiB
	readHeaderTimeout                 = 5 * time.Second
	openAPISummaryBridgeCommandsAudit = "Inspect recent redacted bridge slash-command audit entries"
	openAPIDescBridgeAuditLimit       = "Maximum audit entries to return (default 20, max 100)"
	openAPIPathBridgeActions          = "/v1/bridge/actions/{channel}"
	openAPISummaryBridgeActions       = "Handle signed interactive approval callbacks from messaging bridges"
	openAPIDescBridgeActionsChannel   = "Interactive bridge channel (slack, teams, discord)"
)

// Config binds a private feed API to a project root.
type Config struct {
	ProjectRoot string
	// ListenAddr is host:port (default loopback). Prefer 127.0.0.1 for private API.
	ListenAddr string
	// Token when non-empty requires Authorization: Bearer <token>.
	Token string
	// TokenAgentID optionally binds Token to a specific agent_id seat.
	// When empty and AllowArbitraryAgentID is false, Token is bound to defaultAgentID ("http_api").
	TokenAgentID string
	// AllowArbitraryAgentID permits Token to act as any valid agent_id (admin/operator/test use only).
	AllowArbitraryAgentID bool
	// TokenIdentities maps per-seat bearer tokens to their bound TokenIdentity.
	TokenIdentities map[string]TokenIdentity
	// AllowedSenders restricts receiver-side sender stamps when non-empty.
	AllowedSenders []string
	// AllowedEventTypes restricts receiver-side event_type stamps when non-empty.
	AllowedEventTypes []string
	// MaxPayloadBytes bounds request body size (default 1 MiB).
	MaxPayloadBytes int64
	// RateLimitPerMinute bounds requests per client/token per minute (default 120).
	RateLimitPerMinute int
	// RateLimitBurst bounds burst capacity (default 40).
	RateLimitBurst int
	// DisableRateLimit disables rate limiting (tests only).
	DisableRateLimit bool
	// AllowedHosts restricts accepted HTTP Host headers on non-loopback listeners.
	AllowedHosts []string
	// TLSCertFile and TLSKeyFile when non-empty enable HTTPS/TLS.
	TLSCertFile string
	TLSKeyFile  string
	// ProjectCACertFile optionally overrides .zqk/pki/ca.crt for internode mTLS client-cert verification.
	ProjectCACertFile string
	// ProjectCACRLFile optionally overrides .zqk/pki/revoked.json with an explicit JSON revocation list or X.509 CRL file.
	ProjectCACRLFile string
	// EnableProjectCAMTLS enables Project CA mTLS client-cert verification using .zqk/pki/ca.crt
	// (or ProjectCACertFile when set).
	EnableProjectCAMTLS bool
	// RequireClientCert requires a verified mTLS client certificate on every authenticated request
	// (disables bearer-token fallback when true).
	RequireClientCert bool
	// ExpectedProjectID optionally enforces that verified agent certificates carry a matching project_id claim.
	ExpectedProjectID string
	// ExpectedAccountID optionally enforces that verified agent certificates carry a matching account_id claim.
	ExpectedAccountID string
	// ExpectedPersonaRef optionally enforces that verified agent certificates carry a matching persona_ref claim.
	ExpectedPersonaRef string
	// RequiredRoles optionally enforces that verified agent certificates carry at least one matching role claim.
	RequiredRoles []string
	// SessionVerifier optionally verifies that the SES-* session bound to a client certificate
	// is active and not revoked/expired.
	SessionVerifier mcp.SessionVerifier
	// StorageProvider optionally provides Knowledge Kernel object reads for live SES-* session verification
	// when SessionVerifier is nil.
	StorageProvider mcp.StorageProvider
	// MCPTCPAddr is the MCP daemon TCP address for live interrupt probes
	// (CRIT-COMMS-003). Empty uses mcp.DefaultDaemonTCP.
	MCPTCPAddr string
	// SkipMCPProbe disables MCP ActionRequired / subscriber probes (unit tests).
	SkipMCPProbe bool
	// StreamPollInterval controls SSE live tail polling cadence (default 250ms).
	StreamPollInterval time.Duration
	// StreamKeepaliveInterval controls SSE keepalive comment cadence (default 15s).
	StreamKeepaliveInterval time.Duration
	// Logger for MCP probe diagnostics; optional.
	Logger logging.Logger
	// BridgeSecurity when non-nil enforces fail-closed cryptographic HMAC signature
	// verification and explicit sender allowlist resolution on /v1/bridge/{channel}.
	BridgeSecurity *bridge.SecurityGate
	// EgressRouter optionally enables outbound bridge reply dispatch.
	EgressRouter *bridge.EgressRouter
	// AlertRouter optionally enables proactive outbound alert routing.
	AlertRouter *notify.AlertRouter
	// ThreadStore optionally enables bidirectional thread correlation across
	// bridge ingress and outbound egress replies.
	ThreadStore bridge.ThreadStore
	// BridgeReplyHook optionally computes an outbound EgressMessage to dispatch via
	// EgressRouter after a bridge ingress event is accepted onto agent_feed.
	BridgeReplyHook func(ctx context.Context, msg bridge.IngressMessage, binding bridge.IdentityBinding, eventID string) *bridge.EgressMessage
	// BridgeEgressTimeout bounds outbound bridge egress dispatch (default 10s).
	BridgeEgressTimeout time.Duration
	// CommandDispatcher optionally enables vendor-neutral slash-command parsing,
	// fail-closed RBAC/replay enforcement, and audit inspection on /v1/bridge/{channel}.
	CommandDispatcher *bridge.CommandDispatcher
	// ActionRouter optionally enables vendor-neutral interactive approval callbacks
	// on POST /v1/bridge/actions/{channel}.
	ActionRouter *bridge.ActionRouter
	// ActionParsers optionally overrides the default Slack/Teams/Discord interactive
	// action parser registry used by POST /v1/bridge/actions/{channel}.
	ActionParsers *bridge.ActionParserRegistry
}

// ServerOption configures optional Server capabilities during construction.
type ServerOption func(*Server)

// WithCommandDispatcher configures the vendor-neutral bridge CommandDispatcher
// for slash-command ingress dispatch and audit inspection.
func WithCommandDispatcher(d *bridge.CommandDispatcher) ServerOption {
	return func(s *Server) {
		if s != nil {
			s.cfg.CommandDispatcher = d
		}
	}
}

// WithActionRouter configures the vendor-neutral bridge ActionRouter
// for interactive approval callback routing on /v1/bridge/actions/{channel}.
func WithActionRouter(r *bridge.ActionRouter) ServerOption {
	return func(s *Server) {
		if s != nil {
			s.cfg.ActionRouter = r
		}
	}
}

// Server is a long-lived HTTP listener for feed operations.
type Server struct {
	cfg                Config
	mux                *http.ServeMux
	server             *http.Server
	limiter            *rateLimiter
	explicitListenPort string
	projectCAPool      *x509.CertPool
}

// New builds a Server with routes registered (not listening yet).
func New(cfg Config, opts ...ServerOption) (*Server, error) {
	cfg.ProjectRoot = strings.TrimSpace(cfg.ProjectRoot)
	if cfg.ProjectRoot == "" {
		return nil, errfmt.Errorf("httpapi: project root required")
	}
	cfg.ListenAddr = strings.TrimSpace(cfg.ListenAddr)
	var explicitPort string
	if cfg.ListenAddr != "" {
		if _, p, err := splitHostPortStrict(cfg.ListenAddr); err == nil && p != "" && p != "0" {
			explicitPort = p
		}
	}
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = "127.0.0.1:8787"
	}
	isLoopback := mcp.IsLoopbackAddr(cfg.ListenAddr)
	hasTLS := strings.TrimSpace(cfg.TLSCertFile) != "" && strings.TrimSpace(cfg.TLSKeyFile) != ""
	hasToken := strings.TrimSpace(cfg.Token) != ""
	if !hasToken {
		for tok := range cfg.TokenIdentities {
			if strings.TrimSpace(tok) != "" {
				hasToken = true
				break
			}
		}
	}
	caPool, hasMTLS, err := loadHTTPAPIProjectCAPool(cfg)
	if err != nil {
		return nil, err
	}
	if crlPath := strings.TrimSpace(cfg.ProjectCACRLFile); crlPath != "" {
		if !hasMTLS {
			return nil, errfmt.Errorf("httpapi: ProjectCACRLFile requires Project CA mTLS to be enabled")
		}
		if _, err := pki.LoadProjectRevocations(crlPath); err != nil {
			return nil, errfmt.Errorf("httpapi: load project CRL %q: %w", crlPath, err)
		}
	}
	hasAuth := hasToken || hasMTLS
	if !hasAuth {
		return nil, errfmt.Errorf("httpapi: bearer token or Project CA mTLS required; refusing to start an unauthenticated feed server")
	}
	if !isLoopback && (!hasTLS || !hasAuth) {
		return nil, errfmt.Errorf("refusing to bind unauthenticated plain HTTP feed server to non-loopback address %q; both TLS and token authentication are required for network exposure (CRIT-CEF-R2-SEC-FEED-AUTH / F-SEC-005)", cfg.ListenAddr)
	}
	var rl *rateLimiter
	if !cfg.DisableRateLimit {
		rl = newRateLimiter(cfg.RateLimitPerMinute, cfg.RateLimitBurst)
	}
	s := &Server{cfg: cfg, mux: http.NewServeMux(), limiter: rl, explicitListenPort: explicitPort, projectCAPool: caPool}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.mux.HandleFunc(pathHealth, s.handleHealth)
	s.mux.HandleFunc(pathOpenAPI, s.handleOpenAPI)
	s.mux.HandleFunc(pathFeedSteer, s.withAuth(s.handleSteer))
	s.mux.HandleFunc(pathFeedAck, s.withAuth(s.handleAck))
	s.mux.HandleFunc(pathFeedPending, s.withAuth(s.handlePending))
	s.mux.HandleFunc(pathFeedWake, s.withAuth(s.handleWake))
	s.mux.HandleFunc(pathWebChat, s.withAuth(s.handleWebChat))
	s.mux.HandleFunc(pathFeedStream, s.withAuth(s.handleFeedStream))
	s.mux.HandleFunc(pathBridgeStatus, s.withAuth(s.handleBridgeStatus))
	s.mux.HandleFunc(pathBridgeDLQ, s.withAuth(s.handleBridgeDLQ))
	s.mux.HandleFunc(pathBridgeCommandsAudit, s.withAuth(s.handleBridgeCommandsAudit))
	s.mux.HandleFunc(pathBridgeActionsPrefix, s.handleBridgeAction)
	s.mux.HandleFunc(pathBridgeMetrics, s.withAuth(s.handleBridgeMetrics))
	if s.cfg.BridgeSecurity != nil {
		s.mux.HandleFunc(pathBridgePrefix, s.handleBridgeIngress)
	} else {
		s.mux.HandleFunc(pathBridgePrefix, s.withAuth(s.handleBridgeIngress))
	}
	var tlsCfg *tls.Config
	if s.projectCAPool != nil {
		clientAuth := tls.RequireAndVerifyClientCert
		if hasToken && !cfg.RequireClientCert {
			clientAuth = tls.VerifyClientCertIfGiven
		}
		tlsCfg = &tls.Config{
			MinVersion: tls.VersionTLS13,
			ClientCAs:  s.projectCAPool,
			ClientAuth: clientAuth,
		}
	}
	s.server = &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           s.mux,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	return s, nil
}

// HTTPServer returns the internal http.Server instance.
func (s *Server) HTTPServer() *http.Server { return s.server }

// Handler returns the HTTP handler (for tests).
func (s *Server) Handler() http.Handler { return s.mux }

// EgressRouter returns the configured outbound bridge EgressRouter, if any.
func (s *Server) EgressRouter() *bridge.EgressRouter {
	if s == nil {
		return nil
	}
	return s.cfg.EgressRouter
}

// CommandDispatcher returns the configured bridge CommandDispatcher, if any.
func (s *Server) CommandDispatcher() *bridge.CommandDispatcher {
	if s == nil {
		return nil
	}
	return s.cfg.CommandDispatcher
}

// ActionRouter returns the configured bridge ActionRouter, if any.
func (s *Server) ActionRouter() *bridge.ActionRouter {
	if s == nil {
		return nil
	}
	return s.cfg.ActionRouter
}

// ThreadStore returns the configured bridge ThreadStore, if any.
func (s *Server) ThreadStore() bridge.ThreadStore {
	if s == nil {
		return nil
	}
	return s.cfg.ThreadStore
}

// AlertRouter returns the configured proactive bridge AlertRouter, if any.
func (s *Server) AlertRouter() *notify.AlertRouter {
	if s == nil {
		return nil
	}
	return s.cfg.AlertRouter
}

// ListenAndServe runs until ctx is cancelled or the listener fails.
func (s *Server) ListenAndServe(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.ListenAddr)
	if err != nil {
		return errfmt.Newf("httpapi listen %s", s.cfg.ListenAddr).Wrap(err)
	}
	errCh := make(chan error, 1)
	goroutinelabels.NewGoroutine("feed_httpapi_serve", "agent_feed private HTTP Serve").
		StartSimple(func() {
			if strings.TrimSpace(s.cfg.TLSCertFile) != "" && strings.TrimSpace(s.cfg.TLSKeyFile) != "" {
				errCh <- s.server.ServeTLS(ln, s.cfg.TLSCertFile, s.cfg.TLSKeyFile)
			} else {
				errCh <- s.server.Serve(ln)
			}
		})
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if shutErr := s.server.Shutdown(shutdownCtx); shutErr != nil {
			logging.LogSwallowedError(shutErr)
		}
		err := <-errCh
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	case err := <-errCh:
		if err == http.ErrServerClosed {
			return nil
		}
		return err
	}
}

type httpAuthVerifiedKey struct{}

func (s *Server) withAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.limiter != nil && !s.limiter.allow(clientRateLimitKey(r)) {
			w.Header().Set("Retry-After", "1")
			writeErr(w, http.StatusTooManyRequests, "rate limit exceeded")
			return
		}
		if err := s.validateCSRFAndHeaders(r); err != nil {
			status := http.StatusForbidden
			if strings.Contains(err.Error(), "Content-Type") {
				status = http.StatusUnsupportedMediaType
			}
			writeErr(w, status, err.Error())
			return
		}
		if s.projectCAPool != nil {
			if r.TLS != nil && (len(r.TLS.VerifiedChains) > 0 || len(r.TLS.PeerCertificates) > 0) {
				claims, id, authErr := s.authenticateMTLSRequest(r)
				if authErr != nil {
					status := http.StatusUnauthorized
					var statusErr *httpAuthStatusError
					if errors.As(authErr, &statusErr) {
						status = statusErr.code
					}
					writeErr(w, status, authErr.Error())
					return
				}
				ctx := context.WithValue(r.Context(), httpAuthVerifiedKey{}, true)
				ctx = context.WithValue(ctx, httpAuthIdentityKey{}, id)
				ctx = context.WithValue(ctx, httpMTLSClaimsKey{}, claims)
				next(w, r.WithContext(ctx))
				return
			}
			if s.cfg.RequireClientCert || !s.hasConfiguredTokens() {
				writeErr(w, http.StatusUnauthorized, "unauthorized: verified mTLS client certificate required")
				return
			}
		}
		if !s.hasConfiguredTokens() {
			writeErr(w, http.StatusUnauthorized, "unauthorized: bearer token required")
			return
		}
		id, _, ok := s.authenticateBearerToken(r.Header.Get("Authorization"))
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		ctx := context.WithValue(r.Context(), httpAuthVerifiedKey{}, true)
		ctx = context.WithValue(ctx, httpAuthIdentityKey{}, id)
		next(w, r.WithContext(ctx))
	}
}

func loadHTTPAPIProjectCAPool(cfg Config) (*x509.CertPool, bool, error) {
	caPath := strings.TrimSpace(cfg.ProjectCACertFile)
	if !cfg.EnableProjectCAMTLS && caPath == "" {
		return nil, false, nil
	}
	if caPath != "" {
		certPEM, err := fileutil.ReadFile(caPath)
		if err != nil {
			return nil, false, errfmt.Errorf("httpapi: read project CA certificate %q: %w", caPath, err)
		}
		block, rest := pem.Decode(certPEM)
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, false, errfmt.Errorf("httpapi: invalid PEM block in project CA %q (trailing bytes=%d)", caPath, len(rest))
		}
		caCert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, false, errfmt.Errorf("httpapi: parse project CA certificate %q: %w", caPath, err)
		}
		if !caCert.IsCA {
			return nil, false, errfmt.Errorf("httpapi: certificate in %q is not a CA", caPath)
		}
		pool := x509.NewCertPool()
		pool.AddCert(caCert)
		return pool, true, nil
	}
	_, pool, err := pki.LoadProjectCA(cfg.ProjectRoot)
	if err != nil {
		return nil, false, errfmt.Errorf("httpapi: load project CA: %w", err)
	}
	return pool, true, nil
}

func (s *Server) authenticateMTLSRequest(r *http.Request) (pki.AgentCertClaims, TokenIdentity, error) {
	if r == nil || r.TLS == nil || !r.TLS.HandshakeComplete ||
		len(r.TLS.VerifiedChains) == 0 || len(r.TLS.VerifiedChains[0]) == 0 || r.TLS.VerifiedChains[0][0] == nil {
		return pki.AgentCertClaims{}, TokenIdentity{}, errfmt.Errorf("unauthorized: no verified mTLS client certificate")
	}
	leaf := r.TLS.VerifiedChains[0][0]
	claims, err := pki.VerifyAgentCert(leaf, s.projectCAPool, time.Now().UTC())
	if err != nil {
		return pki.AgentCertClaims{}, TokenIdentity{}, errfmt.Errorf("unauthorized: invalid mTLS agent certificate: %v", err)
	}
	if expectedProj := strings.TrimSpace(s.cfg.ExpectedProjectID); expectedProj != "" && claims.ProjectID != expectedProj {
		return pki.AgentCertClaims{}, TokenIdentity{}, errfmt.Errorf("unauthorized: mTLS certificate project_id %q does not match expected %q", claims.ProjectID, expectedProj)
	}
	if expectedAcc := strings.TrimSpace(s.cfg.ExpectedAccountID); expectedAcc != "" && claims.AccountID != expectedAcc {
		return pki.AgentCertClaims{}, TokenIdentity{}, errfmt.Errorf("unauthorized: mTLS certificate account_id %q does not match expected %q", claims.AccountID, expectedAcc)
	}
	if expectedPersona := strings.TrimSpace(s.cfg.ExpectedPersonaRef); expectedPersona != "" && claims.PersonaRef != expectedPersona {
		return pki.AgentCertClaims{}, TokenIdentity{}, errfmt.Errorf("unauthorized: mTLS certificate persona_ref %q does not match expected %q", claims.PersonaRef, expectedPersona)
	}
	if len(s.cfg.RequiredRoles) > 0 && !hasAnyRequiredRole(claims.Roles, s.cfg.RequiredRoles) {
		return pki.AgentCertClaims{}, TokenIdentity{}, &httpAuthStatusError{
			code: http.StatusForbidden,
			msg:  "forbidden: mTLS certificate lacks required role",
		}
	}
	var serialStr string
	if leaf.SerialNumber != nil {
		serialStr = leaf.SerialNumber.String()
	}
	revoked, revErr := pki.IsCertRevokedWithCRL(s.cfg.ProjectRoot, s.cfg.ProjectCACRLFile, claims.SessionID, serialStr)
	if revErr != nil {
		return pki.AgentCertClaims{}, TokenIdentity{}, errfmt.Errorf("unauthorized: mTLS revocation check failed: %v", revErr)
	}
	if revoked {
		return pki.AgentCertClaims{}, TokenIdentity{}, errfmt.Errorf("unauthorized: mTLS certificate or session %q is revoked", claims.SessionID)
	}
	if s.cfg.SessionVerifier != nil {
		if err := s.cfg.SessionVerifier.VerifySession(r.Context(), claims.SessionID, claims.AccountID); err != nil {
			return pki.AgentCertClaims{}, TokenIdentity{}, errfmt.Errorf("unauthorized: mTLS session verification failed: %v", err)
		}
	} else if s.cfg.StorageProvider != nil {
		sessionObj, err := s.cfg.StorageProvider.Read(r.Context(), pkgctx.NewSystemSecurityContext(), claims.SessionID)
		if err != nil {
			return pki.AgentCertClaims{}, TokenIdentity{}, errfmt.Errorf("unauthorized: mTLS session %q lookup failed: %v", claims.SessionID, err)
		}
		if err := mcp.ValidateKernelSessionObject(sessionObj, claims.AccountID, time.Now().UTC()); err != nil {
			return pki.AgentCertClaims{}, TokenIdentity{}, errfmt.Errorf("unauthorized: mTLS session %q rejected: %v", claims.SessionID, err)
		}
	}
	agentID := strings.TrimSpace(claims.SeatID)
	if agentID == "" {
		agentID = strings.TrimSpace(claims.AccountID)
	}
	return claims, TokenIdentity{AgentID: agentID}, nil
}

func parseBearerToken(header string) (string, bool) {
	trimmed := strings.TrimSpace(header)
	scheme, token, hasSep := strings.Cut(trimmed, " ")
	if !hasSep || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", false
	}
	return token, true
}

func isHTTPAuthVerified(r *http.Request) bool {
	if r == nil {
		return false
	}
	verified, _ := r.Context().Value(httpAuthVerifiedKey{}).(bool)
	return verified
}

func (s *Server) validateCSRFAndHeaders(r *http.Request) error {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		if err := validateStrictOrigin(origin, s.cfg.ListenAddr, s.cfg.AllowedHosts); err != nil {
			return err
		}
	}
	if err := s.validateHostHeader(r.Host); err != nil {
		return err
	}
	if r.Method == http.MethodPost {
		ct := strings.TrimSpace(r.Header.Get("Content-Type"))
		if ct != "" {
			mediaType, _, err := mime.ParseMediaType(ct)
			if err != nil || !strings.EqualFold(mediaType, "application/json") {
				return errfmt.Errorf("unsupported Content-Type %q: application/json required", ct)
			}
		} else if strings.TrimSpace(s.cfg.Token) != "" || len(s.cfg.TokenIdentities) > 0 {
			// Require explicit application/json when authenticated (blocks simple CORS form/text POSTs).
			// Allow missing Content-Type only when Authorization header is absent so unauthenticated callers still receive 401.
			if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
				return errfmt.Errorf("unsupported Content-Type: application/json required")
			}
		}
	}
	return nil
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		objects.FieldKeyStatus: objects.ObjectStatusPass,
		"time":                 time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	spec := map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{
			objects.FieldKeyTitle:       "ZQK Agent Feed API",
			objects.FieldKeyVersion:     "1.0.0",
			objects.FieldKeyDescription: "Private node-local HTTP API for ZQK Agent Feed steer, ack, pending, and wake I/O.",
		},
		"paths": map[string]any{
			"/v1/health": map[string]any{
				"get": map[string]any{objects.FieldKeySummary: "Health check"},
			},
			"/v1/feed/steer": map[string]any{
				"post": map[string]any{objects.FieldKeySummary: "Append steering event"},
			},
			"/v1/feed/ack": map[string]any{
				"post": map[string]any{objects.FieldKeySummary: "Acknowledge event delivery"},
			},
			"/v1/feed/pending": map[string]any{
				"get": map[string]any{objects.FieldKeySummary: "Get unacknowledged inbox events"},
			},
			"/v1/feed/wake": map[string]any{
				"post": map[string]any{objects.FieldKeySummary: "Trigger peer wake interrupt"},
			},
			"/v1/feed/stream": map[string]any{
				"get": map[string]any{
					objects.FieldKeySummary: "Stream live agent_feed events via Server-Sent Events (SSE); every event carries a resumable SSE id",
					"parameters": []map[string]any{
						{"name": "since", "in": "query", "required": false, "description": "Resume cursor (SSE id; the Last-Event-ID header is used when absent). Replays events strictly after it; an unknown cursor or one older than the replay window yields an SSE gap event first"},
						{"name": "limit", "in": "query", "required": false, "description": "Maximum backlog events to replay (default " + strconv.Itoa(StreamReplayDefaultLimit) + " without a cursor, " + strconv.Itoa(StreamReplayMaxLimit) + " with one; capped at " + strconv.Itoa(StreamReplayMaxLimit) + "; 0 for live only)"},
					},
				},
			},
			"/v1/bridge/{channel}": map[string]any{
				"post": map[string]any{
					objects.FieldKeySummary: "Ingest external messaging webhook payload onto agent_feed",
					"parameters": []map[string]any{
						{"name": "channel", "in": "path", "required": true, "description": "Registered bridge channel (slack, teams, telegram, signal, sms, generic)"},
					},
				},
			},
			pathBridgeStatus: map[string]any{
				"get": map[string]any{
					objects.FieldKeySummary: "Get read-only bridge adapter configuration and DLQ depth telemetry",
				},
			},
			pathBridgeDLQ: map[string]any{
				"get": map[string]any{
					objects.FieldKeySummary: "List redacted bridge dead-letter queue entries",
					"parameters": []map[string]any{
						{"name": fieldKeyChannel, "in": "query", "required": false, "description": "Optional bridge channel filter"},
						{"name": queryParamLimit, "in": "query", "required": false, "description": "Maximum entries to return (default 50, max 200)"},
					},
				},
			},
			pathBridgeCommandsAudit: map[string]any{
				"get": map[string]any{
					objects.FieldKeySummary: openAPISummaryBridgeCommandsAudit,
					"parameters": []map[string]any{
						{"name": queryParamLimit, "in": "query", "required": false, "description": openAPIDescBridgeAuditLimit},
					},
				},
			},
			openAPIPathBridgeActions: map[string]any{
				"post": map[string]any{
					objects.FieldKeySummary: openAPISummaryBridgeActions,
					"parameters": []map[string]any{
						{"name": fieldKeyChannel, "in": "path", "required": true, "description": openAPIDescBridgeActionsChannel},
					},
				},
			},
			pathBridgeMetrics: map[string]any{
				"get": map[string]any{
					objects.FieldKeySummary: "Get credential-redacted per-channel bridge delivery metrics and optional recent delivery receipts",
					"parameters": []map[string]any{
						{"name": queryParamReceiptsLimit, "in": "query", "required": false, "description": "Optional maximum number of recent redacted delivery receipts to include (1..200)"},
					},
				},
			},
		},
	}
	writeJSON(w, http.StatusOK, spec)
}

type steerRequest struct {
	Message      string `json:"message"`
	AgentID      string `json:"agent_id"`
	ToAgentID    string `json:"to_agent_id"`
	FeedID       string `json:"feed_id"`
	NoAck        bool   `json:"no_ack"`
	AwaitPeerAck bool   `json:"await_peer_ack"`
}

func validateSafeField(name, val string) error {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return nil
	}
	if strings.Contains(trimmed, "..") || strings.Contains(trimmed, "/") || strings.Contains(trimmed, "\\") {
		return errfmt.Errorf("invalid %s: path traversal sequences and separators are prohibited", name)
	}
	if strings.HasPrefix(trimmed, "-") {
		return errfmt.Errorf("invalid %s: flag-like prefix is prohibited", name)
	}
	return nil
}

func validateAgentPair(w http.ResponseWriter, agentID, toAgentID string) bool {
	if err := validateSafeField("agent_id", agentID); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	if err := agentfeed.ValidateCallerAgentID(agentID); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	if err := validateSafeField("to_agent_id", toAgentID); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func (s *Server) decodePostJSONWithAgentPair(w http.ResponseWriter, r *http.Request, dst any, rawAgentID, rawToAgentID *string) bool {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST required")
		return false
	}
	if err := decodeJSONWithLimit(r, dst, s.maxPayloadBytes()); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, errPayloadTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		writeErr(w, code, err.Error())
		return false
	}
	return validateAgentPair(w, *rawAgentID, *rawToAgentID)
}

func normalizeAgentAndMessage(w http.ResponseWriter, rawAgentID, rawToAgentID, rawMessage string) (agentID, toAgentID, msg string, ok bool) {
	msg = strings.TrimSpace(rawMessage)
	if msg == "" {
		writeErr(w, http.StatusBadRequest, "message is required")
		return "", "", "", false
	}
	agentID = strings.TrimSpace(rawAgentID)
	if agentID == "" {
		agentID = defaultAgentID
	}
	return agentID, strings.TrimSpace(rawToAgentID), msg, true
}

func (s *Server) resolveAndAuthorizeMeshPost(w http.ResponseWriter, r *http.Request, rawAgentID, rawToAgentID, rawMessage string) (agentID, toAgentID, msg string, ok bool) {
	boundAgentID, status, errMsg := s.resolveRequestAgentID(r, rawAgentID)
	if status != 0 {
		writeErr(w, status, errMsg)
		return "", "", "", false
	}
	agentID, toAgentID, msg, ok = normalizeAgentAndMessage(w, boundAgentID, rawToAgentID, rawMessage)
	if !ok {
		return "", "", "", false
	}
	if err := s.checkReceiverAllowList(agentfeed.FeedSenderHTTPAPI, agentfeed.FeedEventTypeMeshStatus); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return "", "", "", false
	}
	return agentID, toAgentID, msg, true
}

func (s *Server) handleSteer(w http.ResponseWriter, r *http.Request) {
	var req steerRequest
	if !s.decodePostJSONWithAgentPair(w, r, &req, &req.AgentID, &req.ToAgentID) {
		return
	}
	if err := validateSafeField("feed_id", req.FeedID); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	agentID, toAgentID, msg, ok := s.resolveAndAuthorizeMeshPost(w, r, req.AgentID, req.ToAgentID, req.Message)
	if !ok {
		return
	}
	// POL-AGENT-ORCH-HOURGLASS-001: directed without await_peer_ack is forbidden.
	if err := agentfeed.EnforceDirectedHourglass(toAgentID, req.AwaitPeerAck); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := agentfeed.ValidateExpectedFeedID(s.cfg.ProjectRoot, req.FeedID); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	res, out, err := s.appendMeshStatusWithResponse(msg, agentID, toAgentID, !req.NoAck)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if want := strings.TrimSpace(req.FeedID); want != "" && res.FeedID != "" && want != res.FeedID {
		writeErr(w, http.StatusConflict, "lite feed_id does not match feed_id")
		return
	}
	if req.AwaitPeerAck {
		aw, aerr := agentfeed.RegisterPeerAckAwait(s.cfg.ProjectRoot, agentfeed.PeerAckAwaitInput{
			EventID:     res.EventID,
			FromAgentID: agentID,
			ToAgentID:   toAgentID,
			Action:      agentfeed.AwaitActionWake,
			WakeMessage: agentfeed.PeerAckPasteStub(res.EventID),
		})
		if aerr != nil {
			writeErr(w, http.StatusBadRequest, aerr.Error())
			return
		}
		out[agentfeed.JSONFieldPeerAckAwaitID] = aw.ID
		out[agentfeed.JSONFieldAwaitPeerAck] = true
	}
	// HTTP steer must match CLI: WakePeer + MCP ActionRequired evidence.
	s.attachPeerWake(r.Context(), out, msg, agentID, toAgentID, res)
	writeJSON(w, http.StatusOK, out)
}

type ackRequest struct {
	InReplyTo  string `json:"in_reply_to"`
	AgentID    string `json:"agent_id"`
	PersonaRef string `json:"persona_ref"`
	Summary    string `json:"summary"`
}

func (s *Server) handleAck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req ackRequest
	if err := decodeJSONWithLimit(r, &req, s.maxPayloadBytes()); err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, errPayloadTooLarge) {
			code = http.StatusRequestEntityTooLarge
		}
		writeErr(w, code, err.Error())
		return
	}
	if err := validateSafeField("in_reply_to", req.InReplyTo); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateSafeField("persona_ref", req.PersonaRef); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	inReplyTo := strings.TrimSpace(req.InReplyTo)
	personaRef := strings.TrimSpace(req.PersonaRef)
	if inReplyTo == "" || personaRef == "" {
		writeErr(w, http.StatusBadRequest, "in_reply_to, agent_id, and persona_ref are required")
		return
	}
	agentID, status, errMsg := s.resolveRequestAgentID(r, req.AgentID)
	if status != 0 {
		writeErr(w, status, errMsg)
		return
	}
	if agentID == "" {
		writeErr(w, http.StatusBadRequest, "in_reply_to, agent_id, and persona_ref are required")
		return
	}
	var pStatus int
	var pErrMsg string
	personaRef, pStatus, pErrMsg = resolveRequestPersonaRef(r, personaRef)
	if pStatus != 0 {
		writeErr(w, pStatus, pErrMsg)
		return
	}
	if err := s.checkReceiverAllowList(agentfeed.FeedSenderPeerAck, agentfeed.FeedEventTypePeerAck); err != nil {
		writeErr(w, http.StatusForbidden, err.Error())
		return
	}
	res, err := agentfeed.AppendPeerAck(s.cfg.ProjectRoot, agentID, personaRef, inReplyTo, req.Summary)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	completed := res.AwaitsCompleted
	out := map[string]any{
		objects.FieldKeyStatus:       objects.ObjectStatusSuccess,
		agentfeed.JSONFieldEventID:   res.EventID,
		agentfeed.JSONFieldEventPath: res.EventPath,
		agentfeed.JSONFieldInReplyTo: inReplyTo,
		agentfeed.JSONFieldAgentID:   agentID,
		objects.FieldKeyPersonaRef:   personaRef,
		objects.FieldKeyEventType:    agentfeed.FeedEventTypePeerAck,
	}
	if len(completed) > 0 {
		ids := make([]string, 0, len(completed))
		for _, a := range completed {
			ids = append(ids, a.ID)
		}
		out[agentfeed.JSONFieldAwaitsCompleted] = ids
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePending(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	q := r.URL.Query()
	rawAgentID := strings.TrimSpace(q.Get(agentfeed.JSONFieldAgentID))
	if rawAgentID == "" {
		writeErr(w, http.StatusBadRequest, "agent_id query param is required")
		return
	}
	if persona := strings.TrimSpace(q.Get(objects.FieldKeyPersonaRef)); persona != "" {
		if err := validateSafeField("persona_ref", persona); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	limit := 50
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeErr(w, http.StatusBadRequest, "limit must be a non-negative integer")
			return
		}
		limit = n
	}
	agentID, status, errMsg := s.resolveRequestAgentID(r, rawAgentID)
	if status != 0 {
		writeErr(w, status, errMsg)
		return
	}
	personaRef, pStatus, pErrMsg := resolveRequestPersonaRef(r, strings.TrimSpace(q.Get(objects.FieldKeyPersonaRef)))
	if pStatus != 0 {
		writeErr(w, pStatus, pErrMsg)
		return
	}
	snap, err := agentfeed.LoadCorrespondence(s.cfg.ProjectRoot, agentfeed.Seat{
		AgentID:    agentID,
		PersonaRef: personaRef,
	}, limit)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		objects.FieldKeyStatus:          objects.ObjectStatusSuccess,
		agentfeed.JSONFieldPersonaID:    snap.PersonaID,
		agentfeed.JSONFieldAgentID:      snap.AgentID,
		agentfeed.JSONFieldInboxUnacked: snap.InboxUnacked,
		agentfeed.JSONFieldOutboxAwait:  snap.OutboxAwaitingPeerAck,
		objects.FieldKeyNextActionHint:  snap.NextActionHint,
		agentfeed.JSONFieldSkipReason:   snap.SkipReason,
	})
}

type wakeRequest struct {
	AgentID   string `json:"agent_id"`
	ToAgentID string `json:"to_agent_id"`
	Message   string `json:"message"`
}

func (s *Server) appendMeshStatusWithResponse(message, agentID, toAgentID string, selfACK bool) (agentfeed.AppendEventResult, map[string]any, error) {
	res, err := agentfeed.AppendEvent(agentfeed.AppendEventInput{
		ProjectRoot: s.cfg.ProjectRoot,
		Message:     message,
		AgentID:     agentID,
		ToAgentID:   toAgentID,
		Sender:      agentfeed.FeedSenderHTTPAPI,
		EventType:   agentfeed.FeedEventTypeMeshStatus,
		SelfACK:     selfACK,
	})
	if err != nil {
		return agentfeed.AppendEventResult{}, nil, err
	}
	out := map[string]any{
		objects.FieldKeyStatus:       objects.ObjectStatusSuccess,
		agentfeed.JSONFieldEventID:   res.EventID,
		agentfeed.JSONFieldFeedID:    res.FeedID,
		agentfeed.JSONFieldEventPath: res.EventPath,
		objects.FieldKeyDeliveryMode: res.DeliveryMode,
		agentfeed.JSONFieldAgentID:   agentID,
		agentfeed.JSONFieldSender:    agentfeed.FeedSenderHTTPAPI,
	}
	return res, out, nil
}

func (s *Server) handleWake(w http.ResponseWriter, r *http.Request) {
	var req wakeRequest
	if !s.decodePostJSONWithAgentPair(w, r, &req, &req.AgentID, &req.ToAgentID) {
		return
	}
	agentID, toAgentID, msg, ok := s.resolveAndAuthorizeMeshPost(w, r, req.AgentID, req.ToAgentID, req.Message)
	if !ok {
		return
	}
	res, out, err := s.appendMeshStatusWithResponse(msg, agentID, toAgentID, true)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// Name said "wake" but previously only appended — must invoke membrane.
	s.attachPeerWake(r.Context(), out, msg, agentID, toAgentID, res)
	writeJSON(w, http.StatusOK, out)
}

// attachPeerWake runs the seat membrane wake (and MCP live interrupt for notify)
// into out.
func (s *Server) attachPeerWake(ctx context.Context, out map[string]any, message, agentID, toAgentID string, res agentfeed.AppendEventResult) {
	if !agentfeed.ShouldWakePeer(res.DeliveryMode) {
		return
	}
	wakeOpts := agentfeed.WakePeerOptions{
		ProjectRoot:  s.cfg.ProjectRoot,
		Message:      message,
		InReplyTo:    res.EventID,
		FromAgentID:  agentID,
		DeliveryMode: res.DeliveryMode,
		ToAgentID:    toAgentID,
	}
	if !s.cfg.SkipMCPProbe {
		probe := mcp.ProbeFeedSteerMCPWake(ctx, s.cfg.MCPTCPAddr, message, agentID, res.EventID, s.cfg.Logger)
		wakeOpts.MCPIPCDelivered = probe.IPCDelivered
		wakeOpts.MCPSubscribersProbed = probe.SubscribersProbed
		wakeOpts.MCPSubscriberCount = probe.SubscriberCount
		if probe.SubscribersProbed {
			out["mcp_subscribers"] = probe.SubscriberCount
		}
	}
	wake := agentfeed.WakePeerOpts(ctx, wakeOpts)
	out["peer_wake"] = wake
	if wake.Transport != "" {
		out["peer_wake_transport"] = wake.Transport
	}
	if unrepaired, reason, detail := agentfeed.IsUnrepairedWake(wake); unrepaired {
		out["peer_wake_unrepaired"] = agentfeed.AlertUnrepairedWakeForProject(s.cfg.ProjectRoot, res.EventID, detail, reason)
	}
}

func decodeJSONWithLimit(r *http.Request, dst any, maxBytes int64) error {
	defer r.Body.Close()
	if maxBytes <= 0 {
		maxBytes = maxBodyBytes
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		return errfmt.Newf("json body").Wrap(err)
	}
	if int64(len(data)) > maxBytes {
		return errPayloadTooLarge
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errfmt.Newf("json body").Wrap(err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		logging.LogSwallowedError(err)
	}
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{objects.FieldKeyStatus: objects.ObjectStatusError, agentfeed.JSONFieldError: msg})
}
