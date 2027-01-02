package httpapi

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zqk-os/zqk/pkg/agentfeed"
	"github.com/zqk-os/zqk/pkg/errfmt"
	"github.com/zqk-os/zqk/pkg/mcp"
	"github.com/zqk-os/zqk/pkg/pki"
)

const (
	defaultRateLimitPerMinute = 120
	defaultRateLimitBurst     = 40
	maxRateLimiterBuckets     = 4096
)

// TokenIdentity binds a bearer token to an authenticated agent seat or privileged role.
type TokenIdentity struct {
	AgentID    string
	Privileged bool
}

type httpAuthIdentityKey struct{}
type httpMTLSClaimsKey struct{}

type httpAuthStatusError struct {
	code int
	msg  string
}

func (e *httpAuthStatusError) Error() string {
	return e.msg
}

func hasAnyRequiredRole(have, required []string) bool {
	if len(required) == 0 {
		return true
	}
	haveSet := make(map[string]struct{}, len(have))
	for _, r := range have {
		if trimmed := strings.ToLower(strings.TrimSpace(r)); trimmed != "" {
			haveSet[trimmed] = struct{}{}
		}
	}
	for _, req := range required {
		if trimmed := strings.ToLower(strings.TrimSpace(req)); trimmed != "" {
			if _, ok := haveSet[trimmed]; ok {
				return true
			}
		}
	}
	return false
}

func resolveRequestPersonaRef(r *http.Request, requestedPersonaRef string) (string, int, string) {
	requested := strings.TrimSpace(requestedPersonaRef)
	if claims, ok := RequestMTLSClaims(r); ok {
		bound := strings.TrimSpace(claims.PersonaRef)
		if bound != "" {
			if requested == "" {
				return bound, 0, ""
			}
			if !strings.EqualFold(requested, bound) {
				return "", http.StatusForbidden, fmt.Sprintf("forbidden: mTLS certificate is bound to persona_ref %q and cannot act as %q", bound, requested)
			}
		}
	}
	return requested, 0, ""
}

var errPayloadTooLarge = errors.New("request payload exceeds maximum allowed size")

// RequestMTLSClaims returns the verified Project CA agent certificate claims attached to r, if any.
func RequestMTLSClaims(r *http.Request) (pki.AgentCertClaims, bool) {
	if r == nil {
		return pki.AgentCertClaims{}, false
	}
	claims, ok := r.Context().Value(httpMTLSClaimsKey{}).(pki.AgentCertClaims)
	return claims, ok
}

func httpAuthIdentity(r *http.Request) (TokenIdentity, bool) {
	if r == nil {
		return TokenIdentity{}, false
	}
	id, ok := r.Context().Value(httpAuthIdentityKey{}).(TokenIdentity)
	return id, ok
}

func (s *Server) hasConfiguredTokens() bool {
	if strings.TrimSpace(s.cfg.Token) != "" {
		return true
	}
	for tok := range s.cfg.TokenIdentities {
		if strings.TrimSpace(tok) != "" {
			return true
		}
	}
	return false
}

func (s *Server) authenticateBearerToken(rawHeader string) (TokenIdentity, string, bool) {
	got, ok := parseBearerToken(rawHeader)
	if !ok {
		return TokenIdentity{}, "", false
	}
	var matched TokenIdentity
	var matchedTok string
	found := false

	if rootTok := strings.TrimSpace(s.cfg.Token); rootTok != "" {
		if subtle.ConstantTimeCompare([]byte(got), []byte(rootTok)) == 1 {
			agentID := strings.TrimSpace(s.cfg.TokenAgentID)
			if agentID == "" {
				agentID = defaultAgentID
			}
			matched = TokenIdentity{
				AgentID:    agentID,
				Privileged: s.cfg.AllowArbitraryAgentID,
			}
			matchedTok = rootTok
			found = true
		}
	}
	for tok, id := range s.cfg.TokenIdentities {
		trimmedTok := strings.TrimSpace(tok)
		if trimmedTok == "" {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(trimmedTok)) == 1 {
			if strings.TrimSpace(id.AgentID) == "" && !id.Privileged {
				id.AgentID = defaultAgentID
			}
			matched = id
			matchedTok = trimmedTok
			found = true
		}
	}
	if !found {
		return TokenIdentity{}, "", false
	}
	return matched, matchedTok, true
}

func (s *Server) resolveRequestAgentID(r *http.Request, requestedAgentID string) (string, int, string) {
	requested := strings.TrimSpace(requestedAgentID)
	if err := validateSafeField(agentfeed.JSONFieldAgentID, requested); err != nil {
		return "", http.StatusBadRequest, err.Error()
	}
	if err := agentfeed.ValidateCallerAgentID(requested); err != nil {
		return "", http.StatusBadRequest, err.Error()
	}
	id, ok := httpAuthIdentity(r)
	if !ok {
		return "", http.StatusUnauthorized, "unauthorized"
	}
	if id.Privileged {
		if requested != "" {
			return requested, 0, ""
		}
		if strings.TrimSpace(id.AgentID) != "" {
			return strings.TrimSpace(id.AgentID), 0, ""
		}
		return defaultAgentID, 0, ""
	}
	bound := strings.TrimSpace(id.AgentID)
	if bound == "" {
		bound = defaultAgentID
	}
	if requested == "" {
		return bound, 0, ""
	}
	if !strings.EqualFold(requested, bound) {
		return "", http.StatusForbidden, fmt.Sprintf("forbidden: authenticated token is bound to agent_id %q and cannot act as %q", bound, requested)
	}
	return requested, 0, ""
}

func (s *Server) maxPayloadBytes() int64 {
	if s != nil && s.cfg.MaxPayloadBytes > 0 {
		return s.cfg.MaxPayloadBytes
	}
	return maxBodyBytes
}

func (s *Server) checkReceiverAllowList(sender, eventType string) error {
	if len(s.cfg.AllowedSenders) > 0 {
		if !containsFold(s.cfg.AllowedSenders, sender) {
			return errfmt.Errorf("forbidden: sender %q is not in receiver allow-list", sender)
		}
	}
	if len(s.cfg.AllowedEventTypes) > 0 {
		if !containsFold(s.cfg.AllowedEventTypes, eventType) {
			return errfmt.Errorf("forbidden: event_type %q is not in receiver allow-list", eventType)
		}
	}
	return nil
}

func containsFold(list []string, target string) bool {
	t := strings.TrimSpace(target)
	if t == "" {
		return false
	}
	return slices.ContainsFunc(list, func(item string) bool {
		return strings.EqualFold(strings.TrimSpace(item), t)
	})
}

func (s *Server) validateHostHeader(rawHost string) error {
	hostHeader := strings.TrimSpace(rawHost)
	if hostHeader == "" {
		return errfmt.Errorf("forbidden: Host header is required")
	}
	if strings.ContainsAny(hostHeader, "@ \t\r\n/\\") {
		return errfmt.Errorf("forbidden: malformed Host header rejected (%q)", hostHeader)
	}
	reqHost, reqPort, err := splitHostPortStrict(hostHeader)
	if err != nil {
		return errfmt.Errorf("forbidden: invalid Host header (%q)", hostHeader)
	}

	if mcp.IsLoopbackAddr(s.cfg.ListenAddr) {
		if !isLoopbackHost(reqHost) {
			return errfmt.Errorf("forbidden: non-loopback Host header rejected (%q)", hostHeader)
		}
		if reqPort != "" && s.explicitListenPort != "" && reqPort != s.explicitListenPort {
			return errfmt.Errorf("forbidden: Host port %q does not match listener port %q", reqPort, s.explicitListenPort)
		}
		return nil
	}

	if len(s.cfg.AllowedHosts) > 0 {
		if !containsFold(s.cfg.AllowedHosts, hostHeader) && !containsFold(s.cfg.AllowedHosts, reqHost) {
			return errfmt.Errorf("forbidden: Host header %q is not allowlisted", hostHeader)
		}
		return nil
	}

	listenHost, listenPort, err := splitHostPortStrict(s.cfg.ListenAddr)
	if err != nil {
		return errfmt.Errorf("forbidden: invalid listener address (%q)", s.cfg.ListenAddr)
	}
	if listenHost != "" && listenHost != "0.0.0.0" && listenHost != "::" {
		if !strings.EqualFold(reqHost, listenHost) {
			return errfmt.Errorf("forbidden: Host header %q does not match listener host", hostHeader)
		}
	}
	if reqPort != "" && listenPort != "" && listenPort != "0" && reqPort != listenPort {
		return errfmt.Errorf("forbidden: Host port %q does not match listener port %q", reqPort, listenPort)
	}
	return nil
}

func validateStrictOrigin(origin string, listenAddr string, allowedHosts []string) error {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil {
		return errfmt.Errorf("forbidden: cross-origin request rejected (%q)", origin)
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return errfmt.Errorf("forbidden: cross-origin scheme rejected (%q)", origin)
	}
	reqHost, _, err := splitHostPortStrict(u.Host)
	if err != nil {
		return errfmt.Errorf("forbidden: cross-origin host rejected (%q)", origin)
	}
	if mcp.IsLoopbackAddr(listenAddr) {
		if !isLoopbackHost(reqHost) {
			return errfmt.Errorf("forbidden: cross-origin request rejected (%q)", origin)
		}
		return nil
	}
	if len(allowedHosts) > 0 && !containsFold(allowedHosts, u.Host) && !containsFold(allowedHosts, reqHost) {
		return errfmt.Errorf("forbidden: cross-origin request rejected (%q)", origin)
	}
	return nil
}

func splitHostPortStrict(addr string) (host, port string, err error) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return "", "", errfmt.Errorf("empty host")
	}
	if strings.HasPrefix(trimmed, "[") {
		h, p, splitErr := net.SplitHostPort(trimmed)
		if splitErr == nil {
			return strings.Trim(h, "[]"), p, validatePortString(p)
		}
		if strings.HasSuffix(trimmed, "]") {
			inner := strings.TrimSuffix(strings.TrimPrefix(trimmed, "["), "]")
			if net.ParseIP(inner) != nil {
				return inner, "", nil
			}
		}
		return "", "", errfmt.Errorf("invalid bracketed host %q", addr)
	}
	if strings.Count(trimmed, ":") == 1 {
		h, p, splitErr := net.SplitHostPort(trimmed)
		if splitErr != nil || h == "" || p == "" {
			return "", "", errfmt.Errorf("invalid host:port %q", addr)
		}
		if err := validatePortString(p); err != nil {
			return "", "", err
		}
		return h, p, nil
	}
	if strings.Count(trimmed, ":") > 1 {
		if ip := net.ParseIP(trimmed); ip != nil {
			return trimmed, "", nil
		}
		return "", "", errfmt.Errorf("invalid ipv6 host %q", addr)
	}
	return trimmed, "", nil
}

func validatePortString(p string) error {
	n, err := strconv.Atoi(p)
	if err != nil || n < 0 || n > 65535 {
		return errfmt.Errorf("invalid port %q", p)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type tokenBucket struct {
	tokens     float64
	lastRefill time.Time
}

type rateLimiter struct {
	mu         sync.Mutex
	ratePerSec float64
	burst      float64
	buckets    map[string]*tokenBucket
	nowFn      func() time.Time
}

func newRateLimiter(perMinute, burst int) *rateLimiter {
	if perMinute <= 0 {
		perMinute = defaultRateLimitPerMinute
	}
	if burst <= 0 {
		burst = defaultRateLimitBurst
	}
	return &rateLimiter{
		ratePerSec: float64(perMinute) / 60.0,
		burst:      float64(burst),
		buckets:    make(map[string]*tokenBucket),
		nowFn:      time.Now,
	}
}

func (rl *rateLimiter) allow(key string) bool {
	if rl == nil {
		return true
	}
	now := rl.nowFn()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	if len(rl.buckets) >= maxRateLimiterBuckets {
		// Evict stale buckets to keep memory bounded.
		cutoff := now.Add(-5 * time.Minute)
		for k, b := range rl.buckets {
			if b.lastRefill.Before(cutoff) {
				delete(rl.buckets, k)
			}
		}
		if len(rl.buckets) >= maxRateLimiterBuckets {
			clear(rl.buckets)
		}
	}

	b, ok := rl.buckets[key]
	if !ok {
		rl.buckets[key] = &tokenBucket{
			tokens:     rl.burst - 1,
			lastRefill: now,
		}
		return true
	}
	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * rl.ratePerSec
		if b.tokens > rl.burst {
			b.tokens = rl.burst
		}
		b.lastRefill = now
	}
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

func clientRateLimitKey(r *http.Request) string {
	if tok, ok := parseBearerToken(r.Header.Get("Authorization")); ok {
		sum := sha256.Sum256([]byte(tok))
		return "tok:" + hex.EncodeToString(sum[:8])
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return "ip:" + host
	}
	return "ip:" + strings.TrimSpace(r.RemoteAddr)
}
